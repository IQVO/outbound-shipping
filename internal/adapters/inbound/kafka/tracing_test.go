package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

type spanReader struct {
	msgs []kafkago.Message
}

func (r *spanReader) FetchMessage(context.Context) (kafkago.Message, error) {
	if len(r.msgs) == 0 {
		return kafkago.Message{}, context.Canceled
	}
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}
func (r *spanReader) CommitMessages(context.Context, ...kafkago.Message) error { return nil }
func (r *spanReader) Close() error                                             { return nil }

func TestConsumeLoopStartsAConsumerSpanContinuingTheProducer(t *testing.T) {
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	var handled trace.SpanContext
	loop := consumeLoop{
		reader: &spanReader{msgs: []kafkago.Message{{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(parent)}}}}},
		handle: func(ctx context.Context, _ kafkago.Message) error {
			handled = trace.SpanContextFromContext(ctx)
			return fmt.Errorf("%w: %w: secret-value", errPoison, usecases.ErrInvalidEvent)
		},
		logger:      slog.New(slog.DiscardHandler),
		maxAttempts: 2,
		deadLetter:  func(context.Context, kafkago.Message, error) error { return nil },
		sleep:       func(context.Context, time.Duration) error { return nil },
	}
	if err := loop.run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("run = %v", err)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "kafka.consume t" || s.SpanKind() != trace.SpanKindConsumer {
		t.Errorf("span = %s %v", s.Name(), s.SpanKind())
	}
	if s.Parent().SpanID().String() != "00f067aa0ba902b7" || handled.SpanID() != s.SpanContext().SpanID() {
		t.Error("the consume span must continue the producer and reach the handler")
	}
	if s.Status().Code != codes.Error || strings.Contains(s.Status().Description, "secret-value") {
		t.Errorf("status = %+v, want a value-free error", s.Status())
	}
}

func TestDecodeFailuresNeverQuoteThePayload(t *testing.T) {
	type payload struct {
		Version int64 `json:"version"`
	}
	for _, data := range []string{`{"version":"secret-value"}`, `{"version":`, `"secret-value"`} {
		e := ce.New()
		e.DataEncoded = []byte(data)
		e.SetDataContentType(ce.ApplicationJSON)
		_, err := decodeData[payload](e)
		if !errors.Is(err, errBadPayload) || strings.Contains(err.Error(), "secret") {
			t.Errorf("decodeData(%s) = %v, want a value-free errBadPayload", data, err)
		}
	}
}
