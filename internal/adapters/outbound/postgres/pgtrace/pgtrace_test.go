package pgtrace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestQueryErrorsReachSpansWithoutValues(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	tracer := Tracer{otelpgx.NewTracer(otelpgx.WithTracerProvider(tp))}

	ctx, parent := tp.Tracer("test").Start(context.Background(), "parent")
	queryCtx := tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT $1", Args: []any{"secret-value"}})
	tracer.TraceQueryEnd(queryCtx, nil, pgx.TraceQueryEndData{Err: &pgconn.PgError{
		Code: "22P02", Message: `invalid input syntax for type uuid: "secret-value"`,
	}})
	parent.End()

	failed := false
	for _, s := range rec.Ended() {
		if s.Status().Code == codes.Error {
			failed = true
		}
		dump := fmt.Sprint(s.Status().Description, s.Attributes(), s.Events())
		if strings.Contains(dump, "secret-value") {
			t.Errorf("span %q quotes the value: %s", s.Name(), dump)
		}
	}
	if !failed {
		t.Fatal("no span records the query error")
	}
	if !errors.Is(safe(pgx.ErrNoRows), pgx.ErrNoRows) {
		t.Error("the sanitised error must keep the chain")
	}
}
