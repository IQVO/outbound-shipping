// Package loadreview holds two pure, deterministic read functions over the
// facts outbound-shipping already holds about one load (ADR 0014):
//
//   - AuditLoad (YF-39) compares the load's bill of lading data with the
//     load's package scans, trailer and carrier, and returns findings, each
//     with a stable code, a severity and the ids of the facts that prove it;
//   - ClosureChecklist (YF-40) lists, in order, what the load still lacks to
//     be closed out, each item met or unmet with the fact that satisfies it.
//
// Both take plain value facts (Facts) and return plain values: no I/O, no
// clock, no randomness, nothing is mutated. The application layer gathers
// the facts from the local copies; this package decides. It performs no
// check the model cannot support: what it cannot check it says so
// (NotChecked) instead of guessing.
package loadreview

import (
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// LoadFacts are the load's own facts.
type LoadFacts struct {
	ID    shared.LoadID
	State outboundload.State
	// Door is the door the appointment assigned ("" before one did).
	Door shared.DoorCode
	// Trailer is the docked trailer attached to the load ("" before docking).
	Trailer shared.TrailerID
	// Appointment is the dock appointment that assigned the door.
	Appointment shared.AppointmentID
	// PackageCount is the loaded package count recorded at close.
	PackageCount int
	// ShortShips are the package ids the close recorded as short-shipped.
	ShortShips []shared.PackageID
}

// PackageFacts are one package of the load as the local store holds it. The
// package's state is the only scan fact the model keeps (LOADED is "scanned
// onto the trailer"); no scan history is stored.
type PackageFacts struct {
	ID      shared.PackageID
	State   shippingpackage.State
	WeightG float64
}

// AppointmentFacts are the carrier the load's dock appointment named, as the
// local appointment copy holds it.
type AppointmentFacts struct {
	ID          shared.AppointmentID
	Carrier     string
	CarrierScac string
}

// BolFacts are the bill of lading of the load. It exists only once the load
// is SHIP_CONFIRMED (the bill is issued at the trailer's departure, ADR 0002).
type BolFacts struct {
	Number       shared.BolNumber
	State        billoflading.State
	Carrier      string
	CarrierScac  string
	Trailer      shared.TrailerID
	Seal         string
	PackageCount int
	TotalWeightG float64
	IssuedAt     time.Time
}

// Facts is everything one review reads. Appointment is nil when the load
// names no appointment or the local copy never saw it; Bol is nil while no
// bill of lading exists for the load.
type Facts struct {
	Load        LoadFacts
	Packages    []PackageFacts
	Appointment *AppointmentFacts
	Bol         *BolFacts
}

// Evidence kinds: what an evidence id names.
const (
	EvidenceLoad         = "load"
	EvidencePackage      = "package"
	EvidenceBillOfLading = "bill_of_lading"
	EvidenceAppointment  = "appointment"
	EvidenceTrailer      = "trailer"
)

// Evidence is one id of a fact that proves a finding or satisfies a checklist
// item.
type Evidence struct {
	Kind string
	ID   string
}

// count returns how many packages are in one of the given states.
func count(pkgs []PackageFacts, states ...shippingpackage.State) int {
	n := 0
	for _, p := range pkgs {
		if inStates(p.State, states) {
			n++
		}
	}
	return n
}

func inStates(s shippingpackage.State, states []shippingpackage.State) bool {
	for _, want := range states {
		if s == want {
			return true
		}
	}
	return false
}

// pick returns the packages that are in one of the given states, in input
// order.
func pick(pkgs []PackageFacts, states ...shippingpackage.State) []PackageFacts {
	var out []PackageFacts
	for _, p := range pkgs {
		if inStates(p.State, states) {
			out = append(out, p)
		}
	}
	return out
}
