-- 0004: shipping-unit identity, receiver profiles, shipping instructions and
-- despatch advices (ADR 0019). Additive.
--
-- The SSCC serials are not here: one SEQUENCE per GS1 company prefix
-- (sscc_serial_<prefix>) is created on first use.
ALTER TABLE shipping_packages
    ADD COLUMN sscc      TEXT NOT NULL DEFAULT '',
    ADD COLUMN lines     JSONB,
    ADD COLUMN container JSONB;

CREATE UNIQUE INDEX uq_shipping_packages_sscc ON shipping_packages (sscc) WHERE sscc <> '';
CREATE INDEX idx_shipping_packages_order_shipped
    ON shipping_packages (source_order_id) WHERE state = 'SHIPPED';

CREATE TABLE receiver_profiles (
    gln                      TEXT PRIMARY KEY,
    despatch_advice_required BOOLEAN NOT NULL,
    label_format             TEXT NOT NULL,
    updated_at               TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE shipping_instructions (
    source_order_id TEXT PRIMARY KEY,
    receiver_gln    TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE despatch_advices (
    load_id      TEXT NOT NULL,
    receiver_gln TEXT NOT NULL,
    site_id      TEXT NOT NULL,
    trailer_id   TEXT NOT NULL,
    departed_at  TIMESTAMPTZ NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('ISSUED', 'INCOMPLETE')),
    units        JSONB NOT NULL,
    gaps         JSONB NOT NULL,
    version      BIGINT NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (load_id, receiver_gln)
);
