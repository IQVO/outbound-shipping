# ADR 0019: Shipping-unit identity, receiver profiles and the despatch advice

- Status: Accepted (2026-12-26). Plan EP-14 T14.2. Extends ADR 0005 (one more
  entity, `despatchadvice`) and ADR 0012 (six new problem types).

## Context

No package label or identifier is produced anywhere in the warehouse, orders
carry no receiver, a load mixes orders, and ship-confirm follows the trailer's
departure (ADR 0002). `PackageManifested` now carries optional `lines` and
`container` (fulfillment-execution ADR 0077).

## Decision

1. **Identity.** `POST /packages/{packageId}/sscc-assignments` allocates one
   SSCC per package, idempotently. It is built from
   `SHIPPER_GS1_COMPANY_PREFIX` (7 to 10 digits, **no default**) with
   `SHIPPER_SSCC_EXTENSION_DIGIT` (default `1`; `0` is receiving's digit) and a
   Postgres sequence `sscc_serial_<prefix>` that never reuses a serial. The GS1
   code is the fleet's `internal/domain/shared/gs1`, copied from the harness
   template and never edited here. Label rendering is out of scope.
2. **Receiver.** `PUT /orders/{sourceOrderId}/shipping-instructions`
   `{receiver_gln}`, allowed before the manifest arrives, refused once a package
   of the order has shipped. `PUT/GET /receiver-profiles/{gln}`
   `{despatch_advice_required, label_format}`. No name, address or contact data.
3. **Advice.** In the ship-confirm unit of work, one advice per receiver on the
   load whose profile requires it, snapshotting shipped packages only:
   shipment, shipping unit (SSCC), lines. When every unit has an SSCC and lines,
   `DespatchAdviceIssued` is published; otherwise the advice is `INCOMPLETE`
   with per-package reasons (`NO_SSCC`, `NO_LINES`) and nothing is published.
   Ship-confirm never fails because of it.
   `POST /loads/{loadId}/despatch-advices` completes incomplete ones,
   `GET` lists them, and the MCP tool `list_despatch_advices` (L1) mirrors it.
4. **Close gate.** `SSCC_CLOSE_GATE=off|on`, default `off`.
5. **Event.** `com.warehouse.wms.outbound-shipping.despatchadvice.DespatchAdviceIssued`,
   `dataschema urn:warehouse:outbound-shipping:events:DespatchAdviceIssued:v1`,
   subject and key `<load_id>:<receiver_gln>`, on the integration topic and the
   analytics twin.

JSON is snake_case, as every route of this service.

## Consequences

- With no prefix, no profile and the gate off, events, bill of lading and REST
  answers are what they were.
- The receiver is entered by the B2B operator or integration until order intake
  carries it.
- Carton quantities are only as good as the pack station's scan list; a package
  manifested without lines keeps its advice `INCOMPLETE` for good.
- One event per load and receiver; a test holds a 2,000-unit advice under the
  broker's 1 MB default.
- X12 856 and DESADV rendering are out of scope.

## Rejected

- Receiver on the load: loads mix orders.
- GLN on order-management now: three more repos; later.
- SSCC at SLAM in fulfillment-execution: the shipping unit's identity belongs
  to shipping, where pallets would be built.
