package httpobs

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
)

// isProbe reports the kubelet probes, which get no span, metric or log line.
func isProbe(r *http.Request) bool {
	return r.URL.Path == "/healthz" || r.URL.Path == "/readyz"
}

// skipProbes applies mw to every request but the probes.
func skipProbes(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		instrumented := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isProbe(r) {
				next.ServeHTTP(w, r)
				return
			}
			instrumented.ServeHTTP(w, r)
		})
	}
}

// Use installs the chain on r, in order: RequestID, otelchi (server span named
// after the route pattern), request duration, active requests, RequestLogger,
// recoverer. telemetry.Setup must have run first: the metrics bind the global
// MeterProvider here.
func Use(r chi.Router, serviceName string, logger *slog.Logger, recoverer func(http.Handler) http.Handler) {
	metricCfg := otelchimetric.NewBaseConfig(serviceName)
	r.Use(middleware.RequestID)
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return !isProbe(r) })))
	r.Use(skipProbes(otelchimetric.NewServerRequestDuration(metricCfg)))
	r.Use(skipProbes(otelchimetric.NewServerActiveRequests(metricCfg)))
	r.Use(RequestLogger(logger))
	r.Use(recoverer)
}
