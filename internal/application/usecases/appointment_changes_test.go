package usecases

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Cutoff ids recur daily and dock-scheduling books days ahead: tomorrow's
// appointment for the same cpt, booked after today's, must not hide
// today's from the load planned today.
func TestALaterBookingOutsideTheWindowDoesNotHideTodaysAppointment(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	today := Appointment{AppointmentID: "appt-today", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: "D04",
		CptID: "cpt-1600", Carrier: "STDOUT", CarrierScac: "STDOUT",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 1, BookedAt: tDock.Add(-6 * time.Hour)}
	tomorrow := with(today, func(a *Appointment) {
		a.AppointmentID, a.DoorCode = "appt-tomorrow", "D07"
		a.WindowStart, a.WindowEnd = tDock.Add(24*time.Hour), tCutoff.Add(24*time.Hour)
		a.BookedAt = tDock.Add(-5 * time.Hour)
	})
	for i, a := range []Appointment{today, tomorrow} {
		if _, err := r.book.Handle(ctx, "ev-b-"+string(rune('a'+i)), a); err != nil {
			t.Fatal(err)
		}
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D04" {
		t.Fatalf("door=%q, want D04 (today's appointment); the later out-of-window booking hid it", l.Door())
	}
}

// A cancelled appointment's copy never gives a door to a load planned
// after the cancel; the copy is kept (the carrier stays readable).
func TestALoadPlannedAfterACancelGetsNoDoorFromIt(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.seedAppt(ctx, t, "ev-book-1")
	out, err := r.cancelAppt.Handle(ctx, "ev-cancel-1", AppointmentCancellation{
		AppointmentID: "appt-2211", Site: "SITE-1", Reason: "DOOR_RETIRED", Version: 2})
	if err != nil || out != OutcomeApplied {
		t.Fatalf("cancel: out=%v err=%v", out, err)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "" || r.published("LoadDoorAssigned") != 0 {
		t.Fatalf("door=%q from a cancelled appointment", l.Door())
	}
	if _, ok, _ := r.appts.Get(ctx, "appt-2211"); !ok {
		t.Fatal("the cancelled copy was deleted")
	}
}

// A load planned after a reschedule takes the new door, judged on the new
// window.
func TestALoadPlannedAfterARescheduleGetsTheNewDoorAndWindow(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.seedAppt(ctx, t, "ev-book-1")
	out, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock.Add(30 * time.Minute), WindowEnd: tCutoff.Add(30 * time.Minute), Version: 2})
	if err != nil || out != OutcomeApplied {
		t.Fatalf("reschedule: out=%v err=%v", out, err)
	}
	got, _, _ := r.appts.Get(ctx, "appt-2211")
	if got.DoorCode != "D09" || !got.WindowEnd.Equal(tCutoff.Add(30*time.Minute)) || got.Version != 2 || got.Carrier != "STDOUT" {
		t.Fatalf("copy after the reschedule = %+v", got)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D09" || l.Appointment() != "appt-2211" {
		t.Fatalf("door=%q appointment=%q, want D09 / appt-2211", l.Door(), l.Appointment())
	}
}

// A reschedule whose window moved past the cutoff takes the copy out of
// this run: the load gets no door from it.
func TestARescheduleIntoAnotherRunGivesNoDoor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.seedAppt(ctx, t, "ev-book-1")
	if _, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock.Add(24 * time.Hour), WindowEnd: tCutoff.Add(24 * time.Hour), Version: 2}); err != nil {
		t.Fatal(err)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "" {
		t.Fatalf("door=%q from an appointment moved to tomorrow", l.Door())
	}
}

// Version guards: a stale reschedule or cancel changes nothing (Ignored); a
// cancel of an appointment the copy never saw leaves a tombstone (Applied);
// a re-delivery is a Duplicate.
func TestStaleOrUnknownAppointmentChangesAreIgnored(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedAppt(ctx, t, "ev-book-1") // version 1
	if out, err := r.reschedule.Handle(ctx, "ev-r-2", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D05", WindowStart: tDock, WindowEnd: tCutoff, Version: 3}); err != nil || out != OutcomeApplied {
		t.Fatalf("reschedule v3: %v %v", out, err)
	}
	if out, err := r.reschedule.Handle(ctx, "ev-r-1", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D06", WindowStart: tDock, WindowEnd: tCutoff, Version: 2}); err != nil || out != OutcomeIgnored {
		t.Fatalf("stale reschedule v2: %v %v, want ignored", out, err)
	}
	if out, err := r.cancelAppt.Handle(ctx, "ev-c-1", AppointmentCancellation{AppointmentID: "appt-2211", Site: "SITE-1",
		Reason: "CARRIER_REQUEST", Version: 3}); err != nil || out != OutcomeIgnored {
		t.Fatalf("stale cancel v3: %v %v, want ignored", out, err)
	}
	if got, _, _ := r.appts.Get(ctx, "appt-2211"); got.DoorCode != "D05" || got.Version != 3 {
		t.Fatalf("copy = %+v, want D05 v3", got)
	}
	if out, err := r.cancelAppt.Handle(ctx, "ev-c-x", AppointmentCancellation{AppointmentID: "appt-none", Site: "SITE-1",
		Reason: "ANY TEXT", Version: 2}); err != nil || out != OutcomeApplied {
		t.Fatalf("cancel of an unknown appointment: %v %v, want applied (a tombstone)", out, err)
	}
	if out, err := r.reschedule.Handle(ctx, "ev-r-2", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D05", WindowStart: tDock, WindowEnd: tCutoff, Version: 3}); err != nil || out != OutcomeDuplicate {
		t.Fatalf("re-delivered reschedule: %v %v", out, err)
	}
	if _, err := r.reschedule.Handle(ctx, "ev-r-bad", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		Version: 4}); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("reschedule without a door: %v, want ErrInvalidEvent", err)
	}
	if _, err := r.cancelAppt.Handle(ctx, "ev-c-bad", AppointmentCancellation{AppointmentID: "appt-2211"}); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("cancel without a version: %v, want ErrInvalidEvent", err)
	}
}

// The latest booking is the producer's booking instant, not the order this
// service consumed them in, and an older-version replay of a booking never
// overwrites the copy nor becomes the latest.
func TestTheLatestBookingIsTheProducersAndAnOlderReplayNeverWins(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	base := Appointment{AppointmentID: "appt-1", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: "D01",
		CptID: "cpt-1600", Carrier: "STDOUT", CarrierScac: "STDOUT",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 2, BookedAt: tDock.Add(-2 * time.Hour)}
	earlier := with(base, func(a *Appointment) {
		a.AppointmentID, a.DoorCode, a.Version, a.BookedAt = "appt-2", "D02", 1, tDock.Add(-3*time.Hour)
	})
	replay := with(base, func(a *Appointment) { a.DoorCode, a.Version, a.BookedAt = "D08", 1, tDock.Add(-time.Hour) })
	for i, a := range []Appointment{base, earlier, replay} { // consumed: appt-1 v2, then appt-2 (booked earlier), then an appt-1 v1 replay
		if _, err := r.book.Handle(ctx, "ev-o-"+string(rune('a'+i)), a); err != nil {
			t.Fatal(err)
		}
	}
	if got, _, _ := r.appts.Get(ctx, "appt-1"); got.DoorCode != "D01" || got.Version != 2 {
		t.Fatalf("an older replay overwrote the copy: %+v", got)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "D01" {
		t.Fatalf("door=%q, want D01 (appt-1 is the producer's latest booking)", l.Door())
	}
}
