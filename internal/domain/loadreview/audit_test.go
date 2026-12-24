package loadreview

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

var departed = time.Date(2026, 12, 2, 18, 10, 0, 0, time.UTC)

// pkgs returns n packages of the given state, ids p1..pn, 100 g each.
func pkgs(state shippingpackage.State, n int) []PackageFacts {
	out := make([]PackageFacts, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, PackageFacts{ID: shared.PackageID(fmt.Sprintf("p%d", i)), State: state, WeightG: 100})
	}
	return out
}

func appointment() *AppointmentFacts {
	return &AppointmentFacts{ID: "APT-3", Carrier: "Acme Freight", CarrierScac: "ACME"}
}

// closedLoad is a consistent CLOSED load: door, trailer and appointment set,
// two packages loaded, the appointment copy naming a carrier and SCAC.
func closedLoad() Facts {
	return Facts{
		Load: LoadFacts{
			ID: "load-1", State: outboundload.StateClosed, Door: "D-07", Trailer: "TRL-9",
			Appointment: "APT-3", PackageCount: 2,
		},
		Packages:    pkgs(shippingpackage.StateLoaded, 2),
		Appointment: appointment(),
	}
}

func goodBol() *BolFacts {
	return &BolFacts{
		Number: "BOL-1", State: billoflading.StateIssued, Carrier: "Acme Freight", CarrierScac: "ACME",
		Trailer: "TRL-9", Seal: "SEAL-77", PackageCount: 2, TotalWeightG: 200, IssuedAt: departed,
	}
}

// confirmedLoad is a consistent SHIP_CONFIRMED load with its issued bill.
func confirmedLoad() Facts {
	f := closedLoad()
	f.Load.State = outboundload.StateShipConfirmed
	f.Packages = pkgs(shippingpackage.StateShipped, 2)
	f.Bol = goodBol()
	return f
}

func codesOf(a Audit) []string {
	out := make([]string, 0, len(a.Findings))
	for _, f := range a.Findings {
		out = append(out, f.Code)
	}
	return out
}

func finding(t *testing.T, a Audit, code string) Finding {
	t.Helper()
	for _, f := range a.Findings {
		if f.Code == code {
			return f
		}
	}
	t.Fatalf("no finding %q in %v", code, codesOf(a))
	return Finding{}
}

func hasEvidence(f Finding, kind, id string) bool {
	return slices.Contains(f.Evidence, Evidence{Kind: kind, ID: id})
}

func wantOnly(t *testing.T, a Audit, want ...string) {
	t.Helper()
	got := codesOf(a)
	slices.Sort(got)
	w := slices.Clone(want)
	slices.Sort(w)
	if !slices.Equal(got, w) {
		t.Fatalf("findings = %v, want %v", got, w)
	}
}

func TestAuditConsistentClosedLoadHasNoFinding(t *testing.T) {
	a := AuditLoad(closedLoad())
	wantOnly(t, a)
	if a.Phase != PhasePreDeparture || a.Verdict != VerdictConsistent {
		t.Fatalf("phase/verdict = %s/%s, want pre_departure/consistent", a.Phase, a.Verdict)
	}
	if a.LoadID != "load-1" || a.State != outboundload.StateClosed {
		t.Fatalf("identity = %s/%s", a.LoadID, a.State)
	}
}

func TestAuditConsistentConfirmedLoadHasNoFinding(t *testing.T) {
	a := AuditLoad(confirmedLoad())
	wantOnly(t, a)
	if a.Phase != PhasePostDeparture || a.Verdict != VerdictConsistent {
		t.Fatalf("phase/verdict = %s/%s, want post_departure/consistent", a.Phase, a.Verdict)
	}
}

func TestAuditCancelledLoadIsNotApplicable(t *testing.T) {
	f := closedLoad()
	f.Load.State = outboundload.StateCancelled
	f.Packages = nil
	a := AuditLoad(f)
	if a.Phase != PhaseNotApplicable || a.Verdict != VerdictNotApplicable || len(a.Findings) != 0 || len(a.Checked) != 0 {
		t.Fatalf("cancelled audit = %+v", a)
	}
	if len(a.NotChecked) != 1 || a.NotChecked[0].Code != "all" {
		t.Fatalf("NotChecked = %+v, want the single all entry", a.NotChecked)
	}
}

func TestAuditPhaseByState(t *testing.T) {
	for _, tc := range []struct {
		state outboundload.State
		want  Phase
	}{
		{outboundload.StatePlanned, PhasePreDeparture},
		{outboundload.StateLoading, PhasePreDeparture},
		{outboundload.StateClosed, PhasePreDeparture},
		{outboundload.StateShipConfirmed, PhasePostDeparture},
		{outboundload.StateCancelled, PhaseNotApplicable},
	} {
		f := Facts{Load: LoadFacts{ID: "l", State: tc.state}}
		if got := AuditLoad(f).Phase; got != tc.want {
			t.Errorf("state %s: phase = %s, want %s", tc.state, got, tc.want)
		}
	}
}

func TestAuditPackageCountMismatch(t *testing.T) {
	f := closedLoad()
	f.Load.PackageCount = 3 // the close recorded 3, only 2 are scanned LOADED
	a := AuditLoad(f)
	wantOnly(t, a, CodePackageCountMismatch)
	fd := finding(t, a, CodePackageCountMismatch)
	if fd.Severity != SeverityError || fd.Expected != "3" || fd.Actual != "2" {
		t.Fatalf("finding = %+v", fd)
	}
	if !hasEvidence(fd, EvidenceLoad, "load-1") || !hasEvidence(fd, EvidencePackage, "p1") || !hasEvidence(fd, EvidencePackage, "p2") {
		t.Fatalf("evidence = %+v, want the load and the scanned packages", fd.Evidence)
	}
	if a.Verdict != VerdictInconsistent {
		t.Fatalf("verdict = %s", a.Verdict)
	}
}

func TestAuditPackageCountMismatchOtherDirection(t *testing.T) {
	f := closedLoad()
	f.Load.PackageCount = 1
	wantOnly(t, AuditLoad(f), CodePackageCountMismatch)
}

func TestAuditPackageCountOnlyChecksClosedAndConfirmed(t *testing.T) {
	for _, st := range []outboundload.State{outboundload.StatePlanned, outboundload.StateLoading} {
		f := closedLoad()
		f.Load.State = st
		f.Load.PackageCount = 0 // the count is recorded at close
		wantOnly(t, AuditLoad(f))
	}
}

func TestAuditPackageCountAfterConfirmUsesShipped(t *testing.T) {
	f := confirmedLoad()
	f.Load.PackageCount = 3
	wantOnly(t, AuditLoad(f), CodePackageCountMismatch)
}

func TestAuditPackagesOutstanding(t *testing.T) {
	for _, tc := range []struct {
		state outboundload.State
		sev   Severity
	}{
		{outboundload.StateClosed, SeverityError},
		{outboundload.StateLoading, SeverityWarning},
		{outboundload.StatePlanned, SeverityWarning},
	} {
		f := closedLoad()
		f.Load.State = tc.state
		f.Load.PackageCount = 1
		f.Packages = []PackageFacts{
			{ID: "p1", State: shippingpackage.StateLoaded, WeightG: 100},
			{ID: "p2", State: shippingpackage.StateStaged, WeightG: 100},
			{ID: "p3", State: shippingpackage.StateExpected, WeightG: 100},
		}
		a := AuditLoad(f)
		fd := finding(t, a, CodePackagesOutstanding)
		if fd.Severity != tc.sev {
			t.Errorf("state %s: severity = %s, want %s", tc.state, fd.Severity, tc.sev)
		}
		if fd.Actual != "2" || !hasEvidence(fd, EvidencePackage, "p2") || !hasEvidence(fd, EvidencePackage, "p3") || hasEvidence(fd, EvidencePackage, "p1") {
			t.Errorf("state %s: finding = %+v", tc.state, fd)
		}
	}
}

func TestAuditPackagesOutstandingAfterConfirmIsAWarning(t *testing.T) {
	f := confirmedLoad()
	f.Packages = append(f.Packages, PackageFacts{ID: "p3", State: shippingpackage.StateStaged, WeightG: 5})
	a := AuditLoad(f)
	wantOnly(t, a, CodePackagesOutstanding)
	if finding(t, a, CodePackagesOutstanding).Severity != SeverityWarning || a.Verdict != VerdictReview {
		t.Fatalf("a left-behind package after departure is a warning: %+v verdict %s", a.Findings, a.Verdict)
	}
}

func TestAuditLoadedNotShippedAfterConfirm(t *testing.T) {
	f := confirmedLoad()
	f.Packages[1].State = shippingpackage.StateLoaded
	f.Bol.PackageCount = 1
	f.Bol.TotalWeightG = 100
	f.Load.PackageCount = 1
	a := AuditLoad(f)
	wantOnly(t, a, CodePackageLoadedNotShipped)
	fd := finding(t, a, CodePackageLoadedNotShipped)
	if fd.Severity != SeverityError || !hasEvidence(fd, EvidencePackage, "p2") {
		t.Fatalf("finding = %+v", fd)
	}
}

func TestAuditLoadedPackagesBeforeDepartureAreNotFlaggedAsNotShipped(t *testing.T) {
	wantOnly(t, AuditLoad(closedLoad()))
}

func TestAuditShortShipMismatch(t *testing.T) {
	// recorded on the load but the package is not SHORT_SHIPPED
	f := closedLoad()
	f.Load.ShortShips = []shared.PackageID{"p2"}
	f.Load.PackageCount = 2
	a := AuditLoad(f)
	wantOnly(t, a, CodeShortShipMismatch)
	fd := finding(t, a, CodeShortShipMismatch)
	if fd.Severity != SeverityError || !hasEvidence(fd, EvidencePackage, "p2") || !hasEvidence(fd, EvidenceLoad, "load-1") {
		t.Fatalf("finding = %+v", fd)
	}

	// a SHORT_SHIPPED package the load did not record
	f = closedLoad()
	f.Load.PackageCount = 1
	f.Packages[1].State = shippingpackage.StateShortShipped
	a = AuditLoad(f)
	wantOnly(t, a, CodeShortShipMismatch)
	if !hasEvidence(finding(t, a, CodeShortShipMismatch), EvidencePackage, "p2") {
		t.Fatalf("evidence = %+v", finding(t, a, CodeShortShipMismatch).Evidence)
	}

	// recorded for a package that is not on the load at all
	f = closedLoad()
	f.Load.ShortShips = []shared.PackageID{"ghost"}
	a = AuditLoad(f)
	wantOnly(t, a, CodeShortShipMismatch)
	if !hasEvidence(finding(t, a, CodeShortShipMismatch), EvidencePackage, "ghost") {
		t.Fatalf("evidence = %+v", finding(t, a, CodeShortShipMismatch).Evidence)
	}
}

func TestAuditShortShipConsistentAndNotCheckedBeforeClose(t *testing.T) {
	f := closedLoad()
	f.Load.ShortShips = []shared.PackageID{"p2"}
	f.Load.PackageCount = 1
	f.Packages[1].State = shippingpackage.StateShortShipped
	wantOnly(t, AuditLoad(f))

	// a DIVERTED package on a LOADING load is not on the load's list yet
	g := closedLoad()
	g.Load.State = outboundload.StateLoading
	g.Load.PackageCount = 0
	g.Packages[1].State = shippingpackage.StateShortShipped
	wantOnly(t, AuditLoad(g))
}

func TestAuditShortShipAfterConfirm(t *testing.T) {
	f := confirmedLoad()
	f.Load.ShortShips = []shared.PackageID{"p2"}
	f.Packages[1].State = shippingpackage.StateShipped
	wantOnly(t, AuditLoad(f), CodeShortShipMismatch)
}

func TestAuditTrailerNotAttached(t *testing.T) {
	f := closedLoad()
	f.Load.Trailer = ""
	a := AuditLoad(f)
	wantOnly(t, a, CodeTrailerNotAttached)
	fd := finding(t, a, CodeTrailerNotAttached)
	if fd.Severity != SeverityError || !hasEvidence(fd, EvidenceLoad, "load-1") {
		t.Fatalf("finding = %+v", fd)
	}
	for _, st := range []outboundload.State{outboundload.StatePlanned, outboundload.StateLoading} {
		g := closedLoad()
		g.Load.State = st
		g.Load.PackageCount = 0
		g.Load.Trailer = ""
		wantOnly(t, AuditLoad(g))
	}
}

func TestAuditCarrierUnresolved(t *testing.T) {
	for name, mutate := range map[string]func(*Facts){
		"no appointment on the load": func(f *Facts) { f.Load.Appointment = ""; f.Appointment = nil },
		"no appointment copy":        func(f *Facts) { f.Appointment = nil },
		"copy without a carrier":     func(f *Facts) { f.Appointment.Carrier = "" },
	} {
		f := closedLoad()
		mutate(&f)
		a := AuditLoad(f)
		fd := finding(t, a, CodeCarrierUnresolved)
		if fd.Severity != SeverityError {
			t.Errorf("%s: a CLOSED load severity = %s, want error (the departure would be refused)", name, fd.Severity)
		}
		if !hasEvidence(fd, EvidenceLoad, "load-1") {
			t.Errorf("%s: evidence = %+v", name, fd.Evidence)
		}
	}
}

func TestAuditCarrierUnresolvedEvidenceNamesTheAppointment(t *testing.T) {
	f := closedLoad()
	f.Appointment = nil
	fd := finding(t, AuditLoad(f), CodeCarrierUnresolved)
	if !hasEvidence(fd, EvidenceAppointment, "APT-3") {
		t.Fatalf("evidence = %+v", fd.Evidence)
	}
	f.Load.Appointment = ""
	fd = finding(t, AuditLoad(f), CodeCarrierUnresolved)
	for _, e := range fd.Evidence {
		if e.Kind == EvidenceAppointment {
			t.Fatalf("no appointment id to cite, got %+v", fd.Evidence)
		}
	}
}

func TestAuditCarrierUnresolvedSeverityByState(t *testing.T) {
	for _, tc := range []struct {
		state outboundload.State
		sev   Severity
	}{
		{outboundload.StatePlanned, SeverityWarning},
		{outboundload.StateLoading, SeverityWarning},
		{outboundload.StateClosed, SeverityError},
		{outboundload.StateShipConfirmed, SeverityWarning},
	} {
		f := confirmedLoad()
		f.Load.State = tc.state
		f.Appointment = nil
		if tc.state != outboundload.StateShipConfirmed {
			f.Bol = nil
			f.Packages = pkgs(shippingpackage.StateLoaded, 2)
		}
		a := AuditLoad(f)
		if got := finding(t, a, CodeCarrierUnresolved).Severity; got != tc.sev {
			t.Errorf("state %s: severity = %s, want %s", tc.state, got, tc.sev)
		}
	}
}

func TestAuditCarrierScacMissing(t *testing.T) {
	f := closedLoad()
	f.Appointment.CarrierScac = ""
	a := AuditLoad(f)
	wantOnly(t, a, CodeCarrierScacMissing)
	if finding(t, a, CodeCarrierScacMissing).Severity != SeverityWarning || a.Verdict != VerdictReview {
		t.Fatalf("a missing SCAC is a warning: %+v", a)
	}
	// not raised when the carrier itself is unresolved (that finding says it)
	g := closedLoad()
	g.Appointment.Carrier = ""
	g.Appointment.CarrierScac = ""
	wantOnly(t, AuditLoad(g), CodeCarrierUnresolved)
	// PLANNED and LOADING loads do not need it yet
	h := closedLoad()
	h.Load.State = outboundload.StateLoading
	h.Load.PackageCount = 0
	h.Appointment.CarrierScac = ""
	wantOnly(t, AuditLoad(h))
}

func TestAuditCarrierScacMissingAfterConfirm(t *testing.T) {
	f := confirmedLoad()
	f.Appointment.CarrierScac = ""
	f.Bol.CarrierScac = ""
	wantOnly(t, AuditLoad(f), CodeCarrierScacMissing)
}

func TestAuditPackageWeightMissing(t *testing.T) {
	f := closedLoad()
	f.Packages[0].WeightG = 0
	a := AuditLoad(f)
	wantOnly(t, a, CodePackageWeightMissing)
	fd := finding(t, a, CodePackageWeightMissing)
	if fd.Severity != SeverityWarning || !hasEvidence(fd, EvidencePackage, "p1") || hasEvidence(fd, EvidencePackage, "p2") {
		t.Fatalf("finding = %+v", fd)
	}
	// a staged package without a weight does not count toward the bill yet
	g := closedLoad()
	g.Load.State = outboundload.StateLoading
	g.Load.PackageCount = 0
	g.Packages[0].WeightG = 0
	wantOnly(t, AuditLoad(g))
}

func TestAuditPackageWeightMissingAfterConfirm(t *testing.T) {
	f := confirmedLoad()
	f.Packages[0].WeightG = 0
	f.Bol.TotalWeightG = 100
	wantOnly(t, AuditLoad(f), CodePackageWeightMissing)
}

func TestAuditNegativeWeightCountsAsMissing(t *testing.T) {
	f := closedLoad()
	f.Packages[0].WeightG = -1
	wantOnly(t, AuditLoad(f), CodePackageWeightMissing)
}

func TestAuditBolMissingAfterConfirm(t *testing.T) {
	f := confirmedLoad()
	f.Bol = nil
	a := AuditLoad(f)
	wantOnly(t, a, CodeBolMissing)
	fd := finding(t, a, CodeBolMissing)
	if fd.Severity != SeverityError || !hasEvidence(fd, EvidenceLoad, "load-1") {
		t.Fatalf("finding = %+v", fd)
	}
}

func TestAuditNoBolIsNormalBeforeDeparture(t *testing.T) {
	for _, st := range []outboundload.State{outboundload.StatePlanned, outboundload.StateLoading, outboundload.StateClosed} {
		f := closedLoad()
		f.Load.State = st
		if st != outboundload.StateClosed {
			f.Load.PackageCount = 0
		}
		f.Bol = nil
		for _, c := range codesOf(AuditLoad(f)) {
			if c == CodeBolMissing {
				t.Errorf("state %s: bol_missing before departure", st)
			}
		}
	}
}

func TestAuditBolVoided(t *testing.T) {
	f := confirmedLoad()
	f.Bol.State = billoflading.StateVoided
	a := AuditLoad(f)
	wantOnly(t, a, CodeBolVoided)
	fd := finding(t, a, CodeBolVoided)
	if fd.Severity != SeverityWarning || !hasEvidence(fd, EvidenceBillOfLading, "BOL-1") {
		t.Fatalf("finding = %+v", fd)
	}
}

func TestAuditBolPackageCountMismatch(t *testing.T) {
	f := confirmedLoad()
	f.Bol.PackageCount = 5
	a := AuditLoad(f)
	wantOnly(t, a, CodeBolPackageCountMismatch)
	fd := finding(t, a, CodeBolPackageCountMismatch)
	if fd.Severity != SeverityError || fd.Expected != "2" || fd.Actual != "5" {
		t.Fatalf("finding = %+v", fd)
	}
	if !hasEvidence(fd, EvidenceBillOfLading, "BOL-1") || !hasEvidence(fd, EvidenceLoad, "load-1") || !hasEvidence(fd, EvidencePackage, "p1") {
		t.Fatalf("evidence = %+v", fd.Evidence)
	}
}

func TestAuditBolWeightMismatchAndTolerance(t *testing.T) {
	f := confirmedLoad()
	f.Bol.TotalWeightG = 201
	a := AuditLoad(f)
	wantOnly(t, a, CodeBolWeightMismatch)
	fd := finding(t, a, CodeBolWeightMismatch)
	if fd.Severity != SeverityError || !hasEvidence(fd, EvidenceBillOfLading, "BOL-1") {
		t.Fatalf("finding = %+v", fd)
	}
	if fd.Expected != "200" || fd.Actual != "201" {
		t.Fatalf("expected/actual = %s/%s", fd.Expected, fd.Actual)
	}
	// the tolerance is half a gram, boundary included
	for _, tc := range []struct {
		bol  float64
		flag bool
	}{{200.5, false}, {199.5, false}, {200, false}, {200.75, true}, {199.25, true}} {
		g := confirmedLoad()
		g.Bol.TotalWeightG = tc.bol
		got := slices.Contains(codesOf(AuditLoad(g)), CodeBolWeightMismatch)
		if got != tc.flag {
			t.Errorf("bol weight %v vs 200: flagged = %v, want %v", tc.bol, got, tc.flag)
		}
	}
}

func TestAuditBolTrailerMismatch(t *testing.T) {
	f := confirmedLoad()
	f.Bol.Trailer = "TRL-1"
	a := AuditLoad(f)
	wantOnly(t, a, CodeBolTrailerMismatch)
	fd := finding(t, a, CodeBolTrailerMismatch)
	if fd.Severity != SeverityError || fd.Expected != "TRL-9" || fd.Actual != "TRL-1" ||
		!hasEvidence(fd, EvidenceTrailer, "TRL-9") || !hasEvidence(fd, EvidenceTrailer, "TRL-1") || !hasEvidence(fd, EvidenceBillOfLading, "BOL-1") {
		t.Fatalf("finding = %+v", fd)
	}
}

func TestAuditBolCarrierMismatch(t *testing.T) {
	for name, mutate := range map[string]func(*Facts){
		"carrier": func(f *Facts) { f.Bol.Carrier = "Other Freight" },
		"scac":    func(f *Facts) { f.Bol.CarrierScac = "OTHR" },
		"both":    func(f *Facts) { f.Bol.Carrier = "Other Freight"; f.Bol.CarrierScac = "OTHR" },
	} {
		f := confirmedLoad()
		mutate(&f)
		a := AuditLoad(f)
		wantOnly(t, a, CodeBolCarrierMismatch)
		fd := finding(t, a, CodeBolCarrierMismatch)
		if fd.Severity != SeverityError || !hasEvidence(fd, EvidenceBillOfLading, "BOL-1") || !hasEvidence(fd, EvidenceAppointment, "APT-3") {
			t.Errorf("%s: finding = %+v", name, fd)
		}
		if !strings.Contains(fd.Expected, "Acme Freight") || !strings.Contains(fd.Expected, "ACME") {
			t.Errorf("%s: expected = %q, want the appointment's carrier and SCAC", name, fd.Expected)
		}
	}
}

func TestAuditBolCarrierNotComparedWithoutACopy(t *testing.T) {
	f := confirmedLoad()
	f.Appointment = nil
	f.Bol.Carrier = "Other Freight"
	wantOnly(t, AuditLoad(f), CodeCarrierUnresolved)
}

func TestAuditNoBolComparisonBeforeDeparture(t *testing.T) {
	// a stray bill on a CLOSED load is not compared: no bill exists before ship-confirm
	f := closedLoad()
	f.Bol = &BolFacts{Number: "BOL-9", State: billoflading.StateIssued, Carrier: "Zzz", Trailer: "TRL-0", PackageCount: 9, TotalWeightG: 1}
	wantOnly(t, AuditLoad(f))
}

func TestAuditManyFindingsOrderAndVerdict(t *testing.T) {
	f := closedLoad()
	f.Load.Trailer = ""
	f.Appointment = nil
	f.Load.PackageCount = 5
	a := AuditLoad(f)
	want := []string{CodeTrailerNotAttached, CodeCarrierUnresolved, CodePackageCountMismatch}
	if got := codesOf(a); !slices.Equal(got, want) {
		t.Fatalf("finding order = %v, want %v (the order of the check table)", got, want)
	}
	if a.Verdict != VerdictInconsistent {
		t.Fatalf("verdict = %s", a.Verdict)
	}
}

func TestAuditEvidenceIsCapped(t *testing.T) {
	f := closedLoad()
	f.Packages = pkgs(shippingpackage.StateLoaded, 40)
	f.Load.PackageCount = 41
	fd := finding(t, AuditLoad(f), CodePackageCountMismatch)
	n := 0
	for _, e := range fd.Evidence {
		if e.Kind == EvidencePackage {
			n++
		}
	}
	if n != MaxEvidencePackages || fd.MoreEvidence != 40-MaxEvidencePackages {
		t.Fatalf("package evidence = %d (more %d), want %d (more %d)", n, fd.MoreEvidence, MaxEvidencePackages, 40-MaxEvidencePackages)
	}
	// exactly at the cap nothing is dropped
	g := closedLoad()
	g.Packages = pkgs(shippingpackage.StateLoaded, MaxEvidencePackages)
	g.Load.PackageCount = MaxEvidencePackages + 1
	fd = finding(t, AuditLoad(g), CodePackageCountMismatch)
	if fd.MoreEvidence != 0 {
		t.Fatalf("more = %d at exactly the cap", fd.MoreEvidence)
	}
}

func notCodes(t *testing.T, a Audit) []string {
	t.Helper()
	var out []string
	for _, n := range a.NotChecked {
		out = append(out, n.Code)
		if n.Reason == "" {
			t.Errorf("not-checked %s has no reason", n.Code)
		}
	}
	return out
}

func TestAuditChecked(t *testing.T) {
	pre := AuditLoad(closedLoad())
	post := AuditLoad(confirmedLoad())
	for _, c := range []string{CodeTrailerNotAttached, CodePackageCountMismatch, CodeCarrierUnresolved} {
		if !slices.Contains(pre.Checked, c) {
			t.Errorf("pre-departure audit did not check %s: %v", c, pre.Checked)
		}
	}
	for _, c := range []string{CodeBolMissing, CodeBolPackageCountMismatch, CodeBolWeightMismatch, CodeBolTrailerMismatch, CodeBolCarrierMismatch, CodeBolVoided} {
		if slices.Contains(pre.Checked, c) {
			t.Errorf("pre-departure audit claims to have checked %s", c)
		}
		if !slices.Contains(post.Checked, c) {
			t.Errorf("post-departure audit did not check %s: %v", c, post.Checked)
		}
	}
	if slices.Contains(post.Checked, CodeTrailerNotAttached) {
		t.Errorf("post-departure audit checks the trailer attachment: %v", post.Checked)
	}
	if !slices.Contains(post.Checked, CodePackageLoadedNotShipped) {
		t.Errorf("post-departure audit does not check loaded-not-shipped: %v", post.Checked)
	}
}

func TestAuditNotChecked(t *testing.T) {
	pre, post := notCodes(t, AuditLoad(closedLoad())), notCodes(t, AuditLoad(confirmedLoad()))
	for _, want := range []string{NotCheckedSeal, NotCheckedHazmat, NotCheckedBolComparison} {
		if !slices.Contains(pre, want) {
			t.Errorf("pre-departure NotChecked lacks %s: %v", want, pre)
		}
	}
	if slices.Contains(post, NotCheckedBolComparison) {
		t.Errorf("post-departure compares the bill: %v", post)
	}
	for _, want := range []string{NotCheckedSeal, NotCheckedHazmat} {
		if !slices.Contains(post, want) {
			t.Errorf("post-departure NotChecked lacks %s", want)
		}
	}
}

func TestAuditDoesNotMutateItsInput(t *testing.T) {
	f := closedLoad()
	f.Load.ShortShips = []shared.PackageID{"p2"}
	before := slices.Clone(f.Packages)
	_ = AuditLoad(f)
	if !slices.Equal(before, f.Packages) || len(f.Load.ShortShips) != 1 {
		t.Fatal("AuditLoad changed its input")
	}
}

func TestAuditIsDeterministic(t *testing.T) {
	f := closedLoad()
	f.Load.PackageCount = 9
	f.Load.Trailer = ""
	a, b := AuditLoad(f), AuditLoad(f)
	if fmt.Sprintf("%+v", a) != fmt.Sprintf("%+v", b) {
		t.Fatal("two runs over the same facts differ")
	}
}

func TestAuditShortShipEvidenceIsCapped(t *testing.T) {
	for _, tc := range []struct{ ghosts, more int }{{MaxEvidencePackages + 5, 5}, {MaxEvidencePackages, 0}} {
		f := closedLoad()
		for i := 0; i < tc.ghosts; i++ {
			f.Load.ShortShips = append(f.Load.ShortShips, shared.PackageID(fmt.Sprintf("ghost-%d", i)))
		}
		fd := finding(t, AuditLoad(f), CodeShortShipMismatch)
		n := 0
		for _, e := range fd.Evidence {
			if e.Kind == EvidencePackage {
				n++
			}
		}
		if n != min(tc.ghosts, MaxEvidencePackages) || fd.MoreEvidence != tc.more {
			t.Errorf("%d ghosts: %d package ids cited, more %d; want more %d", tc.ghosts, n, fd.MoreEvidence, tc.more)
		}
	}
}
