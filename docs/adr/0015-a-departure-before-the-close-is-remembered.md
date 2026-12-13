# ADR 0015: A departure before the close is remembered and confirms at the close

## Status

Accepted (2026-12-12). Supersedes only the ordering paragraph of
ADR 0002 ("Ordering
note"); the rest of ADR 0002 stands, including: the departure itself never
confirms a load that is still LOADING, and ship-confirm follows the physical
departure.

## Context

ADR 0002 recorded that `TrailerDeparted` can arrive before the load is closed
(the yard and the supervisor are independent, and the real truck often leaves
the moment the last pallet is on, before anyone presses close). It ruled that
the departure is flagged (`PackageMissedLoad`) and then forgotten: a load
that closes afterwards stays CLOSED and unconfirmed, and only a genuinely new
`TrailerDeparted` with a new CloudEvents id would confirm it. The yard does
not emit a second departure for a truck that already left, so in practice the
shipment never confirmed: no `ShipmentConfirmed`, no bill of lading, packages
never SHIPPED, and the network was never told. The runbook's workaround was a
manual replay by the yard team.

The departure is a physical fact. Nothing about it is wrong or stale because
the supervisor closed the load later; discarding it is what made the outcome
wrong. Alternatives considered:

- **Confirm at the departure while LOADING.** Rejected: it would confirm a load
  whose packages are not all accounted for, the very case ADR 0002 refuses
  (`ErrLoadNotClosed`, `PackageMissedLoad`).
- **Let the supervisor confirm by hand (REST).** Rejected: a user command
  would become a second source of "shipped", the manual-POST problem ADR 0002
  removed, and there would be no yard seal to certify.
- **Re-read the yard on close (live lookup).** Rejected: a live call into a
  sibling context breaks the local-copy rule (no HTTP client to another
  service).
- **Remember the departure and let the close consume it.** Chosen.

## Decision

1. **A departure copy.** Every `TrailerDeparted` for a trailer this service
   attached to a load is recorded in a local copy, `trailer_departures`
   (migration `0002`, port `ports.DepartureCopy`: `Record`, `Latest`,
   `MarkConsumed`). One row per `(site_id, trailer_id, departed_at)` with the
   seal, the CloudEvents id and `consumed_at` (null until a ship-confirm used
   it). `OnDeparture` records it in the same unit of work as the inbox claim,
   `ON CONFLICT DO NOTHING`, before it splits on the load's state. A departure
   for an unknown trailer, or for a SHIP_CONFIRMED or CANCELLED load, is not
   recorded.
2. **The departure alone still never confirms a LOADING load.** The
   FlagDepartureWithoutClose behaviour of ADR 0002 is unchanged: every package
   not loaded raises `PackageMissedLoad` once and the load is left to a
   supervisor.
3. **The close confirms.** After `CloseLoad` closes and saves the load, in the
   same unit of work, it asks the copy for the latest departure of the load's
   trailer. If that fact is unconsumed, carries a non-empty seal and is not
   older than the load's creation instant (a reused trailer's previous trip
   is not this load's departure), the load is ship-confirmed with the
   REMEMBERED seal and departed-at, the bill of lading is issued, the packages
   become SHIPPED, and the fact is marked consumed. The confirmation (shared
   with `OnDeparture` as `usecases.ShipConfirmer`) is stamped with the
   close's time, not the departure's, so events never run backwards. The
   domain never invents a trailer, seal or departure time. The load now
   carries its creation instant (`OutboundLoad.CreatedAt`, the existing
   `created_at` column, set from the planning instant).
4. **All or nothing.** A confirm that fails (for example the appointment copy
   cannot name the carrier, so the bill of lading is refused) fails the close:
   the whole unit of work rolls back, the load stays LOADING and the
   supervisor's close is answered with the refusal. A close that finds no
   usable departure only closes, as before.
5. **Races.** `OnDeparture` holds the load row at the version it read
   (a version-guarded save of the unchanged load) before it records the fact on
   a LOADING or PLANNED load. A `CloseLoad` committing between the departure's
   read and write moves the version, so the departure fails with
   `ErrConcurrentModification`, rolls back (claim and fact included) and its
   redelivery finds the load CLOSED and confirms through the normal path. A
   close that runs first and waits on the departure's lock finds the fact once
   the departure commits. Either order ends SHIP_CONFIRMED.
6. **Idempotency, four layers.** The inbox claim (same CloudEvents id), the
   fact's primary key (a re-delivery under another id records nothing new),
   `consumed_at`, and the SHIP_CONFIRMED refusal plus the bill of lading's
   `UNIQUE (load_id)`.
7. **Reopen.** A departure remembered before the close is a physical fact: a
   load closed, reopened and closed again confirms from it at the re-close
   (unless a confirm already consumed it). A departure with no seal is
   remembered but confirms nothing; the load stays CLOSED until a sealed
   departure arrives, as ADR 0002 already ruled for a CLOSED load.
8. **No contract change.** No new CloudEvents type, no payload change:
   `ShipmentConfirmed` and `BillOfLadingIssued` are published exactly as
   before, only later. The REST contract and the problem catalogue (ADR 0012)
   are unchanged.

## Consequences

- A truck that leaves before its load is closed ship-confirms when the load
  closes, once, with the yard's seal and departure time. The runbook's manual
  replay is no longer needed.
- `ShipmentConfirmed` can now be raised by the supervisor's close request
  (POST `/loads/{loadId}/closures`), not only by a Kafka consumer. The closure
  response still returns the load, now possibly `SHIP_CONFIRMED`. The close can
  also fail with the confirm's refusal, rolled back.
- `CloseLoad` and `OnDeparture` can now conflict on the load row; the loser
  gets `ErrConcurrentModification` (HTTP 409, retryable under ADR 0012; for the
  consumer, a redelivery).
- A new table with no purger: one row per attached-trailer departure. It stays
  small (the yard's departures for this service's trailers); retention can be
  added like the idempotency purge if it ever matters.
- The "A departure arriving before the load closes" BDD scenario now pins the
  new behaviour; scenarios for re-delivery, close, reopen and close, a seal-less
  early departure and an unknown trailer sit beside it.
