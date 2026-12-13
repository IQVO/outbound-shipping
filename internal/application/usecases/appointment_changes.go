package usecases

import (
	"context"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// RescheduleAppointment applies a dock-scheduling DockAppointmentRescheduled
// to the local appointment copy: the new door and window, at the producer's
// version. Copy only: a load that already took the old door keeps it (a
// later booking re-assigns); a load planned afterwards takes the new door
// (ExpectPackage, ADR 0016). Ignored when the copy never saw the
// appointment or already holds that version or a newer one.
type RescheduleAppointment struct {
	Intake
	Copies ports.AppointmentCopy
}

// AppointmentReschedule is one DockAppointmentRescheduled, decoded from the
// producer's payload.
type AppointmentReschedule struct {
	AppointmentID shared.AppointmentID
	Site          shared.SiteID
	DoorCode      shared.DoorCode
	WindowStart   time.Time
	WindowEnd     time.Time
	Version       int64
}

// Handle applies one reschedule.
func (uc *RescheduleAppointment) Handle(ctx context.Context, eventID string, r AppointmentReschedule) (Outcome, error) {
	return uc.apply(ctx, DockConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if r.AppointmentID == "" || r.DoorCode == "" || r.Version < 1 {
			return "", invalidf("reschedule needs appointment id, door and version")
		}
		applied, err := uc.Copies.Reschedule(ctx, repository.AppointmentReschedule{
			AppointmentID: r.AppointmentID, DoorCode: r.DoorCode,
			WindowStart: r.WindowStart, WindowEnd: r.WindowEnd, Version: r.Version,
		})
		if err != nil {
			return "", err
		}
		if !applied {
			return OutcomeIgnored, nil
		}
		return OutcomeApplied, nil
	})
}

// CancelAppointment applies a dock-scheduling DockAppointmentCancelled to the
// local appointment copy: the copy is marked cancelled, so no load planned
// afterwards takes its door. The reason is free text and not interpreted.
// Copy only, like RescheduleAppointment.
type CancelAppointment struct {
	Intake
	Copies ports.AppointmentCopy
}

// AppointmentCancellation is one DockAppointmentCancelled, decoded from the
// producer's payload.
type AppointmentCancellation struct {
	AppointmentID shared.AppointmentID
	Site          shared.SiteID
	Reason        string
	Version       int64
}

// Handle applies one cancellation.
func (uc *CancelAppointment) Handle(ctx context.Context, eventID string, c AppointmentCancellation) (Outcome, error) {
	return uc.apply(ctx, DockConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if c.AppointmentID == "" || c.Version < 1 {
			return "", invalidf("cancellation needs appointment id and version")
		}
		applied, err := uc.Copies.Cancel(ctx, c.AppointmentID, c.Version)
		if err != nil {
			return "", err
		}
		if !applied {
			return OutcomeIgnored, nil
		}
		return OutcomeApplied, nil
	})
}
