//go:build integration

package kafka

// A consumer group that joins while its topic does not exist yet must pick the
// topic up once it appears, without a restart (ADR 0017). Every consumer of
// this repo (fulfillment, dock, yard, cpt, layout and the analytics one) starts
// BEFORE its topic exists (the broker is described in
// topic_wait_broker_integration_test.go); the topics and one valid event per
// consumer appear ~3 s later; every consumer must handle its event.

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"
)

// seen records the CloudEvents ids the consumers' handlers received.
type seen struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (s *seen) add(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[string]bool{}
	}
	s.ids[id] = true
}

func (s *seen) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ids)
}

// recordOnly replaces every handler of c with one that records the event id:
// the consumer's real constructor (topic, group, reader config) is what the
// test exercises, not the use cases behind it.
func recordOnly(c *Consumer, rec *seen) (eventType string) {
	var types []string
	for typ := range c.Handlers {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		c.Handlers[typ] = func(_ context.Context, e ce.Event) error {
			rec.add(e.ID())
			return nil
		}
	}
	return types[0]
}

func cloudEventBytes(t *testing.T, id, typ string) []byte {
	t.Helper()
	e := ce.New()
	e.SetID(id)
	e.SetType(typ)
	e.SetSource("/outbound-shipping/topic-wait-itest")
	e.SetSubject("subject")
	e.SetTime(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	if err := e.SetData(ce.ApplicationJSON, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	b, err := e.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestEveryConsumerPicksUpItsTopicCreatedAfterStart is the red-first evidence
// for the one reader every consumer of this repo is built on (newConsumer).
func TestEveryConsumerPicksUpItsTopicCreatedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	brokers := startBrokerNoAutoCreate(ctx, t)
	logger := discardLogger()
	consumers := []*Consumer{
		NewFulfillmentConsumer(brokers, "late-fulfillment", FulfillmentUseCases{}, logger),
		NewDockConsumer(brokers, "late-dock", DockUseCases{}, logger),
		NewYardConsumer(brokers, "late-yard", YardUseCases{}, logger),
		NewCptConsumer(brokers, "late-cpt", CptUseCases{}, logger),
		NewLayoutConsumer(brokers, "late-layout", LayoutUseCases{}, logger),
		NewAnalyticsConsumer(brokers, "late-analytics", ProjectorUseCases{}, logger),
	}
	rec := &seen{}
	types := make([]string, len(consumers))
	for i, c := range consumers {
		types[i] = recordOnly(c, rec)
		t.Cleanup(func() { _ = c.Close() })
		runLate(ctx, t, c.Name, c.Run)
	}

	time.Sleep(3 * time.Second) // every consumer has joined (or is waiting): none of the topics exists
	for i, c := range consumers {
		createTopicAndWaitForLeader(ctx, t, brokers[0], c.Topic)
		publishOne(ctx, t, brokers, c.Topic, cloudEventBytes(t, "late-"+c.Name, types[i]))
	}
	waitFor(ctx, t, "every consumer picked its topic up after it appeared", func() bool { return rec.count() == len(consumers) })
}

// runLate starts run and, on cleanup, stops it and requires a clean stop.
func runLate(ctx context.Context, t *testing.T, name string, run func(context.Context) error) {
	t.Helper()
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- run(runCtx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%s stopped with %v, want a clean stop", name, err)
			}
		case <-time.After(15 * time.Second):
			t.Errorf("%s did not stop after cancellation", name)
		}
	})
}

func waitFor(ctx context.Context, t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for !cond() {
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
