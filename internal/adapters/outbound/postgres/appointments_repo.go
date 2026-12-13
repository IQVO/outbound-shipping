package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Appointments is the pgxpool-backed dock-appointment and door-work copy
// (ports.AppointmentCopy + ports.DoorWorkCopy).
type Appointments struct {
	pool *pgxpool.Pool
}

// NewAppointments constructs an Appointments bundle over pool.
func NewAppointments(pool *pgxpool.Pool) *Appointments { return &Appointments{pool: pool} }

// Save implements ports.AppointmentCopy: an upsert as BOOKED that never
// overwrites a copy already at a newer version (an older replay is a
// no-op). booked_at is the producer's booking instant; unknown (zero) takes
// now().
func (a *Appointments) Save(ctx context.Context, ap repository.Appointment) error {
	_, err := queryFor(ctx, a.pool).Exec(ctx, `
		INSERT INTO dock_appointments
		    (appointment_id, site_id, direction, door_code, cpt_id, carrier,
		     carrier_scac, window_start, window_end, version, booked_at, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10, COALESCE($11, now()), 'BOOKED')
		ON CONFLICT (appointment_id) DO UPDATE SET
		    site_id = EXCLUDED.site_id, direction = EXCLUDED.direction,
		    door_code = EXCLUDED.door_code, cpt_id = EXCLUDED.cpt_id,
		    carrier = EXCLUDED.carrier, carrier_scac = EXCLUDED.carrier_scac,
		    window_start = EXCLUDED.window_start, window_end = EXCLUDED.window_end,
		    version = EXCLUDED.version, booked_at = EXCLUDED.booked_at,
		    status = 'BOOKED'
		WHERE dock_appointments.version <= EXCLUDED.version`,
		ap.AppointmentID, ap.Site, ap.Direction, ap.DoorCode, ap.CptID,
		ap.Carrier, ap.CarrierScac, ap.WindowStart, ap.WindowEnd, ap.Version,
		optionalInstant(ap.BookedAt))
	if err != nil {
		return fmt.Errorf("save appointment %s: %w", ap.AppointmentID, err)
	}
	return nil
}

// optionalInstant maps an unknown (zero) instant to SQL NULL.
func optionalInstant(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// Reschedule implements ports.AppointmentCopy.
func (a *Appointments) Reschedule(ctx context.Context, r repository.AppointmentReschedule) (bool, error) {
	tag, err := queryFor(ctx, a.pool).Exec(ctx, `
		UPDATE dock_appointments
		SET door_code = $2, window_start = $3, window_end = $4, version = $5
		WHERE appointment_id = $1 AND version < $5`,
		r.AppointmentID, r.DoorCode, r.WindowStart, r.WindowEnd, r.Version)
	if err != nil {
		return false, fmt.Errorf("reschedule appointment %s: %w", r.AppointmentID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// Cancel implements ports.AppointmentCopy.
func (a *Appointments) Cancel(ctx context.Context, id shared.AppointmentID, version int64) (bool, error) {
	tag, err := queryFor(ctx, a.pool).Exec(ctx, `
		UPDATE dock_appointments SET status = 'CANCELLED', version = $2
		WHERE appointment_id = $1 AND version < $2`, id, version)
	if err != nil {
		return false, fmt.Errorf("cancel appointment %s: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// Get implements ports.AppointmentCopy.
func (a *Appointments) Get(ctx context.Context, id shared.AppointmentID) (repository.Appointment, bool, error) {
	var ap repository.Appointment
	err := queryFor(ctx, a.pool).QueryRow(ctx, `
		SELECT appointment_id, site_id, direction, door_code, cpt_id, carrier,
		       carrier_scac, window_start, window_end, version
		FROM dock_appointments WHERE appointment_id = $1`, id).
		Scan(&ap.AppointmentID, &ap.Site, &ap.Direction, &ap.DoorCode, &ap.CptID,
			&ap.Carrier, &ap.CarrierScac, &ap.WindowStart, &ap.WindowEnd, &ap.Version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repository.Appointment{}, false, nil
		}
		return repository.Appointment{}, false, fmt.Errorf("scan appointment %s: %w", id, err)
	}
	return ap, true, nil
}

// LatestLiveOutboundForCpt implements ports.AppointmentFinder over the
// partial index idx_dock_appointments_outbound_cpt. An unset window bound
// is stored as the zero instant ($5) or NULL and never excludes.
func (a *Appointments) LatestLiveOutboundForCpt(ctx context.Context, site shared.SiteID, cpt shared.CptID, now, cutoff time.Time) (repository.Appointment, bool, error) {
	if cpt == "" {
		return repository.Appointment{}, false, nil
	}
	var ap repository.Appointment
	err := queryFor(ctx, a.pool).QueryRow(ctx, `
		SELECT appointment_id, site_id, direction, door_code, cpt_id, carrier,
		       carrier_scac, window_start, window_end, version, booked_at
		FROM dock_appointments
		WHERE site_id = $1 AND cpt_id = $2
		  AND direction = 'OUTBOUND' AND status = 'BOOKED'
		  AND (window_end IS NULL OR window_end = $5 OR window_end >= $3)
		  AND (window_start IS NULL OR window_start = $5 OR window_start <= $4)
		ORDER BY booked_at DESC, appointment_id DESC
		LIMIT 1`, site, cpt, now, cutoff, time.Time{}).
		Scan(&ap.AppointmentID, &ap.Site, &ap.Direction, &ap.DoorCode, &ap.CptID,
			&ap.Carrier, &ap.CarrierScac, &ap.WindowStart, &ap.WindowEnd, &ap.Version, &ap.BookedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repository.Appointment{}, false, nil
		}
		return repository.Appointment{}, false, fmt.Errorf("latest appointment of %s/%s: %w", site, cpt, err)
	}
	return ap, true, nil
}

// Record implements ports.DoorWorkCopy.
func (a *Appointments) Record(ctx context.Context, w repository.DoorWorkCompletion) error {
	_, err := queryFor(ctx, a.pool).Exec(ctx, `
		INSERT INTO door_work_completions
		    (trailer_id, site_id, door_code, appointment_id, completed_at)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (trailer_id, completed_at) DO NOTHING`,
		w.TrailerID, w.Site, w.DoorCode, w.AppointmentID, w.CompletedAt)
	if err != nil {
		return fmt.Errorf("record door work of %s: %w", w.TrailerID, err)
	}
	return nil
}
