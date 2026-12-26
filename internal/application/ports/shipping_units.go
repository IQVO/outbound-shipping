package ports

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// SSCCSerials allocates serial references, one never-reused sequence per GS1
// company prefix, starting at 1 and at most max
// (repository.ErrSSCCSerialExhausted beyond it).
type SSCCSerials interface {
	Next(ctx context.Context, prefix string, max int64) (int64, error)
}

// ReceiverProfiles persists receiver profiles by GLN.
type ReceiverProfiles interface {
	// Get returns the profile, or repository.ErrReceiverProfileNotFound.
	Get(ctx context.Context, gln string) (receiverprofile.Profile, error)
	Save(ctx context.Context, p receiverprofile.Profile) error
}

// ShippingInstructions persists the receiver of each source order.
type ShippingInstructions interface {
	// Get returns the order's instruction; false when it has none.
	Get(ctx context.Context, sourceOrderID string) (receiverprofile.Instruction, bool, error)
	Save(ctx context.Context, i receiverprofile.Instruction) error
}

// OrderShipments tells whether any package of a source order has shipped.
type OrderShipments interface {
	OrderShipped(ctx context.Context, sourceOrderID string) (bool, error)
}

// DespatchAdviceReader is the read side of the despatch advices.
type DespatchAdviceReader interface {
	// ListByLoad returns the load's advices ordered by receiver GLN.
	ListByLoad(ctx context.Context, load shared.LoadID) ([]*despatchadvice.Advice, error)
}

// DespatchAdvices persists DespatchAdvice aggregates by (load, receiver).
type DespatchAdvices interface {
	DespatchAdviceReader
	// Save is version-guarded like the other aggregates (loadedVersion 0
	// inserts).
	Save(ctx context.Context, a *despatchadvice.Advice, loadedVersion int64) error
}
