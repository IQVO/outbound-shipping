package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
)

// ReceiverProfiles is the Postgres ports.ReceiverProfiles.
type ReceiverProfiles struct{ pool *pgxpool.Pool }

// NewReceiverProfiles constructs the repository over pool.
func NewReceiverProfiles(pool *pgxpool.Pool) *ReceiverProfiles { return &ReceiverProfiles{pool: pool} }

// Get implements ports.ReceiverProfiles.
func (r *ReceiverProfiles) Get(ctx context.Context, gln string) (receiverprofile.Profile, error) {
	p := receiverprofile.Profile{GLN: gln}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT despatch_advice_required, label_format FROM receiver_profiles WHERE gln=$1`, gln).
		Scan(&p.DespatchAdviceRequired, &p.LabelFormat)
	if errors.Is(err, pgx.ErrNoRows) {
		return receiverprofile.Profile{}, repository.ErrReceiverProfileNotFound
	}
	if err != nil {
		return receiverprofile.Profile{}, fmt.Errorf("get receiver profile: %w", err)
	}
	return p, nil
}

// Save implements ports.ReceiverProfiles.
func (r *ReceiverProfiles) Save(ctx context.Context, p receiverprofile.Profile) error {
	_, err := queryFor(ctx, r.pool).Exec(ctx, `
		INSERT INTO receiver_profiles (gln, despatch_advice_required, label_format)
		VALUES ($1,$2,$3)
		ON CONFLICT (gln) DO UPDATE SET despatch_advice_required=$2, label_format=$3, updated_at=now()`,
		p.GLN, p.DespatchAdviceRequired, p.LabelFormat)
	if err != nil {
		return fmt.Errorf("save receiver profile: %w", err)
	}
	return nil
}

// ShippingInstructions is the Postgres ports.ShippingInstructions.
type ShippingInstructions struct{ pool *pgxpool.Pool }

// NewShippingInstructions constructs the repository over pool.
func NewShippingInstructions(pool *pgxpool.Pool) *ShippingInstructions {
	return &ShippingInstructions{pool: pool}
}

// Get implements ports.ShippingInstructions.
func (r *ShippingInstructions) Get(ctx context.Context, order string) (receiverprofile.Instruction, bool, error) {
	i := receiverprofile.Instruction{SourceOrderID: order}
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT receiver_gln, stop_sequence FROM shipping_instructions WHERE source_order_id=$1`, order).
		Scan(&i.ReceiverGLN, &i.StopSequence)
	if errors.Is(err, pgx.ErrNoRows) {
		return receiverprofile.Instruction{}, false, nil
	}
	if err != nil {
		return receiverprofile.Instruction{}, false, fmt.Errorf("get shipping instruction: %w", err)
	}
	return i, true, nil
}

// Save implements ports.ShippingInstructions.
func (r *ShippingInstructions) Save(ctx context.Context, i receiverprofile.Instruction) error {
	_, err := queryFor(ctx, r.pool).Exec(ctx, `
		INSERT INTO shipping_instructions (source_order_id, receiver_gln, stop_sequence) VALUES ($1,$2,$3)
		ON CONFLICT (source_order_id) DO UPDATE SET receiver_gln=$2, stop_sequence=$3, updated_at=now()`,
		i.SourceOrderID, i.ReceiverGLN, i.StopSequence)
	if err != nil {
		return fmt.Errorf("save shipping instruction: %w", err)
	}
	return nil
}
