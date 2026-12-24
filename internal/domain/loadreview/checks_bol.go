package loadreview

import (
	"fmt"
	"math"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// checkBolPresent: ship-confirm and the bill's issue commit together, so a
// SHIP_CONFIRMED load without a bill is a broken invariant.
func checkBolPresent(f Facts) []Finding {
	if f.Bol != nil {
		return nil
	}
	return []Finding{{
		Code: CodeBolMissing, Severity: SeverityError,
		Message:  "the load is SHIP_CONFIRMED but no bill of lading exists for it",
		Expected: "a bill of lading", Actual: "none",
		Evidence: []Evidence{loadEvidence(f)},
	}}
}

// checkBolNotVoided: a voided bill no longer certifies the shipment (the
// shipment itself is not undone).
func checkBolNotVoided(f Facts) []Finding {
	if f.Bol == nil || f.Bol.State != billoflading.StateVoided {
		return nil
	}
	return []Finding{{
		Code: CodeBolVoided, Severity: SeverityWarning,
		Message:  "the load's bill of lading was voided and no other bill replaces it",
		Expected: string(billoflading.StateIssued), Actual: string(billoflading.StateVoided),
		Evidence: []Evidence{loadEvidence(f), bolEvidence(f)},
	}}
}

// checkBolPackageCount: the bill's certified count against the SHIPPED
// packages.
func checkBolPackageCount(f Facts) []Finding {
	if f.Bol == nil {
		return nil
	}
	shipped := pick(f.Packages, shippingpackage.StateShipped)
	if f.Bol.PackageCount == len(shipped) {
		return nil
	}
	ev, more := packageEvidence(shipped)
	return []Finding{{
		Code: CodeBolPackageCountMismatch, Severity: SeverityError,
		Message:  "the bill of lading certifies a different package count than the packages shipped",
		Expected: itoa(len(shipped)), Actual: itoa(f.Bol.PackageCount),
		Evidence: append([]Evidence{loadEvidence(f), bolEvidence(f)}, ev...), MoreEvidence: more,
	}}
}

// checkBolWeight: the bill's total weight against the sum of the SHIPPED
// packages' weights, within half a gram.
func checkBolWeight(f Facts) []Finding {
	if f.Bol == nil {
		return nil
	}
	shipped := pick(f.Packages, shippingpackage.StateShipped)
	sum := 0.0
	for _, p := range shipped {
		sum += p.WeightG
	}
	if math.Abs(f.Bol.TotalWeightG-sum) <= weightToleranceG {
		return nil
	}
	ev, more := packageEvidence(shipped)
	return []Finding{{
		Code: CodeBolWeightMismatch, Severity: SeverityError,
		Message:  "the bill of lading's total weight differs from the weight of the packages shipped",
		Expected: gramsText(sum), Actual: gramsText(f.Bol.TotalWeightG),
		Evidence: append([]Evidence{loadEvidence(f), bolEvidence(f)}, ev...), MoreEvidence: more,
	}}
}

// checkBolTrailer: the trailer the bill says the load left on against the
// trailer attached to the load.
func checkBolTrailer(f Facts) []Finding {
	if f.Bol == nil || f.Bol.Trailer == f.Load.Trailer {
		return nil
	}
	return []Finding{{
		Code: CodeBolTrailerMismatch, Severity: SeverityError,
		Message:  "the bill of lading names a different trailer than the one attached to the load",
		Expected: string(f.Load.Trailer), Actual: string(f.Bol.Trailer),
		Evidence: []Evidence{
			loadEvidence(f), bolEvidence(f),
			{EvidenceTrailer, string(f.Load.Trailer)}, {EvidenceTrailer, string(f.Bol.Trailer)},
		},
	}}
}

// checkBolCarrier: the carrier and SCAC on the bill against the load's
// appointment copy. Not compared when the copy is unusable (then
// carrier_unresolved says so).
func checkBolCarrier(f Facts) []Finding {
	if f.Bol == nil || carrierProblem(f) != "" {
		return nil
	}
	if f.Bol.Carrier == f.Appointment.Carrier && f.Bol.CarrierScac == f.Appointment.CarrierScac {
		return nil
	}
	return []Finding{{
		Code: CodeBolCarrierMismatch, Severity: SeverityError,
		Message:  "the bill of lading's carrier differs from the carrier of the load's appointment",
		Expected: carrierText(f.Appointment.Carrier, f.Appointment.CarrierScac), Actual: carrierText(f.Bol.Carrier, f.Bol.CarrierScac),
		Evidence: []Evidence{loadEvidence(f), bolEvidence(f), {EvidenceAppointment, string(f.Load.Appointment)}},
	}}
}

func carrierText(carrier, scac string) string { return fmt.Sprintf("%s (%s)", carrier, scac) }
