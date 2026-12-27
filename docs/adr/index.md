---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `outbound-shipping`, in the order they were taken. The ADR bodies are
immutable; a changed decision gets a new ADR that supersedes the old one. The
*Status* column is copied from each ADR's own status line.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](/docs/adr/0001-outbound-shipping-bounded-context) | outbound-shipping is a bounded context of the warehouse fleet | Accepted (bootstrap, 2026-11-05). Finalizes design draft OS-0001 |
| [0002](/docs/adr/0002-ship-confirm-follows-the-physical-departure) | Ship-confirm follows the physical departure | Accepted (2026-11-06). Finalizes design draft OS-0002; decision D3 is FINAL. Ordering paragraph superseded by ADR 0015 (2026-12-12). |
| [0003](/docs/adr/0003-package-manifested-carries-ship-correlation) | PackageManifested carries the correlation ship-confirm needs | Accepted (2026-11-06). Finalizes design draft OS-0003; decision D5 is FINAL. |
| [0004](/docs/adr/0004-shipment-confirmed-replaces-the-manual-network-confirmation) | ShipmentConfirmed replaces the manual network shipment confirmation | Accepted (2026-11-06). Finalizes design draft OS-0004; decision D6 is FINAL. |
| [0005](/docs/adr/0005-cloudevents-envelope-and-type-catalogue) | CloudEvents envelope and type catalogue | Accepted (2026-11-06) |
| [0006](/docs/adr/0006-yard-contract-pinned) | The yard-management contract is pinned and tested | Accepted (2026-11-09). Refines ADR 0002 and ADR 0005 (the yard rows of the consumed catalogue). |
| [0007](/docs/adr/0007-dock-scheduling-contract-pinned) | The dock-scheduling contract is pinned and tested | Accepted (2026-11-10). Completes ADR 0006. |
| [0008](/docs/adr/0008-adopt-the-fleet-observability-standard) | Adopt the fleet observability standard (OpenTelemetry Tier 1 and one Tier 2 counter) | Accepted (2026-11-13). Applies the fleet's standard metrics convention. |
| [0009](/docs/adr/0009-pin-the-remaining-event-contracts) | The remaining four event contracts are pinned (E1–E4) | Accepted (2026-11-15). Completes ADR 0006/0007. |
| [0010](/docs/adr/0010-spec-rulings-from-the-bdd-wave) | Rulings on the spec-versus-code divergences the BDD wave found | Accepted (2026-11-15). Refines ADR 0005 and ADR 0008 (REST errors, load adherence) without changing them. |
| [0011](/docs/adr/0011-door-for-an-appointment-booked-before-its-load) | A door for an appointment booked before its load exists | Superseded by ADR 0016 (2026-12-13). |
| [0012](/docs/adr/0012-every-problem-type-has-a-replay-class) | Every problem type has a replay class; a retryable refusal is not stored | Accepted (2026-11-20). Adopts the fleet rule of 2026-11-18; supersedes the middleware's and `apis/openapi.yaml`'s "every 4xx is stored and replayed". ADR 0010 item 6 (the key bound) stands. |
| [0013](/docs/adr/0013-agent-surfaces) | Agent surfaces: MCP read parity and a read-only A2A agent | Accepted (2026-12-02). Plan items OS-M1 and OS-A1; adopts the fleet `a2a` and `agent-authority` rules. Supersedes nothing. |
| [0014](/docs/adr/0014-load-audit-and-closure-checklist) | Load audit and closure checklist: two read tools over the local copies | Accepted (2026-12-02). Plan items YF-39 and YF-40; extends ADR 0013 (MCP `audit_load` L2 and `get_closure_checklist` L1, `shipment_status` `include`). Supersedes nothing. |
| [0015](/docs/adr/0015-a-departure-before-the-close-is-remembered) | A departure before the close is remembered and confirms at the close | Accepted (2026-12-12). Supersedes only the ordering paragraph of ADR 0002; no contract change. |
| [0016](/docs/adr/0016-planning-a-load-takes-the-door-of-an-earlier-appointment) | Planning a load takes the door of an appointment booked first | Accepted (2026-12-13). Supersedes ADR 0011; consumes DockAppointmentRescheduled and DockAppointmentCancelled (copy only). |
| [0017](/docs/adr/0017-consumers-wait-for-their-topics-before-joining) | Every Kafka consumer (all six, built by `newConsumer`) waits for its topic to exist before building its reader and joining its group (kafka-go joins inside `NewReader`; a topic missing then is never picked up): metadata poll, 250 ms to 5 s backoff, no upper bound, clean cancel, never creates a topic, `/readyz` unchanged; red-first integration test | Accepted (2026-12-13) |
| [0018](/docs/adr/0018-fleet-observability-standard-v2) | Fleet observability standard v2: spans for Kafka, Postgres, MCP and A2A, one HTTP chain that skips probes, value-free error text in logs and spans | Accepted (2026-12-25). Extends ADR 0008. |
| [0019](/docs/adr/0019-shipping-unit-identity-receiver-profiles-despatch-advice) | Shipping-unit identity, receiver profiles and the despatch advice | Accepted (2026-12-26). Extends ADR 0005 and ADR 0012. |
| [0020](/docs/adr/0020-pallet-build-plans-and-load-sequence) | Pallet build plans and load sequence: advisory plans over case packages, off until a site policy exists | Accepted (2026-12-26). Extends ADR 0005, 0012 and 0019. |
