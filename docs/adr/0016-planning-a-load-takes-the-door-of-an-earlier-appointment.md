# ADR 0016: Planning a load takes the door of an appointment booked first

## Status

Accepted (2026-12-13). Settles the open points of [ADR 0011](/docs/adr/0011-door-for-an-appointment-booked-before-its-load),
which it supersedes. Adds two consumed types from dock-scheduling (`DockAppointmentRescheduled`,
`DockAppointmentCancelled`, copy only); no new published event or field.

## Context

`DockAppointmentBooked` and `PackageManifested` arrive on different topics with no ordering between them
([Integration](/docs/ecosystem/integration)). `BookAppointment` assigns a door only when an open load of the
appointment's `(site, cpt)` already exists; when the appointment arrives first it only saves the local copy
(`dock_appointments`). `ExpectPackage`, which plans the load on the first manifest of a cutoff, never read that
copy, so the load stayed without a door until dock-scheduling published another booking for the cpt.

## Decision

1. **Trigger: on planning only.** When `ExpectPackage` plans a load, in the same unit of work as the plan, it
   reads the appointment copy for the load's `(site, cpt)` and runs the same `AssignDoor` path `BookAppointment`
   runs (domain `AssignDoor`, save, outbox). It raises the same `LoadDoorAssigned` a live assignment raises,
   after `LoadPlanned`. A package that joins an existing load does not look again.
2. **Which appointment:** of the BOOKED `OUTBOUND` copies of `(site, cpt)` whose window is live for this run
   (not ended before the planning instant, not starting after the load's cutoff; both bounds inclusive, an unset
   bound never excludes), the one the producer booked last. "Booked last" is the producer's booking instant (the
   CloudEvents `time` of the `DockAppointmentBooked`), the appointment id breaking a tie; an unknown instant takes
   the save time. The window rule is part of the lookup, so a later booking for another day's run of the same
   cpt never hides the live one. An upsert never overwrites a copy at a newer version, so an older-version
   replay never becomes the latest.
3. **Cancel and reschedule are consumed, copy only.** `DockAppointmentRescheduled` moves the copy to its new door
   and window, and `DockAppointmentCancelled` marks it `CANCELLED` (the reason is free text, not interpreted);
   each applies only when its `version` is newer than the copy's, and one for an appointment the copy never saw
   is ignored. A cancelled copy is kept (its carrier stays readable) and never gives a door. Neither event
   changes a load that already took the door: re-assigning an assigned load stays with a later booking, as
   before.
4. **Failure:** a failing lookup fails the whole manifestation, so the plan rolls back and the redelivery
   plans the load with its door.

## Consequences

- `ports.AppointmentFinder` (`LatestLiveOutboundForCpt`) is added, and the appointment copy gains `Reschedule`
  and `Cancel`; the Postgres and in-memory copies implement them. `cmd/api` hands the appointment copy to
  `ExpectPackage` and wires the two new handlers on the dock consumer (`DOCK_CONSUMER_GROUP`).
- Migration 0003 adds `dock_appointments.status` and the partial index
  `idx_dock_appointments_outbound_cpt (site_id, cpt_id, booked_at DESC, appointment_id DESC) WHERE direction =
  'OUTBOUND' AND status = 'BOOKED'`: the table is never pruned (one row per appointment forever), and the lookup
  runs inside every new-load transaction.
- `apis/asyncapi.yaml` declares the two consumed types; the services that pin this spec refresh their copy.
- A load planned after its appointment now carries its door from its first state; with a re-booking later it
  raises a second `LoadDoorAssigned`, as before.
- The troubleshooting workaround (re-publish the booking) is no longer needed for this order.
