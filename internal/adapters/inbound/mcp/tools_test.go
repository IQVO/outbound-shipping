package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// fakeLoads implements only the LoadRepo reads the MCP tools use; the embedded
// nil interface makes any other call panic, which is the point: the read
// surface must touch nothing else.
type fakeLoads struct {
	ports.LoadRepo
	byID       map[shared.LoadID]*outboundload.OutboundLoad
	listErr    error
	gotFilter  repository.LoadFilter
	gotAfter   shared.LoadID
	gotLimit   int
	listResult []*outboundload.OutboundLoad
}

func (f *fakeLoads) Get(_ context.Context, id shared.LoadID) (*outboundload.OutboundLoad, error) {
	if l, ok := f.byID[id]; ok {
		return l, nil
	}
	return nil, repository.ErrLoadNotFound
}

func (f *fakeLoads) List(_ context.Context, filter repository.LoadFilter, after shared.LoadID, limit int) ([]*outboundload.OutboundLoad, error) {
	f.gotFilter, f.gotAfter, f.gotLimit = filter, after, limit
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listResult, nil
}

type fakeBols struct {
	ports.BolRepo
	byNumber map[shared.BolNumber]*billoflading.BillOfLading
	err      error
}

func (f *fakeBols) Get(_ context.Context, n shared.BolNumber) (*billoflading.BillOfLading, error) {
	if f.err != nil {
		return nil, f.err
	}
	if b, ok := f.byNumber[n]; ok {
		return b, nil
	}
	return nil, repository.ErrBolNotFound
}

var cutoff = time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)

func newLoad(t *testing.T, id string, state outboundload.State) *outboundload.OutboundLoad {
	t.Helper()
	l, err := outboundload.Rehydrate(outboundload.RehydrateParams{
		ID: shared.LoadID(id), Site: "SITE-1", Cpt: "CPT-18", OperatingDate: "2026-12-02",
		ShipMethod: "GROUND", Cutoff: cutoff, State: state, Door: "D-07",
		Trailer: "TRL-9", Appointment: "APT-3",
		ShortShips:   []shared.ShortShip{{PackageID: "pkg-9", Reason: "damaged"}},
		PackageCount: 12, Version: 4,
	})
	if err != nil {
		t.Fatalf("rehydrate load: %v", err)
	}
	return l
}

func newBol(t *testing.T, n string, state billoflading.State) *billoflading.BillOfLading {
	t.Helper()
	p := billoflading.RehydrateParams{
		BolNumber: shared.BolNumber(n), LoadID: "load-1", Site: "SITE-1", Carrier: "Acme Freight",
		CarrierScac: "ACME", TrailerID: "TRL-9", SealNumber: "SEAL-77", PackageCount: 12,
		TotalWeightG: 4200.5, IssuedAt: cutoff.Add(10 * time.Minute), State: state, Version: 1,
	}
	if state == billoflading.StateVoided {
		p.VoidedAt = cutoff.Add(20 * time.Minute)
		p.VoidReason = "wrong trailer"
		p.Version = 2
	}
	b, err := billoflading.Rehydrate(p)
	if err != nil {
		t.Fatalf("rehydrate bol: %v", err)
	}
	return b
}

// callTool runs one tool through the real server over in-memory transports and
// returns the structured content as a generic map plus the isError flag.
func callTool(t *testing.T, deps Deps, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := NewServer(deps).Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "tools-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if res.IsError {
		return nil, true, text
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode structured content %s: %v", raw, err)
	}
	return out, false, text
}

func depsOver(loads *fakeLoads, bols *fakeBols) Deps {
	return Deps{Queries: &usecases.Queries{Loads: loads, Bols: bols}}
}

func TestGetLoadReturnsTheRESTShape(t *testing.T) {
	loads := &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{"load-1": newLoad(t, "load-1", outboundload.StateShipConfirmed)}}
	out, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "get_load", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("get_load failed: %s", text)
	}
	want := map[string]any{
		"id": "load-1", "site_id": "SITE-1", "cpt_id": "CPT-18", "operating_date": "2026-12-02",
		"ship_method": "GROUND", "cutoff": "2026-12-02T18:00:00Z", "state": "SHIP_CONFIRMED",
		"door_code": "D-07", "trailer_id": "TRL-9", "appointment_id": "APT-3",
		"package_count": float64(12), "version": float64(4),
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s = %v, want %v", k, out[k], v)
		}
	}
	shorts, _ := out["short_ships"].([]any)
	if len(shorts) != 1 {
		t.Fatalf("short_ships = %v, want one entry", out["short_ships"])
	}
	first, _ := shorts[0].(map[string]any)
	if first["package_id"] != "pkg-9" || first["reason"] != "damaged" {
		t.Errorf("short_ships[0] = %v", first)
	}
}

func TestGetLoadErrors(t *testing.T) {
	loads := &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{}}
	if _, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "get_load", map[string]any{"load_id": "nope"}); !isErr || !strings.Contains(text, "load-not-found") {
		t.Errorf("unknown load: isError=%v text=%q, want load-not-found", isErr, text)
	}
	if _, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "get_load", map[string]any{"load_id": "  "}); !isErr || !strings.Contains(text, "invalid-load-id") {
		t.Errorf("blank load id: isError=%v text=%q, want invalid-load-id", isErr, text)
	}
}

func TestListLoadsPassesTheFiltersAndPages(t *testing.T) {
	a, b, c := newLoad(t, "load-a", outboundload.StateLoading), newLoad(t, "load-b", outboundload.StateLoading), newLoad(t, "load-c", outboundload.StateLoading)
	loads := &fakeLoads{listResult: []*outboundload.OutboundLoad{a, b, c}}
	out, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "list_loads", map[string]any{
		"site_id": "SITE-1", "state": "LOADING", "operating_date": "2026-12-02", "limit": 2, "cursor": "load-z",
	})
	if isErr {
		t.Fatalf("list_loads failed: %s", text)
	}
	if loads.gotFilter.Site != "SITE-1" || loads.gotFilter.State != outboundload.StateLoading || loads.gotFilter.OperatingDate != "2026-12-02" {
		t.Errorf("filter = %+v", loads.gotFilter)
	}
	if loads.gotAfter != "load-z" || loads.gotLimit != 3 { // the use case reads one row past the page
		t.Errorf("after=%q limit=%d, want load-z / 3", loads.gotAfter, loads.gotLimit)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2 (page trimmed)", len(items))
	}
	if out["next_cursor"] != "load-b" {
		t.Errorf("next_cursor = %v, want load-b", out["next_cursor"])
	}
}

func TestListLoadsLastPageHasNoCursorAndEmptyIsAnEmptyList(t *testing.T) {
	loads := &fakeLoads{}
	out, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "list_loads", map[string]any{})
	if isErr {
		t.Fatalf("list_loads failed: %s", text)
	}
	items, ok := out["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("items = %v, want an empty list (never null)", out["items"])
	}
	if _, has := out["next_cursor"]; has {
		t.Errorf("next_cursor present on the last page: %v", out["next_cursor"])
	}
	if loads.gotLimit != usecases.DefaultPageLimit+1 {
		t.Errorf("default limit read = %d, want %d", loads.gotLimit, usecases.DefaultPageLimit+1)
	}
}

func TestListLoadsRefusesBadInputs(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"state", map[string]any{"state": "FLYING"}, "invalid-parameter"},
		{"date", map[string]any{"operating_date": "02/12/2026"}, "invalid-parameter"},
		{"limit above max", map[string]any{"limit": usecases.MaxPageLimit + 1}, "invalid-limit"},
		{"negative limit", map[string]any{"limit": -1}, "invalid-limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, isErr, text := callTool(t, depsOver(&fakeLoads{}, &fakeBols{}), "list_loads", tc.args)
			if !isErr || !strings.Contains(text, tc.want) {
				t.Errorf("isError=%v text=%q, want %s", isErr, text, tc.want)
			}
		})
	}
}

func TestListLoadsStoreFailureIsAnInternalError(t *testing.T) {
	loads := &fakeLoads{listErr: errors.New("db down")}
	_, isErr, text := callTool(t, depsOver(loads, &fakeBols{}), "list_loads", map[string]any{})
	if !isErr || !strings.Contains(text, "internal-error") {
		t.Errorf("isError=%v text=%q, want internal-error", isErr, text)
	}
}

func TestGetBillOfLadingIssuedAndVoided(t *testing.T) {
	bols := &fakeBols{byNumber: map[shared.BolNumber]*billoflading.BillOfLading{
		"BOL-1": newBol(t, "BOL-1", billoflading.StateIssued),
		"BOL-2": newBol(t, "BOL-2", billoflading.StateVoided),
	}}
	out, isErr, text := callTool(t, depsOver(&fakeLoads{}, bols), "get_bill_of_lading", map[string]any{"bol_number": "BOL-1"})
	if isErr {
		t.Fatalf("get_bill_of_lading failed: %s", text)
	}
	want := map[string]any{
		"bol_number": "BOL-1", "load_id": "load-1", "site_id": "SITE-1", "carrier": "Acme Freight",
		"carrier_scac": "ACME", "trailer_id": "TRL-9", "seal_number": "SEAL-77",
		"package_count": float64(12), "total_weight_g": 4200.5, "issued_at": "2026-12-02T18:10:00Z",
		"state": "ISSUED", "version": float64(1),
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s = %v, want %v", k, out[k], v)
		}
	}
	if _, has := out["voided_at"]; has {
		t.Errorf("an issued document carries voided_at: %v", out["voided_at"])
	}

	voided, isErr, text := callTool(t, depsOver(&fakeLoads{}, bols), "get_bill_of_lading", map[string]any{"bol_number": "BOL-2"})
	if isErr {
		t.Fatalf("get_bill_of_lading (voided) failed: %s", text)
	}
	if voided["state"] != "VOIDED" || voided["voided_at"] != "2026-12-02T18:20:00Z" || voided["void_reason"] != "wrong trailer" {
		t.Errorf("voided view = %v", voided)
	}
}

func TestGetBillOfLadingErrors(t *testing.T) {
	bols := &fakeBols{byNumber: map[shared.BolNumber]*billoflading.BillOfLading{}}
	if _, isErr, text := callTool(t, depsOver(&fakeLoads{}, bols), "get_bill_of_lading", map[string]any{"bol_number": "BOL-404"}); !isErr || !strings.Contains(text, "bol-not-found") {
		t.Errorf("unknown bol: isError=%v text=%q, want bol-not-found", isErr, text)
	}
	if _, isErr, text := callTool(t, depsOver(&fakeLoads{}, bols), "get_bill_of_lading", map[string]any{"bol_number": ""}); !isErr || !strings.Contains(text, "invalid-bol-number") {
		t.Errorf("blank bol: isError=%v text=%q, want invalid-bol-number", isErr, text)
	}
}

func TestMapErrorCodes(t *testing.T) {
	for err, want := range map[error]string{
		repository.ErrLoadNotFound:    "load-not-found",
		repository.ErrPackageNotFound: "package-not-found",
		repository.ErrBolNotFound:     "bol-not-found",
		usecases.ErrInvalidListQuery:  "invalid-parameter",
		errors.New("boom"):            "internal-error",
	} {
		if got := mapError(err).Error(); !strings.HasPrefix(got, want) {
			t.Errorf("mapError(%v) = %q, want prefix %q", err, got, want)
		}
	}
}
