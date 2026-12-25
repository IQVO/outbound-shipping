package producerspan

import (
	"context"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func record(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
	return rec
}

func TestRelayContinuesTheStoredTrace(t *testing.T) {
	rec := record(t)
	msg := kafkago.Message{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(stored)}}}
	End(Relay(context.Background(), &msg), nil)

	span := rec.Ended()[0]
	if span.Name() != "kafka.publish t" || span.SpanKind() != trace.SpanKindProducer {
		t.Fatalf("span = %s %v", span.Name(), span.SpanKind())
	}
	if span.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("parent = %s, want the stored span", span.Parent().SpanID())
	}
	want := "00-" + span.SpanContext().TraceID().String() + "-" + span.SpanContext().SpanID().String() + "-01"
	if len(msg.Headers) != 1 || string(msg.Headers[0].Value) != want {
		t.Errorf("headers = %v, want the producer span %s", msg.Headers, want)
	}
}

func TestRelayLeavesAnUntracedRowUnchanged(t *testing.T) {
	rec := record(t)
	msg := kafkago.Message{Topic: "t"}
	End(Relay(context.Background(), &msg), errors.New("broker down"))

	if len(msg.Headers) != 0 {
		t.Errorf("headers = %v, want none", msg.Headers)
	}
	if got := rec.Ended()[0].Status().Code; got != codes.Error {
		t.Errorf("status = %v, want error", got)
	}
}

func TestDeadLetterReplacesTheTraceContextWithAChildOfTheConsumeSpan(t *testing.T) {
	rec := record(t)
	ctx, consume := otel.Tracer("test").Start(context.Background(), "consume")
	msg := kafkago.Message{Topic: "t.dlq", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(stored)}}}
	End(DeadLetter(ctx, &msg), nil)
	consume.End()

	span := rec.Ended()[0]
	if span.Parent().SpanID() != consume.SpanContext().SpanID() {
		t.Errorf("parent = %s, want the consume span", span.Parent().SpanID())
	}
	if len(msg.Headers) != 1 || string(msg.Headers[0].Value) == stored {
		t.Errorf("headers = %v, want the producer span's context", msg.Headers)
	}
}
