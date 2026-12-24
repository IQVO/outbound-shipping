package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	inbounda2a "github.com/claudioed/outbound-shipping/internal/adapters/inbound/a2a"
)

const testAgentURL = "http://outbound-shipping-a2a.warehouse-systems.svc.cluster.local:8093/"

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// newTestServer serves the real router over the real A2A handler. No skill
// can reach a database: the zero Deps is enough for the transport tests (an
// unknown skill is answered before any use case runs).
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(newAgent(inbounda2a.Deps{}, testAgentURL, "test", quietLogger(), "outbound-shipping-a2a"))
	t.Cleanup(srv.Close)
	return srv
}

// ---- boot configuration -------------------------------------------------------

// The mandatory configuration refuses to boot, naming the variable.
func TestValidateBootConfigRefusals(t *testing.T) {
	const db = "postgres://u:***@db:5432/os"
	for name, tc := range map[string]struct {
		env     map[string]string
		wantErr string
	}{
		"no database":              {map[string]string{"A2A_AGENT_URL": "http://a:8093/"}, "DATABASE_URL is required"},
		"no agent url":             {map[string]string{"DATABASE_URL": db}, "A2A_AGENT_URL is required"},
		"blank agent url":          {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "   "}, "A2A_AGENT_URL is required"},
		"relative agent url":       {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "/a2a"}, "A2A_AGENT_URL is required"},
		"scheme-less agent url":    {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "outbound-shipping-a2a:8093"}, "A2A_AGENT_URL is required"},
		"non-http agent url":       {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "ftp://a:8093/"}, "A2A_AGENT_URL is required"},
		"hostless agent url":       {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "http:///a2a"}, "A2A_AGENT_URL is required"},
		"unparsable agent url":     {map[string]string{"DATABASE_URL": db, "A2A_AGENT_URL": "http://[::1"}, "A2A_AGENT_URL is required"},
		"kafka alone is no config": {map[string]string{"KAFKA_BROKERS": "k:9092"}, "DATABASE_URL is required"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := validateBootConfig(env(tc.env))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateBootConfig = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateBootConfigAcceptsAbsoluteHTTPURLs(t *testing.T) {
	for _, u := range []string{
		"http://outbound-shipping-a2a.warehouse-systems.svc.cluster.local:8093/",
		"https://agents.example.test/a2a",
		" http://a:8093/ ",
	} {
		got, err := validateBootConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/os", "A2A_AGENT_URL": u}))
		if err != nil || got != strings.TrimSpace(u) {
			t.Errorf("validateBootConfig(%q) = %q, %v", u, got, err)
		}
	}
}

// No Kafka variable is a boot requirement: this binary never publishes, so a
// pod without KAFKA_BROKERS must still validate.
func TestValidateBootConfigNeedsNoKafka(t *testing.T) {
	if _, err := validateBootConfig(env(map[string]string{"DATABASE_URL": "postgres://u@db/os", "A2A_AGENT_URL": "http://a:8093/"})); err != nil {
		t.Fatalf("a read-only agent must not require Kafka: %v", err)
	}
}

// run() refuses a bad A2A_AGENT_URL BEFORE it dials anything or binds a
// listener: with an unreachable DATABASE_URL it would otherwise fail on the
// database, not on the URL.
func TestRunFailsFastOnAMissingAgentURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u@127.0.0.1:1/db")
	t.Setenv("A2A_AGENT_URL", "")
	t.Setenv("A2A_ADDR", "127.0.0.1:0")
	if err := run(); !errors.Is(err, errBadAgentURL) {
		t.Fatalf("run() = %v, want errBadAgentURL", err)
	}
}

func TestRunFailsFastOnAMissingDatabase(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("A2A_AGENT_URL", testAgentURL)
	if err := run(); !errors.Is(err, errNoDatabase) {
		t.Fatalf("run() = %v, want errNoDatabase", err)
	}
}

// A missing DATABASE_URL is a boot error, never a silent in-memory fallback.
func TestBuildDeps_MissingDatabaseFailsBoot(t *testing.T) {
	_, closeAdapters, err := buildDeps("")
	if !errors.Is(err, errNoDatabase) {
		t.Fatalf("buildDeps without a database = %v, want errNoDatabase", err)
	}
	closeAdapters() // the no-op close func is always safe to call
}

func TestAddrOr(t *testing.T) {
	if got := addrOr(""); got != ":8093" {
		t.Errorf("default address = %q, want :8093", got)
	}
	if got := addrOr("127.0.0.1:9999"); got != "127.0.0.1:9999" {
		t.Errorf("explicit address = %q", got)
	}
}

// A listener that cannot bind is a boot error, not a silent exit.
func TestServeA2A_ListenFailureIsReturned(t *testing.T) {
	srv := &http.Server{Addr: "127.0.0.1:-1", Handler: http.NotFoundHandler()}
	if err := serveA2A(quietLogger(), srv); err == nil {
		t.Fatal("serveA2A with an unbindable address must return the listen error")
	}
}

// ---- the router ----------------------------------------------------------------

func TestRouter_HealthzIsOpenAndServesOK(t *testing.T) {
	srv := newTestServer(t)
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != `{"status":"ok"}` {
		t.Fatalf("GET /healthz = %d %q, want 200 {\"status\":\"ok\"}", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
}

// The Agent Card is served at the well-known path and advertises the
// configured agent URL, not the listener's.
func TestRouter_ServesTheAgentCardAtTheWellKnownPath(t *testing.T) {
	srv := newTestServer(t)
	resp, err := http.Get(srv.URL + "/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET agent card = %d, want 200", resp.StatusCode)
	}
	var card a2a.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		t.Fatalf("card is not JSON: %v", err)
	}
	if card.Name != "outbound-shipping" || len(card.Skills) != 2 || len(card.SupportedInterfaces) != 1 ||
		card.SupportedInterfaces[0].URL != testAgentURL || card.SecuritySchemes != nil {
		t.Fatalf("card = %+v", card)
	}
	ids := []string{card.Skills[0].ID, card.Skills[1].ID}
	if ids[0] != "shipment_status" || ids[1] != "cutoff_risk" {
		t.Fatalf("skills = %v, want shipment_status and cutoff_risk", ids)
	}
}

// Both mount points speak JSON-RPC, with no credentials: a real SDK client
// built from the card reaches the executor on "/" and on "/a2a".
func TestJSONRPC_RootAndA2APathsAnswerSkills(t *testing.T) {
	srv := newTestServer(t)
	for _, path := range []string{"/", "/a2a"} {
		card := inbounda2a.Card(inbounda2a.Config{AgentURL: srv.URL + path, Version: "test"})
		client, err := a2aclient.NewFromCard(context.Background(), card)
		if err != nil {
			t.Fatalf("%s: NewFromCard: %v", path, err)
		}
		part := a2a.NewDataPart(map[string]any{"skill": "no_such_skill", "arguments": map[string]any{}})
		resp, err := client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
		if err != nil {
			t.Fatalf("%s: SendMessage: %v", path, err)
		}
		msg, ok := resp.(*a2a.Message)
		if !ok || len(msg.Parts) != 2 {
			t.Fatalf("%s: reply = %T", path, resp)
		}
		raw, _ := json.Marshal(msg.Parts[0].Content.(a2a.Data).Value)
		if !bytes.Contains(raw, []byte(`"type":"unknown-skill"`)) || !bytes.Contains(raw, []byte(`"status":400`)) {
			t.Fatalf("%s: answer = %s, want the in-band unknown-skill problem", path, raw)
		}
	}
}

// The binary reads no credential: requests carrying (or lacking) any
// Authorization header behave identically.
func TestNoAuthIsRequired(t *testing.T) {
	srv := newTestServer(t)
	for _, auth := range []string{"", "Bearer nonsense"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/.well-known/agent-card.json", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("agent card with Authorization=%q = %d, want 200", auth, resp.StatusCode)
		}
	}
}

// ADR 0008 Tier 1 on the A2A router: a request produces
// http.server.request.duration, and the router falls back to the default logger
// and service name when given none.
func TestNewRouter_EmitsStandardHTTPServerMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	router := newRouter(http.NotFoundHandler(), inbounda2a.Card(inbounda2a.Config{AgentURL: testAgentURL}), nil, "")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("GET /healthz = %d %q", rec.Code, rec.Body)
	}

	// /healthz passes through the duration middleware unrecorded (probe
	// noise), so exercise a real route to see the standard metrics.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/agent-card.json", nil))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "http.server.request.duration" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("no http.server.request.duration metric recorded for the a2a router")
	}
}

// ---- telemetry and logger --------------------------------------------------------

func TestTelemetryEnv_Defaults(t *testing.T) {
	name, version, endpoint := telemetryEnv(func(string) string { return "" })
	if name != "outbound-shipping-a2a" {
		t.Errorf("service name = %q, want outbound-shipping-a2a (distinct from the api and mcp series)", name)
	}
	if version != "" || endpoint != "" {
		t.Errorf("version=%q endpoint=%q, want both empty: telemetry is off unless configured", version, endpoint)
	}
}

func TestTelemetryEnv_FromEnvironment(t *testing.T) {
	e := map[string]string{
		"OTEL_SERVICE_NAME":           "custom-a2a",
		"SERVICE_VERSION":             "v1.2.3",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "otel-collector:4317",
	}
	name, version, endpoint := telemetryEnv(env(e))
	if name != "custom-a2a" || version != "v1.2.3" || endpoint != "otel-collector:4317" {
		t.Errorf("telemetryEnv = %q / %q / %q", name, version, endpoint)
	}
}

// With no endpoint the SDK is not installed and startTelemetry returns a
// working no-op flush.
func TestStartTelemetry_DisabledWithoutAnEndpoint(t *testing.T) {
	flush, err := startTelemetry(quietLogger(), "outbound-shipping-a2a", "test", "")
	if err != nil {
		t.Fatalf("startTelemetry: %v", err)
	}
	flush()
}

func TestNewLoggerLevels(t *testing.T) {
	for level, want := range map[string]slog.Level{"debug": slog.LevelDebug, "warn": slog.LevelWarn, "warning": slog.LevelWarn, "error": slog.LevelError, "": slog.LevelInfo, "bogus": slog.LevelInfo} {
		got := newLogger(level)
		if !got.Handler().Enabled(context.Background(), want) || (want > slog.LevelDebug && got.Handler().Enabled(context.Background(), want-1)) {
			t.Errorf("newLogger(%q): level %v not the minimum enabled", level, want)
		}
	}
}
