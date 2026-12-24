// Package a2a is the inbound Agent2Agent adapter: it exposes outbound-shipping
// to the agent ecosystem as a third driving adapter over the same
// application-layer read use cases the REST and MCP adapters use. It is built
// on the official A2A Go SDK (a2aproject/a2a-go/v2) and speaks JSON-RPC 2.0
// over HTTP, with the Agent Card served at the well-known path.
//
// Per docs/adr/0013-agent-surfaces.md, A2A is the DELEGATION channel between
// agents: a client sends a goal-shaped skill request as a structured message
// part and this agent answers from its own state through its own use cases.
// It is not a data-sync channel: facts still travel exclusively as CloudEvents
// on Kafka (ADR 0005), published through the transactional outbox by cmd/api.
//
// This agent is READ-ONLY, exactly like the MCP adapter: both skills read
// outbound-shipping data (shipment_status over GetLoad and GetBillOfLading,
// cutoff_risk over LoadsAtRisk). Staging, loading, closing, reopening,
// cancelling a load, voiding a bill of lading and the missed-load sweep stay
// on REST. Deps carries no write use case, so this package can neither write
// nor publish; it contains no outbound A2A client and calls no sibling
// context.
//
// Like the MCP adapter, this package depends inward on the application layer
// and the domain only, never on an outbound adapter or the REST adapter
// (TestA2AAdapterDependencyRule). The composition root (cmd/a2a) wires the
// concrete repositories into the use cases. Domain structs never leak across
// the message boundary.
package a2a

import (
	"context"
	"iter"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Config carries the deployment-specific identity of this agent: the absolute
// URL clients use to reach its JSON-RPC endpoint (advertised on the Agent
// Card) and the card version. It is supplied by the composition root from
// A2A_AGENT_URL; the card MUST advertise a URL agent clients can actually dial
// (in-cluster: http://<release>-a2a.<ns>.svc.cluster.local:8093/).
type Config struct {
	AgentURL string
	Version  string
}

// Reads is the read-only slice of the application layer the A2A skills need:
// five of the Queries use cases the REST and MCP adapters expose (GetLoad,
// GetBillOfLading, LoadsAtRisk, and the two review reads AuditLoad and
// ClosureChecklist of ADR 0014); *usecases.Queries implements it. The adapter
// holds this and nothing that can write (ADR 0013): the composition root
// wires no write seam at all.
type Reads interface {
	GetLoad(ctx context.Context, id shared.LoadID) (*outboundload.OutboundLoad, error)
	GetBillOfLading(ctx context.Context, n shared.BolNumber) (*billoflading.BillOfLading, error)
	LoadsAtRisk(ctx context.Context, site shared.SiteID, horizonHours int, limit int) ([]repository.LoadBoardRow, error)
	AuditLoad(ctx context.Context, id shared.LoadID) (loadreview.Audit, error)
	ClosureChecklist(ctx context.Context, id shared.LoadID) (loadreview.Checklist, error)
}

// Deps is everything the A2A skills need, injected by the composition root.
type Deps struct {
	Reads Reads
}

// Card builds this agent's Agent Card (ADR 0013, 0014). The surface is two
// curated, goal-shaped READ skills derived from the MCP tools get_load,
// get_bill_of_lading, loads_at_risk, audit_load and get_closure_checklist:
// this context's MCP charter is entirely read-only, so the agent is read-only
// too and never widens what the context exposes. cutoff_risk carries the tag
// authority:L1 (the level of the tool it fronts); shipment_status carries
// authority:L2 because its optional include=audit answer is the L2
// audit_load recommendation (ADR 0014). The card says it is read-only. The card declares no
// security schemes on purpose: this surface is unauthenticated by the same
// fleet-wide decision as REST and MCP; schemes are added here, not in a
// redesign, if that decision is ever reversed.
func Card(cfg Config) *a2a.AgentCard {
	return &a2a.AgentCard{
		Name:        "outbound-shipping",
		Description: "Outbound Shipping agent of the warehouse (read-only): it answers whether a load shipped, when, on which trailer and under which bill of lading (optionally with the load's pre-departure consistency audit or its closure checklist), and which open loads are at risk of missing their cutoff. It never changes data: staging, loading, closing, reopening or cancelling a load, voiding a bill of lading and the missed-load sweep stay on the REST API.",
		Version:     cfg.Version,
		Provider: &a2a.AgentProvider{
			Org: "IQVO",
			URL: "https://github.com/IQVO/outbound-shipping",
		},
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(cfg.AgentURL, a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{contentTypeJSON, "text/plain"},
		DefaultOutputModes: []string{contentTypeJSON, "text/plain"},
		Capabilities:       a2a.AgentCapabilities{Streaming: false},
		Skills: []a2a.AgentSkill{
			{
				ID:          skillShipmentStatus,
				Name:        "Check whether a load shipped",
				Description: "Answer whether one outbound load shipped, when, on which trailer and under which bill of lading. Pass loadId for a load (its state, door, trailer, cutoff, package count and short-ships; shipped is true once the load is SHIP_CONFIRMED) or bolNumber for a bill of lading (carrier, trailer, seal, package count, weight, ISSUED or VOIDED, and the departure instant: a bill of lading is issued at the trailer's departure, so shippedAt is its issue time) together with the load it certifies. Exactly one of the two is required. A load id alone carries no bill of lading number: the number is not readable from the load. Optional include adds one more answer about that load: include=audit returns the pre-departure consistency audit (findings, each with a stable code, a severity, the two sides compared and evidence ids, comparing the bill of lading data with the package scans, trailer and carrier held in the local copies; it also lists the checks the model cannot support, such as the seal reference and a hazmat flag) and include=checklist returns the ordered closure checklist (what the load still lacks to be closed out, each item met with the fact that satisfies it or unmet with what is missing). The audit is a recommendation (authority L2); the rest is a read. Answers a 404 problem when the id or number is unknown and a 400 problem for any other include value. Persists nothing.",
				Tags:        []string{"shipment", "load", "bill-of-lading", "audit", "checklist", "read", "authority:L2"},
				InputModes:  []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"shipment_status","arguments":{"loadId":"load-0f3a91"}}`,
					`{"skill":"shipment_status","arguments":{"bolNumber":"BOL-20261202-0001"}}`,
					`{"skill":"shipment_status","arguments":{"loadId":"load-0f3a91","include":"audit"}}`,
					`{"skill":"shipment_status","arguments":{"loadId":"load-0f3a91","include":"checklist"}}`,
				},
			},
			{
				ID:          skillCutoffRisk,
				Name:        "Find loads at risk of their cutoff",
				Description: "List the open outbound loads whose cutoff falls within the horizon, ordered by cutoff, with the minutes left and the staged, loaded and missed package counts of the projector-fed board (so a load whose staged and loaded counts lag its package count is the one at risk). Arguments, all optional: siteId (default every site), horizonHours (default 4) and limit (default 50, maximum 200). The board may lag the OLTP store by a few seconds. Answers a 400 problem for a limit above 200 or a negative horizon. Persists nothing.",
				Tags:        []string{"cutoff", "risk", "load", "read", "authority:L1"},
				InputModes:  []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"cutoff_risk","arguments":{}}`,
					`{"skill":"cutoff_risk","arguments":{"siteId":"SITE-1","horizonHours":2}}`,
				},
			},
		},
	}
}

// NewExecutor returns the AgentExecutor that maps an incoming message to a
// skill and answers with a single agent Message (a message-only agent in A2A
// terms): both curated skills are transactional request/response reads, so
// there is no long-running Task lifecycle to track. The response carries the
// caller's contextId (and taskId when the client referenced one) so a
// delegating saga can group its interactions.
func NewExecutor(deps Deps) a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			yield(answer(ctx, deps, ec), nil)
		}
	})
}

// Handler wires the executor into the transport-agnostic A2A request handler
// and wraps it in the JSON-RPC 2.0 HTTP handler, the only transport this
// agent ships (ADR 0013), mirroring the MCP adapter's "Streamable HTTP only"
// minimalism.
func Handler(executor a2asrv.AgentExecutor) http.Handler {
	return a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor))
}
