package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// ADR 0015: a departure that arrives before the load closes is remembered, and
// the close that follows ship-confirms the load.

// confirmedPayload returns the data of the single ShipmentConfirmed published.
func confirmedPayload(t *testing.T, r *rig) map[string]any {
	t.Helper()
	var out []map[string]any
	for _, m := range r.rec.Messages() {
		if m.Topic != events.TopicEvents || suffix(m.EventType) != "ShipmentConfirmed" {
			continue
		}
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(m.Value, &env); err != nil {
			t.Fatalf("decode ShipmentConfirmed: %v", err)
		}
		out = append(out, env.Data)
	}
	if len(out) != 1 {
		t.Fatalf("ShipmentConfirmed x%d, want 1", len(out))
	}
	return out[0]
}

func latestFact(t *testing.T, r *rig) repository.DepartureFact {
	t.Helper()
	f, ok, err := r.departures.Latest(context.Background(), "SITE-1", "trl-91")
	if err != nil || !ok {
		t.Fatalf("latest departure: ok=%v err=%v", ok, err)
	}
	return f
}

func TestCloseLoadConfirmsFromTheRememberedDeparture(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)

	if out := departed(t, r, "ev-dep-1", "SL-4471"); out != OutcomeApplied {
		t.Fatalf("early departure: out=%v want applied (the flag ran)", out)
	}
	if got := r.published("ShipmentConfirmed"); got != 0 {
		t.Fatalf("ShipmentConfirmed x%d before the close, want 0 (ADR 0002 holds while LOADING)", got)
	}
	if latestFact(t, r).Consumed() {
		t.Fatal("the remembered departure is consumed before any confirm")
	}

	// The close happens later than the departure (the clock moves on).
	r.clock.t = tDepart.Add(20 * time.Minute)
	r.close.Clock = r.clock
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if l.State() != outboundload.StateShipConfirmed {
		t.Fatalf("load=%s want SHIP_CONFIRMED", l.State())
	}
	assertConfirmedFromEarlyDeparture(t, r, loadID)
}

// assertConfirmedFromEarlyDeparture checks what the late close produced: one
// of each event, the early departure's seal and time everywhere, the packages
// SHIPPED and the fact consumed.
func assertConfirmedFromEarlyDeparture(t *testing.T, r *rig, loadID shared.LoadID) {
	t.Helper()
	ctx := context.Background()
	if r.published("LoadClosed") != 1 || r.published("ShipmentConfirmed") != 1 || r.published("BillOfLadingIssued") != 1 {
		t.Fatalf("published LoadClosed=%d ShipmentConfirmed=%d BillOfLadingIssued=%d, want 1 each",
			r.published("LoadClosed"), r.published("ShipmentConfirmed"), r.published("BillOfLadingIssued"))
	}
	data := confirmedPayload(t, r)
	if data["seal_number"] != "SL-4471" || data["departed_at"] != tDepart.Format(time.RFC3339) {
		t.Fatalf("ShipmentConfirmed seal=%v departed_at=%v, want the early departure's SL-4471 at %s",
			data["seal_number"], data["departed_at"], tDepart.Format(time.RFC3339))
	}
	bol, err := r.bols.GetByLoad(ctx, loadID)
	if err != nil || bol.SealNumber() != "SL-4471" || bol.TrailerID() != "trl-91" {
		t.Fatalf("bol=%v err=%v want seal SL-4471 on trl-91", bol, err)
	}
	if p, _ := r.pkgs.Get(ctx, "pkg-1029"); p.State() != shippingpackage.StateShipped {
		t.Fatalf("package=%s want SHIPPED", p.State())
	}
	if !latestFact(t, r).Consumed() {
		t.Fatal("the departure the confirm used must be consumed")
	}
}

func TestEarlyDepartureRedeliveredStillConfirmsOnce(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)

	departed(t, r, "ev-dep-1", "SL-4471")
	if out := departed(t, r, "ev-dep-1", "SL-4471"); out != OutcomeDuplicate {
		t.Fatalf("same id: out=%v want duplicate", out)
	}
	// A distinct id for the same physical departure records nothing new.
	departed(t, r, "ev-dep-1b", "SL-4471")
	if got := len(r.departures.All()); got != 1 {
		t.Fatalf("remembered departures=%d, want 1 (idempotent per trailer and time)", got)
	}
	if _, err := r.close.Handle(ctx, loadID, nil); err != nil {
		t.Fatal(err)
	}
	// And a re-delivery after the confirm is a no-op.
	if out := departed(t, r, "ev-dep-1c", "SL-4471"); out != OutcomeIgnored {
		t.Fatalf("after confirm: out=%v want ignored", out)
	}
	if r.published("ShipmentConfirmed") != 1 || r.published("BillOfLadingIssued") != 1 {
		t.Fatalf("ShipmentConfirmed x%d BillOfLadingIssued x%d, want 1 each",
			r.published("ShipmentConfirmed"), r.published("BillOfLadingIssued"))
	}
}

func TestCloseLoadReopenedAndReclosedConfirmsFromTheDeparture(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)
	// No departure yet: the first close only closes.
	if l, err := r.close.Handle(ctx, loadID, nil); err != nil || l.State() != outboundload.StateClosed {
		t.Fatalf("first close: %v err=%v", l, err)
	}
	if _, err := r.reopen.Handle(ctx, loadID); err != nil {
		t.Fatal(err)
	}
	departed(t, r, "ev-dep-1", "SL-4471")
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil || l.State() != outboundload.StateShipConfirmed {
		t.Fatalf("reclose: state=%v err=%v want SHIP_CONFIRMED", l, err)
	}
	if r.published("ShipmentConfirmed") != 1 || r.published("BillOfLadingIssued") != 1 || r.published("LoadClosed") != 2 {
		t.Fatalf("ShipmentConfirmed=%d BillOfLadingIssued=%d LoadClosed=%d, want 1, 1, 2",
			r.published("ShipmentConfirmed"), r.published("BillOfLadingIssued"), r.published("LoadClosed"))
	}
}

func TestCloseLoadWithSeallessDepartureStaysClosedUntilASealedOne(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)

	departed(t, r, "ev-dep-noseal", "")
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil || l.State() != outboundload.StateClosed {
		t.Fatalf("close: state=%v err=%v want CLOSED", l, err)
	}
	if r.published("ShipmentConfirmed") != 0 {
		t.Fatal("a seal-less departure must never confirm")
	}
	// The sealed departure that follows confirms the CLOSED load as ever.
	r.depart.Clock = clockStub{t: tDepart.Add(time.Minute)}
	out, err := r.depart.Handle(ctx, "ev-dep-sealed", Departure{TrailerID: "trl-91", Site: "SITE-1", SealNumber: "SL-4471", DepartedAt: tDepart.Add(time.Minute)})
	if err != nil || out != OutcomeApplied {
		t.Fatalf("sealed departure: out=%v err=%v", out, err)
	}
	if r.published("ShipmentConfirmed") != 1 {
		t.Fatalf("ShipmentConfirmed x%d, want 1", r.published("ShipmentConfirmed"))
	}
	if f := latestFact(t, r); !f.Consumed() || f.SealNumber != "SL-4471" {
		t.Fatalf("latest fact=%+v want the sealed departure, consumed", f)
	}
}

func TestCloseLoadIgnoresADepartureThatPredatesTheLoad(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)
	// The trailer's previous trip: a sealed, unconsumed departure two days
	// before this load was planned (a reused trailer).
	if err := r.departures.Record(ctx, repository.DepartureFact{
		Site: "SITE-1", TrailerID: "trl-91", SealNumber: "SL-OLD", DepartedAt: tDock.Add(-48 * time.Hour), EventID: "ev-old",
	}); err != nil {
		t.Fatal(err)
	}
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil || l.State() != outboundload.StateClosed {
		t.Fatalf("close: state=%v err=%v want CLOSED", l, err)
	}
	if r.published("ShipmentConfirmed") != 0 || r.published("BillOfLadingIssued") != 0 {
		t.Fatal("a departure older than the load must not confirm it")
	}
}

func TestCloseLoadNeverReusesAConsumedDeparture(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)
	f := repository.DepartureFact{Site: "SITE-1", TrailerID: "trl-91", SealNumber: "SL-1", DepartedAt: tDepart, EventID: "ev-1"}
	if err := r.departures.Record(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := r.departures.MarkConsumed(ctx, f, tDepart); err != nil {
		t.Fatal(err)
	}
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil || l.State() != outboundload.StateClosed {
		t.Fatalf("close: state=%v err=%v want CLOSED", l, err)
	}
}

func TestCloseLoadWithoutAnyDepartureOnlyCloses(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)
	l, err := r.close.Handle(ctx, loadID, nil)
	if err != nil || l.State() != outboundload.StateClosed {
		t.Fatalf("close: state=%v err=%v want CLOSED", l, err)
	}
	if r.published("ShipmentConfirmed") != 0 {
		t.Fatal("nothing departed: nothing to confirm")
	}
}

func TestCloseLoadFailedConfirmRollsTheCloseBack(t *testing.T) {
	ctx := context.Background()
	r := newRigRollingBack(t)
	loadID := loadedLoad(t, r)
	departed(t, r, "ev-dep-1", "SL-4471")
	// Break the carrier copy so the BOL refuses (the confirm's last step,
	// after the load and packages were already written).
	r.close.Confirmer.Copies = memoryAppointmentsEmpty()

	if _, err := r.close.Handle(ctx, loadID, nil); err == nil {
		t.Fatal("want the confirm's refusal to fail the close")
	}
	l, _ := r.loads.Get(ctx, loadID)
	if l.State() != outboundload.StateLoading {
		t.Fatalf("load=%s want LOADING (the close rolled back)", l.State())
	}
	if p, _ := r.pkgs.Get(ctx, "pkg-1029"); p.State() != shippingpackage.StateLoaded {
		t.Fatalf("package=%s want LOADED (rolled back)", p.State())
	}
	if r.published("LoadClosed") != 0 || r.published("ShipmentConfirmed") != 0 {
		t.Fatalf("LoadClosed x%d ShipmentConfirmed x%d, want 0 (outbox rolled back)",
			r.published("LoadClosed"), r.published("ShipmentConfirmed"))
	}
	if _, err := r.bols.GetByLoad(ctx, loadID); err == nil {
		t.Fatal("no bill of lading may survive the rollback")
	}
	if latestFact(t, r).Consumed() {
		t.Fatal("the departure must stay unconsumed")
	}
	// The supervisor closes once the copy is back: the departure confirms.
	r.close.Confirmer.Copies = r.appts
	if l, err := r.close.Handle(ctx, loadID, nil); err != nil || l.State() != outboundload.StateShipConfirmed {
		t.Fatalf("retry close: state=%v err=%v want SHIP_CONFIRMED", l, err)
	}
}

func TestOnDepartureRecordsOnlyWhatConcernsALoad(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)

	// A trailer no load ever had: nothing remembered.
	if out, err := r.depart.Handle(ctx, "ev-x", Departure{TrailerID: "trl-nope", Site: "SITE-1", SealNumber: "SL-9", DepartedAt: tDepart}); err != nil || out != OutcomeIgnored {
		t.Fatalf("unknown trailer: out=%v err=%v", out, err)
	}
	if got := len(r.departures.All()); got != 0 {
		t.Fatalf("remembered=%d, want 0 for an unknown trailer", got)
	}
	// While LOADING: remembered, unconsumed.
	departed(t, r, "ev-dep-1", "SL-4471")
	if f := latestFact(t, r); f.Consumed() || f.SealNumber != "SL-4471" || !f.DepartedAt.Equal(tDepart) || f.EventID != "ev-dep-1" {
		t.Fatalf("fact=%+v", f)
	}
	// Once SHIP_CONFIRMED a later departure is not remembered.
	if _, err := r.close.Handle(ctx, loadID, nil); err != nil {
		t.Fatal(err)
	}
	departed(t, r, "ev-dep-late", "SL-OTHER")
	r.depart.Handle(ctx, "ev-dep-later", Departure{TrailerID: "trl-91", Site: "SITE-1", SealNumber: "SL-OTHER", DepartedAt: tDepart.Add(time.Hour)})
	if got := len(r.departures.All()); got != 1 {
		t.Fatalf("remembered=%d, want 1 (nothing after the confirm)", got)
	}
}

func TestOnDepartureOfAClosedLoadConsumesItsFact(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	loadID := loadedLoad(t, r)
	if _, err := r.close.Handle(ctx, loadID, nil); err != nil {
		t.Fatal(err)
	}
	departed(t, r, "ev-dep-1", "SL-4471")
	if f := latestFact(t, r); !f.Consumed() || f.SealNumber != "SL-4471" {
		t.Fatalf("fact=%+v want consumed", f)
	}
}

// raceLoads simulates a CloseLoad committing between OnDeparture's read of
// the load and its write: after FindLatestByTrailer returns the LOADING
// snapshot, `interleave` runs once (the rival's committed close).
type raceLoads struct {
	ports.LoadRepo
	interleave func()
}

func (r *raceLoads) FindLatestByTrailer(ctx context.Context, site shared.SiteID, trailer shared.TrailerID) (*outboundload.OutboundLoad, error) {
	l, err := r.LoadRepo.FindLatestByTrailer(ctx, site, trailer)
	if r.interleave != nil {
		run := r.interleave
		r.interleave = nil
		run()
	}
	return l, err
}

func TestOnDepartureLosingTheRaceToTheCloseRetriesAndConfirms(t *testing.T) {
	ctx := context.Background()
	r := newRigRollingBack(t)
	loadID := loadedLoad(t, r)

	// The rival close commits (no departure was visible to it) after our
	// departure read the load as LOADING.
	rivalClose := func() {
		l, err := r.loads.Get(ctx, loadID)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.CloseLoad(outboundload.CloseInput{LoadedCount: 1, At: tDepart}); err != nil {
			t.Fatal(err)
		}
		if err := r.loads.Save(ctx, l, l.Version()-1); err != nil {
			t.Fatal(err)
		}
	}
	r.depart.Loads = &raceLoads{LoadRepo: r.loads, interleave: rivalClose}

	_, err := departedErr(r, "ev-dep-1", "SL-4471")
	if !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("err=%v want ErrConcurrentModification (the held row version moved)", err)
	}
	if got := len(r.departures.All()); got != 0 {
		t.Fatalf("remembered=%d, want 0 (the losing transaction rolled back)", got)
	}
	// The in-memory rollback also undid the rival's write (it ran outside any
	// unit of work); in Postgres that commit is durable. Replay it, then the
	// redelivery finds the load CLOSED and confirms.
	rivalClose()
	out, err := departedErr(r, "ev-dep-1", "SL-4471")
	if err != nil || out != OutcomeApplied {
		t.Fatalf("redelivery: out=%v err=%v", out, err)
	}
	if l, _ := r.loads.Get(ctx, loadID); l.State() != outboundload.StateShipConfirmed {
		t.Fatalf("load=%s want SHIP_CONFIRMED", l.State())
	}
	if r.published("ShipmentConfirmed") != 1 || r.published("BillOfLadingIssued") != 1 {
		t.Fatalf("ShipmentConfirmed x%d BillOfLadingIssued x%d, want 1 each",
			r.published("ShipmentConfirmed"), r.published("BillOfLadingIssued"))
	}
}
