-- 0003_dock_appointment_status.up.sql: the appointment copy follows
-- dock-scheduling's cancel and reschedule (ADR 0016).
--
-- status is BOOKED until a DockAppointmentCancelled marks it CANCELLED; a
-- cancelled copy is kept (its carrier stays readable) but never gives a
-- door to a load planned later. booked_at now holds the producer's booking
-- instant (the CloudEvents time), not the receive time.
--
-- The partial index serves the lookup a load plan runs inside its own
-- transaction: the latest BOOKED OUTBOUND copy of (site, cpt). The table is
-- never pruned, so the lookup must not scan it.
ALTER TABLE dock_appointments
    ADD COLUMN status TEXT NOT NULL DEFAULT 'BOOKED'
        CHECK (status IN ('BOOKED', 'CANCELLED'));

CREATE INDEX idx_dock_appointments_outbound_cpt
    ON dock_appointments (site_id, cpt_id, booked_at DESC, appointment_id DESC)
    WHERE direction = 'OUTBOUND' AND status = 'BOOKED';
