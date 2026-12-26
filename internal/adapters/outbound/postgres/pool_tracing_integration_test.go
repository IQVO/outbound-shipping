//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

func TestPoolTracesQueriesWithoutValues(t *testing.T) {
	url := pgtest.URL(t)
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })
	pool, err := postgres.NewPool(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	var n int
	if err := pool.QueryRow(ctx, "SELECT CAST($1::text AS int)", "secret-value").Scan(&n); err == nil {
		t.Fatal("the cast must fail")
	}
	parent.End()

	failed := false
	for _, s := range rec.Ended() {
		dump := fmt.Sprint(s.Name(), s.Status().Description, s.Attributes(), s.Events())
		if strings.Contains(dump, "secret-value") {
			t.Errorf("span quotes the value: %s", dump)
		}
		failed = failed || s.Status().Code == codes.Error
	}
	if !failed {
		t.Error("no span records the failed query")
	}
}
