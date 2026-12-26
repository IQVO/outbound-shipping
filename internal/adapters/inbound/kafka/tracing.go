package kafka

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/claudioed/outbound-shipping/internal/adapters/inbound/kafka"

// startConsume starts the "kafka.consume <topic>" span of msg, whose remote
// parent is the producer context in the message headers. It covers every
// handling attempt, the dead-letter publish and the offset commit.
func startConsume(ctx context.Context, msg kafkago.Message) (context.Context, trace.Span) {
	carrier := propagation.MapCarrier{}
	for _, h := range msg.Headers {
		carrier[h.Key] = string(h.Value)
	}
	return otel.Tracer(tracerName).Start(otel.GetTextMapPropagator().Extract(ctx, carrier),
		"kafka.consume "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("process"),
		))
}

// recordFailure marks the consume span in ctx as failed.
func recordFailure(ctx context.Context, err error) {
	trace.SpanFromContext(ctx).SetStatus(codes.Error, describeErr(err))
}
