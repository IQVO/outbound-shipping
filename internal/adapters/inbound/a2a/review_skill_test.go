package a2a

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// The include argument of shipment_status (docs/adr/0014): include=audit adds
// the pre-departure audit and include=checklist the closure checklist of the
// load the skill answered about. The skill count stays two and the agent
// stays read-only.

type wireEvidence struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type wireFinding struct {
	Code         string         `json:"code"`
	Severity     string         `json:"severity"`
	Message      string         `json:"message"`
	Expected     string         `json:"expected"`
	Actual       string         `json:"actual"`
	Evidence     []wireEvidence `json:"evidence"`
	MoreEvidence int            `json:"moreEvidence"`
}

type wireReason struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

type wireAudit struct {
	LoadID     string        `json:"loadId"`
	State      string        `json:"state"`
	Phase      string        `json:"phase"`
	Verdict    string        `json:"verdict"`
	Findings   []wireFinding `json:"findings"`
	Checked    []string      `json:"checked"`
	NotChecked []wireReason  `json:"notChecked"`
}

type wireFact struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Detail string `json:"detail"`
}

type wireItem struct {
	Order       int       `json:"order"`
	Code        string    `json:"code"`
	Description string    `json:"description"`
	Met         bool      `json:"met"`
	Fact        *wireFact `json:"fact"`
	Missing     string    `json:"missing"`
}

type wireChecklist struct {
	LoadID      string       `json:"loadId"`
	State       string       `json:"state"`
	Status      string       `json:"status"`
	Unmet       int          `json:"unmet"`
	Next        string       `json:"next"`
	Note        string       `json:"note"`
	Items       []wireItem   `json:"items"`
	NotModelled []wireReason `json:"notModelled"`
}

func (s *stubReads) AuditLoad(_ context.Context, id shared.LoadID) (loadreview.Audit, error) {
	s.reviewed = append(s.reviewed, id)
	if s.reviewErr != nil {
		return loadreview.Audit{}, s.reviewErr
	}
	return s.audits[id], nil
}

func (s *stubReads) ClosureChecklist(_ context.Context, id shared.LoadID) (loadreview.Checklist, error) {
	s.reviewed = append(s.reviewed, id)
	if s.reviewErr != nil {
		return loadreview.Checklist{}, s.reviewErr
	}
	return s.checklists[id], nil
}

func reviewed(t *testing.T) *stubReads {
	t.Helper()
	s := seeded(t)
	s.audits = map[shared.LoadID]loadreview.Audit{
		"load-closed": {
			LoadID: "load-closed", State: outboundload.StateClosed, Phase: loadreview.PhasePreDeparture,
			Verdict: loadreview.VerdictInconsistent,
			Findings: []loadreview.Finding{{
				Code: loadreview.CodePackageCountMismatch, Severity: loadreview.SeverityError,
				Message: "count differs", Expected: "12", Actual: "10",
				Evidence:     []loadreview.Evidence{{Kind: loadreview.EvidenceLoad, ID: "load-closed"}, {Kind: loadreview.EvidencePackage, ID: "p1"}},
				MoreEvidence: 3,
			}},
			Checked:    []string{loadreview.CodePackageCountMismatch},
			NotChecked: []loadreview.NotChecked{{Code: loadreview.NotCheckedSeal, Reason: "no local seal"}},
		},
		"load-shipped": {LoadID: "load-shipped", State: outboundload.StateShipConfirmed, Phase: loadreview.PhasePostDeparture, Verdict: loadreview.VerdictConsistent},
	}
	s.checklists = map[shared.LoadID]loadreview.Checklist{
		"load-closed": {
			LoadID: "load-closed", State: outboundload.StateClosed, Status: loadreview.StatusOpen, Unmet: 3, Next: loadreview.ItemShipConfirmed,
			Items: []loadreview.Item{
				{Order: 1, Code: loadreview.ItemDoorAssigned, Description: "door", Met: true, Fact: &loadreview.Fact{Kind: "appointment", ID: "APT-3", Detail: "door D-07"}},
				{Order: 7, Code: loadreview.ItemShipConfirmed, Description: "ship", Missing: "not departed"},
			},
			NotModelled: []loadreview.NotModelledItem{{Code: loadreview.NotModelledSignedBol, Reason: "no signature"}},
		},
		"load-shipped": {LoadID: "load-shipped", State: outboundload.StateShipConfirmed, Status: loadreview.StatusComplete},
	}
	return s
}

func TestWireShipmentStatusWithoutIncludeReadsNoReview(t *testing.T) {
	stub := reviewed(t)
	env, _ := newWire(t, Deps{Reads: stub}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.Audit != nil || s.Checklist != nil || len(stub.reviewed) != 0 {
		t.Fatalf("envelope = %+v, reviewed %v", env, stub.reviewed)
	}
}

func TestWireShipmentStatusIncludeAuditByLoad(t *testing.T) {
	stub := reviewed(t)
	env, text := newWire(t, Deps{Reads: stub}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed", "include": "audit"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.Audit == nil || s.Checklist != nil {
		t.Fatalf("envelope = %+v", env)
	}
	eq(t, "reviewed ids", stub.reviewed, []shared.LoadID{"load-closed"})
	if s.Load.LoadID != "load-closed" || s.Shipped {
		t.Fatalf("the status part is still answered: %+v", s.Load)
	}
	a := s.Audit
	eq(t, "audit head", []string{a.LoadID, a.State, a.Phase, a.Verdict}, []string{"load-closed", "CLOSED", "pre_departure", "inconsistent"})
	eq(t, "finding", a.Findings, []wireFinding{{
		Code: "package_count_mismatch", Severity: "error", Message: "count differs", Expected: "12", Actual: "10",
		Evidence:     []wireEvidence{{Kind: "load", ID: "load-closed"}, {Kind: "package", ID: "p1"}},
		MoreEvidence: 3,
	}})
	eq(t, "checked", a.Checked, []string{"package_count_mismatch"})
	eq(t, "not checked", a.NotChecked, []wireReason{{Code: "seal_reference", Reason: "no local seal"}})
	if want := "load-closed: CLOSED, not shipped, trailer TRL-9, 12 packages; audit: inconsistent, 1 finding (package_count_mismatch)"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireShipmentStatusIncludeAuditConsistentSummary(t *testing.T) {
	_, text := newWire(t, Deps{Reads: reviewed(t)}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-shipped", "include": "audit"})
	if want := "load-shipped: SHIP_CONFIRMED, shipped, trailer TRL-9, 12 packages; audit: consistent"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireShipmentStatusIncludeAuditPluralFindings(t *testing.T) {
	stub := reviewed(t)
	a := stub.audits["load-closed"]
	a.Findings = append(a.Findings, loadreview.Finding{Code: loadreview.CodeTrailerNotAttached, Severity: loadreview.SeverityError})
	stub.audits["load-closed"] = a
	_, text := newWire(t, Deps{Reads: stub}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed", "include": "audit"})
	if !strings.HasSuffix(text, "audit: inconsistent, 2 findings (package_count_mismatch, trailer_not_attached)") {
		t.Fatalf("summary = %q", text)
	}
}

func TestWireShipmentStatusIncludeChecklistByBol(t *testing.T) {
	stub := reviewed(t)
	env, text := newWire(t, Deps{Reads: stub}).skill(t, skillShipmentStatus, map[string]any{"bolNumber": "BOL-EARLY", "include": "checklist"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.Checklist == nil || s.Audit != nil || s.BillOfLading == nil {
		t.Fatalf("envelope = %+v", env)
	}
	// the review is of the load the bill certifies
	eq(t, "reviewed ids", stub.reviewed, []shared.LoadID{"load-closed"})
	c := s.Checklist
	eq(t, "checklist head", []any{c.LoadID, c.State, c.Status, c.Unmet, c.Next}, []any{"load-closed", "CLOSED", "open", 3, "ship_confirmed"})
	eq(t, "items", c.Items, []wireItem{
		{Order: 1, Code: "door_assigned", Description: "door", Met: true, Fact: &wireFact{Kind: "appointment", ID: "APT-3", Detail: "door D-07"}},
		{Order: 7, Code: "ship_confirmed", Description: "ship", Missing: "not departed"},
	})
	eq(t, "not modelled", c.NotModelled, []wireReason{{Code: "signed_bill_of_lading", Reason: "no signature"}})
	if want := "load-closed: CLOSED, not shipped, trailer TRL-9, 12 packages (BOL-EARLY ISSUED); checklist: open, 3 unmet, next ship_confirmed"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireShipmentStatusIncludeChecklistCompleteSummary(t *testing.T) {
	_, text := newWire(t, Deps{Reads: reviewed(t)}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-shipped", "include": "checklist"})
	if want := "load-shipped: SHIP_CONFIRMED, shipped, trailer TRL-9, 12 packages; checklist: complete"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireShipmentStatusIncludeEmptyMeansNone(t *testing.T) {
	stub := reviewed(t)
	env, _ := newWire(t, Deps{Reads: stub}).skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed", "include": ""})
	if env.Problem != nil || env.Data.ShipmentStatus.Audit != nil || env.Data.ShipmentStatus.Checklist != nil || len(stub.reviewed) != 0 {
		t.Fatalf("envelope = %+v", env)
	}
}

func TestWireShipmentStatusIncludeIsValidated(t *testing.T) {
	stub := reviewed(t)
	wr := newWire(t, Deps{Reads: stub})
	for name, include := range map[string]any{"unknown value": "everything", "case": "AUDIT", "both": "audit,checklist", "wrong type": 7} {
		env, _ := wr.skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed", "include": include})
		wantProblem(t, env, 400, "invalid-argument")
		if len(stub.reviewed) != 0 {
			t.Fatalf("%s: a refused include still read the review", name)
		}
	}
}

func TestWireShipmentStatusIncludeKeepsTheStatusProblems(t *testing.T) {
	stub := reviewed(t)
	wr := newWire(t, Deps{Reads: stub})
	env, _ := wr.skill(t, skillShipmentStatus, map[string]any{"loadId": "load-404", "include": "audit"})
	wantProblem(t, env, 404, "load-not-found")
	env, _ = wr.skill(t, skillShipmentStatus, map[string]any{"include": "audit"})
	wantProblem(t, env, 400, "invalid-argument")
	if len(stub.reviewed) != 0 {
		t.Fatalf("review read despite a refused status: %v", stub.reviewed)
	}
}

func TestWireShipmentStatusIncludeFailuresAreAnsweredWithoutLeaking(t *testing.T) {
	stub := reviewed(t)
	stub.reviewErr = errors.New("dial tcp 10.0.0.9:5432: password authentication failed")
	wr := newWire(t, Deps{Reads: stub})
	for _, include := range []string{"audit", "checklist"} {
		env, text, raw := wr.call(t, a2a.NewDataPart(map[string]any{"skill": skillShipmentStatus, "arguments": map[string]any{"loadId": "load-closed", "include": include}}))
		wantProblem(t, env, 500, "internal-error")
		for _, leak := range []string{"10.0.0.9", "password"} {
			if strings.Contains(raw+text, leak) {
				t.Errorf("%s: the answer leaks %q", include, leak)
			}
		}
	}
}
