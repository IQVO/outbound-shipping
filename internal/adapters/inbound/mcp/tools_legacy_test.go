package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// The board and package reads (loads_at_risk, missed_loads), the load resource
// and the readiness prompt were pinned only by the integration suite; these
// unit tests pin them without a database.

type fakeBoard struct {
	ports.BoardStore
	rows       []repository.LoadBoardRow
	err        error
	gotSite    shared.SiteID
	gotHorizon time.Duration
	gotLimit   int
}

func (f *fakeBoard) RowsAtRisk(_ context.Context, site shared.SiteID, _ time.Time, horizon time.Duration, limit int) ([]repository.LoadBoardRow, error) {
	f.gotSite, f.gotHorizon, f.gotLimit = site, horizon, limit
	return f.rows, f.err
}

type fakePkgs struct {
	ports.PackageRepo
	missed []*shippingpackage.ShippingPackage
	err    error
	gotLim int
}

func (f *fakePkgs) ListMissed(_ context.Context, _ shared.SiteID, limit int) ([]*shippingpackage.ShippingPackage, error) {
	f.gotLim = limit
	return f.missed, f.err
}

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

func TestLoadsAtRiskReturnsTheBoardRowsAndHonoursDefaults(t *testing.T) {
	now := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	board := &fakeBoard{rows: []repository.LoadBoardRow{{
		LoadID: "load-r", Site: "SITE-1", Cpt: "CPT-18", OperatingDate: "2026-12-02", ShipMethod: "GROUND",
		Cutoff: now.Add(30 * time.Minute), StagedCount: 4, LoadedCount: 2, PackagesMissed: 1,
	}}}
	deps := Deps{Queries: &usecases.Queries{Board: board, Clock: fixedClock{at: now}}}

	out, isErr, text := callTool(t, deps, "loads_at_risk", map[string]any{"site_id": "SITE-1", "horizon_hours": 2, "limit": 5})
	if isErr {
		t.Fatalf("loads_at_risk failed: %s", text)
	}
	if board.gotSite != "SITE-1" || board.gotHorizon != 2*time.Hour || board.gotLimit != 5 {
		t.Errorf("board asked site=%q horizon=%v limit=%d", board.gotSite, board.gotHorizon, board.gotLimit)
	}
	rows, _ := out["rows"].([]any)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", out["rows"])
	}
	row, _ := rows[0].(map[string]any)
	if row["load_id"] != "load-r" || row["cpt_id"] != "CPT-18" || row["staged_count"] != float64(4) ||
		row["loaded_count"] != float64(2) || row["packages_missed"] != float64(1) || row["cutoff"] != "2026-12-02T16:30:00Z" {
		t.Errorf("row = %v", row)
	}

}

func TestLoadsAtRiskDefaultsAndLimitBound(t *testing.T) {
	board := &fakeBoard{}
	deps := Deps{Queries: &usecases.Queries{Board: board, Clock: fixedClock{at: time.Now()}}}
	if _, isErr, text := callTool(t, deps, "loads_at_risk", map[string]any{}); isErr || board.gotLimit != usecases.DefaultPageLimit || board.gotHorizon != 4*time.Hour {
		t.Errorf("defaults: isError=%v (%s) limit=%d horizon=%v", isErr, text, board.gotLimit, board.gotHorizon)
	}
	if _, isErr, text := callTool(t, deps, "loads_at_risk", map[string]any{"limit": 201}); !isErr || !strings.Contains(text, "invalid-limit") {
		t.Errorf("limit above max: isError=%v text=%q", isErr, text)
	}
}

func TestLoadsAtRiskStoreFailureIsAnInternalError(t *testing.T) {
	deps := Deps{Queries: &usecases.Queries{Board: &fakeBoard{err: context.DeadlineExceeded}, Clock: fixedClock{at: time.Now()}}}
	if _, isErr, text := callTool(t, deps, "loads_at_risk", map[string]any{}); !isErr || !strings.Contains(text, "internal-error") {
		t.Errorf("isError=%v text=%q, want internal-error", isErr, text)
	}
}

func TestMissedLoadsReturnsThePackages(t *testing.T) {
	pkg, err := shippingpackage.Rehydrate(shippingpackage.RehydrateParams{
		ID: "pkg-1", Site: "SITE-1", SourceOrderID: "order-9", LoadID: "load-1",
		State: shippingpackage.StateStaged, MissedFlagged: true, Version: 3,
	})
	if err != nil {
		t.Fatalf("rehydrate package: %v", err)
	}
	pkgs := &fakePkgs{missed: []*shippingpackage.ShippingPackage{pkg}}
	deps := Deps{Queries: &usecases.Queries{Pkgs: pkgs}}

	out, isErr, text := callTool(t, deps, "missed_loads", map[string]any{"site_id": "SITE-1"})
	if isErr {
		t.Fatalf("missed_loads failed: %s", text)
	}
	rows, _ := out["rows"].([]any)
	if len(rows) != 1 || pkgs.gotLim != usecases.DefaultPageLimit {
		t.Fatalf("rows=%v limit=%d", out["rows"], pkgs.gotLim)
	}
	row, _ := rows[0].(map[string]any)
	if row["package_id"] != "pkg-1" || row["load_id"] != "load-1" || row["source_order_id"] != "order-9" {
		t.Errorf("row = %v", row)
	}
	if _, isErr, text := callTool(t, deps, "missed_loads", map[string]any{"site_id": ""}); !isErr || !strings.Contains(text, "invalid-site-id") {
		t.Errorf("blank site: isError=%v text=%q", isErr, text)
	}
	if _, isErr, text := callTool(t, deps, "missed_loads", map[string]any{"site_id": "S", "limit": 999}); !isErr || !strings.Contains(text, "invalid-limit") {
		t.Errorf("limit above max: isError=%v text=%q", isErr, text)
	}
	failing := Deps{Queries: &usecases.Queries{Pkgs: &fakePkgs{err: context.Canceled}}}
	if _, isErr, text := callTool(t, failing, "missed_loads", map[string]any{"site_id": "S"}); !isErr || !strings.Contains(text, "internal-error") {
		t.Errorf("store failure: isError=%v text=%q", isErr, text)
	}
}

// session connects an in-memory client to the real server.
func session(t *testing.T, deps Deps) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := NewServer(deps).Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "resources-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestLoadResourceReadsTheLoadAndRefusesBadURIs(t *testing.T) {
	loads := &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{"load-1": newLoad(t, "load-1", outboundload.StateLoading)}}
	cs := session(t, depsOver(loads, &fakeBols{}))
	ctx := context.Background()

	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "warehouse://outbound-shipping/loads/load-1"})
	if err != nil {
		t.Fatalf("read resource: %v", err)
	}
	if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, `"id":"load-1"`) || !strings.Contains(res.Contents[0].Text, `"state":"LOADING"`) {
		t.Fatalf("contents = %+v", res.Contents)
	}
	for _, uri := range []string{
		"warehouse://outbound-shipping/loads/load-404", // unknown id
	} {
		if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri}); err == nil || !strings.Contains(err.Error(), "load-not-found") {
			t.Errorf("%s: err = %v, want load-not-found", uri, err)
		}
	}
}

func TestSplitURI(t *testing.T) {
	if id, err := splitURI("warehouse://outbound-shipping/loads/load-1", "loads"); err != nil || id != "load-1" {
		t.Errorf("splitURI = %q, %v", id, err)
	}
	for _, bad := range []string{
		"https://elsewhere/loads/load-1",
		"warehouse://outbound-shipping/packages/pkg-1",
		"warehouse://outbound-shipping/loads/",
		"warehouse://outbound-shipping/loads/a/b",
	} {
		if _, err := splitURI(bad, "loads"); err == nil {
			t.Errorf("splitURI(%q) must fail", bad)
		}
	}
}

func TestReadinessPrompt(t *testing.T) {
	cs := session(t, Deps{})
	ctx := context.Background()
	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: readinessPrompt, Arguments: map[string]string{"site_id": "SITE-1"}})
	if err != nil {
		t.Fatalf("get prompt: %v", err)
	}
	text := ""
	for _, m := range res.Messages {
		if tc, ok := m.Content.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if !strings.Contains(text, "SITE-1") || !strings.Contains(text, "loads_at_risk") || !strings.Contains(text, "read-only") {
		t.Errorf("prompt text = %q", text)
	}
	// go-sdk 1.9 rejects a missing required argument at the protocol level; an
	// empty value still reaches the handler's own validation.
	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: readinessPrompt, Arguments: map[string]string{}}); err == nil || !strings.Contains(err.Error(), "missing required argument") {
		t.Errorf("prompt without site_id: err = %v", err)
	}
	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: readinessPrompt, Arguments: map[string]string{"site_id": ""}}); err == nil || !strings.Contains(err.Error(), "invalid-site-id") {
		t.Errorf("prompt with an empty site_id: err = %v", err)
	}
}

// Handler serves the server over Streamable HTTP.
func TestHandlerServesInitialize(t *testing.T) {
	h := Handler(NewServer(Deps{}))
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "outbound-shipping-mcp") {
		t.Fatalf("initialize = %d %s", rec.Code, rec.Body)
	}
}
