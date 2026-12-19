package billoflading

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Model-based test of the BillOfLading aggregate (fleet standard section 2): Issue (the
// constructor, with its guards) followed by any sequence of Void and reload commands. The model is
// the documented lifecycle ISSUED -> VOIDED in plain fields; every command, legal or not, is
// compared with it: the error (errors.Is), every getter and the exact event raised. The invariant
// rebuilds the document through Rehydrate.

var bmBRT = time.FixedZone("BRT", -3*3600)

// bmValid is the valid issue input the generator starts from before injecting at most one fault.
func bmValid() IssueInput {
	return IssueInput{
		BolNumber: "BOL-1", LoadID: "load-1", Site: "SITE-1", LoadConfirmed: true, Carrier: "ACME", CarrierScac: "ACME",
		TrailerID: "T1", SealNumber: "SEAL-1", PackageCount: 1, TotalWeightG: 0, At: time.Date(2026, 12, 2, 17, 0, 0, 0, bmBRT),
	}
}

// bmFaults are the single faults the generator may inject, each named by the guard it breaks.
var bmFaults = []string{"bol", "load", "site", "carrier", "trailer", "at", "packages", "weight", "seal", "existing", "unconfirmed"}

// bmDrawIssue draws a valid input with boundary values (1 package, weight 0, no SCAC) and, in half
// the draws, breaks exactly one guard (fault != "").
func bmDrawIssue(t *rapid.T) (in IssueInput, fault string) {
	in = bmValid()
	in.PackageCount = rapid.SampledFrom([]int{1, 1, 2, 40}).Draw(t, "packages")
	in.TotalWeightG = rapid.SampledFrom([]float64{0, 0, 120.5, 4200}).Draw(t, "weight")
	in.CarrierScac = rapid.SampledFrom([]string{"", "ACME"}).Draw(t, "scac")
	if rapid.Bool().Draw(t, "faulty") {
		fault = rapid.SampledFrom(bmFaults).Draw(t, "fault")
	}
	switch fault {
	case "bol":
		in.BolNumber = ""
	case "load":
		in.LoadID = ""
	case "site":
		in.Site = ""
	case "carrier":
		in.Carrier = ""
	case "trailer":
		in.TrailerID = ""
	case "at":
		in.At = time.Time{}
	case "packages":
		in.PackageCount = rapid.SampledFrom([]int{0, -1}).Draw(t, "badPackages")
	case "weight":
		in.TotalWeightG = rapid.SampledFrom([]float64{-0.5, -4200}).Draw(t, "badWeight")
	case "seal":
		in.SealNumber = ""
	case "existing":
		in.ExistingBolForLoad = true
	case "unconfirmed":
		in.LoadConfirmed = false
	}
	return in, fault
}

// bmFaultErr is the documented refusal of each single fault.
var bmFaultErr = map[string]error{
	"bol": ErrRequiredField, "load": ErrRequiredField, "site": ErrRequiredField, "carrier": ErrRequiredField,
	"trailer": ErrRequiredField, "at": ErrNoTimestamp, "packages": ErrInvalidPackageCount, "weight": ErrInvalidWeight,
	"seal": ErrSealMissing, "existing": ErrBolAlreadyIssued, "unconfirmed": ErrBolAlreadyIssued,
}

// bolView is everything observable about a document through its getters.
type bolView struct {
	Number     shared.BolNumber
	Load       shared.LoadID
	Site       shared.SiteID
	Carrier    string
	Scac       string
	Trailer    shared.TrailerID
	Seal       string
	Packages   int
	Weight     float64
	IssuedAt   time.Time
	VoidedAt   time.Time
	VoidReason string
	State      State
	Version    int64
}

func bolViewOf(b *BillOfLading) bolView {
	return bolView{b.BolNumber(), b.LoadID(), b.SiteID(), b.Carrier(), b.CarrierScac(), b.TrailerID(), b.SealNumber(),
		b.PackageCount(), b.TotalWeightG(), b.IssuedAt(), b.VoidedAt(), b.VoidReason(), b.State(), b.Version()}
}

// bolModel is the oracle for one issued document.
type bolModel struct {
	b      *BillOfLading
	cov    *modelCoverage
	in     IssueInput
	state  State
	voided time.Time
	reason string
}

func (m *bolModel) view() bolView {
	v := bolView{m.in.BolNumber, m.in.LoadID, m.in.Site, m.in.Carrier, m.in.CarrierScac, m.in.TrailerID, m.in.SealNumber,
		m.in.PackageCount, m.in.TotalWeightG, m.in.At.UTC(), m.voided, m.reason, m.state, 1}
	if m.state == StateVoided {
		v.Version = 2
	}
	return v
}

// void draws a reason and instant (empty and zero included) and checks Void against the model:
// a VOIDED document refuses whatever the arguments, an ISSUED one needs a reason and an instant.
func (m *bolModel) void(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"", "wrong trailer", "typo"}).Draw(t, "reason")
	at := rapid.SampledFrom([]time.Time{{}, time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 19, 0, 0, 0, bmBRT)}).Draw(t, "at")
	var want error
	switch {
	case m.state == StateVoided:
		want = ErrBolAlreadyVoided
	case reason == "":
		want = ErrVoidReasonRequired
	case at.IsZero():
		want = ErrNoTimestamp
	}
	err := m.b.Void(reason, at)
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("Void(%q, %v) on a %s document: err = %v, want %v", reason, at, m.state, err, want)
	case want == nil && err != nil:
		t.Fatalf("Void(%q, %v) refused: %v", reason, at, err)
	case want != nil:
		m.cov.ran("void:refused:" + errorName(want))
		if got := bolViewOf(m.b); got != m.view() {
			t.Fatalf("refused Void changed the document: %+v, model %+v", got, m.view())
		}
		if evs := m.b.PullEvents(); len(evs) != 0 {
			t.Fatalf("refused Void raised %v", evs)
		}
		return
	}
	m.cov.ran("ok:void")
	m.state, m.voided, m.reason = StateVoided, at.UTC(), reason
	wantEv := []Event{BillOfLadingVoided{
		Header: Header{Bol: m.in.BolNumber, Site: m.in.Site, Version: 2, At: at.UTC()}, LoadID: m.in.LoadID, Reason: reason, VoidedAt: at.UTC(),
	}}
	if evs := m.b.PullEvents(); !reflect.DeepEqual(evs, wantEv) {
		t.Fatalf("Void raised %#v, want %#v", evs, wantEv)
	}
}

func errorName(err error) string {
	switch {
	case errors.Is(err, ErrBolAlreadyVoided):
		return "voided"
	case errors.Is(err, ErrVoidReasonRequired):
		return "reason"
	default:
		return "at"
	}
}

func (m *bolModel) rehydrated(t *rapid.T) *BillOfLading {
	t.Helper()
	b := m.b
	back, err := Rehydrate(RehydrateParams{
		BolNumber: b.BolNumber(), LoadID: b.LoadID(), Site: b.SiteID(), Carrier: b.Carrier(), CarrierScac: b.CarrierScac(),
		TrailerID: b.TrailerID(), SealNumber: b.SealNumber(), PackageCount: b.PackageCount(), TotalWeightG: b.TotalWeightG(),
		IssuedAt: b.IssuedAt(), VoidedAt: b.VoidedAt(), VoidReason: b.VoidReason(), State: b.State(), Version: b.Version(),
	})
	if err != nil {
		t.Fatalf("Rehydrate refused a %s document Issue/Void produced: %v", b.State(), err)
	}
	return back
}

func (m *bolModel) reload(t *rapid.T) {
	back := m.rehydrated(t)
	if evs := back.PullEvents(); len(evs) != 0 {
		t.Fatalf("a rehydrated document has pending events %v", evs)
	}
	m.b = back
}

func (m *bolModel) check(t *rapid.T) {
	if got := bolViewOf(m.b); got != m.view() {
		t.Fatalf("document = %+v\nmodel      %+v", got, m.view())
	}
	if len(m.b.events) != 0 {
		t.Fatalf("unchecked pending events %v", m.b.events)
	}
	if back := bolViewOf(m.rehydrated(t)); back != m.view() {
		t.Fatalf("Rehydrate(document) = %+v, want %+v", back, m.view())
	}
	m.cov.reached(string(m.state))
}

// runBolModel tries Issue up to three times with drawn inputs (valid, or with exactly one broken
// guard: each refusal is checked) and runs random Void/reload sequences on the first document
// Issue accepted.
func runBolModel(t *rapid.T, cov *modelCoverage) {
	for range 3 {
		if b, in := bmIssue(t, cov); b != nil {
			m := &bolModel{b: b, cov: cov, in: in, state: StateIssued}
			t.Repeat(cov.wrap(map[string]func(*rapid.T){"void": m.void, "reload": m.reload, "": m.check}))
			return
		}
	}
}

// bmIssue runs one Issue and checks it against the model; it returns the document when accepted.
func bmIssue(t *rapid.T, cov *modelCoverage) (*BillOfLading, IssueInput) {
	in, fault := bmDrawIssue(t)
	b, evs, err := Issue(in)
	if fault != "" {
		if !errors.Is(err, bmFaultErr[fault]) || b != nil || evs != nil {
			t.Fatalf("Issue with fault %q = %v, %v, %v; want refusal %v", fault, b, evs, err, bmFaultErr[fault])
		}
		cov.ran("issue:refused:" + fault)
		return nil, in
	}
	if err != nil {
		t.Fatalf("Issue(%+v) refused: %v", in, err)
	}
	cov.ran("ok:issue")
	wantEv := []Event{BillOfLadingIssued{
		Header: Header{Bol: in.BolNumber, Site: in.Site, Version: 1, At: in.At.UTC()}, LoadID: in.LoadID, Carrier: in.Carrier,
		CarrierScac: in.CarrierScac, TrailerID: in.TrailerID, SealNumber: in.SealNumber, PackageCount: in.PackageCount,
		TotalWeightG: in.TotalWeightG, IssuedAt: in.At.UTC(),
	}}
	if !reflect.DeepEqual(evs, wantEv) || len(b.events) != 0 {
		t.Fatalf("Issue raised %#v (pending %v), want %#v", evs, b.events, wantEv)
	}
	return b, in
}

// TestBillOfLadingModelProp: Issue refuses each single broken guard with its documented error and
// no document; an accepted Issue raises exactly the predicted BillOfLadingIssued (input echoed, UTC
// instant, version 1); afterwards Void succeeds exactly once (needs a reason and an instant), every
// refused Void changes nothing, a VOIDED document refuses every Void, and the document always
// rehydrates equal and keeps behaving the same after a reload.
func TestBillOfLadingModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runBolModel(t, nil) })
}

// TestBillOfLadingModelPropCoverage: every Issue fault and every Void outcome was generated and
// both states were reached. It pools two rapid runs into one counter: eleven single faults
// drawn at rapid's default 100 checks leave one of them out now and then.
func TestBillOfLadingModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 2 {
		rapid.Check(t, func(t *rapid.T) { runBolModel(t, cov) })
	}
	also := []string{"ok:issue", "ok:void", "void:refused:voided", "void:refused:reason", "void:refused:at"}
	for _, f := range bmFaults {
		also = append(also, "issue:refused:"+f)
	}
	cov.require(t, also, []string{string(StateIssued), string(StateVoided)})
}
