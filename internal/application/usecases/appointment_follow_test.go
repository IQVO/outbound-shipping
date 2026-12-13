package usecases

import (
	"context"
	"testing"
	"time"
)

// bookedLoad plans the 16:00 load after appointment appt-2211 (door D04)
// was booked, so the PLANNED load is bound to it.
func bookedLoad(ctx context.Context, t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.seedAppt(ctx, t, "ev-book-1")
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	return r
}

// A reschedule follows the PLANNED load bound to that appointment: it moves
// to the new door with a second LoadDoorAssigned.
func TestARescheduleMovesTheBoundPlannedLoadToTheNewDoor(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	out, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 2})
	if err != nil || out != OutcomeApplied {
		t.Fatalf("reschedule: %v %v", out, err)
	}
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D09" || l.Appointment() != "appt-2211" {
		t.Fatalf("door=%q appointment=%q after the appointment moved to D09", l.Door(), l.Appointment())
	}
	if got := r.published("LoadDoorAssigned"); got != 2 {
		t.Fatalf("LoadDoorAssigned=%d, want 2", got)
	}
	// The same door again (a reschedule of the window only) re-assigns nothing.
	if _, err := r.reschedule.Handle(ctx, "ev-resched-2", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock, WindowEnd: tCutoff.Add(time.Minute), Version: 3}); err != nil {
		t.Fatal(err)
	}
	if got := r.published("LoadDoorAssigned"); got != 2 {
		t.Fatalf("LoadDoorAssigned after a window-only reschedule=%d, want 2", got)
	}
}

// A reschedule whose new window no longer overlaps [now, cutoff] takes the
// door away from the bound PLANNED load (LoadDoorUnassigned).
func TestARescheduleOutOfTheRunUnassignsTheBoundPlannedLoad(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	if _, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock.Add(24 * time.Hour), WindowEnd: tCutoff.Add(24 * time.Hour), Version: 2}); err != nil {
		t.Fatal(err)
	}
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "" || l.Appointment() != "" {
		t.Fatalf("door=%q appointment=%q after the appointment moved to tomorrow", l.Door(), l.Appointment())
	}
	if r.published("LoadDoorUnassigned") != 1 || r.published("LoadDoorAssigned") != 1 {
		t.Fatalf("unassigned=%d assigned=%d, want 1 / 1", r.published("LoadDoorUnassigned"), r.published("LoadDoorAssigned"))
	}
}

// A cancel takes the door away from the PLANNED load bound to it.
func TestACancelUnassignsTheBoundPlannedLoad(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	out, err := r.cancelAppt.Handle(ctx, "ev-cancel-1", AppointmentCancellation{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D04", Reason: "DOOR_RETIRED", Version: 2})
	if err != nil || out != OutcomeApplied {
		t.Fatalf("cancel: %v %v", out, err)
	}
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "" || l.Appointment() != "" {
		t.Fatalf("door=%q appointment=%q after that appointment was cancelled", l.Door(), l.Appointment())
	}
	if got := r.published("LoadDoorUnassigned"); got != 1 {
		t.Fatalf("LoadDoorUnassigned=%d, want 1", got)
	}
}

// A load past PLANNED keeps its door on a cancel or reschedule: its trailer
// may already be at that door.
func TestALoadingLoadKeepsItsDoorOnCancelAndReschedule(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	if out, err := r.dock.Handle(ctx, "ev-dock-1", Docking{TrailerID: "trl-91", Site: "SITE-1", DoorCode: "D04", DockedAt: tDock}); err != nil || out != OutcomeApplied {
		t.Fatalf("dock: %v %v", out, err)
	}
	if _, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cancelAppt.Handle(ctx, "ev-cancel-1", AppointmentCancellation{
		AppointmentID: "appt-2211", Site: "SITE-1", Reason: "CARRIER_REQUEST", Version: 3}); err != nil {
		t.Fatal(err)
	}
	l, _ := r.loads.Get(ctx, r.loadID(ctx, t))
	if l.Door() != "D04" || r.published("LoadDoorUnassigned") != 0 || r.published("LoadDoorAssigned") != 1 {
		t.Fatalf("a LOADING load: door=%q unassigned=%d assigned=%d", l.Door(), r.published("LoadDoorUnassigned"), r.published("LoadDoorAssigned"))
	}
}

// A load bound to ANOTHER appointment of the same cpt is not touched.
func TestAChangeOfAnotherAppointmentLeavesTheLoadAlone(t *testing.T) {
	ctx := context.Background()
	r := bookedLoad(ctx, t)
	if _, err := r.book.Handle(ctx, "ev-book-other", Appointment{AppointmentID: "appt-other", Site: "SITE-1",
		Direction: "OUTBOUND", DoorCode: "D05", CptID: "cpt-0900", Version: 1, BookedAt: tDock}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cancelAppt.Handle(ctx, "ev-cancel-o", AppointmentCancellation{AppointmentID: "appt-other",
		Site: "SITE-1", Reason: "CARRIER_REQUEST", Version: 2}); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "D04" {
		t.Fatalf("door=%q after another appointment was cancelled", l.Door())
	}
}

// A cancel consumed BEFORE its booking leaves a tombstone: the late,
// lower-version booking never revives the appointment.
func TestACancelBeforeItsBookingBlocksTheLateBooking(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	if out, err := r.cancelAppt.Handle(ctx, "ev-cancel-1", AppointmentCancellation{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D04", Reason: "CARRIER_REQUEST", Version: 2}); err != nil || out != OutcomeApplied {
		t.Fatalf("cancel before booked: %v %v, want applied (tombstone)", out, err)
	}
	if out := r.seedAppt(ctx, t, "ev-book-1"); out != OutcomeIgnored { // v1, arrives late
		t.Fatalf("late booking: %v, want ignored", out)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "" {
		t.Fatalf("door=%q from an appointment cancelled at v2 (Booked v1 arrived after the cancel)", l.Door())
	}
}

// A reschedule consumed before its booking is kept as the copy (BOOKED at
// its version); the late lower-version booking does not overwrite it.
func TestARescheduleBeforeItsBookingIsKept(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if out, err := r.reschedule.Handle(ctx, "ev-resched-1", AppointmentReschedule{
		AppointmentID: "appt-2211", Site: "SITE-1", DoorCode: "D09",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 2}); err != nil || out != OutcomeApplied {
		t.Fatalf("reschedule before booked: %v %v", out, err)
	}
	r.seedAppt(ctx, t, "ev-book-1")
	if got, _, _ := r.appts.Get(ctx, "appt-2211"); got.DoorCode != "D09" || got.Version != 2 {
		t.Fatalf("copy = %+v, want D09 v2", got)
	}
}

// An older-version booking replay after a cancel is not applied: the live
// path does not re-assign the open load from it.
func TestAnOlderBookingReplayAfterACancelDoesNotAssign(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.seedAppt(ctx, t, "ev-book-1")
	if _, err := r.cancelAppt.Handle(ctx, "ev-cancel-1", AppointmentCancellation{
		AppointmentID: "appt-2211", Site: "SITE-1", Reason: "CARRIER_REQUEST", Version: 2}); err != nil {
		t.Fatal(err)
	}
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421") // no door: cancelled
	if out := r.seedAppt(ctx, t, "ev-book-1-replay"); out != OutcomeIgnored {
		t.Fatalf("stale v1 replay: %v, want ignored", out)
	}
	if l, _ := r.loads.Get(ctx, r.loadID(ctx, t)); l.Door() != "" {
		t.Fatalf("door=%q: a stale v1 replay re-assigned the open load", l.Door())
	}
}
