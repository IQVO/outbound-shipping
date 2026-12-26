// Command a2a is the composition root for the outbound-shipping A2A agent
// (docs/adr/0013-agent-surfaces.md): it wires the Postgres repositories to the
// SAME read use cases the REST adapter serves its GETs from (Queries: GetLoad,
// GetBillOfLading and LoadsAtRisk, the use case behind the MCP tool
// loads_at_risk) and those to the inbound A2A adapter, then serves A2A over
// JSON-RPC 2.0 on HTTP, with the Agent Card at /.well-known/agent-card.json.
// It is a third, independent deployable beside cmd/api and cmd/mcp, composed
// exactly like cmd/mcp.
//
// The surface is READ-ONLY (the MCP charter is read-only, so the agent is):
// no write use case and no write seam is wired here at all (no unit of work,
// no event sink, no outbox repository, no publisher), so this binary can never
// insert into the outbox. It never starts the outbox relay, never runs the
// local-copy consumers and never dials Kafka (no KAFKA_BROKERS, no consumer
// groups): those run in cmd/api only. It makes no REST, MCP or A2A call to any
// sibling context. Like cmd/api and cmd/mcp it has no in-memory mode: without
// DATABASE_URL it refuses to boot.
//
// There is NO auth of any kind (fleet-wide revert 2026-09-11): no keys, no
// bearer checks, and the Agent Card declares no security schemes. Access
// control is the in-cluster ClusterIP boundary.
//
// Environment:
//
//	DATABASE_URL              REQUIRED. Postgres DSN
//	A2A_AGENT_URL             REQUIRED. Absolute http(s) URL advertised on the Agent Card, e.g.
//	                          http://outbound-shipping-a2a.warehouse-systems.svc.cluster.local:8093/
//	MIGRATIONS_DATABASE_URL   direct DSN for the boot migrations (default DATABASE_URL)
//	A2A_ADDR                  listen address (default :8093)
//	LOG_LEVEL                 debug | info | warn (or warning) | error (default info)
//	OTEL_EXPORTER_OTLP_ENDPOINT  OTLP/gRPC Collector (host:port or URL); empty = telemetry off
//	OTEL_SERVICE_NAME         service.name of spans and metrics (default outbound-shipping-a2a)
//	SERVICE_VERSION           service.version (default dev)
//	ENVIRONMENT               deployment.environment.name (default local)
package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/errdesc"

	inbounda2a "github.com/claudioed/outbound-shipping/internal/adapters/inbound/a2a"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/system"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/telemetry"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// shutdownTimeout bounds the HTTP server's graceful drain.
const shutdownTimeout = 10 * time.Second

// errNoDatabase is the boot error of a missing DATABASE_URL: this binary has
// no in-memory mode.
var errNoDatabase = errors.New("DATABASE_URL is required: this context runs on real Postgres")

// errBadAgentURL is the boot error of a missing or malformed A2A_AGENT_URL: the
// Agent Card advertises it, so a card with no dialable URL would be a lie.
var errBadAgentURL = errors.New("A2A_AGENT_URL is required: an absolute http(s) URL the Agent Card advertises (e.g. http://outbound-shipping-a2a.warehouse-systems.svc.cluster.local:8093/)")

func main() {
	if err := run(); err != nil {
		slog.Error("a2a server exited with error", "error", errdesc.Describe(err))
		os.Exit(1)
	}
}

func run() error {
	logger := newLogger(os.Getenv("LOG_LEVEL"))
	slog.SetDefault(logger)

	// Refuse to boot on a bad configuration before anything is dialled.
	agentURL, err := validateBootConfig(os.Getenv)
	if err != nil {
		return err
	}

	// Telemetry comes up before the router is built (otelchimetric binds the
	// global MeterProvider at construction) and is flushed LAST (deferred
	// first): the drain's final spans and metrics still make it out.
	serviceName, serviceVersion, otlpEndpoint := telemetryEnv(os.Getenv)
	flushTelemetry, err := startTelemetry(logger, serviceName, serviceVersion, otlpEndpoint)
	if err != nil {
		return err
	}
	defer flushTelemetry()

	deps, closeAdapters, err := buildDeps(os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer closeAdapters()

	srv := &http.Server{
		Addr:              addrOr(os.Getenv("A2A_ADDR")),
		Handler:           newAgent(deps, agentURL, serviceVersion, logger, serviceName),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return serveA2A(logger, srv)
}

// validateBootConfig checks the mandatory environment and returns the agent
// URL the card advertises. A missing DATABASE_URL (there is no in-memory mode)
// and a missing or non-absolute-http(s) A2A_AGENT_URL both refuse to boot,
// naming the variable. No Kafka variable is a requirement: this binary never
// publishes.
func validateBootConfig(getenv func(string) string) (string, error) {
	if getenv("DATABASE_URL") == "" {
		return "", errNoDatabase
	}
	raw := strings.TrimSpace(getenv("A2A_AGENT_URL"))
	u, err := url.Parse(raw)
	if err != nil || raw == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errBadAgentURL
	}
	return raw, nil
}

// buildDeps migrates and connects Postgres and wires the READ use cases over
// it, the same Queries the REST adapter serves its GETs from. The returned
// close func releases the pool. An empty databaseURL is a boot error: there
// is no fallback runtime. Like cmd/api and cmd/mcp this binary runs the
// idempotent embedded migrations on start, so it can boot against a fresh
// database before cmd/api has; golang-migrate's advisory lock makes
// concurrent starts safe. The migrations DSN honours MIGRATIONS_DATABASE_URL
// (DDL needs a direct session connection).
//
// READ-ONLY wiring: only the repositories the read use cases touch. No unit of
// work, no event sink and no outbox repository is constructed here, so this
// binary has no seam to write through at all.
func buildDeps(databaseURL string) (inbounda2a.Deps, func(), error) {
	noop := func() {}
	if databaseURL == "" {
		return inbounda2a.Deps{}, noop, errNoDatabase
	}
	if err := postgres.RunMigrations(postgres.MigrationsURL(os.Getenv)); err != nil {
		return inbounda2a.Deps{}, noop, err
	}
	pool, err := postgres.NewPool(context.Background(), databaseURL)
	if err != nil {
		return inbounda2a.Deps{}, noop, err
	}
	queries := &usecases.Queries{
		Loads: postgres.NewLoadRepo(pool),
		Pkgs:  postgres.NewPackageRepo(pool),
		Bols:  postgres.NewBolRepo(pool),
		Board: postgres.NewBoardStore(pool),
		Clock: system.Clock{},
		// Read side only: Queries holds ports.AppointmentReader, so this
		// binary can look an appointment up but never save one.
		Appointments: postgres.NewAppointments(pool),
	}
	return inbounda2a.Deps{Reads: queries}, pool.Close, nil
}

// addrOr defaults the listen address.
func addrOr(addr string) string {
	if addr == "" {
		return ":8093"
	}
	return addr
}

// serveA2A runs srv until it fails or SIGINT/SIGTERM arrives, then drains it
// gracefully.
func serveA2A(logger *slog.Logger, srv *http.Server) error {
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("a2a server listening (JSON-RPC over HTTP)", "addr", srv.Addr)
		serverErr <- srv.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// newLogger maps LOG_LEVEL onto slog levels; unknown values mean info. The
// JSON handler is wrapped so every record written with a context that carries
// a span (the *Context logger variants) gets trace_id and span_id.
func newLogger(level string) *slog.Logger {
	return newLoggerTo(os.Stdout, level)
}

func newLoggerTo(w io.Writer, level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lv})))
}
