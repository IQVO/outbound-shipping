package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

// The topic wait (ADR 0017) is a busy loop only in shape: it must exit the
// moment every topic exists, keep retrying while it does not (no upper bound),
// log the wait at most every ~10 s, and turn a cancelled context into the
// context error (a clean stop). lazyReader must defer the reader, and so the
// group join, which happens inside kafkago.NewReader, until after the wait.

// probeStub scripts what the broker answers and counts the polls.
type probeStub struct {
	calls  int
	answer func(call int) (map[string]bool, error)
}

func (p *probeStub) probe(_ context.Context, _ []string, _ []string) (map[string]bool, error) {
	p.calls++
	return p.answer(p.calls)
}

// sleepStub records the backoff delays without sleeping.
type sleepStub struct{ delays []time.Duration }

func (s *sleepStub) sleep(_ context.Context, d time.Duration) error {
	s.delays = append(s.delays, d)
	return nil
}

func waitWithProbe(probe func(int) (map[string]bool, error)) (topicWait, *probeStub, *sleepStub) {
	stub := &probeStub{answer: probe}
	s := &sleepStub{}
	return topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"},
		logger: quiet(), probe: stub.probe, sleep: s.sleep, logEvery: time.Hour,
	}, stub, s
}

func TestTopicWaitReturnsOnceEveryTopicExists(t *testing.T) {
	w, probe, sleeps := waitWithProbe(func(int) (map[string]bool, error) { return map[string]bool{"t": true}, nil })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.await(ctx); err != nil {
		t.Fatalf("await = %v, want nil", err)
	}
	if probe.calls != 1 || len(sleeps.delays) != 0 {
		t.Fatalf("calls=%d sleeps=%v, want 1 poll and no sleep", probe.calls, sleeps.delays)
	}
}

func TestTopicWaitRetriesUntilTheTopicAppears(t *testing.T) {
	w, probe, sleeps := waitWithProbe(func(call int) (map[string]bool, error) {
		if call < 4 {
			return nil, nil // missing on the first three polls
		}
		return map[string]bool{"t": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.await(ctx); err != nil {
		t.Fatalf("await = %v, want nil", err)
	}
	want := []time.Duration{topicWaitInitial, 2 * topicWaitInitial, 4 * topicWaitInitial}
	if probe.calls != 4 || len(sleeps.delays) != len(want) {
		t.Fatalf("polls = %d, delays = %v, want 4 polls and %v", probe.calls, sleeps.delays, want)
	}
	for i := range want {
		if sleeps.delays[i] != want[i] {
			t.Fatalf("delay %d = %v, want %v (doubling backoff)", i, sleeps.delays[i], want[i])
		}
	}
}

func TestTopicWaitBackoffIsCapped(t *testing.T) {
	w, _, sleeps := waitWithProbe(func(int) (map[string]bool, error) { return nil, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_ = w.await(ctx) // never succeeds; the timeout ends it
	if len(sleeps.delays) == 0 {
		t.Fatal("no sleeps recorded")
	}
	for _, d := range sleeps.delays {
		if d > topicWaitMax {
			t.Fatalf("delay %v exceeds the cap %v", d, topicWaitMax)
		}
	}
}

func TestTopicWaitWaitsForEveryTopicOfAMultiTopicReader(t *testing.T) {
	stub := &probeStub{answer: func(call int) (map[string]bool, error) {
		if call < 3 {
			return map[string]bool{"a": true}, nil // "b" is still missing
		}
		return map[string]bool{"a": true, "b": true}, nil
	}}
	w := topicWait{brokers: []string{"b:9092"}, topics: []string{"a", "b"}, logger: quiet(), probe: stub.probe, sleep: (&sleepStub{}).sleep}
	if err := w.await(context.Background()); err != nil || stub.calls != 3 {
		t.Fatalf("await = %v after %d polls, want nil after 3 (one topic present is not enough)", err, stub.calls)
	}
}

func TestTopicWaitSurvivesProbeErrorsAndReturnsTheContextError(t *testing.T) {
	w, probe, _ := waitWithProbe(func(int) (map[string]bool, error) { return nil, errors.New("broker unreachable") })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := w.await(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("await = %v, want the context error (never a hard failure)", err)
	}
	if probe.calls < 2 {
		t.Fatalf("polls = %d, want retries despite probe errors", probe.calls)
	}
}

func TestTopicWaitCancelledContextCutsTheSleepShort(t *testing.T) {
	// The sleep is real: the cancellation must interrupt it.
	w := topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"}, logger: quiet(),
		probe:    func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil },
		logEvery: time.Hour,
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if err := w.await(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("await = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("await took %v; cancellation must cut the sleep short", elapsed)
	}
}

func TestTopicWaitLogsTheMissingTopicsAtMostEveryLogEvery(t *testing.T) {
	logs := &bytes.Buffer{}
	w := topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"}, logger: slog.New(slog.NewTextHandler(logs, nil)),
		probe:    func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil },
		sleep:    func(context.Context, time.Duration) error { return nil },
		logEvery: time.Hour, // one log for the first miss, none after
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = w.await(ctx)
	if n := strings.Count(logs.String(), "consumed topics do not exist yet"); n != 1 {
		t.Fatalf("logged %d times, want exactly 1 (first miss; then at most once per logEvery)", n)
	}
	if !strings.Contains(logs.String(), "missing_topics=[t]") {
		t.Fatalf("log line does not name the missing topic: %s", logs.String())
	}
}

func TestTopicWaitZeroValueIsANoop(t *testing.T) {
	// Struct-literal consumers (every unit test) must not wait.
	start := time.Now()
	if err := (topicWait{}).await(context.Background()); err != nil || time.Since(start) > 10*time.Millisecond {
		t.Fatalf("zero-value wait = %v after %v, want an immediate nil", err, time.Since(start))
	}
}

func TestLazyReaderBuildsOneRealReader(t *testing.T) {
	// A real kafkago.Reader starts joining a group inside NewReader; the point
	// here is only that open builds exactly one reader, from the consumer's own
	// config, that get/close see nothing before open, and that close releases it.
	l := &lazyReader{cfg: kafkago.ReaderConfig{Brokers: []string{"127.0.0.1:1"}, Topic: "lazy-reader-test", GroupID: "g"}}
	if l.get() != nil {
		t.Fatal("get before open returned a reader")
	}
	if err := l.close(); err != nil {
		t.Fatalf("close before open = %v, want nil (nothing to release)", err)
	}
	r1 := l.open()
	if r1 == nil {
		t.Fatal("open built no reader")
	}
	if r2 := l.open(); r2 != r1 || l.get() != r1 {
		t.Fatal("open built a second reader; it must build exactly one")
	}
	if cfg := l.built.Config(); cfg.Topic != "lazy-reader-test" || cfg.GroupID != "g" {
		t.Fatalf("reader topic/group = %q/%q, want the consumer's own config", cfg.Topic, cfg.GroupID)
	}
	if err := l.close(); err != nil {
		t.Fatalf("close = %v, want nil", err)
	}
}

// quiet is a logger that discards everything.
func quiet() *slog.Logger { return discardLogger() }

func TestRunCancelledDuringTheWaitReturnsTheContextErrorAndBuildsNoReader(t *testing.T) {
	noTopic := func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil }
	c := newConsumer("c", []string{"127.0.0.1:1"}, "t", "g", nil, quiet())
	c.wait.probe = noTopic
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if err := c.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run cancelled during the wait = %v, want context.Canceled (what the consume loop returns on a stop)", err)
	}
	if c.lazy.built != nil {
		t.Fatal("a reader was built although the topic never appeared")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close before the reader was built = %v, want nil", err)
	}
}

func TestMissingTopicsNamesOnlyTheAbsentOnes(t *testing.T) {
	got := missingTopics([]string{"a", "b"}, map[string]bool{"b": true})
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("missingTopics = %v, want [a]", got)
	}
}
