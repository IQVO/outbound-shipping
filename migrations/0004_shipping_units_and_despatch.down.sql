-- 0004 down: back to the 0003 schema. The sscc_serial_<prefix> sequences are
-- left in place so a re-applied migration never reissues a serial.
DROP TABLE IF EXISTS despatch_advices;
DROP TABLE IF EXISTS shipping_instructions;
DROP TABLE IF EXISTS receiver_profiles;
DROP INDEX IF EXISTS idx_shipping_packages_order_shipped;
DROP INDEX IF EXISTS uq_shipping_packages_sscc;
ALTER TABLE shipping_packages
    DROP COLUMN IF EXISTS container,
    DROP COLUMN IF EXISTS lines,
    DROP COLUMN IF EXISTS sscc;
