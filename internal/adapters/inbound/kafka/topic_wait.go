package kafka

import (
	"context"
	"log/slog"
	"sync"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

// topicWait delays a consumer group join until every topic the consumer reads
// exists on the cluster (ADR 0017). kafka-go's group leader assigns NO
// partitions for a topic that is missing at join time, and with
// WatchPartitionChanges off (the default, and this repo's readers) nothing
// ever triggers the rebalance when the topic later comes into being: the
// consumer stays silent until a restart, forever on a fresh cluster before the
// producer's first event.
//
// The wait polls the broker metadata for the consumed topics and only then
// lets the reader be constructed (see lazyReader: the group join starts in
// kafkago.NewReader itself, not at the first fetch). It has NO upper bound (a
// fresh cluster may take arbitrarily long to publish its first event), logs
// the wait at most every ~10 s, and exits on a cancelled context with the
// context error (the caller's drain treats that as a clean stop). It never
// creates a topic and never touches /readyz: readiness keeps checking the
// broker only, not the topics.
type topicWait struct {
	brokers []string
	topics  []string
	logger  *slog.Logger

	// probe, sleep and logEvery are test hooks; nil/zero => the real metadata
	// round trip, the real ctx-cancellable sleep, ~10 s.
	probe    func(ctx context.Context, brokers, topics []string) (map[string]bool, error)
	sleep    sleepFunc
	logEvery time.Duration
}

const (
	// topicWaitInitial doubles on every miss, capped at topicWaitMax.
	topicWaitInitial = 250 * time.Millisecond
	topicWaitMax     = 5 * time.Second
	// topicWaitLogEvery bounds how often the still-waiting line is logged.
	topicWaitLogEvery = 10 * time.Second
	// topicWaitRequestTimeout bounds one metadata round trip.
	topicWaitRequestTimeout = 5 * time.Second
)

// newTopicWait builds the wait for one reader's topics.
func newTopicWait(brokers, topics []string, logger *slog.Logger) topicWait {
	return topicWait{brokers: brokers, topics: topics, logger: logger}
}

// await blocks until every topic in w.topics exists with a leader, and returns
// nil. It gives up only on a cancelled context (returning its error); there is
// no timeout, by decision.
func (w topicWait) await(ctx context.Context) error {
	if len(w.brokers) == 0 || len(w.topics) == 0 {
		return nil // a struct-literal consumer (unit tests) waits on nothing
	}
	probe, sleep, logEvery := w.hooks()
	logger := defaultLogger(w.logger)
	delay := topicWaitInitial
	var lastLog time.Time // zero: the first miss logs immediately
	for {
		exists, err := probe(ctx, w.brokers, w.topics)
		missing := missingTopics(w.topics, exists)
		if err == nil && len(missing) == 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(lastLog) >= logEvery {
			logger.InfoContext(ctx, "consumed topics do not exist yet; the consumer group has not joined",
				"missing_topics", missing, "error", describeErr(err))
			lastLog = time.Now()
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, topicWaitMax)
	}
}

// hooks resolves the test hooks to their defaults.
func (w topicWait) hooks() (func(context.Context, []string, []string) (map[string]bool, error), sleepFunc, time.Duration) {
	probe, sleep, logEvery := w.probe, w.sleep, w.logEvery
	if probe == nil {
		probe = metadataProbe
	}
	if sleep == nil {
		sleep = sleepCtx
	}
	if logEvery <= 0 {
		logEvery = topicWaitLogEvery
	}
	return probe, sleep, logEvery
}

// missingTopics returns the wanted topics absent from exists.
func missingTopics(topics []string, exists map[string]bool) []string {
	var missing []string
	for _, t := range topics {
		if !exists[t] {
			missing = append(missing, t)
		}
	}
	return missing
}

// metadataProbe asks the cluster for the named topics' metadata over a FRESH
// transport. Freshness is not optional: kafka-go's transport serves metadata
// requests from its cached cluster layout, so a shared transport would keep
// answering "does not exist" after the topic appeared. The cache is populated
// only by the transport's own discovery request, which asks for ALL topics, so
// this probe observes the cluster without ever creating a topic: the service
// never creates the topics it consumes.
func metadataProbe(ctx context.Context, brokers, topics []string) (map[string]bool, error) {
	transport := &kafkago.Transport{}
	defer transport.CloseIdleConnections()
	client := &kafkago.Client{Addr: kafkago.TCP(brokers...), Transport: transport, Timeout: topicWaitRequestTimeout}
	resp, err := client.Metadata(ctx, &kafkago.MetadataRequest{Addr: kafkago.TCP(brokers...), Topics: topics})
	if err != nil {
		return nil, err
	}
	exists := make(map[string]bool, len(topics))
	for _, t := range resp.Topics {
		if t.Error != nil {
			continue // unknown or decommissioning: not there yet
		}
		for _, p := range t.Partitions {
			if p.Leader.ID != 0 {
				exists[t.Name] = true
				break
			}
		}
	}
	return exists, nil
}

// lazyReader defers kafkago.NewReader until the topic wait has passed: the
// consumer group join starts INSIDE NewReader (verified against a real
// broker), so a reader constructed before its topic exists joins against
// nothing and never recovers. cfg is the consumer's own reader config; open
// builds the real reader exactly once, after await returned nil. A Reader
// injected on the consumer struct (unit tests) never reaches lazyReader.
type lazyReader struct {
	mu    sync.Mutex
	cfg   kafkago.ReaderConfig
	built *kafkago.Reader
}

// open builds the real reader once and returns it. Call only after
// topicWait.await succeeded.
func (l *lazyReader) open() Reader {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.built == nil {
		l.built = kafkago.NewReader(l.cfg)
	}
	return l.built
}

// get returns the reader open built, or nil before it ran.
func (l *lazyReader) get() Reader {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.built == nil {
		return nil
	}
	return l.built
}

// close releases the reader open built; nil (never opened) is a no-op, so
// Close before Run stays safe.
func (l *lazyReader) close() error {
	if r := l.get(); r != nil {
		return r.Close()
	}
	return nil
}
