package usecases

import (
	"context"
	"testing"
	"time"
)

// The reschedule window bounds are inclusive and agree with the planning
// lookup: the clock is tDock (14:00), the load's cutoff 16:00.
func TestARescheduleWindowBoundIsInclusiveAndAgreesWithTheLookup(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		start, end time.Time
		wantDoor   string
	}{
		{"window ending now moves the load", tDock.Add(-time.Hour), tDock, "D09"},
		{"window ending just before now unassigns", tDock.Add(-time.Hour), tDock.Add(-time.Nanosecond), ""},
		{"window starting at the cutoff moves the load", tCutoff, tCutoff.Add(time.Hour), "D09"},
		{"window starting just after the cutoff unassigns", tCutoff.Add(time.Nanosecond), tCutoff.Add(time.Hour), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := bookedLoad(ctx, t)
			if _, err := r.reschedule.Handle(ctx, "ev-r", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
				DoorCode: "D09", WindowStart: c.start, WindowEnd: c.end, Version: 2}); err != nil {
				t.Fatal(err)
			}
			l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
			if string(l.Door()) != c.wantDoor {
				t.Fatalf("door=%q, want %q", l.Door(), c.wantDoor)
			}
			_, live, _ := r.appts.LatestLiveOutboundForCpt(ctx, "SITE-1", "cpt-1600", tDock, tCutoff)
			if live != (c.wantDoor != "") {
				t.Fatalf("lookup live=%v disagrees with the load's door %q", live, c.wantDoor)
			}
		})
	}
}

// A cancel unassigns; a trailer at the old door attaches nothing; a later
// booking for the same cpt binds the load again, and a newer cancel of the
// OLD appointment never touches the re-bound load.
func TestAnOldAppointmentsCancelLeavesTheReboundLoadAlone(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	if _, err := r.cancelAppt.Handle(ctx, "ev-c", AppointmentCancellation{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D04", Reason: "CARRIER_REQUEST", Version: 2}); err != nil {
		t.Fatal(err)
	}
	out, err := r.dock.Handle(ctx, "ev-dock-old", Docking{TrailerID: "trl-91", Site: "SITE-1", DoorCode: "D04", DockedAt: tDock})
	if err != nil || out != OutcomeIgnored {
		t.Fatalf("dock at the old door after the unassign: %v %v, want ignored", out, err)
	}
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.State() != "PLANNED" || l.Door() != "" {
		t.Fatalf("state=%s door=%q", l.State(), l.Door())
	}
	if out, err := r.book.Handle(ctx, "ev-b3", Appointment{AppointmentID: "appt-3", Site: "SITE-1", Direction: "OUTBOUND",
		DoorCode: "D05", CptID: "cpt-1600", WindowStart: tDock, WindowEnd: tCutoff, Version: 1, BookedAt: tDock.Add(time.Minute)}); err != nil || out != OutcomeApplied {
		t.Fatalf("re-booking: %v %v", out, err)
	}
	l, _ = r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D05" || l.Appointment() != "appt-3" {
		t.Fatalf("after the re-booking door=%q appointment=%q", l.Door(), l.Appointment())
	}
	if _, err := r.cancelAppt.Handle(ctx, "ev-c2", AppointmentCancellation{AppointmentID: "appt-2211", Site: "SITE-1",
		Reason: "CARRIER_REQUEST", Version: 3}); err != nil {
		t.Fatal(err)
	}
	if l, _ = r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "D05" {
		t.Fatalf("the old appointment's cancel touched the re-bound load: door=%q", l.Door())
	}
}

// A doorless PLANNED load that exists before a reschedule-first,
// booking-late pair takes the STORED (rescheduled) door when the late
// booking completes the copy.
func TestALateBookingBehindItsRescheduleGivesTheExistingLoadTheStoredDoor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421") // doorless load
	if _, err := r.reschedule.Handle(ctx, "ev-r", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D09", WindowStart: tDock, WindowEnd: tCutoff, Version: 2}); err != nil {
		t.Fatal(err)
	}
	r.seedAppt(ctx, t, "ev-book-1") // v1 (door D04), late
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D09" || l.Appointment() != "appt-2211" {
		t.Fatalf("existing PLANNED load door=%q appointment=%q, want the stored D09", l.Door(), l.Appointment())
	}
	if got := r.published("LoadDoorAssigned"); got != 1 {
		t.Fatalf("LoadDoorAssigned=%d, want 1", got)
	}
}

// A late booking behind a CANCEL tombstone never gives a door, at booking or
// on the next package; the tombstone's fields survive.
func TestALateBookingBehindItsCancelGivesNoDoor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	if _, err := r.cancelAppt.Handle(ctx, "ev-c", AppointmentCancellation{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D07", Reason: "CARRIER_REQUEST", Version: 2}); err != nil {
		t.Fatal(err)
	}
	if out := r.seedAppt(ctx, t, "ev-book-1"); out != OutcomeIgnored {
		t.Fatalf("late booking: %v, want ignored", out)
	}
	got, _, _ := r.appts.Get(ctx, "appt-2211")
	if got.DoorCode != "D07" || got.Version != 2 || !got.WindowStart.IsZero() || got.CptID != "cpt-1600" {
		t.Fatalf("tombstone after the late booking = %+v", got)
	}
	r.manifest(ctx, t, "ev-man-2", "pkg-1030", "order-88422")
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "" || r.published("LoadDoorAssigned") != 0 {
		t.Fatalf("door %q from a CANCELLED tombstone", l.Door())
	}
}

// A late booking behind a reschedule whose window is no longer live gives
// the existing load no door.
func TestALateBookingBehindARescheduleOutOfTheRunGivesNoDoor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	if _, err := r.reschedule.Handle(ctx, "ev-r", AppointmentReschedule{AppointmentID: "appt-2211", Site: "SITE-1",
		DoorCode: "D09", WindowStart: tDock.Add(24 * time.Hour), WindowEnd: tCutoff.Add(24 * time.Hour), Version: 2}); err != nil {
		t.Fatal(err)
	}
	r.seedAppt(ctx, t, "ev-book-1")
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "" {
		t.Fatalf("door=%q from an appointment rescheduled to tomorrow", l.Door())
	}
}

// A booking at the same version as a cancel already applied never revives
// the appointment.
func TestAnEqualVersionBookingNeverRevivesACancel(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedAppt(ctx, t, "ev-book-1") // v1
	if _, err := r.cancelAppt.Handle(ctx, "ev-c", AppointmentCancellation{AppointmentID: "appt-2211", Site: "SITE-1",
		Reason: "CARRIER_REQUEST", Version: 2}); err != nil {
		t.Fatal(err)
	}
	if out, err := r.book.Handle(ctx, "ev-book-v2", Appointment{AppointmentID: "appt-2211", Site: "SITE-1", Direction: "OUTBOUND",
		DoorCode: "D04", CptID: "cpt-1600", WindowStart: tDock, WindowEnd: tCutoff, Version: 2, BookedAt: tDock}); err != nil || out != OutcomeIgnored {
		t.Fatalf("equal-version booking after the cancel: %v %v, want ignored", out, err)
	}
	if _, live, _ := r.appts.LatestLiveOutboundForCpt(ctx, "SITE-1", "cpt-1600", tDock, tCutoff); live {
		t.Fatal("an equal-version booking revived a cancelled appointment")
	}
}
