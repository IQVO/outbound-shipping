package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// The review tools (docs/adr/0014): audit_load (L2) and get_closure_checklist
// (L1) over the same Queries the REST adapter has. The fakes implement only
// the reads the review makes; the embedded nil interfaces make any other call
// panic.

type reviewPkgs struct {
	ports.PackageRepo
	pkgs []*shippingpackage.ShippingPackage
	err  error
}

func (f reviewPkgs) ListByLoad(_ context.Context, _ shared.LoadID, _ repository.PackageFilter, after shared.PackageID, limit int) ([]*shippingpackage.ShippingPackage, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []*shippingpackage.ShippingPackage
	for _, p := range f.pkgs {
		if after != "" && p.ID() <= after {
			continue
		}
		out = append(out, p)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

type reviewBols struct {
	ports.BolRepo
	byLoad map[shared.LoadID]*billoflading.BillOfLading
}

func (f reviewBols) GetByLoad(_ context.Context, id shared.LoadID) (*billoflading.BillOfLading, error) {
	if b, ok := f.byLoad[id]; ok {
		return b, nil
	}
	return nil, repository.ErrBolNotFound
}

type reviewAppts map[shared.AppointmentID]repository.Appointment

func (f reviewAppts) Get(_ context.Context, id shared.AppointmentID) (repository.Appointment, bool, error) {
	a, ok := f[id]
	return a, ok, nil
}

func newPkg(t *testing.T, id string, state shippingpackage.State) *shippingpackage.ShippingPackage {
	t.Helper()
	p, err := shippingpackage.Rehydrate(shippingpackage.RehydrateParams{
		ID: shared.PackageID(id), Site: "SITE-1", WeightG: 100, LoadID: "load-1", State: state, Version: 1,
	})
	if err != nil {
		t.Fatalf("rehydrate package: %v", err)
	}
	return p
}

// closedFixture is a CLOSED load-1 (12 loaded, pkg-9 short-shipped): loaded
// packages p01..pNN.
func closedFixture(t *testing.T, loaded int) Deps {
	t.Helper()
	pkgs := []*shippingpackage.ShippingPackage{newPkg(t, "pkg-9", shippingpackage.StateShortShipped)}
	for i := 1; i <= loaded; i++ {
		pkgs = append(pkgs, newPkg(t, fmt.Sprintf("p%02d", i), shippingpackage.StateLoaded))
	}
	loads := &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{"load-1": newLoad(t, "load-1", outboundload.StateClosed)}}
	return Deps{Queries: &usecases.Queries{
		Loads: loads, Pkgs: reviewPkgs{pkgs: pkgs}, Bols: reviewBols{},
		Appointments: reviewAppts{"APT-3": {AppointmentID: "APT-3", Carrier: "Acme Freight", CarrierScac: "ACME"}},
	}}
}

func TestAuditLoadConsistentLoad(t *testing.T) {
	out, isErr, text := callTool(t, closedFixture(t, 12), "audit_load", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("audit_load failed: %s", text)
	}
	if out["load_id"] != "load-1" || out["state"] != "CLOSED" || out["phase"] != "pre_departure" || out["verdict"] != "consistent" {
		t.Fatalf("audit = %v", out)
	}
	if findings, ok := out["findings"].([]any); !ok || len(findings) != 0 {
		t.Fatalf("findings = %v, want an empty list (never null)", out["findings"])
	}
	if checked, _ := out["checked"].([]any); len(checked) == 0 {
		t.Fatalf("checked = %v", out["checked"])
	}
	notChecked, _ := out["not_checked"].([]any)
	codes := ""
	for _, n := range notChecked {
		m, _ := n.(map[string]any)
		codes += fmt.Sprint(m["code"], " ")
		if m["reason"] == "" {
			t.Errorf("not_checked entry %v has no reason", m)
		}
	}
	for _, want := range []string{"seal_reference", "hazmat_flag", "bill_of_lading_comparison"} {
		if !strings.Contains(codes, want) {
			t.Errorf("not_checked lacks %s: %s", want, codes)
		}
	}
}

func TestAuditLoadReturnsFindingsWithEvidence(t *testing.T) {
	out, isErr, text := callTool(t, closedFixture(t, 10), "audit_load", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("audit_load failed: %s", text)
	}
	if out["verdict"] != "inconsistent" {
		t.Fatalf("verdict = %v", out["verdict"])
	}
	findings, _ := out["findings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("findings = %v", findings)
	}
	f, _ := findings[0].(map[string]any)
	if f["code"] != "package_count_mismatch" || f["severity"] != "error" || f["expected"] != "12" || f["actual"] != "10" {
		t.Fatalf("finding = %v", f)
	}
	ev, _ := f["evidence"].([]any)
	if len(ev) != 11 { // the load and ten scanned packages
		t.Fatalf("evidence = %v", ev)
	}
	first, _ := ev[0].(map[string]any)
	if first["kind"] != "load" || first["id"] != "load-1" {
		t.Fatalf("first evidence = %v", first)
	}
	if _, has := f["more_evidence"]; has {
		t.Fatalf("more_evidence present with nothing omitted: %v", f)
	}
}

func TestAuditLoadErrors(t *testing.T) {
	deps := closedFixture(t, 12)
	if _, isErr, text := callTool(t, deps, "audit_load", map[string]any{"load_id": "load-404"}); !isErr || !strings.Contains(text, "load-not-found") {
		t.Errorf("unknown load: isError=%v text=%q", isErr, text)
	}
	if _, isErr, text := callTool(t, deps, "audit_load", map[string]any{"load_id": " "}); !isErr || !strings.Contains(text, "invalid-load-id") {
		t.Errorf("blank load: isError=%v text=%q", isErr, text)
	}
	deps.Queries.Appointments = nil
	if _, isErr, text := callTool(t, deps, "audit_load", map[string]any{"load_id": "load-1"}); !isErr || !strings.Contains(text, "internal-error") {
		t.Errorf("not wired: isError=%v text=%q", isErr, text)
	}
	deps = closedFixture(t, 12)
	deps.Queries.Pkgs = reviewPkgs{err: errors.New("db down")}
	if _, isErr, text := callTool(t, deps, "audit_load", map[string]any{"load_id": "load-1"}); !isErr || !strings.Contains(text, "internal-error") || strings.Contains(text, "db down") == false {
		t.Errorf("store failure: isError=%v text=%q", isErr, text)
	}
}

// checkItemShapes: items are numbered in order, and a met item carries its
// fact while an unmet one carries what is missing.
func checkItemShapes(t *testing.T, items []any) {
	t.Helper()
	for i, raw := range items {
		it, _ := raw.(map[string]any)
		if it["order"] != float64(i+1) {
			t.Errorf("item %d order = %v", i, it["order"])
		}
		met, _ := it["met"].(bool)
		_, hasFact := it["fact"]
		_, hasMissing := it["missing"]
		if met != hasFact || met == hasMissing {
			t.Errorf("item %v: a met item carries its fact and an unmet one what is missing", it)
		}
	}
}

func TestGetClosureChecklistReturnsOrderedItems(t *testing.T) {
	out, isErr, text := callTool(t, closedFixture(t, 12), "get_closure_checklist", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("get_closure_checklist failed: %s", text)
	}
	if out["load_id"] != "load-1" || out["state"] != "CLOSED" || out["status"] != "open" || out["next"] != "ship_confirmed" || out["unmet"] != float64(3) {
		t.Fatalf("checklist = %v", out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 9 {
		t.Fatalf("items = %d", len(items))
	}
	checkItemShapes(t, items)
	door, _ := items[0].(map[string]any)
	fact, _ := door["fact"].(map[string]any)
	if door["code"] != "door_assigned" || fact["kind"] != "appointment" || fact["id"] != "APT-3" || !strings.Contains(fmt.Sprint(fact["detail"]), "D-07") {
		t.Fatalf("door item = %v", door)
	}
	nm, _ := out["not_modelled"].([]any)
	if len(nm) != 2 {
		t.Fatalf("not_modelled = %v", nm)
	}
}

func TestGetClosureChecklistCancelledHasNoItems(t *testing.T) {
	deps := closedFixture(t, 0)
	deps.Queries.Loads = &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{"load-1": newLoad(t, "load-1", outboundload.StateCancelled)}}
	out, isErr, text := callTool(t, deps, "get_closure_checklist", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("failed: %s", text)
	}
	items, ok := out["items"].([]any)
	if out["status"] != "not_applicable" || !ok || len(items) != 0 || out["note"] == "" {
		t.Fatalf("cancelled checklist = %v", out)
	}
}

func TestGetClosureChecklistErrors(t *testing.T) {
	deps := closedFixture(t, 12)
	if _, isErr, text := callTool(t, deps, "get_closure_checklist", map[string]any{"load_id": "load-404"}); !isErr || !strings.Contains(text, "load-not-found") {
		t.Errorf("unknown load: isError=%v text=%q", isErr, text)
	}
	if _, isErr, text := callTool(t, deps, "get_closure_checklist", map[string]any{"load_id": ""}); !isErr || !strings.Contains(text, "invalid-load-id") {
		t.Errorf("blank load: isError=%v text=%q", isErr, text)
	}
}

func TestGetClosureChecklistOfAShippedLoadIsComplete(t *testing.T) {
	deps := closedFixture(t, 0)
	deps.Queries.Loads = &fakeLoads{byID: map[shared.LoadID]*outboundload.OutboundLoad{"load-1": newLoad(t, "load-1", outboundload.StateShipConfirmed)}}
	deps.Queries.Bols = reviewBols{byLoad: map[shared.LoadID]*billoflading.BillOfLading{"load-1": newBol(t, "BOL-1", billoflading.StateIssued)}}
	out, isErr, text := callTool(t, deps, "get_closure_checklist", map[string]any{"load_id": "load-1"})
	if isErr {
		t.Fatalf("failed: %s", text)
	}
	if out["status"] != "complete" || out["unmet"] != float64(0) {
		t.Fatalf("checklist = %v", out)
	}
	if _, has := out["next"]; has {
		t.Fatalf("next present on a complete checklist: %v", out["next"])
	}
}
