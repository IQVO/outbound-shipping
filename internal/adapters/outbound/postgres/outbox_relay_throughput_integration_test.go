//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/kafka"
	outboxrelay "github.com/claudioed/outbound-shipping/internal/adapters/outbound/outbox"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/application/outbox"
	"github.com/claudioed/outbound-shipping/internal/testing/kafkatest"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

// The relay sends one message per WriteMessages call (that is what keeps the
// stop-at-first-failure order), so the production writer must not linger on a
// batch that will never fill.
func TestRelayDrainsABacklogThroughTheProductionWriter(t *testing.T) {
	const rows = 50
	ctx := context.Background()
	repo := postgres.NewOutboxRepo(pgtest.NewPool(t))
	topic := kafkatest.Topic(t, "relay-throughput")
	msgs := make([]outbox.Message, rows)
	for i := range msgs {
		msgs[i] = outbox.Message{
			EventID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Topic: topic, EventType: "throughput",
			Subject: "s", Key: []byte(fmt.Sprintf("k-%d", i)), DataSchema: "urn:itest", Value: []byte("{}"),
		}
	}
	if err := repo.Insert(ctx, msgs...); err != nil {
		t.Fatal(err)
	}
	sink := kafka.NewRelaySink(kafkatest.Brokers(t))
	t.Cleanup(func() { _ = sink.Close() })
	relay := outboxrelay.NewOutboxRelay(repo, sink, nil)

	start := time.Now()
	n, err := relay.RelayOnce(ctx)
	took := time.Since(start)

	if err != nil || n != rows {
		t.Fatalf("published %d of %d: %v", n, rows, err)
	}
	t.Logf("published %d rows in %s (%.1f events/s)", n, took, float64(n)/took.Seconds())
	if took > 10*time.Second {
		t.Fatalf("draining %d rows took %s, want under 10s", rows, took)
	}
	kafkatest.ReadN(t, topic, rows, 30*time.Second)
}
