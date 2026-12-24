package outboundload

import "time"

// Reasons a PLANNED load loses its door.
const (
	UnassignAppointmentCancelled   = "APPOINTMENT_CANCELLED"
	UnassignAppointmentRescheduled = "APPOINTMENT_RESCHEDULED"
)

// UnassignDoor clears the door and the appointment of a PLANNED load and
// raises LoadDoorUnassigned. Only PLANNED: a LOADING load has its trailer
// at that door (ErrInvalidTransition). A load without a door has nothing to
// unassign (ErrRequiredField).
func (l *OutboundLoad) UnassignDoor(reason string, at time.Time) error {
	if err := l.refuseIfConfirmed(); err != nil {
		return err
	}
	if l.state != StatePlanned {
		return ErrInvalidTransition
	}
	if l.door == "" || reason == "" {
		return ErrRequiredField
	}
	if at.IsZero() {
		return ErrNoTimestamp
	}
	prevDoor, prevAppt := l.door, l.appointment
	l.door, l.appointment = "", ""
	l.version++
	l.raise(LoadDoorUnassigned{Header: l.header(at), CptID: l.cpt, PreviousDoor: prevDoor,
		AppointmentID: prevAppt, Reason: reason})
	return nil
}
