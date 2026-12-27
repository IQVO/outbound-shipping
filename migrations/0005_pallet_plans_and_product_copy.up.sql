-- 0005: pallet build policies and plans, and the local copy of product-master's
-- pack levels, stacking and classification (ADR 0020). Additive.
ALTER TABLE shipping_instructions
    ADD COLUMN stop_sequence INTEGER NOT NULL DEFAULT 0 CHECK (stop_sequence >= 0);

CREATE TABLE pallet_policies (
    site_id                   TEXT PRIMARY KEY,
    base_length_mm            INTEGER NOT NULL,
    base_width_mm             INTEGER NOT NULL,
    max_height_mm             INTEGER NOT NULL,
    max_gross_weight_g        INTEGER NOT NULL,
    pallet_tare_g             INTEGER NOT NULL,
    default_max_load_on_top_g INTEGER NOT NULL,
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE pallet_plans (
    load_id        TEXT PRIMARY KEY,
    site_id        TEXT NOT NULL,
    version        BIGINT NOT NULL,
    input_revision TEXT NOT NULL,
    planned_at     TIMESTAMPTZ NOT NULL,
    pallets        JSONB NOT NULL,
    unplaced       JSONB NOT NULL
);

CREATE TABLE product_packs (
    sku     TEXT NOT NULL,
    level   TEXT NOT NULL,
    gtin    TEXT NOT NULL,
    retired BOOLEAN NOT NULL,
    version BIGINT NOT NULL,
    PRIMARY KEY (sku, level, gtin)
);

CREATE INDEX idx_product_packs_gtin ON product_packs (gtin);

CREATE TABLE product_stacking (
    sku               TEXT NOT NULL,
    level             TEXT NOT NULL,
    declared          BOOLEAN NOT NULL,
    orientation       TEXT NOT NULL,
    max_load_on_top_g INTEGER NOT NULL,
    version           BIGINT NOT NULL,
    PRIMARY KEY (sku, level)
);

CREATE TABLE product_classifications (
    sku               TEXT PRIMARY KEY,
    handling_tags     TEXT[] NOT NULL,
    temperature_class TEXT NOT NULL,
    dot_hazard_class  INTEGER NOT NULL,
    version           BIGINT NOT NULL
);
