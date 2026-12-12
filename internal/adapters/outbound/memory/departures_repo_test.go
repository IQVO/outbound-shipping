package memory

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
)

var tDeparted = time.Date(2026, 11, 6, 16, 1, 30, 0, time.UTC)

func TestDeparturesRecordLatestAndConsume(t *testing.T) {
	ctx := context.Background()
	d := NewDepartures()
	if _, ok, _ := d.Latest(ctx, "SITE-1", "trl-1"); ok {
		t.Fatal("empty copy has no latest")
	}
	older := repository.DepartureFact{Site: "SITE-1", TrailerID: "trl-1", SealNumber: "SL-1", DepartedAt: tDeparted.Add(-time.Hour), EventID: "ev-1"}
	newer := repository.DepartureFact{Site: "SITE-1", TrailerID: "trl-1", SealNumber: "SL-2", DepartedAt: tDeparted, EventID: "ev-2"}
	for _, f := range []repository.DepartureFact{newer, older, newer} {
		if err := d.Record(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(d.All()); got != 2 {
		t.Fatalf("facts=%d want 2 (idempotent per site, trailer, time)", got)
	}
	got, ok, _ := d.Latest(ctx, "SITE-1", "trl-1")
	if !ok || got.SealNumber != "SL-2" || got.Consumed() {
		t.Fatalf("latest=%+v ok=%v want SL-2 unconsumed", got, ok)
	}
	if _, ok, _ := d.Latest(ctx, "SITE-2", "trl-1"); ok {
		t.Fatal("another site has no departure")
	}
	if _, ok, _ := d.Latest(ctx, "SITE-1", "trl-2"); ok {
		t.Fatal("another trailer has no departure")
	}

	stamp := tDeparted.Add(time.Minute)
	_ = d.MarkConsumed(ctx, got, stamp)
	_ = d.MarkConsumed(ctx, got, stamp.Add(time.Hour)) // keeps the first stamp
	_ = d.Record(ctx, newer)                           // keeps the consumption
	got, _, _ = d.Latest(ctx, "SITE-1", "trl-1")
	if !got.Consumed() || !got.ConsumedAt.Equal(stamp) {
		t.Fatalf("consumed_at=%v want %v", got.ConsumedAt, stamp)
	}
}

func TestDeparturesRecordStoresAnUnconsumedFact(t *testing.T) {
	ctx := context.Background()
	d := NewDepartures()
	_ = d.Record(ctx, repository.DepartureFact{Site: "S", TrailerID: "t", DepartedAt: tDeparted, ConsumedAt: tDeparted})
	if f, _, _ := d.Latest(ctx, "S", "t"); f.Consumed() {
		t.Fatal("Record always stores an unconsumed fact")
	}
}

func TestDeparturesRollBackWithTheUnitOfWork(t *testing.T) {
	ctx := context.Background()
	d := NewDepartures()
	uow := NewUnitOfWork(d)
	f := repository.DepartureFact{Site: "S", TrailerID: "t", SealNumber: "SL", DepartedAt: tDeparted}
	_ = d.Record(ctx, f)
	err := uow.Do(ctx, func(ctx context.Context) error {
		_ = d.MarkConsumed(ctx, f, tDeparted)
		_ = d.Record(ctx, repository.DepartureFact{Site: "S", TrailerID: "t2", DepartedAt: tDeparted})
		return context.Canceled
	})
	if err == nil {
		t.Fatal("want the error back")
	}
	if got, _, _ := d.Latest(ctx, "S", "t"); got.Consumed() {
		t.Fatal("the consumption must roll back")
	}
	if len(d.All()) != 1 {
		t.Fatalf("facts=%d want 1 after rollback", len(d.All()))
	}
}

func TestLoadRepoRollsBackAndKeepsCreationInstant(t *testing.T) {
	ctx := context.Background()
	loads := NewLoadRepo()
	created := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	l, _, err := outboundload.Plan(outboundload.PlanInput{
		LoadID: "load-1", Site: "SITE-1", Cpt: "cpt-1", OperatingDate: "2026-11-06",
		ShipMethod: "STDOUT-2DAY", Cutoff: tDeparted, At: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	uow := NewUnitOfWork(loads)
	if err := loads.Save(ctx, l, 0); err != nil {
		t.Fatal(err)
	}
	got, err := loads.Get(ctx, "load-1")
	if err != nil || !got.CreatedAt().Equal(created) {
		t.Fatalf("created=%v err=%v want %v", got.CreatedAt(), err, created)
	}
	_ = uow.Do(ctx, func(ctx context.Context) error {
		if err := got.AssignDoor(outboundload.AssignDoorInput{DoorCode: "D1", AppointmentID: "a", At: created}); err != nil {
			t.Fatal(err)
		}
		if err := loads.Save(ctx, got, got.Version()-1); err != nil {
			t.Fatal(err)
		}
		return context.Canceled
	})
	again, _ := loads.Get(ctx, "load-1")
	if again.Door() != "" || again.Version() != 1 {
		t.Fatalf("door=%q version=%d want the rolled-back load", again.Door(), again.Version())
	}
}
