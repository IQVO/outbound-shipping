package repository

import "errors"

var (
	// ErrPalletPolicyNotFound: the site has no pallet policy (the feature is
	// off there).
	ErrPalletPolicyNotFound = errors.New("pallet policy not found")
	// ErrPalletPlanNotFound: the load has no pallet build plan.
	ErrPalletPlanNotFound = errors.New("pallet build plan not found")
)

// PackRef names a pack level of a SKU. Retired is set once the GTIN's level
// was end-dated: the GTIN still resolves, its stacking no longer applies.
type PackRef struct {
	SKU     string
	Level   string
	GTIN    string
	Retired bool
	Version int64
}

// Stacking is the declared stacking of a SKU's active pack level. Declared is
// false for the tombstone a retired level leaves behind.
type Stacking struct {
	SKU           string
	Level         string
	Declared      bool
	Orientation   string
	MaxLoadOnTopG int
	Version       int64
}

// Classification is a SKU's handling classification.
type Classification struct {
	SKU              string
	HandlingTags     []string
	TemperatureClass string
	DOTHazardClass   int
	Version          int64
}
