package usecases

import (
	"context"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// BookAppointment is the DoorFromAppointment policy (model.yaml): on an
// OUTBOUND DockAppointmentBooked naming a cpt, save the appointment to the
// local copy and assign its door to the open load of that (site, cpt) —
// LoadDoorAssigned. An appointment naming no cpt, or an INBOUND one, only
// updates the copy. One arriving before any load of that cpt exists is kept
// in the copy, and ExpectPackage assigns its door when it plans that load.
type BookAppointment struct {
	Intake
	Loads  ports.LoadRepo
	Copies ports.AppointmentCopy
	Sink   ports.EventSink
	Clock  ports.Clock
}

// Appointment is one DockAppointmentBooked, decoded from the producer's
// payload. CptID, CarrierScac and the window are nullable on the wire:
// empty/zero means "not set".
type Appointment struct {
	AppointmentID shared.AppointmentID
	Site          shared.SiteID
	Direction     string
	DoorCode      shared.DoorCode
	CptID         shared.CptID
	Carrier       string
	CarrierScac   string
	WindowStart   time.Time
	WindowEnd     time.Time
	Version       int64
	BookedAt      time.Time
}

// Handle applies one appointment booking.
func (uc *BookAppointment) Handle(ctx context.Context, eventID string, a Appointment) (Outcome, error) {
	return uc.apply(ctx, DockConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if a.AppointmentID == "" || a.Site == "" || a.DoorCode == "" || a.Direction == "" || a.Version < 1 {
			return "", invalidf("appointment needs id, site, direction, door and version")
		}
		applied, err := uc.Copies.Save(ctx, repository.Appointment{
			AppointmentID: a.AppointmentID, Site: a.Site, Direction: a.Direction,
			DoorCode: a.DoorCode, CptID: a.CptID, Carrier: a.Carrier,
			CarrierScac: a.CarrierScac, WindowStart: a.WindowStart,
			WindowEnd: a.WindowEnd, Version: a.Version, BookedAt: a.BookedAt,
		})
		if err != nil {
			return "", err
		}
		if !applied {
			// An older version than the copy holds (a replay, or a booking
			// behind its own cancel or reschedule): not the live state.
			return OutcomeIgnored, nil
		}
		if a.Direction != "OUTBOUND" || a.CptID == "" {
			return OutcomeIgnored, nil
		}
		loads, err := uc.Loads.ListOpenByCpt(ctx, a.Site, a.CptID)
		if err != nil {
			return "", err
		}
		if len(loads) == 0 {
			// No load of that cpt yet: the copy is saved, and planning
			// the load assigns this door (ExpectPackage).
			return OutcomeIgnored, nil
		}
		load := loads[0]
		if err := assignDoorFrom(ctx, uc.Loads, uc.Sink, load, a.AppointmentID, a.DoorCode, uc.Clock.Now()); err != nil {
			return "", err
		}
		return OutcomeApplied, nil
	})
}

// assignDoorFrom runs the DoorFromAppointment assignment on load: the
// domain's AssignDoor, the save and the LoadDoorAssigned outbox rows, all on
// the caller's unit of work. Both orders use it: a booking that finds its
// load, and a load planned after its appointment was booked.
func assignDoorFrom(ctx context.Context, loads ports.LoadRepo, sink ports.EventSink, load *outboundload.OutboundLoad, appt shared.AppointmentID, door shared.DoorCode, at time.Time) error {
	if err := load.AssignDoor(outboundload.AssignDoorInput{
		DoorCode: door, AppointmentID: appt, At: at,
	}); err != nil {
		return err
	}
	if err := loads.Save(ctx, load, load.Version()-1); err != nil {
		return err
	}
	return sink.PublishLoadEvents(ctx, load.PullEvents()...)
}
