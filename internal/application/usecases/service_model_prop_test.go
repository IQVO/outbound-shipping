package usecases

import (
	"context"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Model-based test of the service (fleet standard section 2.8): the REAL use cases, wired as
// cmd/api wires them over the in-memory adapters with a unit of work that rolls every store back
// (newRigRollingBack), driven by random sequences of the consumed facts (manifest, divert,
// appointment booking, docking, departure) and the REST commands (stage, load, unload, close,
// reopen, cancel, void, sweep). One site, one cutoff key (cpt-1600, door D04): the model keeps the
// loads in plan order, the packages and the bills of lading in maps, and predicts for every step
// the outcome or error, the repository state, and the CloudEvents published (type, subject, count,
// in order; decoded from the outbox rows). Every consumed fact that succeeded can be replayed with
// the same CloudEvents id: the replay is a duplicate that changes nothing and publishes nothing.
//
// The harness is an explicit loop of 5-80 weighted steps, not t.Repeat: the ship-confirm and the
// remembered-departure paths are 6-9 commands deep, and uniform choice among 16 commands does not
// reach them at rapid's default 100 checks. The "advance" step runs the real next happy-path
// command of the newest load through the same checked action functions.

var svcAllLoads = repository.LoadFilter{}

// svcPkgPool are the package ids the generator uses ("pkg-9" is never manifested).
var svcPkgPool = []shared.PackageID{"pkg-1", "pkg-2", "pkg-3", "pkg-4", "pkg-5", "pkg-6", "pkg-7", "pkg-8"}

const (
	svcUnknownPkg  shared.PackageID = "pkg-9"
	svcUnknownLoad shared.LoadID    = "load-zz"
	svcDoor        shared.DoorCode  = "D04"
	svcOtherDoor   shared.DoorCode  = "D09"
	svcStaging                      = "STG-D04-A"
)

type svcLoad struct {
	id      shared.LoadID
	state   outboundload.State
	door    shared.DoorCode
	trailer shared.TrailerID
	count   int // loaded packages recorded at close
	shorts  int // short-ship entries recorded at close
}

func (l *svcLoad) isOpen() bool {
	return l.state == outboundload.StatePlanned || l.state == outboundload.StateLoading
}

// live: the load can still take a departure or a close (open or CLOSED).
func (l *svcLoad) live() bool { return l.isOpen() || l.state == outboundload.StateClosed }

type svcPkg struct {
	load   shared.LoadID
	state  shippingpackage.State
	loc    string // the staging lane ("" when never staged: an unloaded package is STAGED nowhere)
	missed bool
}

type svcBol struct {
	load     shared.LoadID
	packages int
	voided   bool
}

type svcDeparture struct {
	seal     string
	consumed bool
}

// svcModel is the oracle plus the rig it drives.
type svcModel struct {
	r        *rig
	cov      *svcCoverage
	loads    []*svcLoad
	pkgs     map[shared.PackageID]*svcPkg
	bols     map[shared.BolNumber]*svcBol
	departs  map[shared.TrailerID][]*svcDeparture // in DepartedAt order; the last one is Latest
	booked   bool
	seen     int
	eventIDs map[string]bool
	nextEv   int
	nextDep  int
	replays  []func(*rapid.T) // re-send a consumed fact that succeeded, with its CloudEvents id
}

func (m *svcModel) loadByID(id shared.LoadID) *svcLoad {
	for _, l := range m.loads {
		if l.id == id {
			return l
		}
	}
	return nil
}

func (m *svcModel) openLoad() *svcLoad {
	for _, l := range m.loads {
		if l.isOpen() {
			return l
		}
	}
	return nil
}

func (m *svcModel) newest() *svcLoad {
	if len(m.loads) == 0 {
		return nil
	}
	return m.loads[len(m.loads)-1]
}

// pkgsOn lists the packages of a load in package-id order (the order the use cases walk them).
func (m *svcModel) pkgsOn(id shared.LoadID, states ...shippingpackage.State) []shared.PackageID {
	var out []shared.PackageID
	for pid, p := range m.pkgs {
		if p.load == id && (len(states) == 0 || svcIn(p.state, states...)) {
			out = append(out, pid)
		}
	}
	return svcSorted(out)
}

func svcIn(s shippingpackage.State, states ...shippingpackage.State) bool {
	for _, x := range states {
		if s == x {
			return true
		}
	}
	return false
}

func (m *svcModel) eventID() string {
	m.nextEv++
	return svcName("ev", m.nextEv)
}

// trailerOf is the trailer the yard docks for a load: one per load (FindLatestByTrailer orders by
// version in the memory fake and by updated_at in Postgres, PBT.md O5, so the model never reuses
// a trailer across loads).
func trailerOf(l *svcLoad) shared.TrailerID {
	if l == nil {
		return "trl-none"
	}
	return shared.TrailerID("trl-" + string(l.id))
}

// consumed checks a consumer outcome, and on success remembers the fact for replay.
func (m *svcModel) consumed(t *rapid.T, name string, out Outcome, err error, want Outcome, replay func() (Outcome, error)) {
	t.Helper()
	if err != nil || out != want {
		t.Fatalf("%s: outcome %q err %v, want %q", name, out, err, want)
	}
	if want == OutcomeApplied {
		m.cov.ran("ok:" + name)
	}
	m.replays = append(m.replays, func(t *rapid.T) {
		again, err := replay()
		if err != nil || again != OutcomeDuplicate {
			t.Fatalf("replayed %s: outcome %q err %v, want duplicate", name, again, err)
		}
		m.expectPublished(t, "replayed "+name)
		m.cov.ran("ok:replay")
	})
}

// ---- consumed facts -------------------------------------------------------------------------

func (m *svcModel) manifest(t *rapid.T, id shared.PackageID, order string) {
	ctx, ev := context.Background(), m.eventID()
	mf := Manifest{PackageID: id, SiteID: "SITE-1", SourceOrderID: order, OrderRef: order + "-w1", Cutoff: tCutoff,
		WeightG: 1200, ManifestedAt: tDock}
	out, err := m.r.expect.Handle(ctx, ev, mf)
	replay := func() (Outcome, error) { return m.r.expect.Handle(ctx, ev, mf) }
	if m.pkgs[id] != nil {
		m.consumed(t, "manifest:known", out, err, OutcomeApplied, replay)
		m.expectPublished(t, "manifest of a known package")
		return
	}
	open := m.openLoad()
	if open == nil {
		want := []svcEvent{loadEv("LoadPlanned", svcNewLoad)}
		if m.booked {
			want = append(want, loadEv("LoadDoorAssigned", svcNewLoad))
		}
		got := m.expectPublished(t, "manifest planning a load", want...)
		open = &svcLoad{id: shared.LoadID(got[svcNewLoad]), state: outboundload.StatePlanned}
		if m.booked {
			open.door = svcDoor
		}
		m.loads = append(m.loads, open)
		m.cov.ran("ok:manifest:planned")
	} else {
		m.expectPublished(t, "manifest joining the open load")
	}
	m.pkgs[id] = &svcPkg{load: open.id, state: shippingpackage.StateExpected}
	m.consumed(t, "manifest", out, err, OutcomeApplied, replay)
}

// manifestInvalid: a manifest without a package id is dead-lettered (ErrInvalidEvent); its claim
// rolls back, so it is not a duplicate later.
func (m *svcModel) manifestInvalid(t *rapid.T) {
	_, err := m.r.expect.Handle(context.Background(), m.eventID(), Manifest{SiteID: "SITE-1", Cutoff: tCutoff, ManifestedAt: tDock})
	svcErr(t, "manifest without package id", err, ErrInvalidEvent)
	m.expectPublished(t, "invalid manifest")
}

func (m *svcModel) divert(t *rapid.T, id shared.PackageID) {
	ctx, ev := context.Background(), m.eventID()
	out, err := m.r.divert.Handle(ctx, ev, id, time.Time{})
	replay := func() (Outcome, error) { return m.r.divert.Handle(ctx, ev, id, time.Time{}) }
	p := m.pkgs[id]
	if p == nil || !svcIn(p.state, shippingpackage.StateExpected, shippingpackage.StateStaged) {
		m.consumed(t, "divert:ignored", out, err, OutcomeIgnored, replay)
	} else {
		p.state = shippingpackage.StateShortShipped
		m.consumed(t, "divert", out, err, OutcomeApplied, replay)
	}
	m.expectPublished(t, "divert") // short-shipping raises no event
}

// book is appointment appt-2211 at door D04 for cpt-1600 (window covers the clock and the cutoff):
// it assigns the door to the open load, if any; once stored, every later plan takes the door.
func (m *svcModel) book(t *rapid.T) {
	ctx, ev := context.Background(), m.eventID()
	a := Appointment{AppointmentID: "appt-2211", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: svcDoor, CptID: "cpt-1600",
		Carrier: "STDOUT", CarrierScac: "STDOUT", WindowStart: tDock, WindowEnd: tCutoff, Version: 1, BookedAt: tDock}
	out, err := m.r.book.Handle(ctx, ev, a)
	replay := func() (Outcome, error) { return m.r.book.Handle(ctx, ev, a) }
	m.booked = true
	open := m.openLoad()
	if open == nil {
		m.consumed(t, "book:ignored", out, err, OutcomeIgnored, replay)
		m.expectPublished(t, "booking with no open load")
		return
	}
	open.door = svcDoor
	m.consumed(t, "book", out, err, OutcomeApplied, replay)
	m.expectPublished(t, "booking", loadEv("LoadDoorAssigned", open.id))
}

// dock: a trailer docking at the open load's door attaches and (from PLANNED) starts loading.
func (m *svcModel) dock(t *rapid.T, door shared.DoorCode) {
	ctx, ev := context.Background(), m.eventID()
	open := m.openLoad()
	d := Docking{TrailerID: trailerOf(open), Site: "SITE-1", DoorCode: door, DockedAt: tDock}
	out, err := m.r.dock.Handle(ctx, ev, d)
	replay := func() (Outcome, error) { return m.r.dock.Handle(ctx, ev, d) }
	if open == nil || open.door == "" || open.door != door {
		m.consumed(t, "dock:ignored", out, err, OutcomeIgnored, replay)
		m.expectPublished(t, "docking at no load's door")
		return
	}
	open.trailer = d.TrailerID
	m.consumed(t, "dock", out, err, OutcomeApplied, replay)
	if open.state == outboundload.StatePlanned {
		open.state = outboundload.StateLoading
		m.cov.ran("ok:dock:started")
		m.expectPublished(t, "docking", loadEv("LoadingStarted", open.id))
		return
	}
	m.expectPublished(t, "re-docking a loading load")
}

func (m *svcModel) loadByTrailer(tr shared.TrailerID) *svcLoad {
	for _, l := range m.loads {
		if l.trailer == tr {
			return l
		}
	}
	return nil
}

// depart: the yard's TrailerDeparted. A CLOSED load ship-confirms when the departure carries a
// seal (and issues its bill of lading); a LOADING load flags every package not on the truck; the
// fact is remembered either way so a later close can confirm.
func (m *svcModel) depart(t *rapid.T, tr shared.TrailerID, seal string) {
	ctx, ev := context.Background(), m.eventID()
	m.nextDep++
	d := Departure{TrailerID: tr, Site: "SITE-1", SealNumber: seal, DepartedAt: tDepart.Add(time.Duration(m.nextDep) * time.Minute)}
	out, err := m.r.depart.Handle(ctx, ev, d)
	replay := func() (Outcome, error) { return m.r.depart.Handle(ctx, ev, d) }
	l := m.loadByTrailer(tr)
	switch {
	case l == nil || !l.live():
		m.consumed(t, "depart:ignored", out, err, OutcomeIgnored, replay)
		m.expectPublished(t, "departure of no live load")
	case l.state == outboundload.StateClosed && seal == "":
		m.departs[tr] = append(m.departs[tr], &svcDeparture{seal: seal})
		m.consumed(t, "depart:unsealed", out, err, OutcomeIgnored, replay)
		m.expectPublished(t, "unsealed departure")
	case l.state == outboundload.StateClosed:
		if m.confirm(t, "departure", l, err) {
			m.departs[tr] = append(m.departs[tr], &svcDeparture{seal: seal, consumed: true})
			m.consumed(t, "depart:confirmed", out, err, OutcomeApplied, replay)
		}
	default:
		m.departs[tr] = append(m.departs[tr], &svcDeparture{seal: seal})
		var want []svcEvent
		for _, id := range m.pkgsOn(l.id, shippingpackage.StateExpected, shippingpackage.StateStaged) { // a short-shipped package is accounted for
			if p := m.pkgs[id]; !p.missed {
				p.missed = true
				want = append(want, pkgEv("PackageMissedLoad", id))
			}
		}
		m.consumed(t, "depart:flagged", out, err, OutcomeApplied, replay)
		m.expectPublished(t, "departure while loading", want...)
	}
}

// confirm predicts the ship confirmation of a CLOSED load (inside a departure or a close). With
// no package on the truck the bill of lading cannot be issued (at least one package): the whole
// command fails with a retryable error and rolls back (PBT.md O3). It returns whether it
// confirmed; on a confirmation it checks err is nil and the two events.
func (m *svcModel) confirm(t *rapid.T, name string, l *svcLoad, err error, prefix ...svcEvent) bool {
	t.Helper()
	onTruck := m.pkgsOn(l.id, shippingpackage.StateLoaded, shippingpackage.StateShipped)
	if len(onTruck) == 0 {
		svcErr(t, name+" of a load with nothing loaded", err, errSvcAny)
		m.expectPublished(t, name+" refused")
		m.cov.ran("refused:confirm:nothingLoaded")
		return false
	}
	svcErr(t, name, err, nil)
	want := slices.Concat(prefix, []svcEvent{loadEv("ShipmentConfirmed", l.id), {svcTypeBol + "BillOfLadingIssued", svcNewBol}})
	got := m.expectPublished(t, name+" ship-confirming", want...)
	l.state = outboundload.StateShipConfirmed
	for _, id := range onTruck {
		m.pkgs[id].state = shippingpackage.StateShipped
	}
	m.bols[shared.BolNumber(got[svcNewBol])] = &svcBol{load: l.id, packages: len(onTruck)}
	return true
}

// ---- REST commands ------------------------------------------------------------------------

func (m *svcModel) stage(t *rapid.T, id shared.PackageID, loc string) {
	_, err := m.r.stage.Handle(context.Background(), id, loc)
	p := m.pkgs[id]
	var want error
	switch {
	case p == nil:
		want = repository.ErrPackageNotFound
	case !svcIn(p.state, shippingpackage.StateExpected, shippingpackage.StateStaged):
		want = shippingpackage.ErrInvalidTransition
	case loc != svcStaging:
		want = shippingpackage.ErrNotStagingLocation
	case p.state == shippingpackage.StateStaged && p.loc != loc:
		want = shippingpackage.ErrInvalidTransition
	}
	if !svcErr(t, "stage", err, want) {
		m.expectPublished(t, "refused stage")
		return
	}
	if p.state == shippingpackage.StateStaged { // same lane again: a no-op
		m.expectPublished(t, "re-stage")
		return
	}
	p.state, p.loc = shippingpackage.StateStaged, loc
	m.cov.ran("ok:stage")
	m.expectPublished(t, "stage", pkgEv("PackageStaged", id))
}

func (m *svcModel) loadScan(t *rapid.T, id shared.PackageID, load shared.LoadID, door shared.DoorCode) {
	_, err := m.r.load.Handle(context.Background(), id, load, door)
	p := m.pkgs[id]
	var want error
	switch {
	case p == nil:
		want = repository.ErrPackageNotFound
	case p.state == shippingpackage.StateShipped:
		want = shippingpackage.ErrAlreadyShipped
	case !svcIn(p.state, shippingpackage.StateExpected, shippingpackage.StateStaged):
		want = shippingpackage.ErrInvalidTransition
	case load != p.load || door != m.loadByID(p.load).door || door == "":
		want = shippingpackage.ErrWrongLoad
	}
	if !svcErr(t, "load", err, want) {
		m.expectPublished(t, "refused load")
		return
	}
	p.state = shippingpackage.StateLoaded // the load's own state is not checked (PBT.md O4)
	m.cov.ran("ok:load")
	m.expectPublished(t, "load", pkgEv("PackageLoaded", id))
}

func (m *svcModel) unload(t *rapid.T, id shared.PackageID) {
	_, err := m.r.unload.Handle(context.Background(), id, "damaged")
	p := m.pkgs[id]
	var want error
	switch {
	case p == nil:
		want = repository.ErrPackageNotFound
	case p.state == shippingpackage.StateShipped:
		want = shippingpackage.ErrAlreadyShipped
	case p.state != shippingpackage.StateLoaded:
		want = shippingpackage.ErrInvalidTransition
	}
	if !svcErr(t, "unload", err, want) {
		m.expectPublished(t, "refused unload")
		return
	}
	p.state = shippingpackage.StateStaged
	m.cov.ran("ok:unload")
	m.expectPublished(t, "unload", pkgEv("PackageUnloaded", id))
}

func (m *svcModel) reopen(t *rapid.T, id shared.LoadID) {
	_, err := m.r.reopen.Handle(context.Background(), id)
	l := m.loadByID(id)
	var want error
	switch {
	case l == nil:
		want = repository.ErrLoadNotFound
	case l.state == outboundload.StateShipConfirmed:
		want = outboundload.ErrLoadConfirmed
	case l.state != outboundload.StateClosed:
		want = outboundload.ErrInvalidTransition
	case m.openLoad() != nil: // a newer load of the same cutoff key is open: one open load per key
		want = repository.ErrDuplicateOpenLoad
	}
	if !svcErr(t, "reopen", err, want) {
		m.expectPublished(t, "refused reopen")
		return
	}
	l.state = outboundload.StateLoading
	m.cov.ran("ok:reopen")
	m.expectPublished(t, "reopen", loadEv("LoadReopened", id))
}

// cancel: every load the service plans carries at least the package that planned it, so a
// PLANNED load always refuses with ErrLoadHasPackages.
func (m *svcModel) cancel(t *rapid.T, id shared.LoadID) {
	_, err := m.r.cancel.Handle(context.Background(), id, "no longer needed")
	l := m.loadByID(id)
	want := ErrLoadHasPackages
	switch {
	case l == nil:
		want = repository.ErrLoadNotFound
	case l.state == outboundload.StateShipConfirmed:
		want = outboundload.ErrLoadConfirmed
	case l.state != outboundload.StatePlanned:
		want = outboundload.ErrInvalidTransition
	}
	svcErr(t, "cancel", err, want)
	m.expectPublished(t, "refused cancel")
}

func (m *svcModel) void(t *rapid.T, n shared.BolNumber, reason string) {
	_, err := m.r.voidBol.Handle(context.Background(), n, reason)
	b := m.bols[n]
	var want error
	switch {
	case b == nil:
		want = repository.ErrBolNotFound
	case b.voided:
		want = billoflading.ErrBolAlreadyVoided
	case reason == "":
		want = billoflading.ErrVoidReasonRequired
	}
	if !svcErr(t, "void", err, want) {
		m.expectPublished(t, "refused void")
		return
	}
	b.voided = true
	m.cov.ran("ok:void")
	m.expectPublished(t, "void", svcEvent{svcTypeBol + "BillOfLadingVoided", string(n)})
}

// sweep at the cutoff flags, once, every EXPECTED or STAGED package of an open load; before the
// cutoff (the clock, 14:00) nothing is due.
func (m *svcModel) sweep(t *rapid.T, atCutoff bool) {
	cutoff := time.Time{}
	if atCutoff {
		cutoff = tCutoff
	}
	n, at, err := m.r.sweep.Handle(context.Background(), "SITE-1", cutoff)
	var want []svcEvent
	if atCutoff {
		if open := m.openLoad(); open != nil {
			for _, id := range m.pkgsOn(open.id, shippingpackage.StateExpected, shippingpackage.StateStaged) {
				if p := m.pkgs[id]; !p.missed {
					p.missed = true
					want = append(want, pkgEv("PackageMissedLoad", id))
				}
			}
		}
	}
	wantAt := tDock
	if atCutoff {
		wantAt = tCutoff
	}
	if err != nil || n != len(want) || !at.Equal(wantAt) {
		t.Fatalf("sweep(at cutoff %v) = %d, %v, %v; want %d at %v", atCutoff, n, at, err, len(want), wantAt)
	}
	if len(want) > 0 {
		m.cov.ran("ok:sweep")
	}
	m.expectPublished(t, "sweep", want...)
}

// ---- harness ------------------------------------------------------------------------------

func newSvcModel(t *testing.T, cov *svcCoverage) *svcModel {
	r := newRigRollingBack(t)
	ctx := context.Background()
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	return &svcModel{
		r: r, cov: cov, pkgs: map[shared.PackageID]*svcPkg{}, bols: map[shared.BolNumber]*svcBol{},
		departs: map[shared.TrailerID][]*svcDeparture{}, eventIDs: map[string]bool{}, seen: len(r.rec.Messages()),
	}
}

func runServiceModel(tt *testing.T, cov *svcCoverage) {
	rapid.Check(tt, func(t *rapid.T) {
		m := newSvcModel(tt, cov)
		actions := m.actions()
		for range rapid.IntRange(5, 80).Draw(t, "steps") {
			name := rapid.SampledFrom(svcMenu).Draw(t, "action")
			cov.ran(name)
			actions[name](t)
			m.check(t)
		}
	})
}

// TestServiceModelProp: random sequences of consumed facts and REST commands over the wired
// service keep the repositories equal to the model; every command returns the predicted outcome or
// error; every accepted command publishes exactly the predicted CloudEvents (type, subject, count,
// order; valid 1.0 envelopes with an analytics twin) and a refused one publishes nothing; every
// replayed CloudEvents id is a duplicate that changes and publishes nothing; at most one load per
// cutoff key is open; ids the service mints are fresh.
func TestServiceModelProp(t *testing.T) {
	runServiceModel(t, nil)
}

// TestServiceModelPropCoverage: across three pooled runs (one run at rapid's default 100 checks
// misses a deep outcome now and then) every action ran, every accepting path and the replay were
// taken, and every load, package and bill-of-lading state was reached.
func TestServiceModelPropCoverage(t *testing.T) {
	cov := &svcCoverage{counts: map[string]int{}}
	for range 3 {
		runServiceModel(t, cov)
	}
	labels := append([]string{}, svcMenuNames()...)
	labels = append(labels, "ok:manifest", "ok:manifest:planned", "ok:divert", "ok:book", "ok:dock", "ok:dock:started",
		"ok:depart:confirmed", "ok:depart:flagged", "ok:stage", "ok:load", "ok:unload", "ok:close", "ok:close:remembered",
		"ok:reopen", "ok:void", "ok:sweep", "ok:replay",
		"state load:PLANNED", "state load:LOADING", "state load:CLOSED", "state load:SHIP_CONFIRMED",
		"state pkg:EXPECTED", "state pkg:STAGED", "state pkg:LOADED", "state pkg:SHIPPED", "state pkg:SHORT_SHIPPED",
		"state bol:VOIDED", "refused:confirm:nothingLoaded")
	cov.require(t, labels...)
}
