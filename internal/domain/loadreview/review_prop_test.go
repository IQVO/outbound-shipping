package loadreview

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

func propPackages() *rapid.Generator[[]PackageFacts] {
	states := []shippingpackage.State{
		shippingpackage.StateExpected, shippingpackage.StateStaged, shippingpackage.StateLoaded,
		shippingpackage.StateShipped, shippingpackage.StateShortShipped, "WEIRD",
	}
	return rapid.Custom(func(t *rapid.T) []PackageFacts {
		// half of the runs put every package in one state, so a finding can cite more packages
		// than MaxEvidencePackages (up to 40 here) and the cap is reachable
		same := rapid.Bool().Draw(t, "sameState")
		only := rapid.SampledFrom(states).Draw(t, "onlyState")
		n := rapid.IntRange(0, 40).Draw(t, "packageCount")
		out := make([]PackageFacts, n)
		for i := range out {
			st := only
			if !same {
				st = rapid.SampledFrom(states).Draw(t, "pkgState")
			}
			out[i] = PackageFacts{
				ID:      shared.PackageID("p-" + strconv.Itoa(i)),
				State:   st,
				WeightG: rapid.SampledFrom([]float64{0, 0, 100, 250.5, 1200, -5}).Draw(t, "weight"),
			}
		}
		return out
	})
}

func propFacts() *rapid.Generator[Facts] {
	return rapid.Custom(func(t *rapid.T) Facts {
		states := []outboundload.State{
			outboundload.StatePlanned, outboundload.StateLoading, outboundload.StateClosed,
			outboundload.StateShipConfirmed, outboundload.StateCancelled, "WEIRD",
		}
		f := Facts{
			Load: LoadFacts{
				ID:           "load-1",
				State:        rapid.SampledFrom(states).Draw(t, "state"),
				Door:         rapid.SampledFrom([]shared.DoorCode{"", "D1"}).Draw(t, "door"),
				Trailer:      rapid.SampledFrom([]shared.TrailerID{"", "T1"}).Draw(t, "trailer"),
				Appointment:  rapid.SampledFrom([]shared.AppointmentID{"", "A1"}).Draw(t, "appt"),
				PackageCount: rapid.IntRange(-1, 45).Draw(t, "count"),
				ShortShips:   rapid.SliceOfN(rapid.SampledFrom([]shared.PackageID{"p-1", "p-2", "p-3"}), 0, 3).Draw(t, "shorts"),
			},
			Packages: propPackages().Draw(t, "packages"),
		}
		if rapid.Bool().Draw(t, "hasAppointment") {
			f.Appointment = &AppointmentFacts{
				ID: "A1", Carrier: rapid.SampledFrom([]string{"", "ACME"}).Draw(t, "carrier"),
				CarrierScac: rapid.SampledFrom([]string{"", "ACME"}).Draw(t, "scac"),
			}
		}
		if rapid.Bool().Draw(t, "hasBol") {
			f.Bol = &BolFacts{
				Number: "BOL-1", State: rapid.SampledFrom([]billoflading.State{billoflading.StateIssued, billoflading.StateVoided}).Draw(t, "bolState"),
				Carrier: "ACME", CarrierScac: "ACME", Trailer: rapid.SampledFrom([]shared.TrailerID{"", "T1", "T2"}).Draw(t, "bolTrailer"),
				Seal: "S", PackageCount: rapid.IntRange(0, 45).Draw(t, "bolCount"),
				TotalWeightG: rapid.SampledFrom([]float64{0, 100, 250.5, 1200, 5000}).Draw(t, "bolWeight"),
				IssuedAt:     time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC),
			}
		}
		return f
	})
}

func propClone(f Facts) Facts {
	g := f
	g.Packages = slices.Clone(f.Packages)
	g.Load.ShortShips = slices.Clone(f.Load.ShortShips)
	if f.Appointment != nil {
		a := *f.Appointment
		g.Appointment = &a
	}
	if f.Bol != nil {
		b := *f.Bol
		g.Bol = &b
	}
	return g
}

// TestAuditLoadProp: over arbitrary facts the audit never panics, is pure (same facts, same audit;
// the facts are not modified), a CANCELLED load is not applicable and runs no check, the verdict is
// exactly what the findings say (none: consistent, any error: inconsistent, else review), the
// findings come only from checks that ran and in check-table order, and no finding cites more than
// MaxEvidencePackages package ids.
func TestAuditLoadProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := propFacts().Draw(t, "facts")
		before := propClone(f)
		a := AuditLoad(f)
		if !reflect.DeepEqual(a, AuditLoad(f)) {
			t.Fatalf("AuditLoad is not deterministic for %+v", f.Load)
		}
		if !reflect.DeepEqual(f, before) {
			t.Fatalf("AuditLoad modified its facts")
		}
		if f.Load.State == outboundload.StateCancelled {
			if a.Verdict != VerdictNotApplicable || a.Phase != PhaseNotApplicable || len(a.Findings) != 0 || len(a.Checked) != 0 {
				t.Fatalf("a CANCELLED load audited as %+v", a)
			}
			return
		}
		checkVerdict(t, a)
		checkFindingsOrder(t, a)
	})
}

func checkVerdict(t *rapid.T, a Audit) {
	want := VerdictConsistent
	for _, fd := range a.Findings {
		if fd.Severity == SeverityError {
			want = VerdictInconsistent
			break
		}
		want = VerdictReview
	}
	if a.Verdict != want {
		t.Fatalf("verdict %s for findings %+v, want %s", a.Verdict, a.Findings, want)
	}
}

func checkFindingsOrder(t *rapid.T, a Audit) {
	last := -1
	for _, fd := range a.Findings {
		idx := slices.IndexFunc(checks, func(c check) bool { return c.code == fd.Code })
		if idx < 0 || !slices.Contains(a.Checked, fd.Code) {
			t.Fatalf("finding %s comes from no check that ran (checked %v)", fd.Code, a.Checked)
		}
		if idx < last {
			t.Fatalf("finding %s is out of check-table order", fd.Code)
		}
		last = idx
		pkgs := 0
		for _, ev := range fd.Evidence {
			if ev.Kind == EvidencePackage {
				pkgs++
			}
		}
		if pkgs > MaxEvidencePackages {
			t.Fatalf("finding %s cites %d packages, cap %d", fd.Code, pkgs, MaxEvidencePackages)
		}
	}
}

// checkItems verifies the counters of a checklist against its items.
func checkItems(t *rapid.T, c Checklist) {
	unmet, next := 0, ""
	for i, it := range c.Items {
		if it.Order != i+1 || it.Met != (it.Fact != nil) || it.Met != (it.Missing == "") {
			t.Fatalf("item %d malformed: %+v", i, it)
		}
		if !it.Met {
			unmet++
			if next == "" {
				next = it.Code
			}
		}
	}
	wantStatus := StatusOpen
	if unmet == 0 {
		wantStatus = StatusComplete
	}
	if c.Unmet != unmet || c.Next != next || c.Status != wantStatus {
		t.Fatalf("checklist counters unmet=%d next=%q status=%s, items say unmet=%d next=%q status=%s",
			c.Unmet, c.Next, c.Status, unmet, next, wantStatus)
	}
}

// TestClosureChecklistProp: over arbitrary facts the checklist never panics, is pure, a CANCELLED
// load is not applicable with no items, and otherwise the counters equal the items: Unmet is the
// number of unmet items, Next the first unmet code, Status complete exactly when none is unmet,
// every met item cites a fact and no unmet item does (and the reverse for Missing).
func TestClosureChecklistProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := propFacts().Draw(t, "facts")
		before := propClone(f)
		c := ClosureChecklist(f)
		if !reflect.DeepEqual(c, ClosureChecklist(f)) || !reflect.DeepEqual(f, before) {
			t.Fatalf("ClosureChecklist is not pure for %+v", f.Load)
		}
		if f.Load.State == outboundload.StateCancelled {
			if c.Status != StatusNotApplicable || len(c.Items) != 0 {
				t.Fatalf("a CANCELLED load's checklist = %+v", c)
			}
			return
		}
		checkItems(t, c)
	})
}
