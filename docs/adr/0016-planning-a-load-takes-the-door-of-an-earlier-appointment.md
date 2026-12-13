# ADR 0016: Planning a load takes the door of an appointment booked first

## Status

Accepted (2026-12-13). Settles the open points of [ADR 0011](/docs/adr/0011-door-for-an-appointment-booked-before-its-load),
which it supersedes. No contract change: no new event, no new field, no new consumed type.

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
2. **Which appointment:** the `OUTBOUND` appointment of `(site, cpt)` saved last (`booked_at`, reset on every
   upsert; the appointment id breaks a same-instant tie). It is the same "last booking wins" rule a live
   re-booking already follows. The copy is skipped (the load stays without a door) when its window already
   ended before the planning instant or starts after the load's cutoff: it belongs to another run of the
   same cutoff. A copy with no window is taken.
3. **Cancel and reschedule:** not consumed (unchanged, ADR 0007). A cancelled appointment leaves its copy, so a
   load planned after the cancel can take its door. This is the staleness the appointment-after-load path
   already has; a later booking for the cpt re-assigns, and the supervisor sees the door on the load.
4. **Failure:** a failing lookup fails the whole manifestation, so the plan rolls back and the redelivery
   plans the load with its door.

## Consequences

- `ports.AppointmentFinder` (`LatestOutboundForCpt`) is added; the Postgres and in-memory appointment copies
  implement it. `cmd/api` hands the appointment copy to `ExpectPackage`. No migration: the lookup reads
  `dock_appointments` by `(site_id, cpt_id)`, a small per-site table.
- A load planned after its appointment now carries its door from its first state; with a re-booking later it
  raises a second `LoadDoorAssigned`, as before.
- The troubleshooting workaround (re-publish the booking) is no longer needed for this order.
