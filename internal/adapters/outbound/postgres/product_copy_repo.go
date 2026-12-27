package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
)

// ProductCopy is the Postgres ports.ProductFacts.
type ProductCopy struct{ pool *pgxpool.Pool }

// NewProductCopy constructs the copy over pool.
func NewProductCopy(pool *pgxpool.Pool) *ProductCopy { return &ProductCopy{pool: pool} }

// PackByGTIN implements ports.ProductFactReader.
func (r *ProductCopy) PackByGTIN(ctx context.Context, gtin string) (repository.PackRef, bool, error) {
	p := repository.PackRef{GTIN: gtin}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT sku, level, retired, version FROM product_packs WHERE gtin=$1
		ORDER BY retired, version DESC, sku, level LIMIT 1`, gtin).Scan(&p.SKU, &p.Level, &p.Retired, &p.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.PackRef{}, false, nil
	}
	if err != nil {
		return repository.PackRef{}, false, fmt.Errorf("get product pack: %w", err)
	}
	return p, true, nil
}

// Stacking implements ports.ProductFactReader.
func (r *ProductCopy) Stacking(ctx context.Context, sku, level string) (repository.Stacking, bool, error) {
	s := repository.Stacking{SKU: sku, Level: level}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT declared, orientation, max_load_on_top_g, version FROM product_stacking
		WHERE sku=$1 AND level=$2`, sku, level).Scan(&s.Declared, &s.Orientation, &s.MaxLoadOnTopG, &s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.Stacking{}, false, nil
	}
	if err != nil {
		return repository.Stacking{}, false, fmt.Errorf("get product stacking: %w", err)
	}
	return s, true, nil
}

// Classification implements ports.ProductFactReader.
func (r *ProductCopy) Classification(ctx context.Context, sku string) (repository.Classification, bool, error) {
	c := repository.Classification{SKU: sku}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT handling_tags, temperature_class, dot_hazard_class, version FROM product_classifications
		WHERE sku=$1`, sku).Scan(&c.HandlingTags, &c.TemperatureClass, &c.DOTHazardClass, &c.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.Classification{}, false, nil
	}
	if err != nil {
		return repository.Classification{}, false, fmt.Errorf("get product classification: %w", err)
	}
	return c, true, nil
}

// SavePack implements ports.ProductFacts.
func (r *ProductCopy) SavePack(ctx context.Context, p repository.PackRef) (bool, error) {
	return r.write(ctx, "save product pack", `
		INSERT INTO product_packs (sku, level, gtin, retired, version) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (sku, level, gtin) DO UPDATE SET retired=$4, version=$5
		WHERE product_packs.version < $5`, p.SKU, p.Level, p.GTIN, p.Retired, p.Version)
}

// SaveStacking implements ports.ProductFacts.
func (r *ProductCopy) SaveStacking(ctx context.Context, s repository.Stacking) (bool, error) {
	return r.write(ctx, "save product stacking", `
		INSERT INTO product_stacking (sku, level, declared, orientation, max_load_on_top_g, version)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (sku, level) DO UPDATE SET declared=$3, orientation=$4, max_load_on_top_g=$5, version=$6
		WHERE product_stacking.version < $6`, s.SKU, s.Level, s.Declared, s.Orientation, s.MaxLoadOnTopG, s.Version)
}

// SaveClassification implements ports.ProductFacts.
func (r *ProductCopy) SaveClassification(ctx context.Context, c repository.Classification) (bool, error) {
	tags := c.HandlingTags
	if tags == nil {
		tags = []string{}
	}
	return r.write(ctx, "save product classification", `
		INSERT INTO product_classifications (sku, handling_tags, temperature_class, dot_hazard_class, version)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (sku) DO UPDATE SET handling_tags=$2, temperature_class=$3, dot_hazard_class=$4, version=$5
		WHERE product_classifications.version < $5`, c.SKU, tags, c.TemperatureClass, c.DOTHazardClass, c.Version)
}

func (r *ProductCopy) write(ctx context.Context, what, sql string, args ...any) (bool, error) {
	tag, err := queryFor(ctx, r.pool).Exec(ctx, sql, args...)
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return tag.RowsAffected() == 1, nil
}
