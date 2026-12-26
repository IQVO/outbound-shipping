package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
)

// SSCCSerials is the Postgres ports.SSCCSerials: one SEQUENCE per GS1 company
// prefix. nextval is not transactional, so a serial is never given twice.
type SSCCSerials struct {
	pool *pgxpool.Pool
}

// NewSSCCSerials constructs the allocator over pool.
func NewSSCCSerials(pool *pgxpool.Pool) *SSCCSerials { return &SSCCSerials{pool: pool} }

const (
	sequenceLimitReached = "2200H"
	// ssccSequenceLock serialises the creation of a sequence across
	// replicas: CREATE SEQUENCE IF NOT EXISTS is not race-free on its own.
	ssccSequenceLock = 7249117002
)

// Next implements ports.SSCCSerials.
func (s *SSCCSerials) Next(ctx context.Context, prefix string, max int64) (int64, error) {
	// The name is an identifier, so it cannot be a bind parameter: the
	// prefix is accepted only when it is all digits.
	if _, err := strconv.ParseUint(prefix, 10, 64); err != nil {
		return 0, fmt.Errorf("sscc sequence: the company prefix is not numeric")
	}
	name := pgx.Identifier{"sscc_serial_" + prefix}.Sanitize()
	var serial int64
	err := inTx(ctx, s.pool, func(q querier) error {
		if err := ensureSequence(ctx, q, name, max); err != nil {
			return err
		}
		return q.QueryRow(ctx, `SELECT nextval($1::regclass)`, name).Scan(&serial)
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == sequenceLimitReached {
		return 0, repository.ErrSSCCSerialExhausted
	}
	if err != nil {
		return 0, fmt.Errorf("next sscc serial: %w", err)
	}
	return serial, nil
}

func ensureSequence(ctx context.Context, q querier, name string, max int64) error {
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(ssccSequenceLock)); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `CREATE SEQUENCE IF NOT EXISTS `+name+` MAXVALUE `+strconv.FormatInt(max, 10))
	return err
}
