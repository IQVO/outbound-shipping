package outboundload

import (
	"testing"
	"time"
)

func TestUnassignDoorClearsThePlannedLoadsDoorAndRaisesTheFact(t *testing.T) {
	l := plannedLoad(t)
	wantErr(t, l.UnassignDoor(UnassignAppointmentCancelled, planAt), ErrRequiredField) // no door yet
	mustLoad(t, l.AssignDoor(AssignDoorInput{DoorCode: "D04", AppointmentID: "appt-2211", At: planAt}))
	l.PullEvents()
	wantErr(t, l.UnassignDoor("", planAt), ErrRequiredField)
	wantErr(t, l.UnassignDoor(UnassignAppointmentCancelled, time.Time{}), ErrNoTimestamp)
	before := l.Version()
	mustLoad(t, l.UnassignDoor(UnassignAppointmentCancelled, planAt))
	if l.Door() != "" || l.Appointment() != "" || l.Version() != before+1 || l.State() != StatePlanned {
		t.Fatalf("door=%q appointment=%q version=%d state=%s", l.Door(), l.Appointment(), l.Version(), l.State())
	}
	evs := l.PullEvents()
	if len(evs) != 1 {
		t.Fatalf("events = %d, want 1", len(evs))
	}
	ev, ok := evs[0].(LoadDoorUnassigned)
	if !ok || ev.PreviousDoor != "D04" || ev.AppointmentID != "appt-2211" || ev.CptID != l.CptID() ||
		ev.Reason != UnassignAppointmentCancelled || ev.LoadVersion() != before+1 || !ev.OccurredAt().Equal(planAt) {
		t.Fatalf("LoadDoorUnassigned wrong: %+v", evs[0])
	}
}

func TestUnassignDoorRefusesALoadPastPlanned(t *testing.T) {
	l := loadingLoad(t)
	door := l.Door()
	wantErr(t, l.UnassignDoor(UnassignAppointmentRescheduled, planAt), ErrInvalidTransition)
	if l.Door() != door {
		t.Fatalf("door changed on a refused unassign: %q", l.Door())
	}
}
