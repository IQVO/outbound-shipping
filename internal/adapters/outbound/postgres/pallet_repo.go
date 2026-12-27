package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// PalletPolicies is the Postgres ports.PalletPolicies.
type PalletPolicies struct{ pool *pgxpool.Pool }

// NewPalletPolicies constructs the repository over pool.
func NewPalletPolicies(pool *pgxpool.Pool) *PalletPolicies { return &PalletPolicies{pool: pool} }

// Get implements ports.PalletPolicies.
func (r *PalletPolicies) Get(ctx context.Context, site shared.SiteID) (palletpolicy.Policy, error) {
	p := palletpolicy.Policy{Site: site}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT base_length_mm, base_width_mm, max_height_mm, max_gross_weight_g,
		       pallet_tare_g, default_max_load_on_top_g
		FROM pallet_policies WHERE site_id=$1`, site).
		Scan(&p.BaseLengthMM, &p.BaseWidthMM, &p.MaxHeightMM, &p.MaxGrossWeightG, &p.PalletTareG, &p.DefaultMaxLoadOnTopG)
	if errors.Is(err, pgx.ErrNoRows) {
		return palletpolicy.Policy{}, repository.ErrPalletPolicyNotFound
	}
	if err != nil {
		return palletpolicy.Policy{}, fmt.Errorf("get pallet policy: %w", err)
	}
	return p, nil
}

// Save implements ports.PalletPolicies.
func (r *PalletPolicies) Save(ctx context.Context, p palletpolicy.Policy) error {
	_, err := queryFor(ctx, r.pool).Exec(ctx, `
		INSERT INTO pallet_policies (site_id, base_length_mm, base_width_mm, max_height_mm,
		    max_gross_weight_g, pallet_tare_g, default_max_load_on_top_g)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (site_id) DO UPDATE SET base_length_mm=$2, base_width_mm=$3, max_height_mm=$4,
		    max_gross_weight_g=$5, pallet_tare_g=$6, default_max_load_on_top_g=$7, updated_at=now()`,
		p.Site, p.BaseLengthMM, p.BaseWidthMM, p.MaxHeightMM, p.MaxGrossWeightG, p.PalletTareG, p.DefaultMaxLoadOnTopG)
	if err != nil {
		return fmt.Errorf("save pallet policy: %w", err)
	}
	return nil
}

// PalletPlans is the Postgres ports.PalletPlans.
type PalletPlans struct{ pool *pgxpool.Pool }

// NewPalletPlans constructs the repository over pool.
func NewPalletPlans(pool *pgxpool.Pool) *PalletPlans { return &PalletPlans{pool: pool} }

// Latest implements ports.PalletPlans.
func (r *PalletPlans) Latest(ctx context.Context, load shared.LoadID) (palletplan.Plan, error) {
	p := palletplan.Plan{LoadID: load}
	var pallets, unplaced []byte
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT site_id, version, input_revision, planned_at, pallets, unplaced
		FROM pallet_plans WHERE load_id=$1`, load).
		Scan(&p.Site, &p.Version, &p.InputRevision, &p.PlannedAt, &pallets, &unplaced)
	if errors.Is(err, pgx.ErrNoRows) {
		return palletplan.Plan{}, repository.ErrPalletPlanNotFound
	}
	if err != nil {
		return palletplan.Plan{}, fmt.Errorf("get pallet plan: %w", err)
	}
	p.PlannedAt = p.PlannedAt.UTC()
	if err := json.Unmarshal(pallets, &p.Pallets); err != nil {
		return palletplan.Plan{}, fmt.Errorf("decode pallets: %w", err)
	}
	if err := json.Unmarshal(unplaced, &p.Unplaced); err != nil {
		return palletplan.Plan{}, fmt.Errorf("decode unplaced: %w", err)
	}
	return p, nil
}

// Save implements ports.PalletPlans.
func (r *PalletPlans) Save(ctx context.Context, p palletplan.Plan, loadedVersion int64) error {
	pallets, err := json.Marshal(p.Pallets)
	if err != nil {
		return fmt.Errorf("encode pallets: %w", err)
	}
	unplaced, err := json.Marshal(p.Unplaced)
	if err != nil {
		return fmt.Errorf("encode unplaced: %w", err)
	}
	// loadedVersion 0 inserts; ON CONFLICT DO NOTHING keeps the transaction
	// usable when a rival inserted first.
	sql := `INSERT INTO pallet_plans (load_id, site_id, version, input_revision, planned_at, pallets, unplaced)
		VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (load_id) DO NOTHING`
	args := []any{p.LoadID, p.Site, p.Version, p.InputRevision, p.PlannedAt, pallets, unplaced}
	if loadedVersion != 0 {
		sql = `UPDATE pallet_plans SET site_id=$2, version=$3, input_revision=$4, planned_at=$5,
			pallets=$6, unplaced=$7 WHERE load_id=$1 AND version=$8`
		args = append(args, loadedVersion)
	}
	tag, err := queryFor(ctx, r.pool).Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("save pallet plan: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: pallet plan of load %s", repository.ErrConcurrentModification, p.LoadID)
	}
	return nil
}
