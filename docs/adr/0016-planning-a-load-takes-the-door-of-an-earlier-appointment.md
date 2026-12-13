# ADR 0016: Planning a load takes the door of an appointment booked first

## Status

Accepted (2026-12-13). Settles the open points of [ADR 0011](/docs/adr/0011-door-for-an-appointment-booked-before-its-load),
which it supersedes. Adds two consumed types from dock-scheduling (`DockAppointmentRescheduled`,
`DockAppointmentCancelled`) and one published, additive type (`LoadDoorUnassigned`, analytics only).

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
3. **Cancel and reschedule are consumed and follow the load.** `DockAppointmentRescheduled` moves the copy to its
   new door and window, and `DockAppointmentCancelled` marks it `CANCELLED` (the reason is free text, not
   interpreted); each applies only when its `version` is newer than the copy's. In the same unit of work, every
   PLANNED open load of the copy's `(site, cpt)` whose appointment is this one follows:
   - a reschedule re-assigns the new door (`LoadDoorAssigned`; nothing when the door is unchanged), or, when the
     new window no longer overlaps `[now, the load's cutoff]`, unassigns it;
   - a cancel unassigns it.
   Unassigning is the domain command `UnassignDoor`, valid only in PLANNED: it clears door and appointment and
   raises the additive `LoadDoorUnassigned` (`reason` APPOINTMENT_CANCELLED or APPOINTMENT_RESCHEDULED; analytics
   only, ADR 0005 catalogue). `LoadDoorAssigned` with an empty door was rejected: it would change the meaning of an
   existing type. **A load past PLANNED keeps its door** on either event: its trailer may already be at that door.
   A cancelled copy is kept (its carrier stays readable) and never gives a door.
   - **Order:** a cancel or reschedule of an appointment the copy never saw leaves a tombstone row (CANCELLED,
     or BOOKED with the rescheduled door and window) at its version, so a later lower-version booking is not
     applied; it only fills the fields the tombstone could not know (direction, cpt, carrier, and the producer's
     booking instant). A booking at the same version as an applied cancel is not applied either. `Save` reports
     whether it applied; for an unapplied booking `BookAppointment` never uses the event's door. It re-reads the
     copy: if the STORED copy is BOOKED, OUTBOUND and names a cpt, its door goes to every doorless PLANNED load
     of that cpt whose run its window overlaps (`LoadDoorAssigned`, same unit of work), so a load that existed
     before a reschedule-first, booking-late pair still gets the rescheduled door. A CANCELLED copy never gives
     a door; otherwise the booking is `Ignored`.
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
