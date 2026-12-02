package loadreview

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

func item(t *testing.T, c Checklist, code string) Item {
	t.Helper()
	for _, it := range c.Items {
		if it.Code == code {
			return it
		}
	}
	t.Fatalf("no item %q in %v", code, itemCodes(c))
	return Item{}
}

func itemCodes(c Checklist) []string {
	out := make([]string, 0, len(c.Items))
	for _, it := range c.Items {
		out = append(out, it.Code)
	}
	return out
}

func unmetCodes(c Checklist) []string {
	var out []string
	for _, it := range c.Items {
		if !it.Met {
			out = append(out, it.Code)
		}
	}
	return out
}

// plannedLoad is a PLANNED load with nothing done yet.
func plannedLoad() Facts {
	return Facts{Load: LoadFacts{ID: "load-1", State: outboundload.StatePlanned}}
}

func TestChecklistItemOrder(t *testing.T) {
	c := ClosureChecklist(plannedLoad())
	want := []string{
		ItemDoorAssigned, ItemTrailerDocked, ItemLoadingStarted, ItemPackagesAccounted,
		ItemLoadClosed, ItemCarrierKnown, ItemShipConfirmed, ItemDepartureRecorded, ItemBolIssued,
	}
	if got := itemCodes(c); !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	for i, it := range c.Items {
		if it.Order != i+1 {
			t.Errorf("item %s order = %d, want %d", it.Code, it.Order, i+1)
		}
		if it.Description == "" {
			t.Errorf("item %s has no description", it.Code)
		}
	}
}

func TestChecklistPlannedLoadLacksEverything(t *testing.T) {
	c := ClosureChecklist(plannedLoad())
	if c.Status != StatusOpen || c.Unmet != 9 || c.Next != ItemDoorAssigned {
		t.Fatalf("checklist = %+v", c)
	}
	if c.LoadID != "load-1" || c.State != outboundload.StatePlanned {
		t.Fatalf("identity = %s/%s", c.LoadID, c.State)
	}
	for _, it := range c.Items {
		// no packages: packages_accounted is vacuously met only from LOADING on
		if it.Code == ItemPackagesAccounted {
			continue
		}
		if it.Met {
			t.Errorf("item %s is met on a bare PLANNED load", it.Code)
		}
		if it.Missing == "" || it.Fact != nil {
			t.Errorf("unmet item %s: missing %q fact %v", it.Code, it.Missing, it.Fact)
		}
	}
}

func TestChecklistDoorAndTrailerFacts(t *testing.T) {
	f := plannedLoad()
	f.Load.Door, f.Load.Appointment, f.Load.Trailer = "D-07", "APT-3", "TRL-9"
	c := ClosureChecklist(f)
	d := item(t, c, ItemDoorAssigned)
	if !d.Met || d.Fact == nil || d.Fact.Kind != EvidenceAppointment || d.Fact.ID != "APT-3" || !strings.Contains(d.Fact.Detail, "D-07") {
		t.Fatalf("door item = %+v fact %+v", d, d.Fact)
	}
	if d.Missing != "" {
		t.Fatalf("met item carries a missing text: %q", d.Missing)
	}
	tr := item(t, c, ItemTrailerDocked)
	if !tr.Met || tr.Fact == nil || tr.Fact.Kind != EvidenceTrailer || tr.Fact.ID != "TRL-9" {
		t.Fatalf("trailer item = %+v fact %+v", tr, tr.Fact)
	}
	if c.Next != ItemLoadingStarted {
		t.Fatalf("next = %s", c.Next)
	}
}

func TestChecklistDoorWithoutAppointmentCitesTheDoor(t *testing.T) {
	f := plannedLoad()
	f.Load.Door = "D-07"
	d := item(t, ClosureChecklist(f), ItemDoorAssigned)
	if !d.Met || d.Fact.Kind != EvidenceLoad || d.Fact.ID != "load-1" {
		t.Fatalf("door fact = %+v", d.Fact)
	}
}

func TestChecklistLoadingStartedByState(t *testing.T) {
	for _, tc := range []struct {
		state outboundload.State
		met   bool
	}{
		{outboundload.StatePlanned, false},
		{outboundload.StateLoading, true},
		{outboundload.StateClosed, true},
		{outboundload.StateShipConfirmed, true},
	} {
		f := plannedLoad()
		f.Load.State = tc.state
		it := item(t, ClosureChecklist(f), ItemLoadingStarted)
		if it.Met != tc.met {
			t.Errorf("state %s: loading_started met = %v, want %v", tc.state, it.Met, tc.met)
		}
		if tc.met && (it.Fact == nil || it.Fact.Kind != EvidenceLoad || !strings.Contains(it.Fact.Detail, string(tc.state))) {
			t.Errorf("state %s: fact = %+v", tc.state, it.Fact)
		}
	}
}

func TestChecklistPackagesAccounted(t *testing.T) {
	f := plannedLoad()
	f.Load.State = outboundload.StateLoading
	f.Packages = []PackageFacts{
		{ID: "p1", State: shippingpackage.StateLoaded},
		{ID: "p2", State: shippingpackage.StateShortShipped},
		{ID: "p3", State: shippingpackage.StateStaged},
		{ID: "p4", State: shippingpackage.StateExpected},
	}
	it := item(t, ClosureChecklist(f), ItemPackagesAccounted)
	if it.Met || it.Fact != nil || !strings.Contains(it.Missing, "2") {
		t.Fatalf("with two packages outstanding: %+v", it)
	}
	f.Packages[2].State = shippingpackage.StateLoaded
	f.Packages[3].State = shippingpackage.StateShipped
	it = item(t, ClosureChecklist(f), ItemPackagesAccounted)
	if !it.Met || it.Fact == nil || it.Fact.Kind != EvidenceLoad || it.Missing != "" {
		t.Fatalf("all accounted: %+v", it)
	}
	if !strings.Contains(it.Fact.Detail, "3") || !strings.Contains(it.Fact.Detail, "1") {
		t.Fatalf("detail = %q, want the 3 on the trailer and the 1 short-shipped", it.Fact.Detail)
	}
}

func TestChecklistPackagesAccountedNeedsLoadingStarted(t *testing.T) {
	// a PLANNED load with no package is not "accounted": nothing was done
	it := item(t, ClosureChecklist(plannedLoad()), ItemPackagesAccounted)
	if it.Met {
		t.Fatalf("a PLANNED load must not have its packages accounted: %+v", it)
	}
	// an empty LOADING load has nothing outstanding
	f := plannedLoad()
	f.Load.State = outboundload.StateLoading
	if !item(t, ClosureChecklist(f), ItemPackagesAccounted).Met {
		t.Fatal("an empty LOADING load has no outstanding package")
	}
}

func TestChecklistLoadClosed(t *testing.T) {
	for _, tc := range []struct {
		state outboundload.State
		met   bool
	}{
		{outboundload.StatePlanned, false},
		{outboundload.StateLoading, false},
		{outboundload.StateClosed, true},
		{outboundload.StateShipConfirmed, true},
	} {
		f := plannedLoad()
		f.Load.State = tc.state
		f.Load.PackageCount = 4
		it := item(t, ClosureChecklist(f), ItemLoadClosed)
		if it.Met != tc.met {
			t.Errorf("state %s: load_closed met = %v, want %v", tc.state, it.Met, tc.met)
		}
		if tc.met && (it.Fact == nil || !strings.Contains(it.Fact.Detail, "4")) {
			t.Errorf("state %s: fact = %+v", tc.state, it.Fact)
		}
	}
}

func TestChecklistCarrierKnown(t *testing.T) {
	f := plannedLoad()
	f.Load.Appointment = "APT-3"
	f.Appointment = appointment()
	it := item(t, ClosureChecklist(f), ItemCarrierKnown)
	if !it.Met || it.Fact == nil || it.Fact.Kind != EvidenceAppointment || it.Fact.ID != "APT-3" || !strings.Contains(it.Fact.Detail, "Acme Freight") {
		t.Fatalf("carrier item = %+v fact %+v", it, it.Fact)
	}
	f.Appointment.Carrier = ""
	it = item(t, ClosureChecklist(f), ItemCarrierKnown)
	if it.Met || !strings.Contains(it.Missing, "APT-3") {
		t.Fatalf("copy without carrier: %+v", it)
	}
	f.Appointment = nil
	if item(t, ClosureChecklist(f), ItemCarrierKnown).Met {
		t.Fatal("no copy, carrier not known")
	}
	f.Load.Appointment = ""
	if it := item(t, ClosureChecklist(f), ItemCarrierKnown); it.Met || it.Missing == "" {
		t.Fatalf("no appointment: %+v", it)
	}
}

func TestChecklistShipConfirmedAndDeparture(t *testing.T) {
	c := ClosureChecklist(closedLoad())
	for _, code := range []string{ItemShipConfirmed, ItemDepartureRecorded, ItemBolIssued} {
		if it := item(t, c, code); it.Met {
			t.Errorf("CLOSED load: %s met", code)
		}
	}
	if c.Next != ItemShipConfirmed || c.Status != StatusOpen {
		t.Fatalf("next = %s status %s", c.Next, c.Status)
	}
	if !strings.Contains(item(t, c, ItemShipConfirmed).Missing, "TrailerDeparted") {
		t.Fatalf("ship_confirmed missing text = %q", item(t, c, ItemShipConfirmed).Missing)
	}

}

func TestChecklistConfirmedLoadFacts(t *testing.T) {
	c := ClosureChecklist(confirmedLoad())
	sc := item(t, c, ItemShipConfirmed)
	if !sc.Met || sc.Fact == nil || sc.Fact.Kind != EvidenceLoad || !strings.Contains(sc.Fact.Detail, "SHIP_CONFIRMED") {
		t.Fatalf("ship_confirmed = %+v fact %+v", sc, sc.Fact)
	}
	dep := item(t, c, ItemDepartureRecorded)
	if !dep.Met || dep.Fact == nil || dep.Fact.Kind != EvidenceBillOfLading || dep.Fact.ID != "BOL-1" {
		t.Fatalf("departure = %+v fact %+v", dep, dep.Fact)
	}
	for _, want := range []string{"TRL-9", "SEAL-77", departed.Format(time.RFC3339)} {
		if !strings.Contains(dep.Fact.Detail, want) {
			t.Errorf("departure detail %q lacks %q", dep.Fact.Detail, want)
		}
	}
}

func TestChecklistIssuedBolFact(t *testing.T) {
	bol := item(t, ClosureChecklist(confirmedLoad()), ItemBolIssued)
	if !bol.Met || bol.Fact == nil || bol.Fact.Kind != EvidenceBillOfLading || bol.Fact.ID != "BOL-1" || !strings.Contains(bol.Fact.Detail, "ISSUED") {
		t.Fatalf("bol = %+v fact %+v", bol, bol.Fact)
	}
}

func TestChecklistCompleteLoad(t *testing.T) {
	f := confirmedLoad()
	f.Packages = pkgs(shippingpackage.StateShipped, 2)
	c := ClosureChecklist(f)
	if c.Status != StatusComplete || c.Unmet != 0 || c.Next != "" {
		t.Fatalf("complete load: status %s unmet %d next %q (unmet items %v)", c.Status, c.Unmet, c.Next, unmetCodes(c))
	}
}

func TestChecklistConfirmedWithoutBol(t *testing.T) {
	f := confirmedLoad()
	f.Bol = nil
	c := ClosureChecklist(f)
	if !item(t, c, ItemShipConfirmed).Met {
		t.Fatal("ship_confirmed is about the load state")
	}
	dep := item(t, c, ItemDepartureRecorded)
	if dep.Met || !strings.Contains(dep.Missing, "bill of lading") {
		t.Fatalf("departure without a bill: %+v", dep)
	}
	if item(t, c, ItemBolIssued).Met {
		t.Fatal("no bill, bol_issued unmet")
	}
	if c.Status != StatusOpen || c.Unmet != 2 || c.Next != ItemDepartureRecorded {
		t.Fatalf("checklist = status %s unmet %d next %s", c.Status, c.Unmet, c.Next)
	}
}

func TestChecklistVoidedBol(t *testing.T) {
	f := confirmedLoad()
	f.Bol.State = billoflading.StateVoided
	c := ClosureChecklist(f)
	if !item(t, c, ItemDepartureRecorded).Met {
		t.Fatal("a void does not undo the departure")
	}
	bol := item(t, c, ItemBolIssued)
	if bol.Met || !strings.Contains(bol.Missing, "VOIDED") || bol.Fact != nil {
		t.Fatalf("voided bill: %+v", bol)
	}
	if c.Status != StatusOpen || c.Unmet != 1 || c.Next != ItemBolIssued {
		t.Fatalf("checklist = status %s unmet %d next %s", c.Status, c.Unmet, c.Next)
	}
}

func TestChecklistBolBeforeDepartureIsNotCounted(t *testing.T) {
	f := closedLoad()
	f.Bol = goodBol()
	c := ClosureChecklist(f)
	if item(t, c, ItemDepartureRecorded).Met || item(t, c, ItemBolIssued).Met {
		t.Fatal("a bill on a load that is not SHIP_CONFIRMED proves no departure")
	}
}

func TestChecklistCancelled(t *testing.T) {
	f := closedLoad()
	f.Load.State = outboundload.StateCancelled
	c := ClosureChecklist(f)
	if c.Status != StatusNotApplicable || len(c.Items) != 0 || c.Unmet != 0 || c.Next != "" {
		t.Fatalf("cancelled checklist = %+v", c)
	}
	if c.Note == "" {
		t.Fatal("a not-applicable checklist says why")
	}
}

func TestChecklistUnmetCountAndNext(t *testing.T) {
	c := ClosureChecklist(closedLoad())
	// door, trailer, loading, packages, closed, carrier met; ship, departure, bol unmet
	if c.Unmet != 3 || c.Next != ItemShipConfirmed {
		t.Fatalf("unmet %d next %s (unmet %v)", c.Unmet, c.Next, unmetCodes(c))
	}
	if got, want := unmetCodes(c), []string{ItemShipConfirmed, ItemDepartureRecorded, ItemBolIssued}; !slices.Equal(got, want) {
		t.Fatalf("unmet = %v, want %v", got, want)
	}
}

func TestChecklistNotSignedDocuments(t *testing.T) {
	c := ClosureChecklist(closedLoad())
	if len(c.NotModelled) == 0 {
		t.Fatal("the checklist says what the model does not hold")
	}
	joined := ""
	for _, n := range c.NotModelled {
		joined += n.Code + " "
		if n.Reason == "" {
			t.Errorf("not-modelled %s has no reason", n.Code)
		}
	}
	for _, want := range []string{NotModelledSignedBol, NotModelledProofOfDelivery} {
		if !strings.Contains(joined, want) {
			t.Errorf("not modelled lacks %s: %s", want, joined)
		}
	}
}

func TestChecklistDoesNotMutateItsInput(t *testing.T) {
	f := confirmedLoad()
	before := slices.Clone(f.Packages)
	_ = ClosureChecklist(f)
	if !slices.Equal(before, f.Packages) {
		t.Fatal("ClosureChecklist changed its input")
	}
}
