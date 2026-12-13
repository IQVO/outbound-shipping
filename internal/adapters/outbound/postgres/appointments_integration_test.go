//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

var apptWindow = time.Date(2026, 11, 6, 14, 0, 0, 0, time.UTC)

type apptCopy struct {
	t *testing.T
	a *postgres.Appointments
}

func (c apptCopy) save(id, site, dir, door, cpt string, v int64, bookedAt time.Time, start, end time.Time) {
	c.t.Helper()
	if _, err := c.a.Save(context.Background(), repository.Appointment{AppointmentID: shared.AppointmentID(id),
		Site: shared.SiteID(site), Direction: dir, DoorCode: shared.DoorCode(door), CptID: shared.CptID(cpt),
		WindowStart: start, WindowEnd: end, Version: v, BookedAt: bookedAt}); err != nil {
		c.t.Fatal(err)
	}
}

func (c apptCopy) latest(site, cpt string, now, cutoff time.Time) (shared.DoorCode, bool) {
	c.t.Helper()
	ap, ok, err := c.a.LatestLiveOutboundForCpt(context.Background(), shared.SiteID(site), shared.CptID(cpt), now, cutoff)
	if err != nil {
		c.t.Fatal(err)
	}
	return ap.DoorCode, ok
}

// LatestLiveOutboundForCpt orders by the producer's booking instant (the
// higher id on a tie); INBOUND, another site and another cpt never match;
// no match is (zero, false, nil).
func TestLatestLiveOutboundForCptOrdersByTheProducersBooking(t *testing.T) {
	c := apptCopy{t: t, a: postgres.NewAppointments(pgtest.NewPool(t))}
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	now, cutoff := w, end
	if _, ok := c.latest("S1", "cpt-1600", now, cutoff); ok {
		t.Fatal("empty copy found an appointment")
	}
	b := w.Add(-6 * time.Hour)
	c.save("appt-b", "S1", "OUTBOUND", "D02", "cpt-1600", 1, b, w, end)
	c.save("appt-a", "S1", "OUTBOUND", "D01", "cpt-1600", 1, b.Add(time.Minute), w, end) // later booking, lower id
	c.save("appt-z", "S1", "INBOUND", "D09", "cpt-1600", 1, b.Add(time.Hour), w, end)
	c.save("appt-y", "S2", "OUTBOUND", "D08", "cpt-1600", 1, b.Add(time.Hour), w, end)
	c.save("appt-x", "S1", "OUTBOUND", "D07", "cpt-0900", 1, b.Add(time.Hour), w, end)
	if d, ok := c.latest("S1", "cpt-1600", now, cutoff); !ok || d != "D01" {
		t.Fatalf("latest=%q ok=%v, want D01 (appt-a booked last)", d, ok)
	}
	c.save("appt-b", "S1", "OUTBOUND", "D03", "cpt-1600", 2, b.Add(2*time.Minute), w, end) // re-booking
	if d, _ := c.latest("S1", "cpt-1600", now, cutoff); d != "D03" {
		t.Fatalf("after re-booking latest=%q, want D03", d)
	}
	c.save("appt-c", "S1", "OUTBOUND", "D04", "cpt-1600", 1, b.Add(2*time.Minute), w, end) // same instant, higher id
	if d, _ := c.latest("S1", "cpt-1600", now, cutoff); d != "D04" {
		t.Fatalf("tie latest=%q, want D04 (higher id)", d)
	}
	if _, ok := c.latest("S1", "", now, cutoff); ok {
		t.Fatal("blank cpt matched")
	}
}

// The window rule is in the query: a later booking for another run never
// hides a live one; the bounds are inclusive; an unset window never
// excludes.
func TestLatestLiveOutboundForCptFiltersTheWindowBeforeChoosing(t *testing.T) {
	c := apptCopy{t: t, a: postgres.NewAppointments(pgtest.NewPool(t))}
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	b := w.Add(-6 * time.Hour)
	c.save("appt-today", "S1", "OUTBOUND", "D04", "cpt-1600", 1, b, w, end)
	c.save("appt-tomorrow", "S1", "OUTBOUND", "D07", "cpt-1600", 1, b.Add(time.Hour), w.Add(24*time.Hour), end.Add(24*time.Hour))
	if d, _ := c.latest("S1", "cpt-1600", w, end); d != "D04" {
		t.Fatalf("latest=%q, want D04: tomorrow's booking hid today's", d)
	}
	if d, ok := c.latest("S1", "cpt-1600", end, end); !ok || d != "D04" {
		t.Fatalf("window_end == now: %q %v, want D04", d, ok)
	}
	if _, ok := c.latest("S1", "cpt-1600", end.Add(time.Second), end); ok {
		t.Fatal("an ended window matched")
	}
	if d, _ := c.latest("S1", "cpt-1600", w, w.Add(24*time.Hour)); d != "D07" {
		t.Fatalf("window_start == cutoff: %q, want D07", d)
	}
	c.save("appt-open", "S2", "OUTBOUND", "D05", "cpt-1600", 1, b, time.Time{}, time.Time{})
	if d, ok := c.latest("S2", "cpt-1600", w, end); !ok || d != "D05" {
		t.Fatalf("open window: %q %v, want D05", d, ok)
	}
}

// An older-version replay never overwrites the copy nor becomes the
// latest; a reschedule moves door and window only when newer; a cancel
// takes the copy out of the lookup and keeps it readable.
func TestAppointmentCopyVersionGuardsRescheduleAndCancel(t *testing.T) {
	ctx := context.Background()
	c := apptCopy{t: t, a: postgres.NewAppointments(pgtest.NewPool(t))}
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	b := w.Add(-6 * time.Hour)
	c.save("appt-1", "S1", "OUTBOUND", "D01", "cpt-1600", 2, b, w, end)
	c.save("appt-2", "S1", "OUTBOUND", "D02", "cpt-1600", 1, b.Add(-time.Hour), w, end)
	c.save("appt-1", "S1", "OUTBOUND", "D08", "cpt-1600", 1, b.Add(time.Hour), w, end) // older replay, later instant
	if got, _, _ := c.a.Get(ctx, "appt-1"); got.DoorCode != "D01" || got.Version != 2 {
		t.Fatalf("an older replay overwrote the copy: %+v", got)
	}
	if d, _ := c.latest("S1", "cpt-1600", w, end); d != "D01" {
		t.Fatalf("latest=%q, want D01", d)
	}
	if ok, err := c.a.Reschedule(ctx, repository.AppointmentReschedule{AppointmentID: "appt-1", DoorCode: "D06",
		WindowStart: w, WindowEnd: end, Version: 2}); err != nil || ok {
		t.Fatalf("same-version reschedule applied=%v err=%v", ok, err)
	}
	if ok, err := c.a.Reschedule(ctx, repository.AppointmentReschedule{AppointmentID: "appt-1", DoorCode: "D06",
		WindowStart: w.Add(time.Hour), WindowEnd: end.Add(time.Hour), Version: 3}); err != nil || !ok {
		t.Fatalf("reschedule applied=%v err=%v", ok, err)
	}
	if got, _, _ := c.a.Get(ctx, "appt-1"); got.DoorCode != "D06" || !got.WindowEnd.Equal(end.Add(time.Hour)) || got.Version != 3 {
		t.Fatalf("copy after the reschedule = %+v", got)
	}
	if ok, _ := c.a.Reschedule(ctx, repository.AppointmentReschedule{AppointmentID: "appt-none", Site: "S1", DoorCode: "D06", Version: 9}); !ok {
		t.Fatal("reschedule of an unknown appointment left no tombstone")
	}
	if ok, err := c.a.Cancel(ctx, repository.AppointmentCancel{AppointmentID: "appt-1", Site: "S1", Version: 3}); err != nil || ok {
		t.Fatalf("same-version cancel applied=%v err=%v", ok, err)
	}
	if ok, err := c.a.Cancel(ctx, repository.AppointmentCancel{AppointmentID: "appt-1", Site: "S1", Version: 4}); err != nil || !ok {
		t.Fatalf("cancel applied=%v err=%v", ok, err)
	}
	if d, _ := c.latest("S1", "cpt-1600", w, end); d != "D02" {
		t.Fatalf("after the cancel latest=%q, want D02", d)
	}
	if _, ok, _ := c.a.Get(ctx, "appt-1"); !ok {
		t.Fatal("the cancelled copy is gone")
	}
}

// A cancel or reschedule of an appointment never seen leaves a tombstone:
// the late lower-version booking is not applied, only fills what the
// tombstone could not know, and never revives a cancelled appointment.
func TestAppointmentTombstonesBlockALateLowerVersionBooking(t *testing.T) {
	ctx := context.Background()
	c := apptCopy{t: t, a: postgres.NewAppointments(pgtest.NewPool(t))}
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	if ok, err := c.a.Cancel(ctx, repository.AppointmentCancel{AppointmentID: "appt-c", Site: "S1", DoorCode: "D01", Version: 2}); err != nil || !ok {
		t.Fatalf("tombstone cancel applied=%v err=%v", ok, err)
	}
	// A cancel tombstone carries no window (NULL): it still reads back.
	if got, ok, err := c.a.Get(ctx, "appt-c"); err != nil || !ok || !got.Cancelled || !got.WindowStart.IsZero() || got.DoorCode != "D01" {
		t.Fatalf("cancel tombstone Get = %+v ok=%v err=%v", got, ok, err)
	}
	if ok, err := c.a.Reschedule(ctx, repository.AppointmentReschedule{AppointmentID: "appt-r", Site: "S1", DoorCode: "D09",
		WindowStart: w, WindowEnd: end, Version: 2}); err != nil || !ok {
		t.Fatalf("tombstone reschedule applied=%v err=%v", ok, err)
	}
	for _, id := range []string{"appt-c", "appt-r"} {
		applied, err := c.a.Save(ctx, repository.Appointment{AppointmentID: shared.AppointmentID(id), Site: "S1",
			Direction: "OUTBOUND", DoorCode: "D01", CptID: "cpt-1600", Carrier: "STDOUT", CarrierScac: "STDOUT",
			WindowStart: w, WindowEnd: end, Version: 1, BookedAt: w.Add(-time.Hour)})
		if err != nil || applied {
			t.Fatalf("late booking of %s applied=%v err=%v, want not applied", id, applied, err)
		}
	}
	if d, ok := c.latest("S1", "cpt-1600", w, end); !ok || d != "D09" {
		t.Fatalf("latest=%q ok=%v, want D09 (the rescheduled copy, filled by the late booking)", d, ok)
	}
	if got, _, _ := c.a.Get(ctx, "appt-r"); got.Carrier != "STDOUT" || got.Version != 2 || got.DoorCode != "D09" {
		t.Fatalf("filled tombstone = %+v", got)
	}
	if applied, err := c.a.Save(ctx, repository.Appointment{AppointmentID: "appt-n", Site: "S1", Direction: "OUTBOUND",
		DoorCode: "D02", CptID: "cpt-1600", Version: 1}); err != nil || !applied {
		t.Fatalf("a fresh booking applied=%v err=%v", applied, err)
	}
}

// The late booking fills a reschedule tombstone's booked_at with the
// producer's instant in both twins, so "the latest booking" is the same
// appointment in Postgres and in memory.
func TestALateBookingFillsTheTombstonesBookedAtInBothTwins(t *testing.T) {
	ctx := context.Background()
	pg := postgres.NewAppointments(pgtest.NewPool(t))
	mem := memory.NewAppointments()
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	resched := repository.AppointmentReschedule{AppointmentID: "appt-r", Site: "S1", DoorCode: "D09", WindowStart: w, WindowEnd: end, Version: 2}
	late := repository.Appointment{AppointmentID: "appt-r", Site: "S1", Direction: "OUTBOUND", DoorCode: "D01", CptID: "cpt-1600",
		WindowStart: w, WindowEnd: end, Version: 1, BookedAt: w.Add(-time.Hour)}
	later := repository.Appointment{AppointmentID: "appt-a", Site: "S1", Direction: "OUTBOUND", DoorCode: "D02", CptID: "cpt-1600",
		WindowStart: w, WindowEnd: end, Version: 1, BookedAt: w}
	for _, twin := range []interface {
		Reschedule(context.Context, repository.AppointmentReschedule) (bool, error)
		Save(context.Context, repository.Appointment) (bool, error)
	}{pg, mem} {
		if _, err := twin.Reschedule(ctx, resched); err != nil {
			t.Fatal(err)
		}
		for _, a := range []repository.Appointment{late, later} {
			if _, err := twin.Save(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	lp, _, _ := pg.LatestLiveOutboundForCpt(ctx, "S1", "cpt-1600", w, end)
	lm, _, _ := mem.LatestLiveOutboundForCpt(ctx, "S1", "cpt-1600", w, end)
	if lp.AppointmentID != "appt-a" || lm.AppointmentID != "appt-a" {
		t.Fatalf("latest booked: postgres=%s (booked_at %v) memory=%s (booked_at %v), want appt-a in both (booked after appt-r)",
			lp.AppointmentID, lp.BookedAt, lm.AppointmentID, lm.BookedAt)
	}
	if !lp.BookedAt.Equal(w) {
		t.Fatalf("postgres booked_at=%v, want the producer instant %v", lp.BookedAt, w)
	}
}

// A booking at the same version as an applied cancel is not applied and
// never revives the appointment.
func TestAnEqualVersionBookingAfterACancelIsNotApplied(t *testing.T) {
	ctx := context.Background()
	c := apptCopy{t: t, a: postgres.NewAppointments(pgtest.NewPool(t))}
	w, end := apptWindow, apptWindow.Add(2*time.Hour)
	c.save("appt-e", "S1", "OUTBOUND", "D01", "cpt-1600", 1, w.Add(-time.Hour), w, end)
	if _, err := c.a.Cancel(ctx, repository.AppointmentCancel{AppointmentID: "appt-e", Site: "S1", Version: 2}); err != nil {
		t.Fatal(err)
	}
	applied, err := c.a.Save(ctx, repository.Appointment{AppointmentID: "appt-e", Site: "S1", Direction: "OUTBOUND",
		DoorCode: "D01", CptID: "cpt-1600", WindowStart: w, WindowEnd: end, Version: 2})
	if err != nil || applied {
		t.Fatalf("equal-version booking after the cancel applied=%v err=%v", applied, err)
	}
	if _, live := c.latest("S1", "cpt-1600", w, end); live {
		t.Fatal("an equal-version booking revived a cancelled appointment")
	}
	// A re-delivered booking at an equal version of a BOOKED copy still applies.
	c.save("appt-f", "S1", "OUTBOUND", "D03", "cpt-1600", 1, w, w, end)
	if applied, _ := c.a.Save(ctx, repository.Appointment{AppointmentID: "appt-f", Site: "S1", Direction: "OUTBOUND",
		DoorCode: "D03", CptID: "cpt-1600", WindowStart: w, WindowEnd: end, Version: 1, BookedAt: w}); !applied {
		t.Fatal("an equal-version booking of a BOOKED copy was not applied")
	}
}
