package usecases

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// An appointment that arrives before its load is remembered in the copy;
// planning the load later assigns that door in the same unit of work, with
// the same LoadDoorAssigned a live assignment raises.
func TestPlanningALoadAssignsTheDoorOfAnEarlierAppointment(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	if out := r.seedAppt(ctx, t, "ev-book-early"); out != OutcomeIgnored {
		t.Fatalf("early appointment: out=%v, want Ignored (no load yet)", out)
	}
	if out := r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421"); out != OutcomeApplied {
		t.Fatalf("manifest: out=%v", out)
	}
	l, err := r.loads.Get(ctx, r.loadID(ctx, t))
	if err != nil {
		t.Fatalf("get load: %v", err)
	}
	if l.Door() != "D04" || l.Appointment() != "appt-2211" {
		t.Fatalf("door=%q appointment=%q, want D04 / appt-2211", l.Door(), l.Appointment())
	}
	if l.Version() != 2 {
		t.Fatalf("version=%d, want 2 (planned, then door assigned)", l.Version())
	}
	if got := r.published("LoadPlanned"); got != 1 {
		t.Fatalf("LoadPlanned published %d times, want 1", got)
	}
	if got := r.published("LoadDoorAssigned"); got != 1 {
		t.Fatalf("LoadDoorAssigned published %d times, want 1", got)
	}
	// A second package of the same cutoff joins the load: no re-assignment.
	r.manifest(ctx, t, "ev-man-2", "pkg-1030", "order-88422")
	if got := r.published("LoadDoorAssigned"); got != 1 {
		t.Fatalf("LoadDoorAssigned after a joining package: %d, want 1", got)
	}
}

// The other order (load first, appointment second) keeps assigning live.
func TestAnAppointmentAfterTheLoadStillAssignsTheDoor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "" || r.published("LoadDoorAssigned") != 0 {
		t.Fatalf("a load planned with no appointment has door %q", l.Door())
	}
	if out := r.seedAppt(ctx, t, "ev-book-1"); out != OutcomeApplied {
		t.Fatalf("appointment after the load: out=%v, want Applied", out)
	}
	l, _ = r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D04" || r.published("LoadDoorAssigned") != 1 {
		t.Fatalf("door=%q assigned=%d, want D04 / 1", l.Door(), r.published("LoadDoorAssigned"))
	}
}

// Of several remembered appointments for the cutoff, the last one booked
// wins (the same rule as a live re-booking). An INBOUND appointment, one
// of another cutoff or site, and one whose window already ended never
// assign.
func TestPlanningTakesTheLatestLiveOutboundAppointmentOfTheCutoff(t *testing.T) {
	ctx := context.Background()
	book := func(r *rig, ev string, a Appointment) {
		t.Helper()
		if _, err := r.book.Handle(ctx, ev, a); err != nil {
			t.Fatalf("book %s: %v", ev, err)
		}
	}
	base := Appointment{
		AppointmentID: "appt-1", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: "D01",
		CptID: "cpt-1600", Carrier: "STDOUT", CarrierScac: "STDOUT",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 1, BookedAt: tDock,
	}
	cases := map[string]struct {
		appts    []Appointment
		wantDoor shared.DoorCode
	}{
		"latest booked wins": {appts: []Appointment{with(base, func(a *Appointment) { a.AppointmentID = "appt-9" }),
			with(base, func(a *Appointment) {
				a.AppointmentID, a.DoorCode, a.BookedAt = "appt-2", "D02", tDock.Add(time.Minute)
			})}, wantDoor: "D02"},
		"re-booking moves the door": {appts: []Appointment{base, with(base, func(a *Appointment) {
			a.AppointmentID, a.DoorCode, a.BookedAt = "appt-2", "D02", tDock.Add(time.Minute)
		}),
			with(base, func(a *Appointment) { a.DoorCode, a.Version, a.BookedAt = "D03", 2, tDock.Add(2*time.Minute) })}, wantDoor: "D03"},
		"inbound never assigns":        {appts: []Appointment{with(base, func(a *Appointment) { a.Direction = "INBOUND" })}},
		"another cutoff never assigns": {appts: []Appointment{with(base, func(a *Appointment) { a.CptID = "cpt-0900" })}},
		"another site never assigns":   {appts: []Appointment{with(base, func(a *Appointment) { a.Site = "SITE-2" })}},
		"no cutoff never assigns":      {appts: []Appointment{with(base, func(a *Appointment) { a.CptID = "" })}},
		"an ended window never assigns": {appts: []Appointment{with(base, func(a *Appointment) {
			a.WindowStart, a.WindowEnd = tDock.Add(-3*time.Hour), tDock.Add(-time.Minute)
		})}},
		"a window ending exactly now assigns": {appts: []Appointment{with(base, func(a *Appointment) {
			a.WindowStart, a.WindowEnd = tDock.Add(-time.Hour), tDock
		})}, wantDoor: "D01"},
		"a window starting after the cutoff never assigns": {appts: []Appointment{with(base, func(a *Appointment) {
			a.WindowStart, a.WindowEnd = tCutoff.Add(time.Minute), tCutoff.Add(2*time.Hour)
		})}},
		"a window starting exactly at the cutoff assigns": {appts: []Appointment{with(base, func(a *Appointment) {
			a.WindowStart, a.WindowEnd = tCutoff, tCutoff.Add(time.Hour)
		})}, wantDoor: "D01"},
		"an open-ended window assigns": {appts: []Appointment{with(base, func(a *Appointment) {
			a.WindowStart, a.WindowEnd = time.Time{}, time.Time{}
		})}, wantDoor: "D01"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.seedCpt(ctx, t)
			r.seedLayout(ctx, t)
			for i, a := range tc.appts {
				book(r, "ev-book-"+string(rune('a'+i)), a)
			}
			r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
			l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
			if l.Door() != tc.wantDoor {
				t.Fatalf("door=%q, want %q", l.Door(), tc.wantDoor)
			}
			want := 0
			if tc.wantDoor != "" {
				want = 1
			}
			if got := r.published("LoadDoorAssigned"); got != want {
				t.Fatalf("LoadDoorAssigned=%d, want %d", got, want)
			}
		})
	}
}

func with(a Appointment, f func(*Appointment)) Appointment {
	f(&a)
	return a
}

// failingFinder fails the remembered-appointment lookup.
type failingFinder struct{ err error }

func (f failingFinder) LatestLiveOutboundForCpt(context.Context, shared.SiteID, shared.CptID, time.Time, time.Time) (repository.Appointment, bool, error) {
	return repository.Appointment{}, false, f.err
}

// A failing lookup fails the whole manifestation: the load is not planned
// and nothing is published, so the redelivery plans it with its door.
func TestAFailingAppointmentLookupRollsThePlanBack(t *testing.T) {
	ctx := context.Background()
	r := newRigRollingBack(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	boom := errors.New("boom")
	r.expect.Appointments = failingFinder{err: boom}
	_, err := r.expect.Handle(ctx, "ev-man-1", Manifest{
		PackageID: "pkg-1029", SiteID: "SITE-1", SourceOrderID: "order-88421",
		OrderRef: "order-88421-w1", Cutoff: tCutoff, WeightG: 1200, ManifestedAt: tDock,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v, want boom", err)
	}
	if keys, _ := r.loads.OpenLoadKeys(ctx, "SITE-1"); len(keys) != 0 {
		t.Fatalf("open loads after a failed plan: %v", keys)
	}
	if got := r.published("LoadPlanned"); got != 0 {
		t.Fatalf("LoadPlanned published %d times after a rollback", got)
	}
}
