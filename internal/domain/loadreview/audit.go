package loadreview

import (
	"strconv"

	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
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
