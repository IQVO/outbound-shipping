//go:build integration

package main

// The seed of the cmd/a2a integration test. The agent is READ-ONLY (ADR 0013:
// "no write use case and no write seam is wired here at all"; none of its two
// skills writes, ADR 0014 keeps it so), so there is no write skill to drive.
// The state the skills read is written the way production writes it: through
// the SAME use cases cmd/api wires (cmd/api/wire.go), over the real Postgres
// repositories and the real outbox sink (events.NewSink over the OutboxRepo),
// so outbox_events starts NON-ZERO and an unchanged count after the reads
// proves something.

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/system"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

const (
	seedSite    = "SITE-9"
	seedDoor    = "DOOR-7"
	seedTrailer = "TRL-A2A-1"
	seedSeal    = "SEAL-A2A-9"
	seedAppt    = "APPT-A2A-1"
	seedCarrier = "Acme Freight"
	seedScac    = "ACMF"
)

// seeded is what the application layer wrote before the agent read it.
type seeded struct {
	pool *pgxpool.Pool

	// openLoad is PLANNED with one EXPECTED package, cutoff in 90 minutes:
	// inside the default 4 h risk horizon. laterLoad's cutoff is in 6 hours:
	// outside it. shipLoad went the whole way to SHIP_CONFIRMED.
	openLoad, laterLoad, shipLoad string
	openCutoff, laterCutoff       time.Time
	shipCutoff                    time.Time
	bolNumber                     string
	departedAt                    time.Time
}

// seedOverTheApplicationsOwnUseCases migrates the empty database through the
// binary's own buildDeps, then writes: the CPT schedule copy; three manifests
// (ExpectPackage plans each load); for the shipping load the dock appointment
// that names the carrier and door, the trailer docking, the two loading scans,
// the close and the TrailerDeparted with its seal (ADR 0002: ship-confirm
// follows the physical departure, and the bill of lading is issued with it);
// and the board folds of the two open loads the projector would apply.
func seedOverTheApplicationsOwnUseCases(t *testing.T, url string) *seeded {
	t.Helper()
	ctx := context.Background()

	if _, closeAdapters, err := buildDeps(url); err != nil { // the boot migrations
		t.Fatalf("buildDeps (migration): %v", err)
	} else {
		closeAdapters()
	}
	pool := pgtest.Open(t, url)
	loads := postgres.NewLoadRepo(pool)
	pkgs := postgres.NewPackageRepo(pool)
	bols := postgres.NewBolRepo(pool)
	copies := postgres.NewCopies(pool)
	appts := postgres.NewAppointments(pool)
	uow := postgres.NewUnitOfWork(pool)
	sink := events.NewSink(postgres.NewOutboxRepo(pool))
	intake := usecases.Intake{UoW: uow, Processed: postgres.NewProcessedEventRepo(pool)}
	clock, ids := system.Clock{}, system.RandomIDs{}

	now := time.Now().UTC()
	s := &seeded{
		pool:        pool,
		openCutoff:  now.Add(90 * time.Minute).Truncate(time.Minute),
		shipCutoff:  now.Add(150 * time.Minute).Truncate(time.Minute),
		laterCutoff: now.Add(6 * time.Hour).Truncate(time.Minute),
		departedAt:  time.Now().UTC(), // nanosecond tail on purpose: Postgres keeps microseconds
	}
	if err := copies.Save(ctx, repository.CptSchedule{
		SiteID: seedSite, Timezone: "UTC", Version: 1, Changed: now,
		Cutoffs: []repository.CutoffEntry{
			{CptID: "cpt-open", LocalTime: s.openCutoff.Format("15:04"), ShipMethod: "STDOUT-2DAY"},
			{CptID: "cpt-ship", LocalTime: s.shipCutoff.Format("15:04"), ShipMethod: "STDOUT-1DAY"},
			{CptID: "cpt-later", LocalTime: s.laterCutoff.Format("15:04"), ShipMethod: "STDOUT-GND"},
		},
	}); err != nil {
		t.Fatalf("save schedule copy: %v", err)
	}

	expect := &usecases.ExpectPackage{
		Intake: intake, Loads: loads, Packages: pkgs, Copies: copies, Appointments: appts,
		Sink: sink, IDs: ids, Clock: clock,
	}
	for _, m := range []usecases.Manifest{
		{PackageID: "pkg-a2a-open", SiteID: seedSite, SourceOrderID: "ord-a2a-1", OrderRef: "W-7001", Cutoff: s.openCutoff, WeightG: 700, ManifestedAt: now},
		{PackageID: "pkg-a2a-later", SiteID: seedSite, SourceOrderID: "ord-a2a-2", OrderRef: "W-7002", Cutoff: s.laterCutoff, WeightG: 800, ManifestedAt: now},
		{PackageID: "pkg-a2a-ship-1", SiteID: seedSite, SourceOrderID: "ord-a2a-3", OrderRef: "W-7003", Cutoff: s.shipCutoff, WeightG: 1500, ManifestedAt: now},
		{PackageID: "pkg-a2a-ship-2", SiteID: seedSite, SourceOrderID: "ord-a2a-4", OrderRef: "W-7004", Cutoff: s.shipCutoff, WeightG: 900, ManifestedAt: now},
	} {
		must(t, "expect "+string(m.PackageID), outcome(expect.Handle(ctx, "seed-"+string(m.PackageID), m)))
	}
	s.openLoad = loadOfCpt(t, loads, "cpt-open")
	s.laterLoad = loadOfCpt(t, loads, "cpt-later")
	s.shipLoad = loadOfCpt(t, loads, "cpt-ship")

	book := &usecases.BookAppointment{Intake: intake, Loads: loads, Copies: appts, Sink: sink, Clock: clock}
	must(t, "book", outcome(book.Handle(ctx, "seed-appt", usecases.Appointment{
		AppointmentID: seedAppt, Site: seedSite, Direction: "OUTBOUND", DoorCode: seedDoor, CptID: "cpt-ship",
		Carrier: seedCarrier, CarrierScac: seedScac, WindowStart: now, WindowEnd: now.Add(time.Hour), Version: 1, BookedAt: now,
	})))
	dock := &usecases.DockTrailer{Intake: intake, Loads: loads, Sink: sink, Clock: clock}
	must(t, "dock", outcome(dock.Handle(ctx, "seed-dock", usecases.Docking{
		TrailerID: seedTrailer, Site: seedSite, DoorCode: seedDoor, DockedAt: now,
	})))
	load := &usecases.LoadPackage{UoW: uow, Pkgs: pkgs, Loads: loads, Sink: sink, Clock: clock}
	for _, p := range []shared.PackageID{"pkg-a2a-ship-1", "pkg-a2a-ship-2"} {
		if _, err := load.Handle(ctx, p, shared.LoadID(s.shipLoad), seedDoor); err != nil {
			t.Fatalf("load %s: %v", p, err)
		}
	}
	departures := postgres.NewDepartures(pool)
	confirmer := &usecases.ShipConfirmer{Loads: loads, Packages: pkgs, Bols: bols, Copies: appts, Sink: sink, IDs: ids}
	closeLoad := &usecases.CloseLoad{UoW: uow, Loads: loads, Pkgs: pkgs, Departures: departures, Confirmer: confirmer, Sink: sink, Clock: clock}
	if _, err := closeLoad.Handle(ctx, shared.LoadID(s.shipLoad), nil); err != nil {
		t.Fatalf("close load: %v", err)
	}
	depart := &usecases.OnDeparture{Intake: intake, Loads: loads, Packages: pkgs, Departures: departures, Confirmer: confirmer, Sink: sink, Clock: clock}
	must(t, "depart", outcome(depart.Handle(ctx, "seed-depart", usecases.Departure{
		TrailerID: seedTrailer, Site: seedSite, SealNumber: seedSeal, DepartedAt: s.departedAt,
	})))
	bol, err := bols.GetByLoad(ctx, shared.LoadID(s.shipLoad))
	if err != nil {
		t.Fatalf("the departure must have issued a bill of lading: %v", err)
	}
	s.bolNumber = string(bol.BolNumber())

	// The board folds the analytics consumer would apply for the two loads
	// that are still open (the shipped one has left the board).
	project := &usecases.ProjectBoard{Intake: intake, Board: postgres.NewBoardStore(pool)}
	for i, f := range []usecases.BoardFold{
		{Name: "LoadPlanned", Load: shared.LoadID(s.openLoad), Site: seedSite, Cpt: "cpt-open", Date: s.openCutoff.Format("2006-01-02"), Method: "STDOUT-2DAY", Cutoff: s.openCutoff, At: now},
		{Name: "LoadPlanned", Load: shared.LoadID(s.laterLoad), Site: seedSite, Cpt: "cpt-later", Date: s.laterCutoff.Format("2006-01-02"), Method: "STDOUT-GND", Cutoff: s.laterCutoff, At: now},
	} {
		must(t, "fold "+f.Name, outcome(project.Handle(ctx, "seed-fold-"+string(rune('a'+i)), f)))
	}
	return s
}

// outcome folds a use case's (Outcome, error) into the error alone, requiring
// the applied outcome: an ignored seed step would silently seed nothing.
func outcome(o usecases.Outcome, err error) error {
	if err != nil {
		return err
	}
	if o != usecases.OutcomeApplied {
		return errNotApplied(o)
	}
	return nil
}

type errNotApplied usecases.Outcome

func (e errNotApplied) Error() string { return "outcome " + string(e) + ", want applied" }

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// loadOfCpt returns the id of the one load planned for cpt at the seed site.
func loadOfCpt(t *testing.T, loads *postgres.LoadRepo, cpt string) string {
	t.Helper()
	page, err := loads.List(context.Background(), repository.LoadFilter{Site: seedSite}, shared.LoadID(""), 50)
	if err != nil {
		t.Fatalf("list loads: %v", err)
	}
	for _, l := range page {
		if string(l.CptID()) == cpt {
			return string(l.ID())
		}
	}
	t.Fatalf("no load planned for %s", cpt)
	return ""
}

// outboxRows counts the transactional outbox: the read-only proof.
func (s *seeded) outboxRows(t *testing.T) int {
	t.Helper()
	return pgtest.Count(t, s.pool, "outbox_events")
}
