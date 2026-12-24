# ADR 0013: Agent surfaces: MCP read parity and a read-only A2A agent

## Status

Accepted (2026-12-02). Plan items OS-M1 and OS-A1 of the agentic-gap plan (section 4.3). Adopts the fleet rules
`a2a` and `agent-authority` and the Agent Router split for MCP and A2A routes. Supersedes nothing: ADR 0008 stands
(the observability standard now also covers a third binary), and the sentences "there is no A2A adapter"
(ADR 0012) and "no a2a process" (ADR 0008) describe the state before this change.

## Context

The MCP charter of this context is **read-only**: `cmd/mcp` serves `loads_at_risk` and `missed_loads` and nothing
that writes. The questions put to shipping are status questions ("did this load leave, when, on which trailer,
under which bill of lading") and cutoff risk ("which open loads will miss their cutoff"). Two of those cannot be
asked of the MCP server today, although the REST adapter answers them with three GETs, and an agent that wants to
delegate the goal (rather than assemble the tools) has no A2A endpoint to call.

The fleet rule is that an agent surface never widens what the context exposes: a read-only MCP charter means a
read-only agent, with no write use case in its dependencies, no publisher and no Kafka environment.

## Decision

**1. MCP read parity.** Three L1 tools join `loads_at_risk` and `missed_loads`. Each wraps the `Queries` use case
that already backs a REST GET; none adds a read model:

| Tool | REST GET | Use case |
|---|---|---|
| `get_load` | `GET /loads/{loadId}` | `Queries.GetLoad` |
| `list_loads` | `GET /loads` | `Queries.ListLoads` (same filters, same limit bounds, same cursor) |
| `get_bill_of_lading` | `GET /bills-of-lading/{bolNumber}` | `Queries.GetBillOfLading` |

All three are annotated read-only, idempotent and closed-world, with `com.warehouse/authority: L1`. The golden
registry (`governance_test.go`) pins the five-tool set. `GET /loads/{loadId}/packages` and
`GET /reports/load-adherence` also exist but are not named by the contract and get no tool. The write-verb
detector of the registry treats `load` as a verb only in the leading position, so `get_load` is read and
`load_package` would still be refused.

**2. A read-only A2A agent, `cmd/a2a`.** A third deployable beside `cmd/api` and `cmd/mcp`, port 8093, the Agent
Card at `/.well-known/agent-card.json`, JSON-RPC at `/` and `/a2a`, unauthenticated (the 2026-09-11 revert covers
A2A), message-only. Two goal-shaped skills, both L1:

| Skill | Answers | Reads through |
|---|---|---|
| `shipment_status` | did this load ship, when, on which trailer, under which bill of lading | `GetLoad` (`loadId`) or `GetBillOfLading` then `GetLoad` (`bolNumber`); exactly one id |
| `cutoff_risk` | the open loads inside the risk window and their staged, loaded and missed counts | `LoadsAtRisk`, the use case behind `loads_at_risk` (`siteId`, `horizonHours`, `limit`, all optional) |

`shipped` is true exactly when the load is `SHIP_CONFIRMED`. `shippedAt` is the bill of lading's issue time: the
bill is issued at the trailer's departure (`ConfirmOnDeparture`), so it is the departure instant, and it is
reported only when a bill of lading was read **and** its load is `SHIP_CONFIRMED`; otherwise it is omitted, never
guessed. Rejections are answered in-band as RFC 7807-shaped problems with the REST adapter's slugs and status
classes (`load-not-found` 404, `bol-not-found` 404, `invalid-parameter` 400, `internal-error` 500, plus the
A2A-only `malformed-skill-request`, `unknown-skill`, `invalid-argument`, `invalid-limit`); a 500 never carries
infrastructure text.

**3. The read-only charter is structural, not a convention.**

- `a2a.Deps` holds one field, `Reads`, an interface of exactly `GetLoad`, `GetBillOfLading` and `LoadsAtRisk`
  (`*usecases.Queries` implements it). A test fails when a method or a field is added.
- `cmd/a2a` builds no unit of work, event sink, outbox repository or publisher; it never starts the relay or a
  consumer, and it reads no `KAFKA_BROKERS`, consumer-group or outbox variable (`TestA2AAgentIsReadOnly` scans the
  imports, the `postgres.*` constructors and the string literals of the adapter and of `cmd/a2a`, and fails on a
  fixture of each write seam). The chart's a2a Deployment renders none of those variables either.
- `TestA2AAdapterDependencyRule`: the adapter depends only on the application and domain layers and nothing else
  depends on it.
- No outbound A2A client and no call to a sibling context (hard rule 6 of the service stands).

**4. Deployment.** The chart gains `a2a` templates (Deployment, Service, HTTPRoute) and an `a2a` values block, all
**default off**, command `/app/a2a` from the image the Dockerfile already builds for every `cmd/*`. `A2A_AGENT_URL`
is mandatory and absolute; the chart defaults it to the Service's in-cluster DNS name. The route
`/api/a2a/outbound-shipping` (rewritten to `/`) carries **no `konghq.com` annotation** and takes its parentRefs from
the platform anchor (`warehouse-infra` `helm-values/_platform.yaml`, `a2a.route.parentRefs`, the `agent-router`
Gateway), never from `gatewayApi.parentRefs`. The MCP templates already existed and cover the three new tools: no
new component, no new value. `warehouse-infra` turning the component on is that repository's decision.

## Consequences

- An agent can read a load, page through loads, read a bill of lading and ask the two goal-shaped questions
  without REST access. Nothing it can do changes data.
- **Two answers the contract asks for are not readable today, and this ADR does not invent a read model for them:**
  a load does not carry its bill of lading number and no REST GET finds a bill by load (`BolRepo.GetByLoad` is on the
  port, but no `Queries` use case or REST route reads through it), so `shipment_status` answers "which bill of lading" when the caller holds the
  number, and answers a load id with the load alone; and there is no `GET /packages/{id}`, so "did this package
  ship" is answerable through the load's package list on REST but not by a skill. Closing either needs a new GET
  (a use case plus an openapi change) first, then a tool and a skill field in a later ADR.
- A third binary shares the database: `cmd/a2a` runs the same idempotent embedded migrations as `cmd/api` and
  `cmd/mcp` (advisory-locked), so it can boot first against a fresh database.
- The Agent Card is the discovery contract: a change to a skill or an argument also updates the fleet card index
  in warehouse-docs.
- `a2aproject/a2a-go/v2` is pinned at v2.9.0, the version the reference implementations (warehouse-planning,
  seller-inbound, asrs-control) run on `develop`; the fleet rule text still says v2.7.0.
- Out of scope, listed in the plan and not built here: `audit_load` (YF-39, L2), `get_closure_checklist` (YF-40,
  L1), and missed-pickup recovery (re-booking is dock-scheduling's decision and must arrive there as an event).
- Whether this service is deployed on k3s at all is a wave-0 question outside this repository; the chart
  components stay off until warehouse-infra enables them.
