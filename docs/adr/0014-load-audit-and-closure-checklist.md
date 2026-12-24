# ADR 0014: Load audit and closure checklist: two read tools over the local copies

## Status

Accepted (2026-12-02). Plan items YF-39 (`audit_load`, L2) and YF-40 (`get_closure_checklist`, L1) of the agentic-gap
plan (section 4.3, wave 2). Extends ADR 0013 (agent surfaces) and fulfils the two items it listed as out of scope.
Adopts the fleet rules `agent-authority` and `a2a`. Supersedes nothing: the MCP charter stays read-only and the A2A
agent stays read-only.

## Context

Dock supervisors and the agents that help them ask two questions that no read answers today: "is this load consistent
enough to let it leave?" and "what does this load still lack before it is closed out?". Both are answerable from facts
`outbound-shipping` already holds in its own tables and event-fed copies: the load, its packages, the appointment copy
that names the carrier and, once the trailer has left, the bill of lading.

Two facts of the model shape the answer and are easy to get wrong:

- **There is no bill of lading before ship-confirm.** ADR 0002 makes ship-confirm follow the physical departure: the bill
  is issued by `ConfirmOnDeparture` in the same transaction as `ShipmentConfirmed`, from the departure's seal, the
  appointment copy's carrier and the shipped packages. An audit "of the bill of lading before ship-confirm" therefore
  cannot compare a document that does not exist yet. What it can check is the facts the bill **will be built from**,
  and, after ship-confirm, the issued bill against those facts.
- **The seal is not held before the departure.** The seal arrives in yard-management's `TrailerDeparted`, is consumed
  once, and lives afterwards only on the bill of lading, which the aggregate refuses to issue or rehydrate without one.
  There is no local seal copy.

The fleet rules fix the rest: a read-only MCP charter means a read-only agent (no write use case, no publisher); a tool
that recommends is L2, one that reads facts is L1; deterministic code decides and no LLM runs inside a service; no
live call into a sibling context.

## Decision

**1. Two pure domain functions in `internal/domain/loadreview`.** `AuditLoad(Facts) Audit` and
`ClosureChecklist(Facts) Checklist`. They take plain value facts and return plain values: no I/O, no clock, no
randomness, no mutation of the input, findings in the order of one check table, so the same facts always give the same
answer. The package is in the fast mutation set (`make mutation`, CI `mutation-fast`); every check, every severity
branch and every boundary (the half-gram weight tolerance, the 25-id evidence cap) is pinned by a test that kills its
mutants.

**2. Two application read use cases on `Queries`.** `Queries.AuditLoad` and `Queries.ClosureChecklist` gather the facts
through the existing ports (`LoadRepo.Get`, `PackageRepo.ListByLoad` paged by 200, `BolRepo.GetByLoad`, and the
appointment copy) and call the pure functions. They change nothing, raise no event and call no sibling. The appointment
copy comes in through a new **Get-only port**, `ports.AppointmentReader` (`ports.AppointmentCopy` already satisfies it),
so the read-only binaries can look an appointment up but never save one. The three reads are not one snapshot: a
departure landing between them can show a CLOSED load next to a bill already issued, and the next call is exact.
`Queries.Appointments` is required for these two reads (`ErrReviewNotWired` otherwise, a composition-root error);
`cmd/api`, `cmd/mcp` and `cmd/a2a` wire it.

**3. Two MCP tools** next to the five of ADR 0013, both `ReadOnlyHint: true`, `IdempotentHint: true`,
`OpenWorldHint: false`, input `load_id`:

| Tool | Authority | Returns |
|---|---|---|
| `audit_load` | **L2** (recommends: findings to act on elsewhere, changes nothing) | `load_id`, `state`, `phase` (`pre_departure`, `post_departure`, `not_applicable`), `verdict` (`consistent`, `review` = warnings only, `inconsistent` = at least one error, `not_applicable` for a cancelled load), `findings[]`, `checked[]` (the codes that ran), `not_checked[]` (what the model cannot support, with the reason) |
| `get_closure_checklist` | **L1** | `load_id`, `state`, `status` (`open`, `complete`, `not_applicable`), `unmet`, `next`, `items[]` in order, `not_modelled[]` |

Each finding has a stable `code`, a `severity` (`error` or `warning`), `message`, the two sides compared (`expected`,
`actual`) and `evidence[]`: ids of the facts that prove it, each `{kind, id}` with kind `load`, `package`,
`bill_of_lading`, `appointment` or `trailer`. Package ids are capped at 25 per finding and `more_evidence` counts the
rest. Each checklist item has `order`, `code`, `description`, `met`, and either `fact` (`{kind, id, detail}`, the fact
that satisfies it) when met or `missing` (what is lacking) when not. The golden registry
(`internal/adapters/inbound/mcp/governance_test.go`) pins the seven tools and the level of each; the tool names carry no
write verb. No REST route is added (these are derived reads for agents), so `apis/openapi.yaml` is unchanged.

**4. A2A: extend the existing skill, add no skill.** `shipment_status` gains an optional `include` argument,
`audit` or `checklist` (anything else is a 400 `invalid-argument`). The answer for the load the skill already read gains
an `audit` or a `checklist` member; the one-line summary gains `; audit: ...` or `; checklist: ...`. By `bolNumber` the
review is of the load the bill certifies. The card keeps **two skills**; `Deps` keeps its single `Reads` field, now an
interface of five read use cases (`GetLoad`, `GetBillOfLading`, `LoadsAtRisk`, `AuditLoad`, `ClosureChecklist`), none a
write. **`shipment_status` is tagged `authority:L2`** (it was L1): one skill carries one level and `include=audit`
returns the L2 `audit_load` recommendation, so declaring L1 would understate it. `cutoff_risk` stays L1. For a caller
the gating is the same (neither level needs an approval); a controller that prefers the skill at L1 flips the tag and the
one assertion in `authority_test.go`. `cmd/a2a` may construct `postgres.NewAppointments` (added to the read-only
fitness allow-list with a sensor case proving `postgres.NewCopies` still bites); it hands the bundle to `Queries`,
whose field is the Get-only port.

**5. The checks that exist.** All run from the local copies; "pre" is a PLANNED, LOADING or CLOSED load, "post" a
SHIP_CONFIRMED one. A CANCELLED load is `not_applicable`.

| Code | Runs on | Severity | Compares |
|---|---|---|---|
| `trailer_not_attached` | CLOSED | error | a trailer id: a CLOSED load with none can never be matched by a `TrailerDeparted` |
| `carrier_unresolved` | every non-cancelled state | error on CLOSED (the departure would fail to issue the bill), warning otherwise | the load's appointment id, the appointment copy and its carrier |
| `carrier_scac_missing` | CLOSED, post | warning | the copy's SCAC, when the carrier resolved |
| `package_count_mismatch` | CLOSED, post | error | the count recorded at close against packages LOADED (pre) or SHIPPED (post): "package count vs scanned count" |
| `packages_outstanding` | every non-cancelled state | error on CLOSED, warning otherwise | packages still EXPECTED or STAGED |
| `package_loaded_not_shipped` | post | error | packages still LOADED after ship-confirm (a crash between the package saves) |
| `short_ship_mismatch` | CLOSED, post | error | the short-ships recorded at close against the SHORT_SHIPPED packages, both directions |
| `package_weight_missing` | CLOSED, post | warning | scanned packages with no manifested weight (the bill's total weight is then understated) |
| `bol_missing` | post | error | a bill of lading exists for the SHIP_CONFIRMED load |
| `bol_voided` | post | warning | the bill is ISSUED, not VOIDED |
| `bol_package_count_mismatch` | post | error | the bill's count against the SHIPPED packages |
| `bol_weight_mismatch` | post | error | the bill's total weight against the sum of SHIPPED weights (tolerance half a gram) |
| `bol_trailer_mismatch` | post | error | the bill's trailer against the load's trailer |
| `bol_carrier_mismatch` | post | error | the bill's carrier and SCAC against the appointment copy: "carrier on the BOL differs from the load carrier" (the load holds no carrier field, so its carrier is the appointment's) |

The closure checklist is nine ordered items, each met with its satisfying fact or unmet with what is missing:
`door_assigned`, `trailer_docked`, `loading_started`, `packages_accounted`, `load_closed`, `carrier_known`,
`ship_confirmed`, `departure_recorded` (the trailer, seal and instant the bill of lading holds: the departure instant is
held nowhere else), `bol_issued` (a bill that is ISSUED, not VOIDED; a void does not undo the departure). A
`not_applicable` checklist for a cancelled load has no items.

**6. The checks the model cannot support, and the reason** (also returned in `not_checked` / `not_modelled`, so an agent
never reads silence as a pass):

| Wanted | Why it is not built |
|---|---|
| Missing seal reference | before departure no seal is held locally (it first arrives in `TrailerDeparted`); after it the bill cannot exist without one, so the check could never fire. Reported as `seal_reference` in `not_checked`. |
| Hazmat flag mismatch | no package, load or bill carries a hazmat attribute: `PackageManifested` has `source_order_id`, `cpt` and `weight_g` only (ADR 0003). The hazmat attribute in the contracts belongs to facility-layout zones (`hazmat` on a zone), and yard-management's `hazmat_class` is in fact the ISO 17712 class of a seal; neither is a hazardous-materials flag of a package or a load, and neither is consumed here. Reported as `hazmat_flag`. |
| Bill of lading before ship-confirm | the bill does not exist yet (ADR 0002); the audit checks what it will be built from. Reported as `bill_of_lading_comparison` on the pre phase. |
| Altered or incomplete document detection | the bill is a row with no document body, hash or revision history; only its fields can be compared. |
| Signed bill of lading, proof of delivery | no signature or signer is recorded, and delivery belongs to the last-mile contexts. Reported in `not_modelled` of the checklist. |
| Scan history and timestamps | only the package's current state is kept; "scanned count" means packages in LOADED (SHIPPED after departure). |
| Carrier substitution by policy (plan item 7 of brief A) | no carrier policy exists in the model. |

**7. The MCP handler is really stateless (separate commit).** `mcp.Handler` said stateless but passed nil options, so
`initialize` issued an `Mcp-Session-Id` and `server/discover` was refused. It now passes
`StreamableHTTPOptions{Stateless: true}` as seller-inbound does, with raw-POST tests of the wire facts. This is a fix of
wave 1, not part of the decision above.

## Consequences

- An agent can ask one question per load and get a verdict with the facts that prove it, from MCP or from the existing
  `shipment_status` skill, without REST access. Nothing it can do changes data.
- The audit before departure checks the load's own consistency, not a document. Operators who expect "the BOL" to be
  compared before ship-confirm must read the `bill_of_lading_comparison` entry in `not_checked`: closing that gap needs
  a bill (or its draft) to exist before the departure, which is a change to ADR 0002 and out of scope here.
- Because the carrier is read from the appointment copy (last writer wins), a re-booking after the bill was issued shows
  as `bol_carrier_mismatch`. That is intended: the bill certifies the carrier at departure and the copy is what dock
  scheduling says now.
- `shipment_status` moves from L1 to L2 on the card. A fleet registry that imports skill authority (iqvo-assets-control)
  sees the change on the next import; the card index in warehouse-docs changes with it.
- A new package, `loadreview`, joins `MUTATION_FAST_PKGS` and the `mutation-fast` job; the measured result is 88 mutants,
  88 killed, 100% efficacy and mutator coverage.
- The A2A agent depends on one more postgres constructor (`NewAppointments`). The read-only fitness test allows it by
  name and the Get-only port keeps the write unreachable; a future write on that bundle needs the port, not the
  allow-list, to be widened first.
- Out of scope, unchanged from ADR 0013: missed-pickup recovery (re-booking is dock-scheduling's decision and must reach
  it as an event).
