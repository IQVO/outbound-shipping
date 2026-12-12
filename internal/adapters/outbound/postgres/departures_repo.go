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

// Departures is the pgxpool-backed ports.DepartureCopy over the
// trailer_departures table (ADR 0015).
type Departures struct {
	pool *pgxpool.Pool
}

// NewDepartures constructs a Departures copy over pool.
func NewDepartures(pool *pgxpool.Pool) *Departures { return &Departures{pool: pool} }

// Record implements ports.DepartureCopy: idempotent per
// (site, trailer, departed_at), so a re-recorded fact (a re-delivery under
// another CloudEvents id) keeps the first row and its consumed_at.
func (d *Departures) Record(ctx context.Context, f repository.DepartureFact) error {
	_, err := queryFor(ctx, d.pool).Exec(ctx, `
		INSERT INTO trailer_departures
		    (site_id, trailer_id, departed_at, seal_number, event_id)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (site_id, trailer_id, departed_at) DO NOTHING`,
		f.Site, f.TrailerID, f.DepartedAt.UTC(), f.SealNumber, f.EventID)
	if err != nil {
		return fmt.Errorf("record departure of %s: %w", f.TrailerID, err)
	}
	return nil
}

// Latest implements ports.DepartureCopy.
func (d *Departures) Latest(ctx context.Context, site shared.SiteID, trailer shared.TrailerID) (repository.DepartureFact, bool, error) {
	var (
		f        repository.DepartureFact
		consumed *time.Time
	)
	err := queryFor(ctx, d.pool).QueryRow(ctx, `
		SELECT site_id, trailer_id, departed_at, seal_number, event_id, consumed_at
		FROM trailer_departures
		WHERE site_id = $1 AND trailer_id = $2
		ORDER BY departed_at DESC LIMIT 1`, site, trailer).
		Scan(&f.Site, &f.TrailerID, &f.DepartedAt, &f.SealNumber, &f.EventID, &consumed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repository.DepartureFact{}, false, nil
		}
		return repository.DepartureFact{}, false, fmt.Errorf("scan latest departure of %s: %w", trailer, err)
	}
	f.DepartedAt = f.DepartedAt.UTC()
	if consumed != nil {
		f.ConsumedAt = consumed.UTC()
	}
	return f, true, nil
}

// MarkConsumed implements ports.DepartureCopy.
func (d *Departures) MarkConsumed(ctx context.Context, f repository.DepartureFact, at time.Time) error {
	_, err := queryFor(ctx, d.pool).Exec(ctx, `
		UPDATE trailer_departures SET consumed_at = $4
		WHERE site_id = $1 AND trailer_id = $2 AND departed_at = $3
		  AND consumed_at IS NULL`,
		f.Site, f.TrailerID, f.DepartedAt.UTC(), at.UTC())
	if err != nil {
		return fmt.Errorf("consume departure of %s: %w", f.TrailerID, err)
	}
	return nil
}
