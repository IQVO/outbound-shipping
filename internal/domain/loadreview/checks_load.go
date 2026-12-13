package loadreview

import (
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// --- the checks --------------------------------------------------------------

// checkTrailerAttached: a CLOSED load with no trailer can never match a
// TrailerDeparted (the departure finds the load by trailer), so it would
// never ship-confirm.
func checkTrailerAttached(f Facts) []Finding {
	if f.Load.Trailer != "" {
		return nil
	}
	return []Finding{{
		Code: CodeTrailerNotAttached, Severity: SeverityError,
		Message:  "the load is CLOSED but no trailer is attached, so neither a TrailerDeparted nor a remembered departure can ever find it to confirm the shipment",
		Expected: "a trailer id", Actual: "none",
		Evidence: []Evidence{loadEvidence(f)},
	}}
}

// carrierProblem says why the appointment copy cannot name the load's
// carrier ("" when it can).
func carrierProblem(f Facts) string {
	if f.Load.Appointment == "" {
		return "the load names no dock appointment, so no carrier is known"
	}
	if f.Appointment == nil {
		return "the local copy of appointment " + string(f.Load.Appointment) + " was never seen, so no carrier is known"
	}
	if f.Appointment.Carrier == "" {
		return "the local copy of appointment " + string(f.Load.Appointment) + " names no carrier"
	}
	return ""
}

// checkCarrierResolved: the bill of lading certifies the carrier of the
// appointment; a CLOSED load without one makes the departure's issue of the
// bill fail (the domain refuses an empty carrier), so it is an error there
// and a warning elsewhere.
func checkCarrierResolved(f Facts) []Finding {
	why := carrierProblem(f)
	if why == "" {
		return nil
	}
	sev := SeverityWarning
	if f.Load.State == outboundload.StateClosed {
		sev = SeverityError
	}
	ev := []Evidence{loadEvidence(f)}
	if f.Load.Appointment != "" {
		ev = append(ev, Evidence{EvidenceAppointment, string(f.Load.Appointment)})
	}
	return []Finding{{
		Code: CodeCarrierUnresolved, Severity: sev, Message: why,
		Expected: "a carrier from the load's appointment copy", Actual: "none", Evidence: ev,
	}}
}

// checkCarrierScac: the appointment named a carrier but no SCAC, so the bill
// carries none. Only meaningful when the carrier itself resolved.
func checkCarrierScac(f Facts) []Finding {
	if carrierProblem(f) != "" || f.Appointment.CarrierScac != "" {
		return nil
	}
	return []Finding{{
		Code: CodeCarrierScacMissing, Severity: SeverityWarning,
		Message:  "the appointment names carrier " + f.Appointment.Carrier + " but no SCAC, so the bill of lading carries none",
		Expected: "a carrier SCAC", Actual: "none",
		Evidence: []Evidence{loadEvidence(f), {EvidenceAppointment, string(f.Load.Appointment)}},
	}}
}

// scannedState is what "scanned onto the trailer" means for the phase: LOADED
// before departure, SHIPPED after it.
func scannedState(s outboundload.State) shippingpackage.State {
	if s == outboundload.StateShipConfirmed {
		return shippingpackage.StateShipped
	}
	return shippingpackage.StateLoaded
}

// checkPackageCount: the count the close recorded against the packages
// actually in the scanned state.
func checkPackageCount(f Facts) []Finding {
	scanned := pick(f.Packages, scannedState(f.Load.State))
	if len(scanned) == f.Load.PackageCount {
		return nil
	}
	ev, more := packageEvidence(scanned)
	return []Finding{{
		Code: CodePackageCountMismatch, Severity: SeverityError,
		Message:  "the load's recorded package count differs from the packages scanned " + string(scannedState(f.Load.State)),
		Expected: itoa(f.Load.PackageCount), Actual: itoa(len(scanned)),
		Evidence: append([]Evidence{loadEvidence(f)}, ev...), MoreEvidence: more,
	}}
}

// checkPackagesOutstanding: packages still EXPECTED or STAGED on the load.
// On a CLOSED load that contradicts the close invariant; while the load is
// open they are work in progress that a departure would flag as missed; after
// departure they are packages left behind.
func checkPackagesOutstanding(f Facts) []Finding {
	out := pick(f.Packages, shippingpackage.StateExpected, shippingpackage.StateStaged)
	if len(out) == 0 {
		return nil
	}
	sev := SeverityWarning
	if f.Load.State == outboundload.StateClosed {
		sev = SeverityError
	}
	ev, more := packageEvidence(out)
	return []Finding{{
		Code: CodePackagesOutstanding, Severity: sev,
		Message:  "packages are still EXPECTED or STAGED and are not on the trailer",
		Expected: "0", Actual: itoa(len(out)),
		Evidence: append([]Evidence{loadEvidence(f)}, ev...), MoreEvidence: more,
	}}
}

// checkLoadedNotShipped: after ship-confirm every LOADED package must have
// moved to SHIPPED; a LOADED one is a crash between the package saves.
func checkLoadedNotShipped(f Facts) []Finding {
	left := pick(f.Packages, shippingpackage.StateLoaded)
	if len(left) == 0 {
		return nil
	}
	ev, more := packageEvidence(left)
	return []Finding{{
		Code: CodePackageLoadedNotShipped, Severity: SeverityError,
		Message:  "the load is SHIP_CONFIRMED but packages are still LOADED, not SHIPPED",
		Expected: "0", Actual: itoa(len(left)),
		Evidence: append([]Evidence{loadEvidence(f)}, ev...), MoreEvidence: more,
	}}
}

// checkShortShips: the short-ships the close recorded on the load must be
// exactly the SHORT_SHIPPED packages of the load.
func checkShortShips(f Facts) []Finding {
	recorded := map[shared.PackageID]bool{}
	for _, id := range f.Load.ShortShips {
		recorded[id] = true
	}
	state := map[shared.PackageID]shippingpackage.State{}
	for _, p := range f.Packages {
		state[p.ID] = p.State
	}
	var bad []Evidence
	for _, id := range f.Load.ShortShips { // recorded, but the package is not SHORT_SHIPPED (or not on the load)
		if state[id] != shippingpackage.StateShortShipped {
			bad = append(bad, Evidence{EvidencePackage, string(id)})
		}
	}
	for _, p := range f.Packages { // SHORT_SHIPPED, but the load did not record it
		if p.State == shippingpackage.StateShortShipped && !recorded[p.ID] {
			bad = append(bad, Evidence{EvidencePackage, string(p.ID)})
		}
	}
	if len(bad) == 0 {
		return nil
	}
	bad, more := capEvidence(bad)
	return []Finding{{
		Code: CodeShortShipMismatch, Severity: SeverityError,
		Message:  "the load's recorded short-ships and its SHORT_SHIPPED packages disagree",
		Expected: itoa(len(f.Load.ShortShips)), Actual: itoa(count(f.Packages, shippingpackage.StateShortShipped)),
		Evidence: append([]Evidence{loadEvidence(f)}, bad...), MoreEvidence: more,
	}}
}

// checkWeightsPresent: a package without a manifested weight adds nothing to
// the bill's total weight, which then understates the load.
func checkWeightsPresent(f Facts) []Finding {
	var light []PackageFacts
	for _, p := range pick(f.Packages, scannedState(f.Load.State)) {
		if p.WeightG <= 0 {
			light = append(light, p)
		}
	}
	if len(light) == 0 {
		return nil
	}
	ev, more := packageEvidence(light)
	return []Finding{{
		Code: CodePackageWeightMissing, Severity: SeverityWarning,
		Message:  "packages on the trailer carry no manifested weight, so the bill of lading's total weight understates the load",
		Expected: "0", Actual: itoa(len(light)),
		Evidence: append([]Evidence{loadEvidence(f)}, ev...), MoreEvidence: more,
	}}
}
