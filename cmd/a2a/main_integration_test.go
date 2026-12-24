//go:build integration

package main

// The cmd/a2a integration test: the real router and real buildDeps over
// testcontainers Postgres (internal/testing/pgtest), driven by the a2a SDK
// client the way a delegating agent drives it — discovered from the served
// /.well-known/agent-card.json, not built from a local card.
//
// What it proves, and where it is documented:
//   - the binary boots on a FRESH database, running the idempotent embedded
//     migrations itself (cmd/a2a/main.go buildDeps; ADR 0013 section 3),
//   - the Agent Card is served at /.well-known/agent-card.json, advertises
//     A2A_AGENT_URL over JSON-RPC, declares no security scheme and two skills
//     with their authority tags (ADR 0013 sections 2 and 4; ADR 0014 section 4:
//     shipment_status L2, cutoff_risk L1), and says it is read-only,
//   - /healthz answers 200 {"status":"ok"}; JSON-RPC is mounted at "/" and
//     "/a2a" (cmd/a2a/router.go, ADR 0013),
//   - every documented skill answers from state the application layer wrote,
//   - the agent is READ-ONLY (ADR 0013 section 3, "can never insert into the
//     outbox"): outbox_events, seeded non-zero through the real write use
//     cases, is unchanged after every read.

import (
	"os"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	// The database this test uses is booted by internal/testing/pgtest; the
	// blank import keeps the testcontainers rule visible to the package
	// (TestPostgresIntegrationTestsUseTestcontainers).
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pgtest.Shutdown()
	os.Exit(code)
}

func TestA2AAnswersWhatTheApplicationWroteAndNeverWrites(t *testing.T) {
	url := pgtest.EmptyURL(t) // the binary migrates it itself
	// run() reads DATABASE_URL from the environment and buildDeps derives the
	// migrations DSN from it (MIGRATIONS_DATABASE_URL defaults to it), so the
	// test sets the documented variable exactly as the deployment does.
	t.Setenv("DATABASE_URL", url)

	s := seedOverTheApplicationsOwnUseCases(t, url)
	before := s.outboxRows(t)
	if before == 0 {
		t.Fatal("the real write use cases must have left outbox rows: an unchanged zero would prove nothing")
	}

	base, advertised := serveAgent(t, url)
	card, client := discover(t, base, base)
	checkAgentCard(t, card, advertised)

	if code, body := getJSON(t, base+"healthz"); code != 200 || body != `{"status":"ok"}` {
		t.Fatalf("/healthz = %d %q, want 200 {\"status\":\"ok\"}", code, body)
	}

	t.Run("shipment_status", func(t *testing.T) { checkShipmentStatus(t, client, s) })
	t.Run("shipment_status problems", func(t *testing.T) { checkShipmentStatusProblems(t, client, s) })
	t.Run("include=audit", func(t *testing.T) { checkAudit(t, client, s) })
	t.Run("include=checklist", func(t *testing.T) { checkChecklist(t, client, s) })
	t.Run("cutoff_risk", func(t *testing.T) { checkCutoffRisk(t, client, s) })
	t.Run("second JSON-RPC mount /a2a", func(t *testing.T) {
		_, viaA2A := discover(t, base, base+"a2a")
		r := ask(t, viaA2A, "shipment_status", map[string]any{"loadId": s.shipLoad})
		if r.at(status+"shipped") != true {
			t.Fatalf("/a2a must answer as / does: %s", r.dump())
		}
	})

	if after := s.outboxRows(t); after != before {
		t.Fatalf("outbox rows %d -> %d: the read-only A2A agent wrote an event", before, after)
	}
}

// checkAgentCard asserts the card as SERVED (before the client-side rewrite).
func checkAgentCard(t *testing.T, card *a2a.AgentCard, advertised string) {
	t.Helper()
	if card.Name != "outbound-shipping" || card.Version != "it" {
		t.Fatalf("card identity = %q %q", card.Name, card.Version)
	}
	if len(card.SupportedInterfaces) != 1 || card.SupportedInterfaces[0].URL != advertised ||
		card.SupportedInterfaces[0].ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Fatalf("the card must advertise A2A_AGENT_URL over JSON-RPC, got %+v", card.SupportedInterfaces)
	}
	if card.SecuritySchemes != nil || len(card.SecurityRequirements) != 0 || card.Capabilities.Streaming ||
		!strings.Contains(card.Description, "read-only") {
		t.Fatalf("the card is unauthenticated (no security scheme), message-only (no streaming) and says it is read-only: %+v", card)
	}
	if level := authorityTags(card); len(card.Skills) != 2 || level["shipment_status"] != "L2" || level["cutoff_risk"] != "L1" {
		t.Fatalf("skills = %d, authority tags = %v, want shipment_status L2 and cutoff_risk L1", len(card.Skills), level)
	}
}

// authorityTags maps each skill id to the level of its "authority:<level>" tag.
func authorityTags(card *a2a.AgentCard) map[string]string {
	level := map[string]string{}
	for _, sk := range card.Skills {
		for _, tag := range sk.Tags {
			if strings.HasPrefix(tag, "authority:") {
				level[sk.ID] = strings.TrimPrefix(tag, "authority:")
			}
		}
	}
	return level
}
