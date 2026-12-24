//go:build integration

package main

// The REAL entry point: run() with the documented environment over a fresh
// testcontainers Postgres. Source: docs/docs/operations/configuration.md,
// "cmd/a2a" (DATABASE_URL and A2A_AGENT_URL required, A2A_ADDR the listen
// address, the card advertises A2A_AGENT_URL, no Kafka variable) and
// cmd/a2a/main.go (SIGINT/SIGTERM drain the server gracefully, run returns nil).

import (
	"syscall"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

func TestRunBootsOnTheDocumentedEnvironmentAndDrainsOnSIGTERM(t *testing.T) {
	url := pgtest.EmptyURL(t) // no migrations: the binary applies them at boot
	addr := freeAddr(t)
	t.Setenv("DATABASE_URL", url)
	t.Setenv("A2A_AGENT_URL", testAgentURL)
	t.Setenv("A2A_ADDR", addr)
	t.Setenv("SERVICE_VERSION", "it") // also the card's version
	t.Setenv("LOG_LEVEL", "error")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "") // telemetry off
	t.Setenv("KAFKA_BROKERS", "")               // never needed: this binary never dials Kafka

	done := make(chan error, 1)
	go func() { done <- run() }()
	base := "http://" + addr + "/"

	ready := false
	for deadline := time.Now().Add(60 * time.Second); !ready && time.Now().Before(deadline); {
		select {
		case err := <-done:
			t.Fatalf("run returned before serving: %v", err)
		default:
		}
		if code, _ := getJSON(t, base+"healthz"); code == 200 {
			ready = true
		} else {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if !ready {
		t.Fatal("the agent never answered /healthz")
	}

	// The card is served from the well-known path and advertises
	// A2A_AGENT_URL; a skill call over the discovered client reads the
	// freshly migrated (empty) database and answers the documented 404.
	card, client := discover(t, base, base)
	checkAgentCard(t, card, testAgentURL)
	ask(t, client, "shipment_status", map[string]any{"loadId": "load-ghost"}).wantProblem("load-not-found", 404)
	if r := ask(t, client, "cutoff_risk", map[string]any{}); r.summary != "no load at risk of its cutoff" ||
		len(r.at(rows).([]any)) != 0 {
		t.Fatalf("cutoff_risk on an empty database = %s", r.dump())
	}

	// SIGTERM is the documented graceful stop; the signal is retried until
	// run returns (the handler registered once in the helpers stays alive).
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(30 * time.Second)
	for {
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("a SIGTERM must drain cleanly, run returned %v", err)
			}
			return
		case <-tick.C:
		case <-timeout:
			t.Fatal("run did not return after SIGTERM")
		}
	}
}
