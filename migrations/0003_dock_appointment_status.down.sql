-- 0003_dock_appointment_status.down.sql: back to the 0002 schema.
DROP INDEX IF EXISTS idx_dock_appointments_outbound_cpt;
ALTER TABLE dock_appointments DROP COLUMN IF EXISTS status;
