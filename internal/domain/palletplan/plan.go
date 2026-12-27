// Package palletplan builds advisory pallet build plans over a load's shipping
// units (ADR 0020). It is deterministic and greedy: no optimality claim, no
// stability claim and no trailer weight compliance.
package palletplan

import (
	"slices"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Reason says why a package is on no pallet.
type Reason string

// The unplaced reasons.
const (
	ReasonNoDimensions Reason = "NO_DIMENSIONS"
	ReasonTooLarge     Reason = "TOO_LARGE"
	ReasonTooHeavy     Reason = "TOO_HEAVY"
)

// Item is one shipping unit to be placed, with everything the plan needs
// already resolved from local copies.
type Item struct {
	PackageID shared.PackageID
	// Stop is the typed stop sequence (0 = none, which is stop 1).
	Stop     int
	Receiver string
	// TemperatureClass "" is Ambient.
	TemperatureClass string
	// DOTClass 0 is no hazard class.
	DOTClass   int
	Classified bool
	// LengthMM, WidthMM and HeightMM are 0 when the unit has no dimensions.
	LengthMM int
	WidthMM  int
	HeightMM int
	WeightG  int
	// MaxLoadOnTopG is what may rest on the unit (0 = nothing).
	MaxLoadOnTopG int
}

// Pallet is one planned pallet. WeightG is the gross weight (tare included)
// and HeightMM the height of the stacked units.
type Pallet struct {
	Sequence     int
	StopSequence int
	HeightMM     int
	WeightG      int
	PackageIDs   []shared.PackageID
	// Unclassified are the units placed as general goods for want of a
	// product classification.
	Unclassified []shared.PackageID
}

// Unplaced is a package on no pallet.
type Unplaced struct {
	PackageID shared.PackageID
	Reason    Reason
}

// Plan is the latest pallet build plan of one load. Version is 1 for the first
// plan and +1 per rebuild; InputRevision identifies the inputs it was built
// from.
type Plan struct {
	LoadID        shared.LoadID
	Site          shared.SiteID
	Version       int64
	InputRevision string
	PlannedAt     time.Time
	Pallets       []Pallet
	Unplaced      []Unplaced
}

// Planned is the PalletBuildPlanned fact.
type Planned struct {
	LoadID   shared.LoadID
	Site     shared.SiteID
	Pallets  []Pallet
	Unplaced []Unplaced
	Version  int64
	At       time.Time
}

// Event returns the fact of this plan.
func (p Plan) Event() Planned {
	return Planned{
		LoadID: p.LoadID, Site: p.Site, Pallets: slices.Clone(p.Pallets),
		Unplaced: slices.Clone(p.Unplaced), Version: p.Version, At: p.PlannedAt,
	}
}
