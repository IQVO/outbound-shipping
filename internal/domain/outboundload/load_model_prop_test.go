package outboundload

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Model-based test of the OutboundLoad aggregate (fleet standard section 2). The model is the
// documented transition table (model.yaml, load.go) kept in plain fields: state, door,
// appointment, trailer, short-ships, count and version. Every command, legal or not for the
// current state, is compared with the model: the error (errors.Is), every getter, and the exact
// event it raised (built from the model, never read back from the aggregate). The invariant
// rebuilds the load through Rehydrate and compares the full view, and a reload command swaps the
// live load for the rehydrated one so later commands run on a restored row.

var (
	propT0   = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	propBRT  = time.FixedZone("BRT", -3*3600)
	propCut  = propT0.Add(10 * time.Hour)
	propKey  = LoadKey{Site: "SITE-1", Cpt: "CPT-1", OperatingDate: "2026-12-02", ShipMethod: "GROUND"}
	propLoad = shared.LoadID("load-1")
)

// propGuard is one precondition of a command, in the order the command checks them: when fail is
// true the command must refuse with err.
type propGuard struct {
	fail bool
	err  error
}

// propFirst returns the error of the first failing guard (nil when every guard passes).
func propFirst(gs ...propGuard) error {
	for _, g := range gs {
		if g.fail {
			return g.err
		}
	}
	return nil
}

// loadModel is the oracle for one OutboundLoad.
type loadModel struct {
	l       *OutboundLoad
	cov     *modelCoverage
	state   State
	door    shared.DoorCode
	appt    shared.AppointmentID
	trailer shared.TrailerID
	shorts  []shared.ShortShip
	count   int
	version int64
}

// loadView is everything observable about a load through its getters.
type loadView struct {
	ID         shared.LoadID
	Key        LoadKey
	Cutoff     time.Time
	CreatedAt  time.Time
	State      State
	Door       shared.DoorCode
	Appt       shared.AppointmentID
	Trailer    shared.TrailerID
	ShortShips []shared.ShortShip
	Count      int
	Version    int64
}

func viewOf(l *OutboundLoad) loadView {
	return loadView{
		ID: l.ID(), Key: l.Key(), Cutoff: l.Cutoff(), CreatedAt: l.CreatedAt(), State: l.State(), Door: l.Door(),
		Appt: l.Appointment(), Trailer: l.Trailer(), ShortShips: l.ShortShips(), Count: l.PackageCount(), Version: l.Version(),
	}
}

// view is what the model says the getters return; the identity fields are the literals Plan was
// called with.
func (m *loadModel) view() loadView {
	return loadView{
		ID: propLoad, Key: propKey, Cutoff: propCut, CreatedAt: propT0, State: m.state, Door: m.door, Appt: m.appt,
		Trailer: m.trailer, ShortShips: slices.Clone(m.shorts), Count: m.count, Version: m.version,
	}
}

func (m *loadModel) open() bool { return m.state == StatePlanned || m.state == StateLoading }

// confirmed is the guard every mutating command starts with: a SHIP_CONFIRMED load never changes.
func (m *loadModel) confirmed() propGuard {
	return propGuard{m.state == StateShipConfirmed, ErrLoadConfirmed}
}

// hdr is the header the model expects on the event of a change that just moved it to m.version.
func (m *loadModel) hdr(at time.Time) Header {
	return Header{Load: propLoad, Site: propKey.Site, Version: m.version, At: at.UTC()}
}

// The generators lean towards valid input (a zero instant, an empty id or reason is the minority
// draw) so a run walks the whole PLANNED -> LOADING -> CLOSED -> SHIP_CONFIRMED path, and they
// include a non-UTC instant so the UTC normalisation of every event is checked.
func propAt(t *rapid.T) time.Time {
	h, h2 := propT0.Add(time.Hour), propT0.Add(2*time.Hour).In(propBRT)
	return rapid.SampledFrom([]time.Time{{}, h, h, h, h2, h2}).Draw(t, "at")
}

func propDoor(t *rapid.T) shared.DoorCode {
	return rapid.SampledFrom([]shared.DoorCode{"", "D1", "D1", "D1", "D2"}).Draw(t, "door")
}

func propReason(t *rapid.T) string {
	return rapid.SampledFrom([]string{"", "APPOINTMENT_CANCELLED", "damaged", "damaged"}).Draw(t, "reason")
}

// outcome checks a command's error against the model's prediction. A refusal must be exactly
// want and leave every getter and the pending events untouched; it returns true when the
// command was accepted (the caller then applies the model change and checks the event).
func (m *loadModel) outcome(t *rapid.T, name string, err, want error) bool {
	t.Helper()
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s on a %s load: err = %v, want %v", name, m.state, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s on a %s load refused: %v", name, m.state, err)
	case want == nil:
		m.cov.ran("ok:" + name)
		return true
	}
	if got := viewOf(m.l); !reflect.DeepEqual(got, m.view()) {
		t.Fatalf("refused %s changed the load: %+v, model %+v", name, got, m.view())
	}
	if evs := m.l.PullEvents(); len(evs) != 0 {
		t.Fatalf("refused %s raised %v", name, evs)
	}
	return false
}

// expectEvents pulls the pending events and compares them with want exactly (payload, version,
// UTC instant). ShipmentConfirmed's order list is compared as a list separately: whether an empty
// list is nil or empty is not part of the contract.
func (m *loadModel) expectEvents(t *rapid.T, name string, want ...Event) {
	t.Helper()
	got := m.l.PullEvents()
	if len(got) != len(want) {
		t.Fatalf("%s raised %v, want %v", name, got, want)
	}
	for i := range got {
		g, w := got[i], want[i]
		if gs, ok := g.(ShipmentConfirmed); ok {
			ws, _ := w.(ShipmentConfirmed)
			if !slices.Equal(gs.Orders, ws.Orders) {
				t.Fatalf("%s orders = %v, want %v", name, gs.Orders, ws.Orders)
			}
			gs.Orders, ws.Orders = nil, nil
			g, w = gs, ws
		}
		if !reflect.DeepEqual(g, w) {
			t.Fatalf("%s raised %#v, want %#v", name, g, w)
		}
	}
}

func (m *loadModel) assignDoor(t *rapid.T) {
	m.applyAssignDoor(t, AssignDoorInput{
		DoorCode:      propDoor(t),
		AppointmentID: rapid.SampledFrom([]shared.AppointmentID{"", "A1", "A1", "A2"}).Draw(t, "appt"),
		At:            propAt(t),
	})
}

func (m *loadModel) applyAssignDoor(t *rapid.T, in AssignDoorInput) {
	want := propFirst(m.confirmed(), propGuard{!m.open(), ErrInvalidTransition},
		propGuard{in.DoorCode == "" || in.AppointmentID == "", ErrRequiredField}, propGuard{in.At.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "assignDoor", m.l.AssignDoor(in), want) {
		m.door, m.appt = in.DoorCode, in.AppointmentID
		m.version++
		m.expectEvents(t, "AssignDoor", LoadDoorAssigned{Header: m.hdr(in.At), DoorCode: in.DoorCode, AppointmentID: in.AppointmentID})
	}
}

func (m *loadModel) unassignDoor(t *rapid.T) {
	reason, at := propReason(t), propAt(t)
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{m.door == "" || reason == "", ErrRequiredField}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "unassignDoor", m.l.UnassignDoor(reason, at), want) {
		prevDoor, prevAppt := m.door, m.appt
		m.door, m.appt = "", ""
		m.version++
		m.expectEvents(t, "UnassignDoor", LoadDoorUnassigned{
			Header: m.hdr(at), CptID: propKey.Cpt, PreviousDoor: prevDoor, AppointmentID: prevAppt, Reason: reason,
		})
	}
}

func (m *loadModel) attachTrailer(t *rapid.T) {
	m.applyAttachTrailer(t, TrailerDocked{
		TrailerID: rapid.SampledFrom([]shared.TrailerID{"", "T1", "T1", "T2"}).Draw(t, "trailer"),
		DoorCode:  rapid.SampledFrom([]shared.DoorCode{m.door, m.door, m.door, "D1", "D2", ""}).Draw(t, "dockedAt"),
		At:        propAt(t),
	})
}

func (m *loadModel) applyAttachTrailer(t *rapid.T, d TrailerDocked) {
	want := propFirst(m.confirmed(), propGuard{!m.open(), ErrInvalidTransition}, propGuard{m.door == "", ErrTrailerNotDocked},
		propGuard{d.TrailerID == "" || d.At.IsZero(), ErrRequiredField}, propGuard{d.DoorCode != m.door, ErrWrongDoor})
	if m.outcome(t, "attachTrailer", m.l.AttachTrailer(d), want) {
		m.trailer = d.TrailerID // the model publishes no attach event and the version does not move
		m.expectEvents(t, "AttachTrailer")
	}
}

func (m *loadModel) startLoading(t *rapid.T) { m.applyStartLoading(t, propAt(t)) }

func (m *loadModel) applyStartLoading(t *rapid.T, at time.Time) {
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{m.door == "" || m.trailer == "", ErrTrailerNotDocked}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "startLoading", m.l.StartLoading(at), want) {
		m.state = StateLoading
		m.version++
		m.expectEvents(t, "StartLoading", LoadingStarted{Header: m.hdr(at), DoorCode: m.door, TrailerID: m.trailer, StartedAt: at.UTC()})
	}
}

func propShorts(t *rapid.T) []shared.ShortShip {
	pkgs := rapid.SampledFrom([]shared.PackageID{"", "p1", "p1", "p2", "p2"})
	reasons := rapid.SampledFrom([]string{"", "DIVERTED", "DIVERTED"})
	n := rapid.SampledFrom([]int{0, 0, 0, 1, 2}).Draw(t, "shortCount")
	return rapid.SliceOfN(rapid.Custom(func(t *rapid.T) shared.ShortShip {
		return shared.ShortShip{PackageID: pkgs.Draw(t, "shortPkg"), Reason: reasons.Draw(t, "shortReason")}
	}), n, n).Draw(t, "shorts")
}

func propOutstanding(t *rapid.T) []shared.PackageID {
	n := rapid.SampledFrom([]int{0, 0, 0, 0, 1, 2}).Draw(t, "outstandingCount")
	return rapid.SliceOfN(rapid.SampledFrom([]shared.PackageID{"p3", "p4"}), n, n).Draw(t, "outstanding")
}

func (m *loadModel) closeLoad(t *rapid.T) {
	m.applyCloseLoad(t, CloseInput{
		OutstandingPackages: propOutstanding(t),
		ShortShips:          propShorts(t), LoadedCount: rapid.IntRange(-1, 6).Draw(t, "loaded"), At: propAt(t),
	})
}

// propValidShort is the documented rule of a short-ship entry: it names a package and a reason.
func propValidShort(s shared.ShortShip) bool { return s.PackageID != "" && s.Reason != "" }

func (m *loadModel) applyCloseLoad(t *rapid.T, in CloseInput) {
	badShort := slices.ContainsFunc(in.ShortShips, func(s shared.ShortShip) bool { return !propValidShort(s) })
	want := propFirst(m.confirmed(), propGuard{m.state != StateLoading, ErrInvalidTransition},
		propGuard{len(in.OutstandingPackages) > 0, ErrPackagesOutstanding}, propGuard{in.At.IsZero(), ErrNoTimestamp},
		propGuard{in.LoadedCount < 0 || badShort, ErrInvalidShortShip})
	if m.outcome(t, "closeLoad", m.l.CloseLoad(in), want) {
		m.state, m.shorts, m.count = StateClosed, slices.Clone(in.ShortShips), in.LoadedCount
		m.version++
		m.expectEvents(t, "CloseLoad", LoadClosed{
			Header: m.hdr(in.At), DoorCode: m.door, TrailerID: m.trailer, PackageCount: in.LoadedCount,
			ShortShippedCount: len(in.ShortShips), ClosedAt: in.At.UTC(),
		})
		if len(in.ShortShips) > 0 { // the aggregate must keep its own copy of the caller's slice
			in.ShortShips[0].Reason = "mutated-by-caller"
		}
	}
}

func (m *loadModel) reopenLoad(t *rapid.T) { m.applyReopenLoad(t, propAt(t)) }

func (m *loadModel) applyReopenLoad(t *rapid.T, at time.Time) {
	want := propFirst(m.confirmed(), propGuard{m.state != StateClosed, ErrInvalidTransition}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "reopenLoad", m.l.ReopenLoad(at), want) {
		m.state = StateLoading
		m.version++
		m.expectEvents(t, "ReopenLoad", LoadReopened{Header: m.hdr(at), ReopenedAt: at.UTC()})
	}
}

func propOrders(t *rapid.T) []string {
	return rapid.SliceOfN(rapid.SampledFrom([]string{"o3", "o1", "o2"}), 0, 5).Draw(t, "orders")
}

func (m *loadModel) confirmShipment(t *rapid.T) {
	m.applyConfirmShipment(t, ConfirmInput{
		Departure: Departure{
			TrailerID:  rapid.SampledFrom([]shared.TrailerID{"", "T1", "T1", "T1"}).Draw(t, "departedTrailer"),
			SealNumber: rapid.SampledFrom([]string{"", "SEAL-1"}).Draw(t, "seal"),
			DepartedAt: propAt(t),
		},
		Carrier: rapid.SampledFrom([]string{"", "ACME"}).Draw(t, "carrier"),
		Orders:  propOrders(t),
		At:      propAt(t),
	})
}

// propDistinctSorted is the order-list rule of ship-confirm written as a set: every order once,
// ascending.
func propDistinctSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, o := range in {
		if !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if a < b {
			return -1
		}
		return 1
	})
	return out
}

func (m *loadModel) applyConfirmShipment(t *rapid.T, in ConfirmInput) {
	want := propFirst(m.confirmed(), propGuard{m.state != StateClosed, ErrLoadNotClosed},
		propGuard{in.Departure.TrailerID == "" || in.Departure.DepartedAt.IsZero(), ErrRequiredField}, propGuard{in.At.IsZero(), ErrNoTimestamp})
	sent := slices.Clone(in.Orders)
	if !m.outcome(t, "confirmShipment", m.l.ConfirmShipment(in), want) {
		return
	}
	if !slices.Equal(in.Orders, sent) {
		t.Fatalf("ConfirmShipment reordered the caller's orders: %v, sent %v", in.Orders, sent)
	}
	m.state = StateShipConfirmed
	m.version++
	m.expectEvents(t, "ConfirmShipment", ShipmentConfirmed{
		Header: m.hdr(in.At), CptID: propKey.Cpt, Carrier: in.Carrier, TrailerID: in.Departure.TrailerID,
		SealNumber: in.Departure.SealNumber, DepartedAt: in.Departure.DepartedAt.UTC(), Orders: propDistinctSorted(sent),
	})
}

func (m *loadModel) cancelLoad(t *rapid.T) {
	reason, at := propReason(t), propAt(t)
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{reason == "", ErrCancelReasonRequired}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "cancelLoad", m.l.CancelLoad(reason, at), want) {
		m.state = StateCancelled
		m.version++
		m.expectEvents(t, "CancelLoad", LoadCancelled{Header: m.hdr(at), CancelledAt: at.UTC()})
	}
}

// checkCancellable is a pure state question: it never mutates and never raises.
func (m *loadModel) checkCancellable(t *rapid.T) {
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition})
	if m.outcome(t, "checkCancellable", m.l.CheckCancellable(), want) {
		m.expectEvents(t, "CheckCancellable")
	}
}

// advance performs the next step of the happy path from the current state with valid input (or
// nothing once the load is terminal): without it the uniform choice among the commands would
// rarely walk the five-step road to SHIP_CONFIRMED. The steps go through the same checked apply
// functions as the random commands.
func (m *loadModel) advance(t *rapid.T) {
	at := propT0.Add(time.Hour)
	switch {
	case m.state == StatePlanned && m.door == "":
		m.applyAssignDoor(t, AssignDoorInput{DoorCode: "D1", AppointmentID: "A1", At: at})
	case m.state == StatePlanned && m.trailer == "":
		m.applyAttachTrailer(t, TrailerDocked{TrailerID: "T1", DoorCode: m.door, At: at})
	case m.state == StatePlanned:
		m.applyStartLoading(t, at)
	case m.state == StateLoading:
		shorts := rapid.SliceOfN(rapid.SampledFrom([]shared.ShortShip{{PackageID: "p1", Reason: "DIVERTED"}, {PackageID: "p2", Reason: "DAMAGED"}}), 0, 2).Draw(t, "advanceShorts")
		m.applyCloseLoad(t, CloseInput{ShortShips: shorts, LoadedCount: rapid.IntRange(0, 6).Draw(t, "loaded"), At: at})
	case m.state == StateClosed && rapid.IntRange(0, 2).Draw(t, "advanceReopen") == 0:
		m.applyReopenLoad(t, at)
	case m.state == StateClosed:
		m.applyConfirmShipment(t, ConfirmInput{
			Departure: Departure{TrailerID: m.trailer, SealNumber: "SEAL-1", DepartedAt: at},
			Carrier:   rapid.SampledFrom([]string{"", "ACME", "UPS"}).Draw(t, "advanceCarrier"),
			Orders:    propOrders(t), At: at,
		})
	}
}

// rehydrated rebuilds the load from its getters through Rehydrate (what the repository does).
func (m *loadModel) rehydrated(t *rapid.T) *OutboundLoad {
	t.Helper()
	l := m.l
	back, err := Rehydrate(RehydrateParams{
		ID: l.ID(), Site: l.SiteID(), Cpt: l.CptID(), OperatingDate: l.OperatingDate(), ShipMethod: l.ShipMethod(),
		Cutoff: l.Cutoff(), State: l.State(), Door: l.Door(), Trailer: l.Trailer(), Appointment: l.Appointment(),
		ShortShips: l.ShortShips(), PackageCount: l.PackageCount(), Version: l.Version(), CreatedAt: l.CreatedAt(),
	})
	if err != nil {
		t.Fatalf("Rehydrate refused a %s load the commands produced: %v", l.State(), err)
	}
	return back
}

// reload persists and rebuilds the load; later commands run on the rebuilt one.
func (m *loadModel) reload(t *rapid.T) {
	back := m.rehydrated(t)
	if evs := back.PullEvents(); len(evs) != 0 {
		t.Fatalf("a rehydrated load has pending events %v", evs)
	}
	m.l = back
}

// check holds after every step: the getters equal the model (identity included, as literals), no
// event is pending (every command's events were checked when it ran), Restore(Snapshot(x)) == x,
// and the coverage counters see the state.
func (m *loadModel) check(t *rapid.T) {
	if got := viewOf(m.l); !reflect.DeepEqual(got, m.view()) {
		t.Fatalf("load = %+v\nmodel  %+v", got, m.view())
	}
	if evs := m.l.events; len(evs) != 0 {
		t.Fatalf("unchecked pending events %v", evs)
	}
	if back := viewOf(m.rehydrated(t)); !reflect.DeepEqual(back, m.view()) {
		t.Fatalf("Rehydrate(load) = %+v, want %+v", back, m.view())
	}
	m.cov.reached(string(m.state))
	if m.door != "" {
		m.cov.reached("door")
	}
	if len(m.shorts) > 0 {
		m.cov.reached("shortShipped")
	}
}

func runLoadModel(t *rapid.T, cov *modelCoverage) {
	l, evs, err := Plan(PlanInput{
		LoadID: propLoad, Site: propKey.Site, Cpt: propKey.Cpt, OperatingDate: propKey.OperatingDate, ShipMethod: propKey.ShipMethod,
		Cutoff: propCut.In(propBRT), At: propT0,
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	wantPlanned := []Event{LoadPlanned{
		Header: Header{Load: propLoad, Site: propKey.Site, Version: 1, At: propT0},
		CptID:  propKey.Cpt, OperatingDate: propKey.OperatingDate, ShipMethod: propKey.ShipMethod, Cutoff: propCut,
	}}
	if !reflect.DeepEqual(evs, wantPlanned) || len(l.events) != 0 {
		t.Fatalf("Plan raised %#v (pending %v), want %#v", evs, l.events, wantPlanned)
	}
	m := &loadModel{l: l, cov: cov, state: StatePlanned, version: 1}
	t.Repeat(cov.wrap(map[string]func(*rapid.T){
		"assignDoor": m.assignDoor, "unassignDoor": m.unassignDoor, "attachTrailer": m.attachTrailer,
		"startLoading": m.startLoading, "closeLoad": m.closeLoad, "reopenLoad": m.reopenLoad,
		"confirmShipment": m.confirmShipment, "advance": m.advance, "cancelLoad": m.cancelLoad,
		"checkCancellable": m.checkCancellable, "reload": m.reload,
		"": m.check,
	}))
}

// TestOutboundLoadLifecycleProp: random command sequences over a freshly planned load keep the
// aggregate equal to the documented state machine: a command succeeds exactly when its guards
// hold and otherwise refuses with the documented error in the documented order, leaving every
// getter and the pending events untouched; an accepted command raises exactly the event the model
// predicts (payload, version + 1, UTC instant); a SHIP_CONFIRMED load never changes; ship-confirm
// lists the distinct orders sorted; a live load always rehydrates to an equal load, and commands
// on a rehydrated load behave the same.
func TestOutboundLoadLifecycleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) { runLoadModel(t, nil) })
}

// TestOutboundLoadLifecyclePropCoverage: the generators run every command, every command is
// accepted at least once, and every state (CANCELLED and SHIP_CONFIRMED included) is reached, so
// TestOutboundLoadLifecycleProp is not passing vacuously.
func TestOutboundLoadLifecyclePropCoverage(t *testing.T) {
	cov := newModelCoverage()
	rapid.Check(t, func(t *rapid.T) { runLoadModel(t, cov) })
	cov.require(t,
		[]string{"ok:assignDoor", "ok:unassignDoor", "ok:attachTrailer", "ok:startLoading", "ok:closeLoad", "ok:reopenLoad",
			"ok:confirmShipment", "ok:cancelLoad", "ok:checkCancellable"},
		[]string{string(StatePlanned), string(StateLoading), string(StateClosed), string(StateShipConfirmed), string(StateCancelled), "door", "shortShipped"})
}

// TestPropPlanRefusesDuplicateOpenKey: Plan refuses exactly when the cutoff key is among the open
// keys (ErrDuplicateOpenLoad) and otherwise the load starts PLANNED at version 1 with the key it
// was planned for.
func TestPropPlanRefusesDuplicateOpenKey(t *testing.T) {
	keys := rapid.Custom(func(t *rapid.T) LoadKey {
		return LoadKey{
			Site:          rapid.SampledFrom([]shared.SiteID{"S1", "S2"}).Draw(t, "site"),
			Cpt:           rapid.SampledFrom([]shared.CptID{"C1", "C2"}).Draw(t, "cpt"),
			OperatingDate: rapid.SampledFrom([]OperatingDate{"2026-12-02", "2026-12-03"}).Draw(t, "date"),
			ShipMethod:    rapid.SampledFrom([]shared.ShipMethod{"GROUND", "AIR"}).Draw(t, "method"),
		}
	})
	rapid.Check(t, func(t *rapid.T) {
		key := keys.Draw(t, "key")
		open := rapid.SliceOfN(keys, 0, 6).Draw(t, "open")
		l, evs, err := Plan(PlanInput{
			LoadID: "load-1", Site: key.Site, Cpt: key.Cpt, OperatingDate: key.OperatingDate, ShipMethod: key.ShipMethod,
			Cutoff: propT0.Add(time.Hour), At: propT0, OpenLoadKeys: open,
		})
		if slices.Contains(open, key) {
			if !errors.Is(err, ErrDuplicateOpenLoad) || l != nil || len(evs) != 0 {
				t.Fatalf("Plan on an open key: load=%v events=%d err=%v, want ErrDuplicateOpenLoad", l, len(evs), err)
			}
			return
		}
		if err != nil || l.State() != StatePlanned || l.Version() != 1 || l.Key() != key {
			t.Fatalf("Plan: err=%v load=%+v, want a PLANNED v1 load with key %+v", err, l, key)
		}
	})
}

// TestPlanGuardsProp: Plan refuses with the first failing guard in the documented order (load
// id, the cutoff-key fields and cutoff, a YYYY-MM-DD operating date, the instant) and then returns
// no load and no event.
func TestPlanGuardsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		str := func(label string) string { return rapid.SampledFrom([]string{"", "x", "x", "x"}).Draw(t, label) }
		in := PlanInput{
			LoadID: shared.LoadID(str("id")), Site: shared.SiteID(str("site")), Cpt: shared.CptID(str("cpt")),
			ShipMethod:    shared.ShipMethod(str("method")),
			OperatingDate: rapid.SampledFrom([]OperatingDate{"", "2026-02-30", "2026-12-2", "2026-12-02", "2026-12-02"}).Draw(t, "date"),
			Cutoff:        rapid.SampledFrom([]time.Time{{}, propCut, propCut}).Draw(t, "cutoff"),
			At:            rapid.SampledFrom([]time.Time{{}, propT0, propT0}).Draw(t, "at"),
		}
		_, dateErr := time.Parse("2006-01-02", string(in.OperatingDate))
		want := propFirst(propGuard{in.LoadID == "", ErrInvalidLoadID},
			propGuard{in.Site == "" || in.Cpt == "" || in.ShipMethod == "" || in.Cutoff.IsZero(), ErrRequiredField},
			propGuard{dateErr != nil, ErrInvalidOperatingDate}, propGuard{in.At.IsZero(), ErrNoTimestamp})
		l, evs, err := Plan(in)
		switch {
		case want != nil && (!errors.Is(err, want) || l != nil || evs != nil):
			t.Fatalf("Plan(%+v) = %v, %v, %v; want refusal %v", in, l, evs, err, want)
		case want == nil && (err != nil || len(evs) != 1):
			t.Fatalf("Plan(%+v) = %v, %v; want a planned load", in, evs, err)
		}
	})
}
