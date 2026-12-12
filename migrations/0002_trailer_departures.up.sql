-- 0002_trailer_departures.up.sql: the TrailerDeparted copy (ADR 0015).
--
-- Every departure the yard reports for a trailer that this service attached
-- to a load is remembered here, so a load that closes AFTER its truck left
-- can still ship-confirm with the seal and departure time the yard recorded
-- (the hot spot of ADR 0002's out-of-order note). The row is a physical fact
-- of the yard, never a state of ours: it is written in the same transaction
-- as the inbox claim of the departure and is idempotent per
-- (site_id, trailer_id, departed_at).
--
-- consumed_at is set when a ship-confirm used the row, so a later load that
-- reuses the trailer never confirms from a departure that already shipped
-- another load. A row with an empty seal_number is remembered too (the yard
-- recorded none) but never confirms anything on its own.
CREATE TABLE trailer_departures (
    site_id      TEXT COLLATE "C" NOT NULL,
    trailer_id   TEXT COLLATE "C" NOT NULL,
    departed_at  TIMESTAMPTZ      NOT NULL,
    seal_number  TEXT COLLATE "C" NOT NULL DEFAULT '',
    event_id     TEXT COLLATE "C" NOT NULL,
    recorded_at  TIMESTAMPTZ      NOT NULL DEFAULT now(),
    consumed_at  TIMESTAMPTZ,
    PRIMARY KEY (site_id, trailer_id, departed_at)
);
