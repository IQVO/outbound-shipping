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
| `TestOutboundLoadLifecycleProp` (+ `...PropCoverage`) | `internal/domain/outboundload` | model-based (wave 2 upgrade): one action per command (AssignDoor, UnassignDoor, AttachTrailer, StartLoading, CloseLoad, ReopenLoad, ConfirmShipment, CancelLoad, CheckCancellable) plus `reload` (commands continue on the rehydrated row) and `advance`; legal and illegal commands for every state; a refusal is exactly the documented error (`errors.Is`) and leaves every getter and the pending events untouched; an accepted command raises exactly the event the model builds (payload, version + 1, UTC instant; orders distinct and sorted); the caller's short-ship slice is copied; identity fields compared as literals; `Rehydrate(getters) == load` in the invariant. Coverage twin: every command ran and was accepted, every state reached |
| `TestPropPlanRefusesDuplicateOpenKey` | `internal/domain/outboundload` | Plan refuses exactly when the cutoff key is among the open keys |
| `TestPlanGuardsProp` | `internal/domain/outboundload` | Plan refuses with the first failing guard (load id, key fields + cutoff, YYYY-MM-DD date, instant), no load and no event |
| `TestShippingPackageWalkProp`, `TestLoadUnloadRoundTripProp` | `internal/domain/shippingpackage` | random command walks: refusals change nothing, successes follow the transitions table with legitimate input, version = 1 + events, SHIPPED/SHORT_SHIPPED terminal, `PackageMissedLoad` at most once, Load only onto the package's own load; load/unload round trip |
| `TestShippingPackageModelProp` (+ `...PropCoverage`), `TestExpectGuardsProp` | `internal/domain/shippingpackage` | model-based (wave 2, new): one action per command (AssignToLoad, Stage, Load, Unload, MarkShipped, MarkShortShipped, FlagMissedLoad) plus `reload` and `advance`; illegal commands in every state refused with the documented error in the documented order and no change; exact predicted event (none for assign/ship/short-ship); re-stage at the same lane and a second flag are no-ops; identity as literals; Rehydrate round trip. Coverage twin: every command accepted, both no-op paths, every state and the missed flag. Expect: first failing guard, verbatim correlation |
| `TestIssueProp`, `TestVoidProp` | `internal/domain/billoflading` | Issue succeeds exactly when every guard holds and refuses with the first failing one; issued document echoes its input (UTC) and rehydrates equal; a bill of lading voids at most once |
| `TestBillOfLadingModelProp` (+ `...PropCoverage`) | `internal/domain/billoflading` | model-based (wave 2, new): Issue from a valid input with boundary values (1 package, weight 0, no SCAC) or exactly one broken guard (11 kinds, each its documented error, no document, no event); then Void/reload sequences: Void succeeds once (exact `BillOfLadingVoided`, version 2, UTC), every other Void refused unchanged, Rehydrate round trip in the invariant. Coverage twin (two pooled runs): every fault, every Void outcome, both states |
| `TestShortShipValidProp` | `internal/domain/shared` | a short-ship is valid exactly with a package and a reason; the package is checked first |
| `TestAuditLoadProp`, `TestClosureChecklistProp` | `internal/domain/loadreview` | pure and deterministic, facts not modified; CANCELLED is not applicable; verdict follows the findings; findings only from checks that ran, in table order, evidence capped at 25 packages; checklist counters, `Next` and `Status` equal what the items say |
| `TestParseLimitProp`, `TestListLoadsPaginationProp` | `internal/application/usecases` | `limit` accepted on exactly 1..200; pages concatenate to the unpaged list, pages are full except the last, last page has no next cursor |
| `TestServiceModelProp` (+ `...PropCoverage`) | `internal/application/usecases` | model-based test of the service (wave 2, new): the real use cases over the in-memory adapters with a rolling-back unit of work; consumed facts (manifest, invalid manifest, divert, booking, docking, departure) and REST commands (stage, load, unload, close with short-ships, reopen, cancel, void, sweep) against a model of loads / packages / bills of lading / remembered departures; every outcome or error predicted; every accepted command publishes exactly the predicted CloudEvents (type, subject, count, order; decoded from the outbox rows, valid 1.0, unique ids, one analytics twin each); refusals publish nothing; a replayed CloudEvents id is `duplicate`, changes and publishes nothing; at most one open load per key; minted load ids and BOL numbers are fresh. Explicit 5-80 step loop with a weighted `advance` (ship-confirm and the remembered-departure close are 6-9 commands deep); coverage twin pools three runs |
| `TestIdempotencyMiddlewareProp` | `internal/adapters/inbound/http` | model of the `Idempotency-Key` middleware over a counting handler: empty or >128-rune key refused (rune count, not bytes) without running the handler; first use runs it once; same key + same request replays the first answer without running it; same key + other path/body is 409 |
| `TestIdempotencyRouterModelProp` (+ `...PropCoverage`) | `internal/adapters/inbound/http` | model of the key table on the REAL router (real use cases, memory repositories, memory idempotency store, one rolling-back unit of work): no key = 400; a stored key with the same request replays the byte-identical status and body with `Idempotency-Replayed: true` and writes nothing (no second event); another request on a stored key = 409; a fresh key runs once, a 2xx is stored with valid CloudEvents rows about the path's resource, a 4xx changes nothing and is stored exactly when its problem type is FINAL; never a 5xx |

## Model-based coverage (wave 2)

Every package under `internal/domain` plus the main use-case layer, classified per the fleet rule
(`.claude/rules/fleet/property-and-fuzz-testing.md`, section 1):

| Package | Class | Test |
|---|---|---|
| `internal/domain/outboundload` | A (aggregate: Plan + 9 commands, Rehydrate) | `TestOutboundLoadLifecycleProp` upgraded: exact event postconditions built from the model (was count + version only), illegal-command refusals compared on every getter, identity as literals, `reload` action, `TestOutboundLoadLifecyclePropCoverage` (new), `TestPlanGuardsProp` (new) |
| `internal/domain/shippingpackage` | A (aggregate: Expect + 7 commands, Rehydrate) | `TestShippingPackageModelProp` + coverage twin (new; the wave-1 walk property stays) |
| `internal/domain/billoflading` | A (aggregate: Issue + Void, Rehydrate) | `TestBillOfLadingModelProp` + coverage twin (new) |
| `internal/domain/loadreview` | B (pure audit / checklist over facts) | wave-1 `TestAuditLoadProp`, `TestClosureChecklistProp` (unchanged) |
| `internal/domain/shared` | B (value objects: ids, `ShortShip.Valid`) | `TestShortShipValidProp` (new) |
| `internal/application/usecases` | A (service over the aggregates) | `TestServiceModelProp` + coverage twin (new) |
| `internal/adapters/inbound/http` (Idempotency-Key) | A (key table) | `TestIdempotencyRouterModelProp` + coverage twin (new), next to the wave-1 middleware model |

Harness shape: domain models use `t.Repeat` with one harness method per action and a shared
`modelCoverage` (`model_coverage_test.go`, one copy per package; nil counts nothing, so the property
and its coverage twin share one `run...Model`). Each coverage twin asserts every action ran, every command
was accepted at least once (`ok:<action>`) and every non-initial state was reached, and is stable at rapid's
default 100 checks (the count gremlins runs): verified with `go test -run Coverage -count=200` (500 for
billoflading) with zero misses. The service model is an explicit 5-80 step loop with a weighted menu and an
`advance` step that runs the real next happy-path command, because ship-confirm and the remembered-departure
close sit 6-9 commands deep; its twin pools three runs into one counter.

Every new property was checked against hand mutations (`go test -overlay`, the tree untouched): 7/7 killed in
outboundload (guard widened, event count, UTC, previous door, slice aliasing, Rehydrate field, carrier), 7/7 in
shippingpackage, 5/5 in billoflading, 6 in usecases (duplicate detection, sweep once-guard, remembered-departure
time check, booking outcome, plan without the earlier appointment's door), 2/2 in the idempotency router model.
Survivors judged equivalent: an unsealed remembered departure (ShipConfirmer refuses an unsealed departure
itself), flagging LOADED packages on departure (`FlagMissedLoad` refuses them, the save is a no-op), and the
SHIPPED branch of `markShipped` (a CLOSED load never has SHIPPED packages).

## Not covered, and why

- Postgres adapters, the outbox relay and the projector replay: integration tests (testcontainers, Docker) cover them; no Docker here, `make check-all` ran without them.
- `loadreview` is pure (class B): its wave-1 properties stay as they are (no model test needed).
- `kafka` consumers run the real use cases over the in-memory ports, so a use-case that started returning a retryable error for a hostile payload would be reported as a finding here; none does for a payload alone. The service model found a state-dependent one (O3: a departure of a CLOSED load with nothing loaded).

## Findings

- `decodeJSON` (REST) and the A2A `decodeStrict` accepted a body with a stray closing bracket (`{}}`): `dec.More()` is false before `}`/`]`. Fixed (second token must be EOF); `{}}` and `{}]` are seeds of the fuzz targets.

## Observations (not changed here, for the owner)

- O1 (fixed in the `fix/outbound-flag-missed-load` PR). `ShippingPackage.FlagMissedLoad` accepted a `SHORT_SHIPPED` package (it only refused LOADED/SHIPPED), and `OnDeparture.flagWithoutClose` calls it for every package of the load, so a diverted (short-shipped) package of a load that departed while still LOADING raised `PackageMissedLoad` (exception-management opened a case, order-management re-promised a package a supervisor had already taken off the load). The cutoff sweep never did this (`ListSweepable` takes only EXPECTED/STAGED, and the sweep's contract says `EXPECTED` or `STAGED`). `FlagMissedLoad` now refuses LOADED, SHIPPED and SHORT_SHIPPED with `ErrInvalidTransition` (the error the same guard already returned); `flagWithoutClose` skips the refusal as it already did for LOADED. Tests: `TestFlagMissedLoadRefusesAShortShippedPackage`, `TestOnDepartureWhileLoadingDoesNotFlagAShortShippedPackage`; the walk, the package model and the service model now predict the refusal (`okFrom["FlagMissedLoad"]` is EXPECTED, STAGED).
- O2. No retryable error is reachable from a Kafka payload with in-memory ports (`FuzzConsumersDeadLetterOnlyPoison`): every refused payload is `ErrInvalidEvent`/`errBadPayload` (dead-lettered) or a logged skip.
- O3 (OPEN DECISION). A load whose every package was short-shipped (diverted or short-shipped at close) closes
  with `LoadedCount` 0, but it can never be ship-confirmed: `ShipConfirmer` issues the bill of lading with
  `PackageCount` 0 and `billoflading.Issue` refuses it (`ErrInvalidPackageCount`, "at least one package"), so the
  departure returns a plain (retryable) error and the whole unit of work rolls back; the load stays CLOSED and
  the TrailerDeparted fact is retried / dead-lettered. The same happens to a close that finds a remembered sealed
  departure: the close itself fails. Choices (owner): skip the bill of lading for an empty load, refuse a close
  with nothing loaded, or treat the departure as ignored. `TestServiceModelProp` pins today's behaviour
  (`refused:confirm:nothingLoaded` is a required coverage outcome).
- O4. `LoadPackage` and `UnloadPackage` do not look at the load's state: a package can be unloaded after its load
  CLOSED (the load then sails with a STAGED package that is neither shipped nor flagged) and loaded again onto a
  CLOSED or SHIP_CONFIRMED load (it then stays LOADED forever). The close invariant "every package loaded or
  short-shipped" holds only at the instant of the close. The service model pins the current behaviour.
- O5. `memory.LoadRepo.FindLatestByTrailer` picks the highest VERSION, the Postgres adapter the newest
  `updated_at`: with a trailer reused across loads the fake can pick an older, longer-lived load. The service
  model gives every load its own trailer, so it does not depend on the difference; the fake is not changed here.
- O6. An unloaded package goes back to STAGED with the staging location it had, which is empty when it was loaded
  straight off the line; such a package can never be staged at a lane afterwards (`Stage` answers
  `ErrInvalidTransition` for any location). Pinned by both models.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
