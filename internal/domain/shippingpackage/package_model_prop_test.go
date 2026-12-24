package shippingpackage

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Model-based test of the ShippingPackage aggregate (fleet standard section 2). The model is the
// documented transition table (package.go, model.yaml) in plain fields: state, load, staging
// location, the missed-load once-flag and the version. Every command, legal or not for the current
// state, is compared with the model: the error (errors.Is), every getter and the exact event it
// raised (built from the model). The invariant rebuilds the package through Rehydrate, and a reload
// command swaps the live package for the rehydrated one.

var (
	pkgT0  = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	pkgBRT = time.FixedZone("BRT", -3*3600)
)

// The identity the package was expected with; the model writes it as literals.
const (
	pkgID     shared.PackageID = "p-1"
	pkgSite   shared.SiteID    = "S1"
	pkgOrder                   = "o-1"
	pkgRef                     = "o-1-w1"
	pkgWeight                  = 120.5
)

type pkgGuard struct {
	fail bool
	err  error
}

func pkgFirst(gs ...pkgGuard) error {
	for _, g := range gs {
		if g.fail {
			return g.err
		}
	}
	return nil
}

// pkgModel is the oracle for one ShippingPackage.
type pkgModel struct {
	p       *ShippingPackage
	cov     *modelCoverage
	state   State
	load    shared.LoadID
	loc     string
	missed  bool
	version int64
}

// pkgView is everything observable about a package through its getters.
type pkgView struct {
	ID      shared.PackageID
	Site    shared.SiteID
	Order   string
	Ref     string
	Weight  float64
	Load    shared.LoadID
	Loc     string
	State   State
	Missed  bool
	Version int64
}

func pkgViewOf(p *ShippingPackage) pkgView {
	return pkgView{p.ID(), p.SiteID(), p.SourceOrderID(), p.WorkUnitRef(), p.WeightG(), p.LoadID(), p.StagingLocation(),
		p.State(), p.MissedFlagged(), p.Version()}
}

func (m *pkgModel) view() pkgView {
	return pkgView{pkgID, pkgSite, pkgOrder, pkgRef, pkgWeight, m.load, m.loc, m.state, m.missed, m.version}
}

func (m *pkgModel) hdr(at time.Time) Header {
	return Header{Package: pkgID, Site: pkgSite, Version: m.version, At: at.UTC()}
}

func (m *pkgModel) in(states ...State) bool {
	for _, s := range states {
		if m.state == s {
			return true
		}
	}
	return false
}

func pmAt(t *rapid.T) time.Time {
	return rapid.SampledFrom([]time.Time{{}, pkgT0, pkgT0, pkgT0.Add(time.Hour).In(pkgBRT)}).Draw(t, "at")
}

func pkgLoadID(t *rapid.T) shared.LoadID {
	return rapid.SampledFrom([]shared.LoadID{"", "L1", "L1", "L1", "L2"}).Draw(t, "loadId")
}

func pkgDoor(t *rapid.T, label string) shared.DoorCode {
	return rapid.SampledFrom([]shared.DoorCode{"", "D1", "D1", "D1", "D2"}).Draw(t, label)
}

// outcome compares a command's error with the prediction; a refusal must leave every getter and
// the pending events untouched. It returns true when the command was accepted.
func (m *pkgModel) outcome(t *rapid.T, name string, err, want error) bool {
	t.Helper()
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s on a %s package: err = %v, want %v", name, m.state, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s on a %s package refused: %v", name, m.state, err)
	case want == nil:
		m.cov.ran("ok:" + name)
		return true
	}
	if got := pkgViewOf(m.p); got != m.view() {
		t.Fatalf("refused %s changed the package: %+v, model %+v", name, got, m.view())
	}
	if evs := m.p.PullEvents(); len(evs) != 0 {
		t.Fatalf("refused %s raised %v", name, evs)
	}
	return false
}

// expectEvents pulls the pending events and compares them with want exactly.
func (m *pkgModel) expectEvents(t *rapid.T, name string, want ...Event) {
	t.Helper()
	got := m.p.PullEvents()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s raised %#v, want %#v", name, got, want)
	}
}

func (m *pkgModel) assign(t *rapid.T) { m.applyAssign(t, pkgLoadID(t)) }

func (m *pkgModel) applyAssign(t *rapid.T, id shared.LoadID) {
	want := pkgFirst(pkgGuard{id == "", ErrRequiredField}, pkgGuard{m.load != "" && m.load != id, ErrPackageOnAnotherLoad})
	if m.outcome(t, "assign", m.p.AssignToLoad(id), want) {
		m.load = id // in any state, raises nothing, version unchanged
		m.expectEvents(t, "AssignToLoad")
	}
}

func (m *pkgModel) stage(t *rapid.T) {
	m.applyStage(t, StageInput{
		Location:     rapid.SampledFrom([]string{"", "ST-1", "ST-1", "ST-2"}).Draw(t, "location"),
		IsStaging:    rapid.SampledFrom([]bool{false, true, true, true}).Draw(t, "isStaging"),
		LocationSite: rapid.SampledFrom([]shared.SiteID{"S1", "S1", "S1", "S2"}).Draw(t, "locSite"),
		At:           pmAt(t),
	})
}

// applyStage: EXPECTED -> STAGED at a Staging location of the package's own site; staging again
// at the same location is a no-op, at another one a refusal.
func (m *pkgModel) applyStage(t *rapid.T, in StageInput) {
	want := pkgFirst(pkgGuard{m.in(StateShipped, StateShortShipped, StateLoaded), ErrInvalidTransition},
		pkgGuard{in.Location == "" || !in.IsStaging || in.LocationSite != pkgSite, ErrNotStagingLocation},
		pkgGuard{in.At.IsZero(), ErrNoTimestamp},
		pkgGuard{m.state == StateStaged && m.loc != in.Location, ErrInvalidTransition})
	if !m.outcome(t, "stage", m.p.Stage(in), want) {
		return
	}
	if m.state == StateStaged {
		m.cov.ran("stage:noop")
		m.expectEvents(t, "Stage (again)")
		return
	}
	m.state, m.loc = StateStaged, in.Location
	m.version++
	m.expectEvents(t, "Stage", PackageStaged{Header: m.hdr(in.At), LoadID: m.load, StagingLocation: in.Location, StagedAt: in.At.UTC()})
}

func (m *pkgModel) loadCmd(t *rapid.T) {
	door := pkgDoor(t, "door")
	m.applyLoad(t, LoadInput{LoadID: pkgLoadID(t), DoorCode: door,
		LoadDoor: rapid.SampledFrom([]shared.DoorCode{door, door, "", "D2"}).Draw(t, "loadDoor"), At: pmAt(t)})
}

// applyLoad: only onto the package's own (assigned) load and through that load's door.
func (m *pkgModel) applyLoad(t *rapid.T, in LoadInput) {
	want := pkgFirst(pkgGuard{m.state == StateShipped, ErrAlreadyShipped},
		pkgGuard{!m.in(StateExpected, StateStaged), ErrInvalidTransition},
		pkgGuard{m.load == "" || in.LoadID != m.load, ErrWrongLoad},
		pkgGuard{in.DoorCode == "" || in.DoorCode != in.LoadDoor, ErrWrongLoad},
		pkgGuard{in.At.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "load", m.p.Load(in), want) {
		m.state = StateLoaded
		m.version++
		m.expectEvents(t, "Load", PackageLoaded{Header: m.hdr(in.At), LoadID: m.load, LoadedAt: in.At.UTC()})
	}
}

func (m *pkgModel) unload(t *rapid.T) {
	m.applyUnload(t, rapid.SampledFrom([]string{"", "damaged"}).Draw(t, "reason"), pmAt(t))
}

func (m *pkgModel) applyUnload(t *rapid.T, reason string, at time.Time) {
	want := pkgFirst(pkgGuard{m.state == StateShipped, ErrAlreadyShipped},
		pkgGuard{m.state != StateLoaded, ErrInvalidTransition}, pkgGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "unload", m.p.Unload(reason, at), want) {
		m.state = StateStaged // back to STAGED, the staging location it had is kept
		m.version++
		m.expectEvents(t, "Unload", PackageUnloaded{Header: m.hdr(at), LoadID: m.load, UnloadedAt: at.UTC(), Reason: reason})
	}
}

func (m *pkgModel) markShipped(t *rapid.T) { m.applyMarkShipped(t, pmAt(t)) }

func (m *pkgModel) applyMarkShipped(t *rapid.T, at time.Time) {
	want := pkgFirst(pkgGuard{m.state != StateLoaded, ErrInvalidTransition}, pkgGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "markShipped", m.p.MarkShipped(at), want) {
		m.state = StateShipped // no event, version unchanged
		m.expectEvents(t, "MarkShipped")
	}
}

func (m *pkgModel) markShortShipped(t *rapid.T) {
	m.applyMarkShortShipped(t, rapid.SampledFrom([]string{"", "DIVERTED", "DIVERTED"}).Draw(t, "reason"), pmAt(t))
}

func (m *pkgModel) applyMarkShortShipped(t *rapid.T, reason string, at time.Time) {
	want := pkgFirst(pkgGuard{!m.in(StateExpected, StateStaged), ErrInvalidTransition},
		pkgGuard{reason == "", ErrShortShipReasonRequired}, pkgGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "markShortShipped", m.p.MarkShortShipped(reason, at), want) {
		m.state = StateShortShipped // no event, version unchanged
		m.expectEvents(t, "MarkShortShipped")
	}
}

func (m *pkgModel) flagMissed(t *rapid.T) {
	cutoff := rapid.SampledFrom([]time.Time{pkgT0.Add(time.Hour), pkgT0.Add(2 * time.Hour).In(pkgBRT)}).Draw(t, "cutoff")
	m.applyFlagMissed(t, cutoff, pmAt(t))
}

// applyFlagMissed raises PackageMissedLoad at most once; it changes no state. Only EXPECTED and STAGED
// packages can miss their load: LOADED, SHIPPED and SHORT_SHIPPED ones are refused (observation O1, fixed).
func (m *pkgModel) applyFlagMissed(t *rapid.T, cutoff, at time.Time) {
	want := pkgFirst(pkgGuard{m.in(StateLoaded, StateShipped, StateShortShipped), ErrInvalidTransition},
		pkgGuard{m.load == "", ErrLoadRequired}, pkgGuard{at.IsZero(), ErrNoTimestamp})
	if !m.outcome(t, "flagMissed", m.p.FlagMissedLoad(cutoff, at), want) {
		return
	}
	if m.missed {
		m.cov.ran("flagMissed:again")
		m.expectEvents(t, "FlagMissedLoad (again)")
		return
	}
	m.missed = true
	m.version++
	m.expectEvents(t, "FlagMissedLoad", PackageMissedLoad{Header: m.hdr(at), LoadID: m.load, SourceOrderID: pkgOrder,
		Cutoff: cutoff.UTC(), DetectedAt: at.UTC()})
}

// advance runs the next step of the happy path with valid input so deep states are reached at
// rapid's default 100 checks: assign, then stage or load, then ship or unload; it short-ships or
// flags now and then.
func (m *pkgModel) advance(t *rapid.T) {
	switch {
	case m.load == "":
		m.applyAssign(t, "L1")
	case m.in(StateExpected, StateStaged):
		switch rapid.IntRange(0, 7).Draw(t, "advanceStep") {
		case 0:
			m.applyMarkShortShipped(t, "DIVERTED", pkgT0)
		case 1:
			m.applyFlagMissed(t, pkgT0, pkgT0)
		case 2, 3:
			m.applyStage(t, StageInput{Location: "ST-1", IsStaging: true, LocationSite: pkgSite, At: pkgT0})
		default:
			m.applyLoad(t, LoadInput{LoadID: m.load, DoorCode: "D1", LoadDoor: "D1", At: pkgT0})
		}
	case m.state == StateLoaded && rapid.Bool().Draw(t, "advanceShip"):
		m.applyMarkShipped(t, pkgT0)
	case m.state == StateLoaded:
		m.applyUnload(t, "damaged", pkgT0)
	}
}

func (m *pkgModel) rehydrated(t *rapid.T) *ShippingPackage {
	t.Helper()
	p := m.p
	back, err := Rehydrate(RehydrateParams{
		ID: p.ID(), Site: p.SiteID(), SourceOrderID: p.SourceOrderID(), WorkUnitRef: p.WorkUnitRef(), WeightG: p.WeightG(),
		LoadID: p.LoadID(), StagingLoc: p.StagingLocation(), State: p.State(), MissedFlagged: p.MissedFlagged(), Version: p.Version(),
	})
	if err != nil {
		t.Fatalf("Rehydrate refused a %s package the commands produced: %v", p.State(), err)
	}
	return back
}

func (m *pkgModel) reload(t *rapid.T) {
	back := m.rehydrated(t)
	if evs := back.PullEvents(); len(evs) != 0 {
		t.Fatalf("a rehydrated package has pending events %v", evs)
	}
	m.p = back
}

// check: the getters equal the model (identity as literals), nothing is pending, the version is
// 1 + the events raised, Restore(Snapshot(x)) == x, and the coverage counters see the state.
func (m *pkgModel) check(t *rapid.T) {
	if got := pkgViewOf(m.p); got != m.view() {
		t.Fatalf("package = %+v\nmodel     %+v", got, m.view())
	}
	if len(m.p.events) != 0 {
		t.Fatalf("unchecked pending events %v", m.p.events)
	}
	if back := pkgViewOf(m.rehydrated(t)); back != m.view() {
		t.Fatalf("Rehydrate(package) = %+v, want %+v", back, m.view())
	}
	m.cov.reached(string(m.state))
	if m.missed {
		m.cov.reached("missed")
	}
}

func runPackageModel(t *rapid.T, cov *modelCoverage) {
	p, err := Expect(ExpectInput{PackageID: pkgID, Site: pkgSite, SourceOrderID: pkgOrder, WorkUnitRef: pkgRef, WeightG: pkgWeight, At: pkgT0})
	if err != nil || len(p.events) != 0 {
		t.Fatalf("Expect: %v (events %v)", err, p.events)
	}
	m := &pkgModel{p: p, cov: cov, state: StateExpected, version: 1}
	t.Repeat(cov.wrap(map[string]func(*rapid.T){
		"assign": m.assign, "stage": m.stage, "load": m.loadCmd, "unload": m.unload, "markShipped": m.markShipped,
		"markShortShipped": m.markShortShipped, "flagMissed": m.flagMissed, "advance": m.advance, "reload": m.reload,
		"": m.check,
	}))
}

// TestShippingPackageModelProp: random command sequences over an expected package keep it equal to
// the documented state machine: each command succeeds exactly when its guards hold, otherwise
// refuses with the documented error in the documented order and changes nothing; an accepted
// command raises exactly the predicted event (or none for assign, ship and short-ship); a re-stage
// at the same location and a second missed-load flag are no-ops; SHIPPED and SHORT_SHIPPED are
// terminal; the package always rehydrates equal and keeps behaving the same after a reload.
func TestShippingPackageModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runPackageModel(t, nil) })
}

// TestShippingPackageModelPropCoverage: every command ran and was accepted at least once, both
// no-op paths ran, and every state (and the missed flag) was reached.
func TestShippingPackageModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	rapid.Check(t, func(t *rapid.T) { runPackageModel(t, cov) })
	cov.require(t,
		[]string{"ok:assign", "ok:stage", "ok:load", "ok:unload", "ok:markShipped", "ok:markShortShipped", "ok:flagMissed",
			"stage:noop", "flagMissed:again"},
		[]string{string(StateExpected), string(StateStaged), string(StateLoaded), string(StateShipped), string(StateShortShipped), "missed"})
}

// TestExpectGuardsProp: Expect refuses with the first failing guard (package id and site, the
// instant, a non-negative weight) and otherwise starts EXPECTED at version 1 with no load, no
// staging location, no flag and the manifested correlation stored verbatim.
func TestExpectGuardsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := ExpectInput{
			PackageID:     rapid.SampledFrom([]shared.PackageID{"", "p-1", "p-1"}).Draw(t, "id"),
			Site:          rapid.SampledFrom([]shared.SiteID{"", "S1", "S1"}).Draw(t, "site"),
			SourceOrderID: rapid.SampledFrom([]string{"", "o-1"}).Draw(t, "order"),
			WorkUnitRef:   rapid.SampledFrom([]string{"", "ref"}).Draw(t, "ref"),
			WeightG:       rapid.SampledFrom([]float64{-0.5, 0, 0, 120.5}).Draw(t, "weight"),
			At:            rapid.SampledFrom([]time.Time{{}, pkgT0, pkgT0}).Draw(t, "at"),
		}
		want := pkgFirst(pkgGuard{in.PackageID == "" || in.Site == "", ErrRequiredField},
			pkgGuard{in.At.IsZero(), ErrNoTimestamp}, pkgGuard{in.WeightG < 0, ErrInvalidWeight})
		p, err := Expect(in)
		if want != nil {
			if !errors.Is(err, want) || p != nil {
				t.Fatalf("Expect(%+v) = %v, %v; want refusal %v", in, p, err, want)
			}
			return
		}
		wantView := pkgView{in.PackageID, in.Site, in.SourceOrderID, in.WorkUnitRef, in.WeightG, "", "", StateExpected, false, 1}
		if err != nil || pkgViewOf(p) != wantView {
			t.Fatalf("Expect(%+v) = %+v, %v; want %+v", in, p, err, wantView)
		}
	})
}
