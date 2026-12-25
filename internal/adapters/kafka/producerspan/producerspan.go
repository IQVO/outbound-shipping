// Package producerspan is the producer span of every message this service
// publishes: the relayed outbox rows and the dead letters.
package producerspan

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/outbound-shipping/internal/application/errdesc"
)

const (
	tracerName  = "github.com/claudioed/outbound-shipping/internal/adapters/kafka/producerspan"
	traceparent = "traceparent"
)

// headerCarrier adapts Kafka headers to the OTel propagator; Set replaces.
type headerCarrier struct{ msg *kafkago.Message }

func (c headerCarrier) Get(key string) string {
	for _, h := range c.msg.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func (c headerCarrier) Set(key, value string) {
	for i, h := range c.msg.Headers {
		if h.Key == key {
			c.msg.Headers[i].Value = []byte(value)
			return
		}
	}
	c.msg.Headers = append(c.msg.Headers, kafkago.Header{Key: key, Value: []byte(value)})
}

func (c headerCarrier) Keys() []string {
	keys := make([]string, len(c.msg.Headers))
	for i, h := range c.msg.Headers {
		keys[i] = h.Key
	}
	return keys
}

// Relay starts the producer span of a stored message, a child of the context
// stored with its row. A message that carried a context is sent with the
// producer span's instead; one without is sent unchanged. msg.Headers must not
// be shared with the caller's copy.
func Relay(ctx context.Context, msg *kafkago.Message) trace.Span {
	carrier := headerCarrier{msg}
	parent := otel.GetTextMapPropagator().Extract(ctx, carrier)
	spanCtx, span := start(parent, msg.Topic)
	if carrier.Get(traceparent) != "" {
		otel.GetTextMapPropagator().Inject(spanCtx, carrier)
	}
	return span
}

// DeadLetter starts the producer span of a dead letter, a child of the failed
// consume span in ctx, and replaces the message's trace context with it.
func DeadLetter(ctx context.Context, msg *kafkago.Message) trace.Span {
	spanCtx, span := start(ctx, msg.Topic)
	otel.GetTextMapPropagator().Inject(spanCtx, headerCarrier{msg})
	return span
}

func start(ctx context.Context, topic string) (context.Context, trace.Span) {
	return otel.Tracer(tracerName).Start(ctx, "kafka.publish "+topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("publish"),
		))
}

// End records a failed write and ends the span.
func End(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, errdesc.Describe(err))
	}
	span.End()
}
