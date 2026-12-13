package memory

import (
	"context"
	"sync"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Appointments is the in-memory dock-appointment and door-work copy
// (ports.AppointmentCopy + ports.DoorWorkCopy).
type Appointments struct {
	mu           sync.Mutex
	appointments map[shared.AppointmentID]repository.Appointment
	cancelled    map[shared.AppointmentID]bool // the status column twin
	doorWork     []repository.DoorWorkCompletion
}

// NewAppointments constructs an empty Appointments bundle.
func NewAppointments() *Appointments {
	return &Appointments{
		appointments: map[shared.AppointmentID]repository.Appointment{},
		cancelled:    map[shared.AppointmentID]bool{},
	}
}

// Save implements ports.AppointmentCopy: an upsert as BOOKED unless the
// stored copy is at a newer version; an unknown BookedAt takes the save
// instant (the postgres twin's now()).
func (c *Appointments) Save(_ context.Context, a repository.Appointment) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, ok := c.appointments[a.AppointmentID]; ok && prev.Version > a.Version {
		return nil
	}
	if a.BookedAt.IsZero() {
		a.BookedAt = time.Now().UTC()
	}
	c.appointments[a.AppointmentID] = a
	delete(c.cancelled, a.AppointmentID)
	return nil
}

// Reschedule implements ports.AppointmentCopy.
func (c *Appointments) Reschedule(_ context.Context, r repository.AppointmentReschedule) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.appointments[r.AppointmentID]
	if !ok || a.Version >= r.Version {
		return false, nil
	}
	a.DoorCode, a.WindowStart, a.WindowEnd, a.Version = r.DoorCode, r.WindowStart, r.WindowEnd, r.Version
	c.appointments[r.AppointmentID] = a
	return true, nil
}

// Cancel implements ports.AppointmentCopy.
func (c *Appointments) Cancel(_ context.Context, id shared.AppointmentID, version int64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.appointments[id]
	if !ok || a.Version >= version {
		return false, nil
	}
	a.Version = version
	c.appointments[id] = a
	c.cancelled[id] = true
	return true, nil
}

// LatestLiveOutboundForCpt implements ports.AppointmentFinder, the twin of
// the postgres query: BOOKED, OUTBOUND, (site, cpt), window live for
// [now, cutoff], latest BookedAt, the higher id on a tie.
func (c *Appointments) LatestLiveOutboundForCpt(_ context.Context, site shared.SiteID, cpt shared.CptID, now, cutoff time.Time) (repository.Appointment, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var (
		best  repository.Appointment
		found bool
	)
	if cpt == "" {
		return best, false, nil
	}
	for id, a := range c.appointments {
		if a.Site != site || a.CptID != cpt || a.Direction != "OUTBOUND" || c.cancelled[id] {
			continue
		}
		if (!a.WindowEnd.IsZero() && a.WindowEnd.Before(now)) || (!a.WindowStart.IsZero() && a.WindowStart.After(cutoff)) {
			continue
		}
		if !found || a.BookedAt.After(best.BookedAt) || (a.BookedAt.Equal(best.BookedAt) && a.AppointmentID > best.AppointmentID) {
			best, found = a, true
		}
	}
	return best, found, nil
}

// Get implements ports.AppointmentCopy.
func (c *Appointments) Get(_ context.Context, id shared.AppointmentID) (repository.Appointment, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.appointments[id]
	return a, ok, nil
}

// Record implements ports.DoorWorkCopy.
func (c *Appointments) Record(_ context.Context, w repository.DoorWorkCompletion) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.doorWork {
		if existing.TrailerID == w.TrailerID && existing.CompletedAt.Equal(w.CompletedAt) {
			return nil
		}
	}
	c.doorWork = append(c.doorWork, w)
	return nil
}

// DoorWork returns the recorded completions (a test helper).
func (c *Appointments) DoorWork() []repository.DoorWorkCompletion {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]repository.DoorWorkCompletion(nil), c.doorWork...)
}
