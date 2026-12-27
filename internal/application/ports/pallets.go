package ports

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// PalletPolicies persists one pallet policy per site.
type PalletPolicies interface {
	// Get returns the policy, or repository.ErrPalletPolicyNotFound.
	Get(ctx context.Context, site shared.SiteID) (palletpolicy.Policy, error)
	Save(ctx context.Context, p palletpolicy.Policy) error
}

// PalletPlanReader is the read side of the pallet build plans.
type PalletPlanReader interface {
	// Latest returns the load's plan, or repository.ErrPalletPlanNotFound.
	Latest(ctx context.Context, load shared.LoadID) (palletplan.Plan, error)
}

// PalletPlans persists the latest pallet build plan of each load.
type PalletPlans interface {
	PalletPlanReader
	// Save replaces the load's plan, guarded by the version the caller loaded
	// (0 inserts); repository.ErrConcurrentModification otherwise.
	Save(ctx context.Context, p palletplan.Plan, loadedVersion int64) error
}

// ProductFactReader reads the local copy of product-master's facts.
type ProductFactReader interface {
	// PackByGTIN returns the pack level a GTIN names, retired ones included.
	PackByGTIN(ctx context.Context, gtin string) (repository.PackRef, bool, error)
	// Stacking returns the stored stacking of (sku, level).
	Stacking(ctx context.Context, sku, level string) (repository.Stacking, bool, error)
	// Classification returns the stored classification of a SKU.
	Classification(ctx context.Context, sku string) (repository.Classification, bool, error)
}

// ProductFacts writes the local copy. Every write is version-guarded: a fact
// older than, or equal to, the stored one changes nothing and answers false.
type ProductFacts interface {
	ProductFactReader
	// SavePack upserts one (sku, level, gtin).
	SavePack(ctx context.Context, p repository.PackRef) (bool, error)
	SaveStacking(ctx context.Context, s repository.Stacking) (bool, error)
	SaveClassification(ctx context.Context, c repository.Classification) (bool, error)
}
