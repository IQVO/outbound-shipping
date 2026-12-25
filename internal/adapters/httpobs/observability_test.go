package httpobs_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/outbound-shipping/internal/adapters/httpobs"
)

func TestUse_ProbesLeaveNoSpanAndNoLog(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.Use(r, "test", slog.New(slog.NewJSONHandler(&logs, nil)), middleware.Recoverer)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	for _, path := range []string{"/healthz", "/readyz", "/loads"} {
		r.Get(path, ok)
	}

	for _, path := range []string{"/healthz", "/readyz"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	if len(recorder.Ended()) != 0 || logs.Len() != 0 {
		t.Fatalf("probes left %d spans and logs %q", len(recorder.Ended()), logs.String())
	}

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/loads", nil))
	if len(recorder.Ended()) != 1 || logs.Len() == 0 {
		t.Fatalf("a request left %d spans and logs %q", len(recorder.Ended()), logs.String())
	}
}
