package outboundload

import (
	"errors"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

var propT0 = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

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

// loadModel is the oracle for an OutboundLoad: the state machine PLANNED -> LOADING -> CLOSED ->
// SHIP_CONFIRMED (+ reopen, + cancel from PLANNED) written from the documented transition table
// (model.yaml, load.go), with the door, trailer, appointment, short-ships and version the
// documented rules lead to.
type loadModel struct {
	l       *OutboundLoad
	state   State
	door    shared.DoorCode
	appt    shared.AppointmentID
	trailer shared.TrailerID
	shorts  []shared.ShortShip
	count   int
	version int64
	events  int // events the model expects to have been raised in total
	pulled  int // events actually pulled so far
	lastVer int64
}

func (m *loadModel) open() bool { return m.state == StatePlanned || m.state == StateLoading }

// confirmed is the guard every mutating command starts with: a SHIP_CONFIRMED load never changes.
func (m *loadModel) confirmed() propGuard {
	return propGuard{m.state == StateShipConfirmed, ErrLoadConfirmed}
}

// The generators lean towards valid input (a zero instant, an empty id or reason is the minority
// draw) so a run can walk the whole PLANNED -> LOADING -> CLOSED -> SHIP_CONFIRMED path and not
// only refusals.
func propAt(t *rapid.T) time.Time {
	h, h2 := propT0.Add(time.Hour), propT0.Add(2*time.Hour)
	return rapid.SampledFrom([]time.Time{{}, h, h, h, h2, h2}).Draw(t, "at")
}

func propDoor(t *rapid.T) shared.DoorCode {
	return rapid.SampledFrom([]shared.DoorCode{"", "D1", "D1", "D1", "D2"}).Draw(t, "door")
}

func propReason(t *rapid.T) string {
	return rapid.SampledFrom([]string{"", "APPOINTMENT_CANCELLED", "damaged", "damaged"}).Draw(t, "reason")
}

// outcome checks a command against its predicted error: success iff want is nil, the refusal is
// exactly want, a refusal changes nothing and raises nothing, and a success raises wantEvents
// events whose version is the model's new version.
func (m *loadModel) outcome(t *rapid.T, name string, err, want error, wantEvents int) bool {
	t.Helper()
	if !errors.Is(err, want) || (err == nil) != (want == nil) {
		t.Fatalf("%s on a %s load: err = %v, want %v", name, m.state, err, want)
	}
	if err != nil {
		if evs := m.l.PullEvents(); len(evs) != 0 {
			t.Fatalf("refused %s raised %d events", name, len(evs))
		}
		return false
	}
	m.events += wantEvents
	return true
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
	if m.outcome(t, "AssignDoor", m.l.AssignDoor(in), want, 1) {
		m.door, m.appt = in.DoorCode, in.AppointmentID
		m.version++
	}
}

func (m *loadModel) unassignDoor(t *rapid.T) {
	reason, at := propReason(t), propAt(t)
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{m.door == "" || reason == "", ErrRequiredField}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "UnassignDoor", m.l.UnassignDoor(reason, at), want, 1) {
		m.door, m.appt = "", ""
		m.version++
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
	if m.outcome(t, "AttachTrailer", m.l.AttachTrailer(d), want, 0) {
		m.trailer = d.TrailerID // the model publishes no attach event and the version does not move
	}
}

func (m *loadModel) startLoading(t *rapid.T) { m.applyStartLoading(t, propAt(t)) }

func (m *loadModel) applyStartLoading(t *rapid.T, at time.Time) {
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{m.door == "" || m.trailer == "", ErrTrailerNotDocked}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "StartLoading", m.l.StartLoading(at), want, 1) {
		m.state = StateLoading
		m.version++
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

func (m *loadModel) applyCloseLoad(t *rapid.T, in CloseInput) {
	badShort := slices.ContainsFunc(in.ShortShips, func(s shared.ShortShip) bool { return s.Valid() != nil })
	want := propFirst(m.confirmed(), propGuard{m.state != StateLoading, ErrInvalidTransition},
		propGuard{len(in.OutstandingPackages) > 0, ErrPackagesOutstanding}, propGuard{in.At.IsZero(), ErrNoTimestamp},
		propGuard{in.LoadedCount < 0 || badShort, ErrInvalidShortShip})
	if m.outcome(t, "CloseLoad", m.l.CloseLoad(in), want, 1) {
		m.state, m.shorts, m.count = StateClosed, slices.Clone(in.ShortShips), in.LoadedCount
		m.version++
	}
}

func (m *loadModel) reopenLoad(t *rapid.T) {
	at := propAt(t)
	want := propFirst(m.confirmed(), propGuard{m.state != StateClosed, ErrInvalidTransition}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "ReopenLoad", m.l.ReopenLoad(at), want, 1) {
		m.state = StateLoading
		m.version++
	}
}

func (m *loadModel) confirmShipment(t *rapid.T) {
	m.applyConfirmShipment(t, ConfirmInput{
		Departure: Departure{
			TrailerID:  rapid.SampledFrom([]shared.TrailerID{"", "T1", "T1", "T1"}).Draw(t, "departedTrailer"),
			SealNumber: rapid.SampledFrom([]string{"", "SEAL-1"}).Draw(t, "seal"),
			DepartedAt: propAt(t),
		},
		Carrier: "ACME",
		Orders:  rapid.SliceOfN(rapid.SampledFrom([]string{"o3", "o1", "o2"}), 0, 5).Draw(t, "orders"),
		At:      propAt(t),
	})
}

func (m *loadModel) applyConfirmShipment(t *rapid.T, in ConfirmInput) {
	want := propFirst(m.confirmed(), propGuard{m.state != StateClosed, ErrLoadNotClosed},
		propGuard{in.Departure.TrailerID == "" || in.Departure.DepartedAt.IsZero(), ErrRequiredField}, propGuard{in.At.IsZero(), ErrNoTimestamp})
	err := m.l.ConfirmShipment(in)
	if !m.outcome(t, "ConfirmShipment", err, want, 1) {
		return
	}
	m.state = StateShipConfirmed
	m.version++
	m.checkConfirmedOrders(t, in.Orders)
}

// checkConfirmedOrders pins the one payload rule of ship-confirm: the orders are the distinct
// order ids, sorted, whatever the caller sent (peeks at the pending event without consuming it).
func (m *loadModel) checkConfirmedOrders(t *rapid.T, sent []string) {
	evs := m.l.events
	ev, ok := evs[len(evs)-1].(ShipmentConfirmed)
	if !ok {
		t.Fatalf("ConfirmShipment raised %T, want ShipmentConfirmed", evs[len(evs)-1])
	}
	want := slices.Clone(sent)
	slices.Sort(want)
	want = slices.Compact(want)
	if !slices.Equal(ev.Orders, want) && (len(ev.Orders) != 0 || len(want) != 0) {
		t.Fatalf("ShipmentConfirmed.Orders = %v for %v, want %v", ev.Orders, sent, want)
	}
}

func (m *loadModel) cancelLoad(t *rapid.T) {
	reason, at := propReason(t), propAt(t)
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition},
		propGuard{reason == "", ErrCancelReasonRequired}, propGuard{at.IsZero(), ErrNoTimestamp})
	if m.outcome(t, "CancelLoad", m.l.CancelLoad(reason, at), want, 1) {
		m.state = StateCancelled
		m.version++
	}
}

// advance performs the next step of the happy path from the current state with valid input (or
// nothing once the load is terminal): without it the uniform choice among nine commands would
// rarely walk the five-step road to SHIP_CONFIRMED, and the guards behind it would go unexercised.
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
		m.applyCloseLoad(t, CloseInput{LoadedCount: rapid.IntRange(0, 6).Draw(t, "loaded"), At: at})
	case m.state == StateClosed:
		m.applyConfirmShipment(t, ConfirmInput{
			Departure: Departure{TrailerID: m.trailer, SealNumber: "SEAL-1", DepartedAt: at}, Carrier: "ACME",
			Orders: rapid.SliceOfN(rapid.SampledFrom([]string{"o3", "o1", "o2"}), 0, 5).Draw(t, "orders"), At: at,
		})
	}
}

// checkCancellable is a pure state question: it never mutates and never raises.
func (m *loadModel) checkCancellable(t *rapid.T) {
	want := propFirst(m.confirmed(), propGuard{m.state != StatePlanned, ErrInvalidTransition})
	if err := m.l.CheckCancellable(); !errors.Is(err, want) || (err == nil) != (want == nil) {
		t.Fatalf("CheckCancellable on a %s load = %v, want %v", m.state, err, want)
	}
}

// check holds after every step: the aggregate equals the model, every raised event carries the
// version after its change (strictly rising by one), a rehydrated copy equals the original, a
// SHIP_CONFIRMED or CANCELLED load never leaves its state.
func (m *loadModel) check(t *rapid.T) {
	l := m.l
	if l.State() != m.state || l.Version() != m.version || l.Door() != m.door || l.Appointment() != m.appt ||
		l.Trailer() != m.trailer || l.PackageCount() != m.count || !slices.Equal(l.ShortShips(), m.shorts) {
		t.Fatalf("load = %s v%d door=%q appt=%q trailer=%q count=%d shorts=%v; model %s v%d door=%q appt=%q trailer=%q count=%d shorts=%v",
			l.State(), l.Version(), l.Door(), l.Appointment(), l.Trailer(), l.PackageCount(), l.ShortShips(),
			m.state, m.version, m.door, m.appt, m.trailer, m.count, m.shorts)
	}
	m.checkEvents(t)
	m.checkRehydrate(t)
}

func (m *loadModel) checkEvents(t *rapid.T) {
	evs := m.l.PullEvents()
	m.pulled += len(evs)
	if m.pulled != m.events {
		t.Fatalf("%d events raised in total, model expects %d", m.pulled, m.events)
	}
	for _, ev := range evs {
		if ev.LoadVersion() != m.lastVer+1 {
			t.Fatalf("%s carries version %d after version %d", ev.EventName(), ev.LoadVersion(), m.lastVer)
		}
		m.lastVer = ev.LoadVersion()
	}
	if len(evs) > 0 && m.lastVer != m.version {
		t.Fatalf("last event version %d, aggregate version %d", m.lastVer, m.version)
	}
}

func (m *loadModel) checkRehydrate(t *rapid.T) {
	l := m.l
	back, err := Rehydrate(RehydrateParams{
		ID: l.ID(), Site: l.SiteID(), Cpt: l.CptID(), OperatingDate: l.OperatingDate(), ShipMethod: l.ShipMethod(),
		Cutoff: l.Cutoff(), State: l.State(), Door: l.Door(), Trailer: l.Trailer(), Appointment: l.Appointment(),
		ShortShips: l.ShortShips(), PackageCount: l.PackageCount(), Version: l.Version(), CreatedAt: l.CreatedAt(),
	})
	if err != nil {
		t.Fatalf("a live load does not rehydrate: %v", err)
	}
	if back.State() != l.State() || back.Version() != l.Version() || back.Key() != l.Key() || back.Door() != l.Door() ||
		back.Trailer() != l.Trailer() || back.PackageCount() != l.PackageCount() || !slices.Equal(back.ShortShips(), l.ShortShips()) {
		t.Fatalf("rehydrate(load) differs from the load")
	}
}

// TestOutboundLoadLifecycleProp: random command sequences over a freshly planned load keep the
// aggregate equal to the documented state machine: a command succeeds exactly when its guards
// hold and otherwise refuses with the documented error leaving state, version and events
// untouched; the version rises by one per event-raising change and each event carries it; a
// SHIP_CONFIRMED load never changes; ship-confirm lists the distinct orders sorted; a live load
// always rehydrates to an equal load.
func TestOutboundLoadLifecycleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l, evs, err := Plan(PlanInput{
			LoadID: "load-1", Site: "SITE-1", Cpt: "CPT-1", OperatingDate: "2026-12-02", ShipMethod: "GROUND",
			Cutoff: propT0.Add(10 * time.Hour), At: propT0,
		})
		if err != nil || len(evs) != 1 {
			t.Fatalf("Plan: events=%v err=%v", evs, err)
		}
		m := &loadModel{l: l, state: StatePlanned, version: 1, events: 1, pulled: 1, lastVer: 1}
		t.Repeat(map[string]func(*rapid.T){
			"assignDoor": m.assignDoor, "unassignDoor": m.unassignDoor, "attachTrailer": m.attachTrailer,
			"startLoading": m.startLoading, "closeLoad": m.closeLoad, "reopenLoad": m.reopenLoad,
			"confirmShipment": m.confirmShipment, "advance": m.advance, "cancelLoad": m.cancelLoad, "checkCancellable": m.checkCancellable,
			"": m.check,
		})
	})
}

// TestPlanRefusesDuplicateOpenKey: Plan refuses exactly when the cutoff key is among the open
// keys (ErrDuplicateOpenLoad) and otherwise the load starts PLANNED at version 1 with the key it
// was planned for.
func TestPlanRefusesDuplicateOpenKey(t *testing.T) {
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
