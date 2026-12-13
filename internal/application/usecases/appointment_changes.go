package usecases

import (
	"context"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// RescheduleAppointment applies a dock-scheduling DockAppointmentRescheduled
// (ADR 0016): the appointment copy takes the new door and window at the
// producer's version, and every PLANNED load bound to the appointment
// follows in the same unit of work. It is moved to the new door
// (LoadDoorAssigned), or, when the new window no longer overlaps
// [now, the load's cutoff], it loses the door (LoadDoorUnassigned). A load
// past PLANNED keeps its door: its trailer may already be there. Ignored
// when the copy already holds that version or a newer one; a reschedule of
// an appointment the copy never saw is kept as the copy.
type RescheduleAppointment struct {
	Intake
	Copies ports.AppointmentCopy
	Loads  ports.LoadRepo
	Sink   ports.EventSink
	Clock  ports.Clock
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
		if r.AppointmentID == "" || r.Site == "" || r.DoorCode == "" || r.Version < 1 {
			return "", invalidf("reschedule needs appointment id, site, door and version")
		}
		applied, err := uc.Copies.Reschedule(ctx, repository.AppointmentReschedule{
			AppointmentID: r.AppointmentID, Site: r.Site, DoorCode: r.DoorCode,
			WindowStart: r.WindowStart, WindowEnd: r.WindowEnd, Version: r.Version,
		})
		if err != nil || !applied {
			return ignoredUnless(applied, err)
		}
		loads, err := boundPlannedLoads(ctx, uc.Copies, uc.Loads, r.AppointmentID)
		if err != nil {
			return "", err
		}
		now := uc.Clock.Now()
		for _, l := range loads {
			if err := uc.follow(ctx, l, r, now); err != nil {
				return "", err
			}
		}
		return OutcomeApplied, nil
	})
}

func (uc *RescheduleAppointment) follow(ctx context.Context, l *outboundload.OutboundLoad, r AppointmentReschedule, now time.Time) error {
	ended := !r.WindowEnd.IsZero() && r.WindowEnd.Before(now)
	later := !r.WindowStart.IsZero() && r.WindowStart.After(l.Cutoff())
	if ended || later {
		return unassignDoor(ctx, uc.Loads, uc.Sink, l, outboundload.UnassignAppointmentRescheduled, now)
	}
	if l.Door() == r.DoorCode {
		return nil
	}
	return assignDoorFrom(ctx, uc.Loads, uc.Sink, l, r.AppointmentID, r.DoorCode, now)
}

// CancelAppointment applies a dock-scheduling DockAppointmentCancelled
// (ADR 0016): the copy is marked cancelled, so no load planned afterwards
// takes its door, and every PLANNED load bound to the appointment loses the
// door in the same unit of work (LoadDoorUnassigned). A load past PLANNED
// keeps it. The reason is free text and not interpreted. A cancel of an
// appointment the copy never saw leaves a cancelled tombstone, so a late
// lower-version booking never revives it.
type CancelAppointment struct {
	Intake
	Copies ports.AppointmentCopy
	Loads  ports.LoadRepo
	Sink   ports.EventSink
	Clock  ports.Clock
}

// AppointmentCancellation is one DockAppointmentCancelled, decoded from the
// producer's payload.
type AppointmentCancellation struct {
	AppointmentID shared.AppointmentID
	Site          shared.SiteID
	DoorCode      shared.DoorCode
	Reason        string
	Version       int64
}

// Handle applies one cancellation.
func (uc *CancelAppointment) Handle(ctx context.Context, eventID string, c AppointmentCancellation) (Outcome, error) {
	return uc.apply(ctx, DockConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if c.AppointmentID == "" || c.Site == "" || c.Version < 1 {
			return "", invalidf("cancellation needs appointment id, site and version")
		}
		applied, err := uc.Copies.Cancel(ctx, repository.AppointmentCancel{
			AppointmentID: c.AppointmentID, Site: c.Site, DoorCode: c.DoorCode, Version: c.Version,
		})
		if err != nil || !applied {
			return ignoredUnless(applied, err)
		}
		loads, err := boundPlannedLoads(ctx, uc.Copies, uc.Loads, c.AppointmentID)
		if err != nil {
			return "", err
		}
		now := uc.Clock.Now()
		for _, l := range loads {
			if err := unassignDoor(ctx, uc.Loads, uc.Sink, l, outboundload.UnassignAppointmentCancelled, now); err != nil {
				return "", err
			}
		}
		return OutcomeApplied, nil
	})
}

// ignoredUnless maps a copy update to the consumer outcome.
func ignoredUnless(applied bool, err error) (Outcome, error) {
	if err != nil {
		return "", err
	}
	if !applied {
		return OutcomeIgnored, nil
	}
	return OutcomeApplied, nil
}

// boundPlannedLoads returns the PLANNED open loads whose door came from the
// appointment: the copy names the (site, cpt), the load names the
// appointment. An INBOUND copy, one without a cpt, or a tombstone binds no
// load.
func boundPlannedLoads(ctx context.Context, copies ports.AppointmentCopy, loads ports.LoadRepo, id shared.AppointmentID) ([]*outboundload.OutboundLoad, error) {
	appt, ok, err := copies.Get(ctx, id)
	if err != nil || !ok || appt.Direction != "OUTBOUND" || appt.CptID == "" {
		return nil, err
	}
	open, err := loads.ListOpenByCpt(ctx, appt.Site, appt.CptID)
	if err != nil {
		return nil, err
	}
	var bound []*outboundload.OutboundLoad
	for _, l := range open {
		if l.Appointment() == id && l.State() == outboundload.StatePlanned {
			bound = append(bound, l)
		}
	}
	return bound, nil
}

// unassignDoor runs the domain's UnassignDoor on load, saves it and writes
// the LoadDoorUnassigned outbox rows, on the caller's unit of work.
func unassignDoor(ctx context.Context, loads ports.LoadRepo, sink ports.EventSink, load *outboundload.OutboundLoad, reason string, at time.Time) error {
	if err := load.UnassignDoor(reason, at); err != nil {
		return err
	}
	if err := loads.Save(ctx, load, load.Version()-1); err != nil {
		return err
	}
	return sink.PublishLoadEvents(ctx, load.PullEvents()...)
}
