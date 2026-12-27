# ADR 0020: Pallet build plans and load sequence

- Status: Accepted (2026-12-26). Plan EP-17 T17.2. Extends ADR 0005 (entity
  `palletbuildplan`), ADR 0012 (four problem types) and ADR 0019 (stop
  sequence on the shipping instruction).

## Context

No flow ships case packages to several stops: a load is keyed by site, cutoff,
date and ship method. Outbound plans shipping units, not order lines, and only
own-container (case) packages have dimensions. product-master publishes pack
levels, classification and, since its ADR 0019, stacking per CASE and INNER.

## Decision

1. **Local copy.** A consumer of `warehouse.product-master.events`
   (`ProductPackLevelDeclared`, `ProductPackLevelRetired`,
   `ProductStackingDeclared`, `ProductClassified`), version-guarded per fact.
   It starts only when `PRODUCT_CONSUMER_GROUP` is set. A retired level drops
   its stacking; its GTIN still resolves to the SKU. The producer's spec is
   pinned in `contracts/`.
2. **Policy.** `PUT /pallet-policies/{siteId}`. No policy, no planning
   (`409 pallet-policy-not-configured`): off by default. The maximum height is
   that of the stacked units (no deck height); the maximum gross weight
   includes the pallet tare.
3. **Plan.** `POST /loads/{loadId}/pallet-plans` (PLANNED or LOADING) and
   `GET /loads/{loadId}/pallet-plans/latest` (also the MCP read
   `get_pallet_plan`, L1). Every package that is not short-shipped is placed
   once or listed unplaced (`NO_DIMENSIONS`, `TOO_LARGE`, `TOO_HEAVY`).
   Weight is the manifested weight, else the case's declared one.
4. **Groups.** A pallet never mixes stops, receivers, temperature classes or
   DOT-incompatible classes (the class table fulfillment-execution applies to
   a carton, restated). No classification means general goods (Ambient, no
   hazard class), listed in `unclassified_package_ids`.
5. **Placement.** Deterministic greedy: units that may carry weight first,
   then heaviest and largest; layers turned in the horizontal plane only. For
   every layer, what is above it is at most the sum of `maxLoadOnTopG` of its
   tallest units; a layer holding a unit that bears nothing takes nothing on
   top. Without a declaration a unit bears `default_max_load_on_top_g` (0).
6. **Sequence.** Pallets are listed in reverse stop order, heaviest first
   within a stop. `stop_sequence` (1 to 9999) is optional on
   `PUT /orders/{sourceOrderId}/shipping-instructions`; absent is stop 1.
7. **Staleness.** The plan stores a hash of its inputs (load, packages, stops,
   receivers, product facts, policy); a read answers `stale: true` when it no
   longer matches. Scanning a package changes its version, so a plan reads
   stale once the dock starts working the load.
8. **Advisory.** Staging, loading, close and ship-confirm are unchanged.
9. **Event.**
   `com.warehouse.wms.outbound-shipping.palletbuildplan.PalletBuildPlanned`,
   `dataschema urn:warehouse:outbound-shipping:events:PalletBuildPlanned:v1`,
   key and subject = load id, on both topics.

## Consequences

- Only case packages can be placed. The fill rate is heuristic: no optimality
  and no stability claim (no support-area check).
- Only the order of pallets is given: no trailer position, axle or weight
  distribution compliance.
- The consumer reads product-master from the earliest offset, so it needs the
  retained history; if facts have expired, product-master re-declares them.
- `orientation` is stored; with horizontal-only turns it changes nothing.
- One event carries the whole plan; very large loads approach the broker limit.

## Rejected

- A load-building context: no new language yet and the cluster is full.
- Gating close on the plan: the plan cannot be confirmed by the floor yet.
- Pallet SSCC and a pallet level in the despatch advice: next increment.
