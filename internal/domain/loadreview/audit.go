package loadreview

import (
	"fmt"
	"math"
	"strconv"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Severity ranks a finding. An error blocks (the departure would be refused
// or the document contradicts the facts); a warning needs a human look.
type Severity string

// The severities.
const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Phase says which side of ship-confirm the audit ran on.
type Phase string

// The phases. Before ship-confirm no bill of lading exists (ADR 0002), so the
// audit checks the facts the bill will be built from; after it, the issued
// bill is compared with the facts.
const (
	PhasePreDeparture  Phase = "pre_departure"
	PhasePostDeparture Phase = "post_departure"
	PhaseNotApplicable Phase = "not_applicable"
)

// Verdict is the audit's one-word answer.
type Verdict string

// The verdicts.
const (
	VerdictConsistent    Verdict = "consistent"     // no finding
	VerdictReview        Verdict = "review"         // warnings only
	VerdictInconsistent  Verdict = "inconsistent"   // at least one error
	VerdictNotApplicable Verdict = "not_applicable" // a CANCELLED load ships nothing
)

// The finding codes: stable identifiers an agent can branch on.
const (
	CodeTrailerNotAttached      = "trailer_not_attached"
	CodeCarrierUnresolved       = "carrier_unresolved"
	CodeCarrierScacMissing      = "carrier_scac_missing"
	CodePackageCountMismatch    = "package_count_mismatch"
	CodePackagesOutstanding     = "packages_outstanding"
	CodePackageLoadedNotShipped = "package_loaded_not_shipped"
	CodeShortShipMismatch       = "short_ship_mismatch"
	CodePackageWeightMissing    = "package_weight_missing"
	CodeBolMissing              = "bol_missing"
	CodeBolVoided               = "bol_voided"
	CodeBolPackageCountMismatch = "bol_package_count_mismatch"
	CodeBolWeightMismatch       = "bol_weight_mismatch"
	CodeBolTrailerMismatch      = "bol_trailer_mismatch"
	CodeBolCarrierMismatch      = "bol_carrier_mismatch"
)

// The checks the model cannot support, by code (NotChecked entries).
const (
	NotCheckedAll           = "all"
	NotCheckedSeal          = "seal_reference"
	NotCheckedHazmat        = "hazmat_flag"
	NotCheckedBolComparison = "bill_of_lading_comparison"
)

// MaxEvidencePackages caps the package ids one finding cites; the rest are
// counted in Finding.MoreEvidence.
const MaxEvidencePackages = 25

// weightToleranceG is the gram difference below which a bill's total weight
// still equals the packages' sum (weights are float grams).
const weightToleranceG = 0.5

// Finding is one inconsistency the audit found.
type Finding struct {
	Code     string
	Severity Severity
	Message  string
	// Expected and Actual are the two sides compared, as text.
	Expected string
	Actual   string
	// Evidence are the ids of the facts that prove it; package ids are
	// capped at MaxEvidencePackages and MoreEvidence counts the rest.
	Evidence     []Evidence
	MoreEvidence int
}

// NotChecked names a check the audit did not run, and why.
type NotChecked struct {
	Code   string
	Reason string
}

// Audit is the result of AuditLoad.
type Audit struct {
	LoadID   shared.LoadID
	State    outboundload.State
	Phase    Phase
	Verdict  Verdict
	Findings []Finding
	// Checked lists the codes of the checks that ran, so "no finding" is
	// distinguishable from "nothing was looked at".
	Checked    []string
	NotChecked []NotChecked
}

// check is one entry of the check table: where it applies and what it finds.
type check struct {
	code string
	// applies reports whether the check runs for the load's state.
	applies func(outboundload.State) bool
	run     func(Facts) []Finding
}

func closedOnly(s outboundload.State) bool { return s == outboundload.StateClosed }

func closedOrConfirmed(s outboundload.State) bool {
	return s == outboundload.StateClosed || s == outboundload.StateShipConfirmed
}

func anyOpenOrDone(s outboundload.State) bool { return s != outboundload.StateCancelled }

func confirmedOnly(s outboundload.State) bool { return s == outboundload.StateShipConfirmed }

// checks is the ordered check table. Findings come out in this order.
var checks = []check{
	{CodeTrailerNotAttached, closedOnly, checkTrailerAttached},
	{CodeCarrierUnresolved, anyOpenOrDone, checkCarrierResolved},
	{CodeCarrierScacMissing, closedOrConfirmed, checkCarrierScac},
	{CodePackageCountMismatch, closedOrConfirmed, checkPackageCount},
	{CodePackagesOutstanding, anyOpenOrDone, checkPackagesOutstanding},
	{CodePackageLoadedNotShipped, confirmedOnly, checkLoadedNotShipped},
	{CodeShortShipMismatch, closedOrConfirmed, checkShortShips},
	{CodePackageWeightMissing, closedOrConfirmed, checkWeightsPresent},
	{CodeBolMissing, confirmedOnly, checkBolPresent},
	{CodeBolVoided, confirmedOnly, checkBolNotVoided},
	{CodeBolPackageCountMismatch, confirmedOnly, checkBolPackageCount},
	{CodeBolWeightMismatch, confirmedOnly, checkBolWeight},
	{CodeBolTrailerMismatch, confirmedOnly, checkBolTrailer},
	{CodeBolCarrierMismatch, confirmedOnly, checkBolCarrier},
}

// AuditLoad runs every check that applies to the load's state over the facts
// and returns the findings in check-table order. It is pure: the same facts
// always give the same Audit, and the facts are not modified.
func AuditLoad(f Facts) Audit {
	a := Audit{LoadID: f.Load.ID, State: f.Load.State}
	switch f.Load.State {
	case outboundload.StateCancelled:
		a.Phase, a.Verdict = PhaseNotApplicable, VerdictNotApplicable
		a.NotChecked = []NotChecked{{NotCheckedAll, "the load is CANCELLED: nothing ships on it, so there is nothing to audit"}}
		return a
	case outboundload.StateShipConfirmed:
		a.Phase = PhasePostDeparture
	default:
		a.Phase = PhasePreDeparture
	}
	for _, c := range checks {
		if !c.applies(f.Load.State) {
			continue
		}
		a.Checked = append(a.Checked, c.code)
		a.Findings = append(a.Findings, c.run(f)...)
	}
	a.Verdict = verdictOf(a.Findings)
	a.NotChecked = notChecked(a.Phase)
	return a
}

func verdictOf(fs []Finding) Verdict {
	v := VerdictConsistent
	for _, f := range fs {
		if f.Severity == SeverityError {
			return VerdictInconsistent
		}
		v = VerdictReview
	}
	return v
}

// notChecked is the static list of checks the model cannot support.
func notChecked(p Phase) []NotChecked {
	out := []NotChecked{
		{NotCheckedSeal, "the seal is first held when yard-management's TrailerDeparted arrives and lives only on the bill of lading, which cannot be issued or rehydrated without one; there is no local seal copy to compare it with"},
		{NotCheckedHazmat, "no package, load or bill of lading carries a hazmat attribute (PackageManifested has source_order_id, cpt and weight_g only, ADR 0003), so there is nothing to compare"},
	}
	if p == PhasePreDeparture {
		out = append(out, NotChecked{NotCheckedBolComparison, "no bill of lading exists before ship-confirm (ADR 0002); the audit checked the facts the bill will be built from"})
	}
	return out
}

// --- evidence helpers --------------------------------------------------------

func loadEvidence(f Facts) Evidence { return Evidence{EvidenceLoad, string(f.Load.ID)} }

func bolEvidence(f Facts) Evidence { return Evidence{EvidenceBillOfLading, string(f.Bol.Number)} }

// packageEvidence cites up to MaxEvidencePackages packages and reports how
// many more were left out.
func packageEvidence(pkgs []PackageFacts) (ev []Evidence, more int) {
	for _, p := range pkgs {
		ev = append(ev, Evidence{EvidencePackage, string(p.ID)})
	}
	return capEvidence(ev)
}

// capEvidence keeps the first MaxEvidencePackages entries and counts the rest.
func capEvidence(ev []Evidence) (kept []Evidence, more int) {
	kept = ev[:min(len(ev), MaxEvidencePackages)]
	return kept, len(ev) - len(kept)
}

func itoa(n int) string { return strconv.Itoa(n) }

func gramsText(g float64) string { return strconv.FormatFloat(g, 'f', -1, 64) }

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
		Message:  "the load is CLOSED but no trailer is attached, so a TrailerDeparted can never find it to confirm the shipment",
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
