# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each). CI: job `prop-fuzz` in `ci.yml` (on every PR) and `fuzz-nightly.yml` (longer run).

## Fuzz targets (Go native fuzzing)

| Target | Package | Input | Contract |
|---|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | skill request bytes | accepted only if exactly one JSON value (or empty) |
| `FuzzSkillRequest` | `internal/adapters/inbound/a2a` | first message part text | `parseSkillRequest` answers 400 or a request that names a skill; running it with never-failing reads answers a result or a 4xx problem (never 500), never panics; `LoadsAtRisk` is only asked for limit 1..200 and horizon >= 0 |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | request body | accepted only if exactly one JSON value |
| `FuzzListLoadsQuery` | `internal/adapters/inbound/http` | raw query string of `GET /loads` (router + recorder) | 200 or 400, never 5xx; a 200 means only the five documented parameters, limit 1..200, a known state; empty store gives an empty page and a null `nextCursor` |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | valid CloudEvents 1.0 envelope, any data, any consumed type (all six consumers, real handlers over the in-memory ports) | returns nil, never panics |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | any bytes on the topic | returns nil, never panics |
| `FuzzConsumersDeadLetterOnlyPoison` | `internal/adapters/inbound/kafka` | as `...EventData`, with a DLQ configured | the only error is `errPoison` (the class the run loop dead-letters at once), never a retryable one |
| `FuzzSplitURI` | `internal/adapters/inbound/mcp` | resource uri, kind | accepted uri is exactly `warehouse://outbound-shipping/<kind>/<id>`, id non-empty without `/`; rebuilds to the input |
| `FuzzListLoadsArgs` | `internal/adapters/inbound/mcp` | `list_loads` arguments | refused with exactly invalid-parameter / invalid-limit (repository untouched) or reaches the repository with the caller's state, cursor and limit (+1 look-ahead) |
| `FuzzGetLoadArgs` | `internal/adapters/inbound/mcp` | `get_load` id | blank/whitespace id is invalid-load-id; any other id is looked up and answers load-not-found in an empty store |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestOutboundLoadLifecycleProp` | `internal/domain/outboundload` | model-based state machine over AssignDoor, UnassignDoor, AttachTrailer, StartLoading, CloseLoad, ReopenLoad, ConfirmShipment, CancelLoad, CheckCancellable (+ an `advance` step along the happy path): a command succeeds exactly when its guards hold and otherwise refuses with the documented error in the documented order, leaving state, version and events untouched; version +1 per event-raising change and every event carries it; SHIP_CONFIRMED never changes; ship-confirm lists distinct orders sorted; a live load rehydrates to an equal load |
| `TestPlanRefusesDuplicateOpenKey` | `internal/domain/outboundload` | Plan refuses exactly when the cutoff key is among the open keys |
| `TestShippingPackageWalkProp`, `TestLoadUnloadRoundTripProp` | `internal/domain/shippingpackage` | random command walks: refusals change nothing, successes follow the transitions table with legitimate input, version = 1 + events, SHIPPED/SHORT_SHIPPED terminal, `PackageMissedLoad` at most once, Load only onto the package's own load; load/unload round trip |
| `TestIssueProp`, `TestVoidProp` | `internal/domain/billoflading` | Issue succeeds exactly when every guard holds and refuses with the first failing one; issued document echoes its input (UTC) and rehydrates equal; a bill of lading voids at most once |
| `TestAuditLoadProp`, `TestClosureChecklistProp` | `internal/domain/loadreview` | pure and deterministic, facts not modified; CANCELLED is not applicable; verdict follows the findings; findings only from checks that ran, in table order, evidence capped at 25 packages; checklist counters, `Next` and `Status` equal what the items say |
| `TestParseLimitProp`, `TestListLoadsPaginationProp` | `internal/application/usecases` | `limit` accepted on exactly 1..200; pages concatenate to the unpaged list, pages are full except the last, last page has no next cursor |
| `TestIdempotencyMiddlewareProp` | `internal/adapters/inbound/http` | model of the `Idempotency-Key` middleware over a counting handler: empty or >128-rune key refused (rune count, not bytes) without running the handler; first use runs it once; same key + same request replays the first answer without running it; same key + other path/body is 409 |

## Not covered, and why

- Postgres adapters, the outbox relay and the projector replay: integration tests (testcontainers, Docker) cover them; no Docker here, `make check-all` ran without them.
- `ShippingPackage` has a walk property, not a full model (one model test per service: `OutboundLoad`).
- `kafka` consumers run the real use cases over the in-memory ports, so a use-case that started returning a retryable error for a hostile payload would be reported as a finding here; none does today.

## Findings

- `decodeJSON` (REST) and the A2A `decodeStrict` accepted a body with a stray closing bracket (`{}}`): `dec.More()` is false before `}`/`]`. Fixed (second token must be EOF); `{}}` and `{}]` are seeds of the fuzz targets.

## Observations (not changed here, for the owner)

- O1. `ShippingPackage.FlagMissedLoad` accepts a `SHORT_SHIPPED` package (it only refuses LOADED/SHIPPED), and `OnDeparture.flagWithoutClose` calls it for every package of the load, so a diverted (short-shipped) package of a load that departs while still LOADING raises `PackageMissedLoad`. The cutoff sweep does not do this (`ListSweepable` takes only EXPECTED/STAGED). Whether a diverted package counts as "missed" is a contract decision; the walk property pins the current behaviour (`FlagMissedLoad` allowed from EXPECTED, STAGED, SHORT_SHIPPED).
- O2. No retryable error is reachable from a Kafka payload with in-memory ports (`FuzzConsumersDeadLetterOnlyPoison`): every refused payload is `ErrInvalidEvent`/`errBadPayload` (dead-lettered) or a logged skip.
