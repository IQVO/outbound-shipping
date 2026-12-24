---
id: tools
title: MCP tools
sidebar_label: MCP tools
description: "The read-only MCP surface of outbound-shipping: seven tools, one resource, one prompt, with inputs, outputs and annotations."
---

# MCP tools

Source: `internal/adapters/inbound/mcp/{server,tools,read_tools,review_tools,resources}.go`, `cmd/mcp/{main,router}.go`. This page is written from the registration code, **not** from a live `tools/list` call (the binary was not run to write it).

`cmd/mcp` is a separate binary serving MCP over **Streamable HTTP only** (no stdio, no SSE) at `/` and `/mcp` on `MCP_ADDR` (default `:8090`), plus `GET /healthz`. It is unauthenticated, like the rest of the fleet. The server name is `outbound-shipping-mcp`, version `1.0.0`.

The server is **stateless** (`StreamableHTTPOptions{Stateless: true}`): no `Mcp-Session-Id` is issued and the 2026-07-28 per-request handshake (`server/discover`) answers beside legacy `initialize`.

The surface is **read-only**: every mutating operation (staging, loading, unloading, closing, reopening, cancelling, voiding a bill of lading, the missed-load sweep) stays on REST. `cmd/mcp` builds no event sink, no unit of work and no outbox repository, so it cannot write. It reads Postgres directly; the board behind `loads_at_risk` is the projector-fed `load_board`, which may lag the OLTP store by a few seconds.

The server's `initialize` instructions tell a client the same: the tools below, the board may lag, and nothing here changes data.

## Tools

All tools carry `ReadOnlyHint: true`, `IdempotentHint: true`, `OpenWorldHint: false` and the authority metadata `com.warehouse/authority`: `"L1"` (reads facts, changes nothing) for every tool except `audit_load`, which is `"L2"` (recommends: returns findings, changes nothing). A handler error is returned as an `isError` tool result carrying the error text, never as a protocol failure.

| Tool | Read-only | Authority | Purpose |
|---|---|---|---|
| `loads_at_risk` | yes | L1 | The open outbound loads whose cutoff falls within a horizon, ordered by cutoff, with the staged, loaded and missed package counts. |
| `missed_loads` | yes | L1 | The packages of a site that raised `PackageMissedLoad`, newest first. |
| `get_load` | yes | L1 | One load by id, as `GET /loads/{loadId}` returns it. |
| `list_loads` | yes | L1 | One page of loads, newest first, as `GET /loads` returns it. |
| `get_bill_of_lading` | yes | L1 | One bill of lading by number, as `GET /bills-of-lading/{bolNumber}` returns it. |
| `audit_load` | yes | L2 | The consistency audit of one load: findings with codes, severities and evidence ids (ADR 0014). |
| `get_closure_checklist` | yes | L1 | The ordered checklist of what one load still lacks to be closed out (ADR 0014). |

`get_load`, `list_loads` and `get_bill_of_lading` are read parity with the REST GETs (ADR 0013): each calls the same `Queries` use case as its GET (`GetLoad`, `ListLoads`, `GetBillOfLading`) and adds no read model. There is no MCP tool for `GET /loads/{loadId}/packages` or `GET /reports/load-adherence`: ADR 0013 does not widen the surface beyond the three named GETs.

### `loads_at_risk`

Input:

| Field | Type | Required | Meaning |
|---|---|---|---|
| `site_id` | string | no | Narrow to one site; empty means every site. |
| `horizon_hours` | integer | no | How far ahead a cutoff counts as at risk; default 4. |
| `limit` | integer | no | Row cap; default 50, maximum 200 (`invalid-limit` above). |

Output: `{"rows": [...]}` where each row has `load_id`, `site_id`, `cpt_id`, `operating_date`, `ship_method`, `cutoff` (RFC 3339), `minutes_left` (number), `staged_count`, `loaded_count`, `packages_missed`.

### `missed_loads`

Input:

| Field | Type | Required | Meaning |
|---|---|---|---|
| `site_id` | string | **yes** | The site; a blank value fails with `invalid-site-id`. |
| `limit` | integer | no | Row cap; default 50, maximum 200 (`invalid-limit` above). |

Output: `{"rows": [...]}` where each row has `package_id`, `load_id`, `site_id`, optional `source_order_id`, `state`.

### `get_load`

Input: `load_id` (string, **required**; blank fails with `invalid-load-id`). Output: the load as REST returns it (`id`, `site_id`, `cpt_id`, `operating_date`, `ship_method`, `cutoff`, `state`, optional `door_code`, `trailer_id`, `appointment_id`, `short_ships[]` of `{package_id, reason}`, `package_count`, `version`). A load in `SHIP_CONFIRMED` has shipped. An unknown id fails with `load-not-found`.

### `list_loads`

Input (all optional): `site_id`, `state` (`PLANNED`, `LOADING`, `CLOSED`, `SHIP_CONFIRMED`, `CANCELLED`), `operating_date` (`YYYY-MM-DD`), `limit` (default 50, maximum 200, `invalid-limit` outside 1 to 200), `cursor` (the previous page's `next_cursor`). Output: `{"items": [...], "next_cursor": "..."}` with the items shaped like `get_load`; `next_cursor` is absent on the last page. An unknown state or a malformed date fails with `invalid-parameter`.

### `get_bill_of_lading`

Input: `bol_number` (string, **required**; blank fails with `invalid-bol-number`). Output: `bol_number`, `load_id`, `site_id`, `carrier`, optional `carrier_scac`, `trailer_id`, `seal_number`, `package_count`, `total_weight_g`, `issued_at`, optional `voided_at` and `void_reason`, `state` (`ISSUED` or `VOIDED`), `version`. An unknown number fails with `bol-not-found`.

### `audit_load`

Input: `load_id` (string, **required**; blank fails with `invalid-load-id`, an unknown id with `load-not-found`). Reads the load, its packages, its bill of lading when one exists and the appointment copy, from the local copies only. Before ship-confirm no bill of lading exists (ADR 0002), so `phase` is `pre_departure` and the audit checks what the bill will be built from; after it `phase` is `post_departure` and the issued bill is compared with the facts. Output: `load_id`, `state`, `phase` (`pre_departure`, `post_departure`, `not_applicable`), `verdict` (`consistent`, `review`, `inconsistent`, `not_applicable`), `findings[]`, `checked[]` (codes that ran) and `not_checked[]` (`{code, reason}`: `seal_reference`, `hazmat_flag`, and before departure `bill_of_lading_comparison`). A finding is `{code, severity (error|warning), message, expected, actual, evidence[] of {kind, id}, more_evidence?}`. The codes, what each compares and what the model cannot support are in [ADR 0014](/docs/adr/0014-load-audit-and-closure-checklist).

### `get_closure_checklist`

Input: `load_id` (as above). Output: `load_id`, `state`, `status` (`open`, `complete`, `not_applicable`), `unmet`, `next` (the first unmet item, absent when none), `note` (why a cancelled load is not applicable), `items[]` and `not_modelled[]`. An item is `{order, code, description, met, fact?, missing?}`: nine items in order (`door_assigned`, `trailer_docked`, `loading_started`, `packages_accounted`, `load_closed`, `carrier_known`, `ship_confirmed`, `departure_recorded`, `bol_issued`), each met with the `fact` (`{kind, id, detail}`) that satisfies it or unmet with what is `missing`. Signed bills of lading and proof of delivery are not modelled and are named in `not_modelled`.

Both tools run the pure functions of `internal/domain/loadreview` through `Queries.AuditLoad` and `Queries.ClosureChecklist`. The same two answers are available from the A2A skill `shipment_status` with `include=audit` or `include=checklist`.

`internal/adapters/inbound/mcp/governance_test.go` pins the read-only surface against the real `tools/list`: the tool set is exactly these seven tools, no tool name carries a write verb, and every tool is read-only, idempotent and closed-world with its pinned level (`audit_load` L2, the rest L1). Adding a tool means changing that pin deliberately.

Optional inputs carry `omitempty`, so `tools/list` does not publish them as required (`TestMCPOptionalToolInputsCarryOmitempty`).

## Resource

| URI template | Name | MIME type | Content |
|---|---|---|---|
| `warehouse://outbound-shipping/loads/{loadId}` | outbound load | `application/json` | One load as `GET /loads/{loadId}` returns it: cutoff key, cutoff instant, state, door, trailer, appointment, loaded package count and version. An unknown id is `load-not-found`. |

## Prompt

| Name | Argument | Content |
|---|---|---|
| `load-close-readiness` | `site_id` (required) | A user message asking the model to summarise whether the site's loads can close before their cutoff: it instructs the client to call `loads_at_risk` (horizon four hours) and `missed_loads`, and to recommend finishing loading, short-shipping with reasons, or letting the sweep flag the misses. It forbids proposing any write through this server. |

## Error codes

Tool errors start with a stable code: `load-not-found`, `package-not-found`, `bol-not-found`, `invalid-parameter`, `invalid-limit`, `invalid-site-id`, `invalid-load-id`, `invalid-bol-number`. Anything else is the underlying error text.

## Fitness checks on this surface

`internal/architecture` pins the MCP adapter: it depends inward only (`TestMCPAdapterDependencyRule`), has no auth (`TestNoAuthMiddlewareReintroduced`), every tool declares an authority level and a write tool would have to be at least L3 (`TestEveryMCPToolDeclaresAuthority`, `TestMCPWriteToolsAreAtLeastL3`), and the server offers a resource and a prompt (`TestMCPServerOffersResourceAndPrompt`).
