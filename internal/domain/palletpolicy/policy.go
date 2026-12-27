// Package palletpolicy is a site's pallet build policy (ADR 0020). A site
// without one plans no pallets: the feature is off by default.
package palletpolicy

import (
	"errors"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// ErrInvalidPolicy is returned for a policy outside its bounds.
var ErrInvalidPolicy = errors.New("palletpolicy: invalid pallet policy")

const (
	// MaxDimensionMM bounds every length of a policy.
	MaxDimensionMM = 20_000
	// MaxWeightG bounds every weight of a policy.
	MaxWeightG = 100_000_000
)

// Policy is one site's pallet limits. MaxHeightMM is the height of the stacked
// cases (the pallet deck is not counted); MaxGrossWeightG includes the pallet
// tare. DefaultMaxLoadOnTopG is what a pack with no stacking declaration may
// carry (0 = nothing on top).
type Policy struct {
	Site                 shared.SiteID
	BaseLengthMM         int
	BaseWidthMM          int
	MaxHeightMM          int
	MaxGrossWeightG      int
	PalletTareG          int
	DefaultMaxLoadOnTopG int
}

// New validates a policy.
func New(p Policy) (Policy, error) {
	for _, mm := range []int{p.BaseLengthMM, p.BaseWidthMM, p.MaxHeightMM} {
		if mm < 1 || mm > MaxDimensionMM {
			return Policy{}, ErrInvalidPolicy
		}
	}
	if p.Site == "" || p.PalletTareG < 0 || p.MaxGrossWeightG <= p.PalletTareG || p.MaxGrossWeightG > MaxWeightG {
		return Policy{}, ErrInvalidPolicy
	}
	if p.DefaultMaxLoadOnTopG < 0 || p.DefaultMaxLoadOnTopG > MaxWeightG {
		return Policy{}, ErrInvalidPolicy
	}
	return p, nil
}
