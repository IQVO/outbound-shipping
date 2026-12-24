//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

// TestMigration0002DownRestoresTheSchemaOf0001 proves the additive pair:
// up to 0002 adds only trailer_departures, down 1 leaves the exact 0001 schema.
func TestMigration0002DownRestoresTheSchemaOf0001(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m, err := postgres.Migrator(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(1); err != nil {
		t.Fatalf("migrate to 1: %v", err)
	}
	v1 := pgtest.Schema(t, url)
	if err := m.Migrate(2); err != nil {
		t.Fatalf("migrate to 2: %v", err)
	}
	v2 := pgtest.Schema(t, url)
	if v1 == v2 {
		t.Fatal("0002 changed nothing")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0002: %v", err)
	}
	if got := pgtest.Schema(t, url); got != v1 {
		t.Fatalf("down 0002 did not restore the 0001 schema:\n--- want\n%s\n--- got\n%s", v1, got)
	}
}

func TestDeparturesRecordLatestAndConsume(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	d := postgres.NewDepartures(pool)

	if _, ok, err := d.Latest(ctx, "SITE-1", "trl-1"); err != nil || ok {
		t.Fatalf("empty: ok=%v err=%v", ok, err)
	}
	older := repository.DepartureFact{Site: "SITE-1", TrailerID: "trl-1", SealNumber: "SL-1", DepartedAt: itDepart.Add(-time.Hour), EventID: "ev-1"}
	newer := repository.DepartureFact{Site: "SITE-1", TrailerID: "trl-1", SealNumber: "SL-2", DepartedAt: itDepart, EventID: "ev-2"}
	for _, f := range []repository.DepartureFact{newer, older, newer} { // newer twice: idempotent
		if err := d.Record(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if got := pgtest.Count(t, pool, "trailer_departures"); got != 2 {
		t.Fatalf("rows=%d want 2", got)
	}
	got, ok, err := d.Latest(ctx, "SITE-1", "trl-1")
	if err != nil || !ok || got.SealNumber != "SL-2" || !got.DepartedAt.Equal(itDepart) || got.EventID != "ev-2" || got.Consumed() {
		t.Fatalf("latest=%+v ok=%v err=%v", got, ok, err)
	}
	// Another site or trailer is a different fact.
	if _, ok, _ := d.Latest(ctx, "SITE-2", "trl-1"); ok {
		t.Fatal("departures leaked across sites")
	}

	if err := d.MarkConsumed(ctx, got, itDepart.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Consuming again keeps the first stamp; re-recording keeps the consumption.
	if err := d.MarkConsumed(ctx, got, itDepart.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.Record(ctx, newer); err != nil {
		t.Fatal(err)
	}
	got, _, _ = d.Latest(ctx, "SITE-1", "trl-1")
	if !got.Consumed() || !got.ConsumedAt.Equal(itDepart.Add(time.Minute)) {
		t.Fatalf("consumed_at=%v want %v", got.ConsumedAt, itDepart.Add(time.Minute))
	}
}

func TestLoadRepoKeepsTheCreationInstant(t *testing.T) {
	ctx := context.Background()
	w := wired(t)
	w.seedSchedule(ctx, t)
	if _, err := w.expect.Handle(ctx, "it-man-created", usecases.Manifest{
		PackageID: "pkg-created", SiteID: "SITE-1", SourceOrderID: "order-created",
		OrderRef: "order-created-w1", Cutoff: itCutoff, WeightG: 900, ManifestedAt: itDock,
	}); err != nil {
		t.Fatal(err)
	}
	keys, _ := w.loads.OpenLoadKeys(ctx, "SITE-1")
	l, err := w.loads.FindOpenByKey(ctx, keys[0])
	if err != nil {
		t.Fatal(err)
	}
	// The aggregate's planning instant (the real clock the use case ran
	// with), not a database default: it is what the departure guard compares.
	if l.CreatedAt().IsZero() || time.Since(l.CreatedAt()) > time.Minute {
		t.Fatalf("created_at=%v want the planning instant", l.CreatedAt())
	}
}

// TestCloseAfterDepartureRaceConfirmsExactlyOnce is the close-after-departure
// race over real Postgres: a load with every package loaded, and a CloseLoad
// racing the TrailerDeparted of its trailer, many times over. Whatever the
// interleaving, the end state is SHIP_CONFIRMED with exactly one
// ShipmentConfirmed and one BOL carrying the departure's seal; a loser of the
// held row version fails with ErrConcurrentModification and succeeds when
// retried (a Kafka redelivery / the supervisor's second click).
func TestCloseAfterDepartureRaceConfirmsExactlyOnce(t *testing.T) {
	const rounds = 12
	for round := range rounds {
		t.Run(fmt.Sprintf("round-%02d", round), func(t *testing.T) {
			ctx := context.Background()
			w := wired(t)
			loadID := w.loadedLoad(ctx, t)

			// The use cases run on the real clock here, so the load was planned
			// "now": the truck leaves after that (a departure before the
			// load existed would be ignored, ADR 0015).
			dep := usecases.Departure{TrailerID: "trl-path-91", Site: "SITE-1", SealNumber: "SL-RACE", DepartedAt: time.Now().UTC()}
			start := make(chan struct{})
			var wg sync.WaitGroup
			var closeErr, departErr error
			var closeTries, departTries int
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				closeErr = retryOnConflict(&closeTries, func() error {
					_, err := w.close.Handle(ctx, loadID, nil)
					return err
				})
			}()
			go func() {
				defer wg.Done()
				<-start
				departErr = retryOnConflict(&departTries, func() error {
					_, err := w.depart.Handle(ctx, "it-race-dep", dep)
					return err
				})
			}()
			close(start)
			wg.Wait()

			if closeErr != nil || departErr != nil {
				t.Fatalf("close=%v (tries %d) depart=%v (tries %d)", closeErr, closeTries, departErr, departTries)
			}
			l, err := w.loads.Get(ctx, loadID)
			if err != nil || l.State() != "SHIP_CONFIRMED" {
				t.Fatalf("load=%v err=%v want SHIP_CONFIRMED", l, err)
			}
			if got := w.countOutbox(t, fullType("outboundload", "ShipmentConfirmed")); got != 1 {
				t.Fatalf("ShipmentConfirmed x%d, want 1", got)
			}
			if got := w.countOutbox(t, fullType("billoflading", "BillOfLadingIssued")); got != 1 {
				t.Fatalf("BillOfLadingIssued x%d, want 1", got)
			}
			if got := w.countTable(t, "bills_of_lading"); got != 1 {
				t.Fatalf("bills_of_lading=%d want 1", got)
			}
			bol, err := w.bols.GetByLoad(ctx, loadID)
			if err != nil || bol.SealNumber() != "SL-RACE" {
				t.Fatalf("bol=%v err=%v want seal SL-RACE", bol, err)
			}
			if got := w.scanInt(t, `SELECT count(*) FROM trailer_departures WHERE consumed_at IS NOT NULL`); got != 1 {
				t.Fatalf("consumed departures=%d want 1", got)
			}
		})
	}
}

// afterFind runs `then` once, right after FindLatestByTrailer returned: the
// window between OnDeparture's read of the load and its writes.
type afterFind struct {
	ports.LoadRepo
	then func()
}

func (a *afterFind) FindLatestByTrailer(ctx context.Context, site shared.SiteID, trailer shared.TrailerID) (*outboundload.OutboundLoad, error) {
	l, err := a.LoadRepo.FindLatestByTrailer(ctx, site, trailer)
	if a.then != nil {
		run := a.then
		a.then = nil
		run()
	}
	return l, err
}

// TestDepartureHoldsTheLoadRowAgainstAClosePassingBetweenItsReadAndWrite is the
// deterministic form of the race: the departure has read the load LOADING,
// then a close commits (it saw no remembered departure, so it only closes).
// Without the held row version the departure would remember its fact and
// flag a CLOSED-by-then load that nothing ever confirms; with it, the
// departure fails with ErrConcurrentModification, leaves nothing behind, and
// its redelivery finds the load CLOSED and confirms.
func TestDepartureHoldsTheLoadRowAgainstAClosePassingBetweenItsReadAndWrite(t *testing.T) {
	ctx := context.Background()
	w := wired(t)
	loadID := w.loadedLoad(ctx, t)
	dep := usecases.Departure{TrailerID: "trl-path-91", Site: "SITE-1", SealNumber: "SL-HOLD", DepartedAt: time.Now().UTC()}

	w.depart.Loads = &afterFind{LoadRepo: w.loads, then: func() {
		if l, err := w.close.Handle(ctx, loadID, nil); err != nil || l.State() != outboundload.StateClosed {
			t.Errorf("rival close: state=%v err=%v want CLOSED", l, err)
		}
	}}
	if _, err := w.depart.Handle(ctx, "it-hold-dep", dep); !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("departure err=%v want ErrConcurrentModification", err)
	}
	if got := w.countTable(t, "trailer_departures"); got != 0 {
		t.Fatalf("trailer_departures=%d want 0 (the losing transaction rolled back)", got)
	}
	if got := w.countTable(t, "processed_events"); got != w.scanInt(t, `SELECT count(*) FROM processed_events WHERE event_id <> 'it-hold-dep'`) {
		t.Fatal("the departure's inbox claim must roll back with it")
	}

	out, err := w.depart.Handle(ctx, "it-hold-dep", dep)
	if err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("redelivery: out=%v err=%v", out, err)
	}
	l, _ := w.loads.Get(ctx, loadID)
	if l.State() != outboundload.StateShipConfirmed {
		t.Fatalf("load=%s want SHIP_CONFIRMED", l.State())
	}
	if got := w.countOutbox(t, fullType("outboundload", "ShipmentConfirmed")); got != 1 {
		t.Fatalf("ShipmentConfirmed x%d want 1", got)
	}
}

// retryOnConflict runs op, retrying while it loses a version race (the
// redelivery the real callers get), up to a handful of times. A load that
// is already past the step (a close refused because the departure confirmed
// it first cannot happen: the close wins the version or retries) is a failure.
func retryOnConflict(tries *int, op func() error) error {
	var err error
	for range 6 {
		*tries++
		if err = op(); err == nil || !errors.Is(err, repository.ErrConcurrentModification) {
			return err
		}
	}
	return err
}

// loadedLoad runs the path up to a LOADING load with its one package LOADED
// (trailer trl-path-91 docked at D04), returning the load id.
func (w *wiring) loadedLoad(ctx context.Context, t *testing.T) shared.LoadID {
	t.Helper()
	w.seedSchedule(ctx, t)
	if out, err := w.applyLay.HandleZone(ctx, "it-zone-1", usecases.ZoneChange{ZoneID: "zone-1", SiteCode: "SITE-1", ZoneCode: "DOCK-D"}); err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("seed zone: %v %v", out, err)
	}
	if _, err := w.applyLay.HandleLocation(ctx, "it-loc-1", usecases.LocationChange{Code: "STG-D04-A", ZoneID: "zone-1", Role: repository.RoleStaging}); err != nil {
		t.Fatalf("seed location: %v", err)
	}
	appt := usecases.Appointment{
		AppointmentID: "appt-3301", Site: "SITE-1", Direction: "OUTBOUND",
		DoorCode: "D04", CptID: "cpt-1600", Carrier: "STDOUT", CarrierScac: "STDOUT",
		WindowStart: itDock, WindowEnd: itCutoff, Version: 1, BookedAt: itDock,
	}
	if _, err := w.book.Handle(ctx, "it-book-early", appt); err != nil {
		t.Fatal(err)
	}
	if _, err := w.expect.Handle(ctx, "it-man-1", usecases.Manifest{
		PackageID: "pkg-race-1", SiteID: "SITE-1", SourceOrderID: "order-race-1",
		OrderRef: "order-race-1-w1", Cutoff: itCutoff, WeightG: 1200, ManifestedAt: itDock,
	}); err != nil {
		t.Fatal(err)
	}
	keys, err := w.loads.OpenLoadKeys(ctx, "SITE-1")
	if err != nil || len(keys) != 1 {
		t.Fatalf("open load keys: %v %v", keys, err)
	}
	l, err := w.loads.FindOpenByKey(ctx, keys[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.book.Handle(ctx, "it-book-assign", appt); err != nil {
		t.Fatal(err)
	}
	if out, err := w.dock.Handle(ctx, "it-dock-1", usecases.Docking{TrailerID: "trl-path-91", Site: "SITE-1", DoorCode: "D04", DockedAt: itDock}); err != nil || out != usecases.OutcomeApplied {
		t.Fatalf("dock: %v %v", out, err)
	}
	if _, err := w.stage.Handle(ctx, "pkg-race-1", "STG-D04-A"); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, err := w.load.Handle(ctx, "pkg-race-1", l.ID(), "D04"); err != nil {
		t.Fatalf("load: %v", err)
	}
	return l.ID()
}
