# ADR 0017: Every Kafka consumer waits for its topic before joining its group

## Status

Accepted (2026-12-13). Changes no contract: the topics, the groups, the CloudEvents envelope
([ADR 0005](/docs/adr/0005-cloudevents-envelope-and-type-catalogue)), the dead-letter policy, graceful shutdown and the
environment contract are as they were. `/readyz` keeps dialling the first broker only, not the topics. No earlier ADR in
this repository recorded the limit below; `docs/docs/ecosystem/integration.md` said a missing consumed topic "is retried
by the reader" and the troubleshooting page said it "is retried silently by kafka-go", both wrong for the group join, so
those two lines are corrected (they are not ADRs, there is no status note to add on an older record).

## Context

`cmd/api` starts six Kafka group consumers (`startConsumers`), all built by one function, `newConsumer`:

| Consumer | Topic | Group variable |
|---|---|---|
| fulfillment (`NewFulfillmentConsumer`) | `warehouse.fulfillment.events` | `FULFILLMENT_CONSUMER_GROUP` |
| dock (`NewDockConsumer`) | `warehouse.dock-scheduling.events` | `DOCK_CONSUMER_GROUP` |
| yard (`NewYardConsumer`) | `warehouse.yard-management.events` | `YARD_CONSUMER_GROUP` |
| cpt (`NewCptConsumer`) | `warehouse.process-path-management.events` | `CPT_CONSUMER_GROUP` |
| layout (`NewLayoutConsumer`) | `warehouse.facility.events` | `LAYOUT_CONSUMER_GROUP` |
| analytics (`NewAnalyticsConsumer`) | `warehouse.outbound-shipping.analytics` (own) | `ANALYTICS_CONSUMER_GROUP` |

Every topic is created by its producer's first write (fleet convention: the writer creates it, this service never does).
On a fresh cluster, or before a sibling has published its first event, any consumer can start before its topic exists.

Verified for this decision on kafka-go v0.4.51 and `confluentinc/confluent-local:7.6.1` with
`auto.create.topics.enable=false`:

- `kafkago.NewReader` starts the consumer group join at **construction**, not at the first fetch.
- kafka-go's group leader tolerates a missing topic and returns a generation with **empty assignments**.
- `WatchPartitionChanges` is off by default (and here), so nothing triggers a rebalance when the topic later appears: the
  heartbeat keeps the empty generation alive and the consumer stays silent until the process restarts. The reader's
  `ErrorLogger` logs nothing for it, because nothing fails.

## Red-first evidence

`TestEveryConsumerPicksUpItsTopicCreatedAfterStart`
(`internal/adapters/inbound/kafka/topic_wait_integration_test.go`) starts all six consumers through their real exported
constructors before any of their topics exists, creates the six topics and publishes one valid CloudEvent per consumer
~3 s later, and requires every consumer to handle its event. On unmodified `develop` none does:

```text
--- FAIL: TestEveryConsumerPicksUpItsTopicCreatedAfterStart (153.28s)
    topic_wait_integration_test.go:108: timed out waiting: every consumer picked its topic up after it appeared
```

Two near-misses hide the defect on other setups, so the test uses a private broker
(`topic_wait_broker_integration_test.go`):

- On a broker with `auto.create.topics.enable=true` the consumer's own offset/metadata round trips create the topic, so
  the missing-topic window never exists.
- On a fresh cluster the FIRST group join fails for several seconds with `Group Coordinator Not Available` while the
  internal offsets topic bootstraps; a topic appearing inside that window beats the first successful join. The test
  therefore bootstraps the group coordinator with a throwaway group first.

## Decision

1. `Consumer.Run` waits before the group joins: a `topicWait` polls the broker metadata (`kafkago.Client.Metadata` with
   the explicit topic) until the topic exists with a leader.
2. The reader is built **after** the wait (`lazyReader`), once, from the reader config `newConsumer` already assembled
   (including the `ErrorLogger`). `newConsumer` no longer calls `kafkago.NewReader`. A `Reader` injected on the struct
   (unit tests) is used as-is. `Close` before `Run`, or during the wait, releases no reader and returns nil (the
   dead-letter writer is still closed).
3. Wait semantics: capped exponential backoff (250 ms doubling to 5 s), **no upper bound**, one INFO log per ~10 s naming
   the missing topics (`consumed topics do not exist yet; the consumer group has not joined`), and a cancelled context
   ends the wait with the context error, exactly what the consume loop returns on cancellation, so `startConsumers`
   keeps treating it as a clean stop. A probe error (broker down at boot) is retried exactly like a missing topic.
4. Topics stay **out of `/readyz`**. The wait lives in the consumer startup path only.
5. The probe never creates a topic. Each poll uses a FRESH `kafkago.Transport` (a shared transport serves metadata from
   its cached cluster layout and keeps answering "does not exist" after the topic appeared); the transport's cache is
   populated only by its own all-topics discovery request, so the probe observes the cluster without creating anything.
6. No new environment variable, no chart change, no contract change.

### Sites covered

`git grep kafkago.NewReader` on `develop` finds three call sites; ONE is a group-joining site and is covered (it serves
all six consumers):

| Site | Group | Covered |
|---|---|---|
| `internal/adapters/inbound/kafka/consumer.go` `newConsumer` (six consumers) | yes | yes |
| `internal/testing/kafkatest/kafkatest.go` `ReadN` | no (`Partition: 0`, no `GroupID`) | no: a test helper that reads a partition directly joins no group |
| `cmd/api/e2e_harness_test.go` `awaitEvents` | no (`Partition: 0`, no `GroupID`) | no: same |

`kafkatest.go`'s `OffsetFetch` of a group is an admin read, not a reader.

## Consequences

- A fresh cluster converges on its own: the first event creates the topic, the wait ends, the group joins and the work
  flows. No pod restart and no need to pre-create the topics before the first sync (warehouse-infra still may).
- A Kafka outage at boot no longer ends a consumer with dial errors: the wait retries (logging at most every ~10 s) while
  `/readyz` reports the broker down. A broker going away AFTER a successful boot is unchanged.
- The same gap exists on every other kafka-go group consumer in the fleet; each repository carries its own local copy of
  this wait (no shared module).

## Out of scope

- Any `/readyz` change.
- kafka-go's `WatchPartitionChanges` as the alternative: it triggers rebalances for every partition event, a broader
  behavioural change than waiting once at startup, and it was not verified against this defect.
- Topic creation by the service.
