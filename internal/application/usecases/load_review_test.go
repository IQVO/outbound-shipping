package usecases

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// reviewQueries is the Queries the review reads run on, with the appointment
// copy wired (the rig's own Queries predates it).
func (r *rig) reviewQueries() *Queries {
	q := *r.queries
	q.Appointments = r.appts
	return &q
}

func auditCodes(a loadreview.Audit) []string {
	var out []string
	for _, f := range a.Findings {
		out = append(out, f.Code)
	}
	return out
}

// closedLoadReady closes the rig's one-package load; the trailer has not left.
func closedLoadReady(t *testing.T, r *rig) shared.LoadID {
	t.Helper()
	id := loadedLoad(t, r)
	if _, err := r.close.Handle(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAuditLoadBeforeDepartureIsConsistent(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)

	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Phase != loadreview.PhasePreDeparture || a.Verdict != loadreview.VerdictConsistent || len(a.Findings) != 0 {
		t.Fatalf("audit = %+v", a)
	}
	if !slices.Contains(a.Checked, loadreview.CodeCarrierUnresolved) {
		t.Fatalf("checked = %v", a.Checked)
	}
}

func TestAuditLoadAfterDepartureIsConsistent(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)
	departed(t, r, "ev-dep-1", "SL-4471")

	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Phase != loadreview.PhasePostDeparture || a.Verdict != loadreview.VerdictConsistent || len(a.Findings) != 0 {
		t.Fatalf("audit = %+v", a)
	}
	if !slices.Contains(a.Checked, loadreview.CodeBolCarrierMismatch) {
		t.Fatalf("checked = %v", a.Checked)
	}
}

func TestAuditLoadFlagsACarrierChangedAfterTheBillWasIssued(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)
	departed(t, r, "ev-dep-1", "SL-4471")
	// dock-scheduling re-books the appointment with another carrier
	if _, err := r.book.Handle(ctx, "ev-book-2", Appointment{
		AppointmentID: "appt-2211", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: "D04", CptID: "cpt-1600",
		Carrier: "OTHERCO", CarrierScac: "OTHR", WindowStart: tDock, WindowEnd: tCutoff, Version: 2, BookedAt: tDock,
	}); err != nil {
		t.Fatal(err)
	}

	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodeBolCarrierMismatch}) {
		t.Fatalf("findings = %v", got)
	}
	f := a.Findings[0]
	if f.Expected != "OTHERCO (OTHR)" || f.Actual != "STDOUT (STDOUT)" {
		t.Fatalf("expected/actual = %q/%q", f.Expected, f.Actual)
	}
	bol, _ := r.bols.GetByLoad(ctx, id)
	if !slices.Contains(f.Evidence, loadreview.Evidence{Kind: loadreview.EvidenceBillOfLading, ID: string(bol.BolNumber())}) {
		t.Fatalf("evidence = %+v, want the bill %s", f.Evidence, bol.BolNumber())
	}
}

func TestAuditLoadFlagsAMissingCarrierBeforeDeparture(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)
	// the appointment is re-booked without a carrier: the departure would
	// fail to issue the bill
	if _, err := r.book.Handle(ctx, "ev-book-2", Appointment{
		AppointmentID: "appt-2211", Site: "SITE-1", Direction: "OUTBOUND", DoorCode: "D04", CptID: "cpt-1600",
		WindowStart: tDock, WindowEnd: tCutoff, Version: 2, BookedAt: tDock,
	}); err != nil {
		t.Fatal(err)
	}
	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodeCarrierUnresolved}) || a.Verdict != loadreview.VerdictInconsistent {
		t.Fatalf("audit = %+v", a)
	}
}

func TestAuditLoadFlagsAWeightlessPackage(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.openLoad(ctx, t)
	// a second package, manifested without a weight
	if _, err := r.expect.Handle(ctx, "ev-man-2", Manifest{
		PackageID: "pkg-2055", SiteID: "SITE-1", SourceOrderID: "order-2", OrderRef: "order-2-w1", Cutoff: tCutoff, ManifestedAt: tDock,
	}); err != nil {
		t.Fatal(err)
	}
	id := r.loadID(ctx, t)
	for _, p := range []string{"pkg-1029", "pkg-2055"} {
		stagedAt(t, r, p)
		if _, err := r.load.Handle(ctx, shared.PackageID(p), id, "D04"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.close.Handle(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodePackageWeightMissing}) {
		t.Fatalf("findings = %v", got)
	}
	if !slices.Contains(a.Findings[0].Evidence, loadreview.Evidence{Kind: loadreview.EvidencePackage, ID: "pkg-2055"}) {
		t.Fatalf("evidence = %+v", a.Findings[0].Evidence)
	}
}

func TestAuditLoadPagesThroughEveryPackage(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.openLoad(ctx, t)
	const total = 450 // more than two pages of 200
	for i := 0; i < total-1; i++ {
		r.manifest(ctx, t, fmt.Sprintf("ev-man-x%d", i), fmt.Sprintf("pkg-x%04d", i), "order-x")
	}
	id := r.loadID(ctx, t)
	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodePackagesOutstanding}) {
		t.Fatalf("findings = %v", got)
	}
	if a.Findings[0].Actual != fmt.Sprint(total) || a.Findings[0].MoreEvidence != total-loadreview.MaxEvidencePackages {
		t.Fatalf("outstanding = %s more %d, want all %d seen", a.Findings[0].Actual, a.Findings[0].MoreEvidence, total)
	}
}

func TestAuditLoadAndChecklistUnknownLoad(t *testing.T) {
	r := newRig(t)
	q := r.reviewQueries()
	if _, err := q.AuditLoad(context.Background(), "load-nope"); !errors.Is(err, repository.ErrLoadNotFound) {
		t.Fatalf("audit err = %v", err)
	}
	if _, err := q.ClosureChecklist(context.Background(), "load-nope"); !errors.Is(err, repository.ErrLoadNotFound) {
		t.Fatalf("checklist err = %v", err)
	}
}

func TestClosureChecklistFollowsTheLoadToCompletion(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)
	q := r.reviewQueries()

	c, err := q.ClosureChecklist(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != loadreview.StatusOpen || c.Next != loadreview.ItemShipConfirmed || c.Unmet != 3 {
		t.Fatalf("closed, not departed: %+v", c)
	}

	departed(t, r, "ev-dep-1", "SL-4471")
	c, err = q.ClosureChecklist(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != loadreview.StatusComplete || c.Unmet != 0 {
		t.Fatalf("departed: %+v", c)
	}
	var dep loadreview.Item
	for _, it := range c.Items {
		if it.Code == loadreview.ItemDepartureRecorded {
			dep = it
		}
	}
	bol, _ := r.bols.GetByLoad(ctx, id)
	if dep.Fact == nil || dep.Fact.ID != string(bol.BolNumber()) {
		t.Fatalf("departure fact = %+v, want bill %s", dep.Fact, bol.BolNumber())
	}
}

func TestClosureChecklistOfAFreshLoad(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	id := r.loadID(ctx, t)

	c, err := r.reviewQueries().ClosureChecklist(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != loadreview.StatusOpen || c.Next != loadreview.ItemDoorAssigned || c.Unmet != 9 {
		t.Fatalf("fresh load: %+v", c)
	}
}

func TestClosureChecklistVoidedBill(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id := closedLoadReady(t, r)
	departed(t, r, "ev-dep-1", "SL-4471")
	bol, _ := r.bols.GetByLoad(ctx, id)
	if _, err := r.voidBol.Handle(ctx, bol.BolNumber(), "wrong seal"); err != nil {
		t.Fatal(err)
	}
	c, err := r.reviewQueries().ClosureChecklist(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Next != loadreview.ItemBolIssued || c.Unmet != 1 {
		t.Fatalf("voided: %+v", c)
	}
	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodeBolVoided}) {
		t.Fatalf("findings = %v", got)
	}
}

func TestReviewRequiresTheAppointmentCopy(t *testing.T) {
	r := newRig(t)
	id := closedLoadReady(t, r)
	if _, err := r.queries.AuditLoad(context.Background(), id); !errors.Is(err, ErrReviewNotWired) {
		t.Fatalf("audit err = %v, want ErrReviewNotWired", err)
	}
	if _, err := r.queries.ClosureChecklist(context.Background(), id); !errors.Is(err, ErrReviewNotWired) {
		t.Fatalf("checklist err = %v, want ErrReviewNotWired", err)
	}
}

// --- read failures propagate ---------------------------------------------------

type failingPkgs struct {
	ports.PackageRepo
	err error
}

func (f failingPkgs) ListByLoad(context.Context, shared.LoadID, repository.PackageFilter, shared.PackageID, int) ([]*shippingpackage.ShippingPackage, error) {
	return nil, f.err
}

type failingBols struct {
	ports.BolRepo
	err error
}

func (f failingBols) GetByLoad(context.Context, shared.LoadID) (*billoflading.BillOfLading, error) {
	return nil, f.err
}

type failingAppts struct{ err error }

func (f failingAppts) Get(context.Context, shared.AppointmentID) (repository.Appointment, bool, error) {
	return repository.Appointment{}, false, f.err
}

func TestReviewReadFailuresPropagate(t *testing.T) {
	boom := errors.New("boom")
	for name, mutate := range map[string]func(*Queries){
		"packages":    func(q *Queries) { q.Pkgs = failingPkgs{PackageRepo: q.Pkgs, err: boom} },
		"bill":        func(q *Queries) { q.Bols = failingBols{BolRepo: q.Bols, err: boom} },
		"appointment": func(q *Queries) { q.Appointments = failingAppts{err: boom} },
	} {
		r := newRig(t)
		id := closedLoadReady(t, r)
		q := r.reviewQueries()
		mutate(q)
		if _, err := q.AuditLoad(context.Background(), id); !errors.Is(err, boom) {
			t.Errorf("%s: audit err = %v", name, err)
		}
		if _, err := q.ClosureChecklist(context.Background(), id); !errors.Is(err, boom) {
			t.Errorf("%s: checklist err = %v", name, err)
		}
	}
}

func TestReviewAFactsOfALoadWithoutAnAppointment(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.seedCpt(ctx, t)
	r.seedLayout(ctx, t)
	r.manifest(ctx, t, "ev-man-1", "pkg-1029", "order-88421")
	id := r.loadID(ctx, t)
	l, _ := r.loads.Get(ctx, id)
	if l.State() != outboundload.StatePlanned || l.Appointment() != "" {
		t.Fatalf("fixture load = %s/%s", l.State(), l.Appointment())
	}
	a, err := r.reviewQueries().AuditLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditCodes(a); !slices.Equal(got, []string{loadreview.CodeCarrierUnresolved, loadreview.CodePackagesOutstanding}) {
		t.Fatalf("findings = %v", got)
	}
	if a.Verdict != loadreview.VerdictReview {
		t.Fatalf("verdict = %s", a.Verdict)
	}
}

// The review reads hold the Get-only appointment reader, so the read-only
// binaries (cmd/mcp, cmd/a2a) can look an appointment up but never save one.
func TestQueriesAppointmentsIsAReadOnlyPort(t *testing.T) {
	f, ok := reflect.TypeOf(Queries{}).FieldByName("Appointments")
	if !ok || f.Type.Kind() != reflect.Interface || f.Type.NumMethod() != 1 || f.Type.Method(0).Name != "Get" {
		t.Fatalf("Queries.Appointments = %v, want an interface of exactly Get", f.Type)
	}
}
