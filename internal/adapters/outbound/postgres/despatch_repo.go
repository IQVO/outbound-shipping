package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// DespatchAdvices is the Postgres ports.DespatchAdvices.
type DespatchAdvices struct{ pool *pgxpool.Pool }

// NewDespatchAdvices constructs the repository over pool.
func NewDespatchAdvices(pool *pgxpool.Pool) *DespatchAdvices { return &DespatchAdvices{pool: pool} }

type unitRow struct {
	SSCC          string    `json:"sscc"`
	PackageID     string    `json:"package_id"`
	SourceOrderID string    `json:"source_order_id"`
	Lines         []lineRow `json:"lines"`
}

type gapRow struct {
	PackageID string   `json:"package_id"`
	Reasons   []string `json:"reasons"`
}

// ListByLoad implements ports.DespatchAdvices.
func (r *DespatchAdvices) ListByLoad(ctx context.Context, load shared.LoadID) ([]*despatchadvice.Advice, error) {
	rows, err := queryFor(ctx, r.pool).Query(ctx, `
		SELECT load_id, receiver_gln, site_id, trailer_id, departed_at, status, units, gaps, version
		FROM despatch_advices WHERE load_id=$1 ORDER BY receiver_gln`, load)
	if err != nil {
		return nil, fmt.Errorf("query despatch advices: %w", err)
	}
	defer rows.Close()
	var out []*despatchadvice.Advice
	for rows.Next() {
		a, err := scanAdvice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func scanAdvice(row pgx.Row) (*despatchadvice.Advice, error) {
	var (
		p           despatchadvice.RehydrateParams
		units, gaps []byte
	)
	h := &p.Header
	if err := row.Scan(&h.LoadID, &h.ReceiverGLN, &h.Site, &h.TrailerID, &h.DepartedAt,
		&p.Status, &units, &gaps, &p.Version); err != nil {
		return nil, fmt.Errorf("scan despatch advice: %w", err)
	}
	h.DepartedAt = h.DepartedAt.UTC()
	var u []unitRow
	var g []gapRow
	if err := json.Unmarshal(units, &u); err != nil {
		return nil, fmt.Errorf("decode despatch units: %w", err)
	}
	if err := json.Unmarshal(gaps, &g); err != nil {
		return nil, fmt.Errorf("decode despatch gaps: %w", err)
	}
	for _, x := range u {
		p.Units = append(p.Units, despatchadvice.Unit{
			SSCC: x.SSCC, PackageID: shared.PackageID(x.PackageID),
			SourceOrderID: x.SourceOrderID, Lines: fromLineRows(x.Lines),
		})
	}
	for _, x := range g {
		p.Gaps = append(p.Gaps, despatchadvice.Gap{PackageID: shared.PackageID(x.PackageID), Reasons: x.Reasons})
	}
	return despatchadvice.Rehydrate(p)
}

// Save implements ports.DespatchAdvices.
func (r *DespatchAdvices) Save(ctx context.Context, a *despatchadvice.Advice, loadedVersion int64) error {
	units, gaps, err := encodeAdvice(a)
	if err != nil {
		return err
	}
	h := a.Header()
	var tag pgconn.CommandTag
	if loadedVersion == 0 {
		tag, err = queryFor(ctx, r.pool).Exec(ctx, `
			INSERT INTO despatch_advices
			    (load_id, receiver_gln, site_id, trailer_id, departed_at, status, units, gaps, version)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			h.LoadID, h.ReceiverGLN, h.Site, h.TrailerID, h.DepartedAt, a.Status(), units, gaps, a.Version())
	} else {
		tag, err = queryFor(ctx, r.pool).Exec(ctx, `
			UPDATE despatch_advices SET status=$3, units=$4, gaps=$5, version=$6, updated_at=now()
			WHERE load_id=$1 AND receiver_gln=$2 AND version=$7`,
			h.LoadID, h.ReceiverGLN, a.Status(), units, gaps, a.Version(), loadedVersion)
	}
	if err != nil {
		return fmt.Errorf("save despatch advice: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: despatch advice of load %s", repository.ErrConcurrentModification, h.LoadID)
	}
	return nil
}

func encodeAdvice(a *despatchadvice.Advice) (units, gaps []byte, err error) {
	u := []unitRow{}
	for _, x := range a.Units() {
		u = append(u, unitRow{SSCC: x.SSCC, PackageID: string(x.PackageID), SourceOrderID: x.SourceOrderID, Lines: toLineRows(x.Lines)})
	}
	g := []gapRow{}
	for _, x := range a.Gaps() {
		g = append(g, gapRow{PackageID: string(x.PackageID), Reasons: x.Reasons})
	}
	if units, err = json.Marshal(u); err != nil {
		return nil, nil, fmt.Errorf("encode despatch units: %w", err)
	}
	if gaps, err = json.Marshal(g); err != nil {
		return nil, nil, fmt.Errorf("encode despatch gaps: %w", err)
	}
	return units, gaps, nil
}
