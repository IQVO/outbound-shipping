# ADR 0018: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends [ADR 0008](/docs/adr/0008-adopt-the-fleet-observability-standard).

## Context

ADR 0008 gave the binaries OpenTelemetry setup, HTTP spans and trace-correlated logs. Kafka, Postgres and the MCP surface
had no spans, and several error texts that quote payload values could reach logs and spans.

## Decision

- **HTTP:** the three routers share one chain, `internal/adapters/httpobs`. `/healthz` and `/readyz` get no span, metric
  or access-log line.
- **Postgres:** every pool is opened by `postgres/pgtrace.Open`: otelpgx spans and pool statistics, never query
  parameters, and errors reduced to their SQLSTATE.
- **Kafka:** one `kafka.publish <topic>` span per relayed message and dead letter; one `kafka.consume <topic>` span per
  consumed message, continuing the producer's trace and covering retries, dead-lettering and the commit. A relayed row
  stored without `traceparent` is sent unchanged.
- **MCP and A2A:** one span per tool call or skill run. Client-chosen names are bounded to the advertised set, and no
  error text from the caller is recorded.
- **Error text:** logs and spans use `internal/application/errdesc` (no Postgres, JSON or time values); a payload that
  does not decode is described by field and JSON kind, and an event the domain refuses by a fixed reason. The full cause
  of a refused event stays in the dead letter's `x-dlq-error`.

No HTTP client exists in this service, so there is no `otelhttp` transport to add.

## Consequences

`outbound.loads.closures` stays the only business counter. Consumer lag, outbox depth and dead-letter rate are still not
instrumented. New pools, publishers and consumers must go through the packages above; a fitness test enforces the pool
and logger rules.
