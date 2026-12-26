package despatchadvice_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

var (
	departed = time.Date(2026, 11, 6, 16, 1, 30, 0, time.UTC)
	issuedAt = departed.Add(time.Minute)
	header   = despatchadvice.Header{LoadID: "load-1", Site: "SITE-1", ReceiverGLN: "4012345000009", TrailerID: "trl-1", DepartedAt: departed}
)

func full(id string) despatchadvice.Candidate {
	return despatchadvice.Candidate{
		PackageID: shared.PackageID("p-" + id), SourceOrderID: "ord", SSCC: "140123450000000013",
		Lines: []shippingpackage.Line{{SKU: "sku", Quantity: 2}},
	}
}

func TestAssembleIssuesACompleteAdvice(t *testing.T) {
	a, err := despatchadvice.Assemble(header, []despatchadvice.Candidate{full("1"), full("2")}, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status() != despatchadvice.StatusIssued || len(a.Units()) != 2 || len(a.Gaps()) != 0 || a.Version() != 1 || a.Header() != header {
		t.Fatalf("advice = %s units=%d gaps=%d v=%d", a.Status(), len(a.Units()), len(a.Gaps()), a.Version())
	}
	events := a.PullEvents()
	if len(events) != 1 || events[0].Version != 1 || len(events[0].Units) != 2 || !events[0].At.Equal(issuedAt) || events[0].ReceiverGLN != header.ReceiverGLN {
		t.Fatalf("events = %+v", events)
	}
	if len(a.PullEvents()) != 0 {
		t.Fatal("events handed over twice")
	}
	if changed, err := a.Complete(nil, issuedAt); changed || err != nil {
		t.Fatalf("an issued advice changed: %v %v", changed, err)
	}
}

func TestIncompleteAdviceNamesGapsAndCompletes(t *testing.T) {
	noSSCC, noLines := full("1"), full("2")
	noSSCC.SSCC = ""
	noLines.Lines = nil
	a, err := despatchadvice.Assemble(header, []despatchadvice.Candidate{noSSCC, noLines}, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	gaps := a.Gaps()
	if a.Status() != despatchadvice.StatusIncomplete || len(a.Units()) != 0 || len(a.PullEvents()) != 0 || len(gaps) != 2 ||
		gaps[0].PackageID != noSSCC.PackageID || gaps[0].Reasons[0] != despatchadvice.ReasonNoSSCC ||
		gaps[1].Reasons[0] != despatchadvice.ReasonNoLines {
		t.Fatalf("advice = %s gaps=%+v", a.Status(), gaps)
	}

}

func TestCompleteAnIncompleteAdvice(t *testing.T) {
	noSSCC, noLines := full("1"), full("2")
	noSSCC.SSCC = ""
	noLines.Lines = nil
	a, err := despatchadvice.Assemble(header, []despatchadvice.Candidate{noSSCC, noLines}, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name    string
		units   []despatchadvice.Candidate
		changed bool
		version int64
		gaps    int
		events  int
	}{
		{name: "same gaps", units: []despatchadvice.Candidate{noSSCC, noLines}, version: 1, gaps: 2},
		{name: "fewer gaps", units: []despatchadvice.Candidate{full("1"), noLines}, changed: true, version: 2, gaps: 1},
		{name: "complete", units: []despatchadvice.Candidate{full("1"), full("2")}, changed: true, version: 3, events: 1},
	}
	for _, step := range steps {
		changed, err := a.Complete(step.units, issuedAt)
		got := []any{changed, err, a.Version(), len(a.Gaps()), len(a.PullEvents())}
		want := []any{step.changed, error(nil), step.version, step.gaps, step.events}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", step.name, got, want)
		}
	}
	if a.Status() != despatchadvice.StatusIssued {
		t.Fatalf("status = %s", a.Status())
	}
}

func TestAdviceRefusals(t *testing.T) {
	one := []despatchadvice.Candidate{full("1")}
	if _, err := despatchadvice.Assemble(header, nil, issuedAt); !errors.Is(err, despatchadvice.ErrNoShippingUnits) {
		t.Fatalf("no units: %v", err)
	}
	if _, err := despatchadvice.Assemble(header, one, time.Time{}); !errors.Is(err, despatchadvice.ErrRequiredField) {
		t.Fatalf("no time: %v", err)
	}
	for _, mutate := range []func(*despatchadvice.Header){
		func(h *despatchadvice.Header) { h.LoadID = "" },
		func(h *despatchadvice.Header) { h.Site = "" },
		func(h *despatchadvice.Header) { h.ReceiverGLN = "" },
		func(h *despatchadvice.Header) { h.DepartedAt = time.Time{} },
	} {
		h := header
		mutate(&h)
		if _, err := despatchadvice.Assemble(h, one, issuedAt); !errors.Is(err, despatchadvice.ErrRequiredField) {
			t.Fatalf("header %+v: %v", h, err)
		}
	}
	gap := full("1")
	gap.SSCC = ""
	a, err := despatchadvice.Assemble(header, []despatchadvice.Candidate{gap}, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Complete(nil, issuedAt); !errors.Is(err, despatchadvice.ErrNoShippingUnits) {
		t.Fatalf("complete with no units: %v", err)
	}
	if _, err := a.Complete(one, time.Time{}); !errors.Is(err, despatchadvice.ErrRequiredField) {
		t.Fatalf("complete without time: %v", err)
	}
}

func TestRehydrate(t *testing.T) {
	ok := despatchadvice.RehydrateParams{Header: header, Status: despatchadvice.StatusIncomplete, Version: 1}
	a, err := despatchadvice.Rehydrate(ok)
	if err != nil || a.Status() != despatchadvice.StatusIncomplete || a.Version() != 1 {
		t.Fatalf("rehydrate: %v", err)
	}
	for _, mutate := range []func(*despatchadvice.RehydrateParams){
		func(p *despatchadvice.RehydrateParams) { p.Header.LoadID = "" },
		func(p *despatchadvice.RehydrateParams) { p.Header.ReceiverGLN = "" },
		func(p *despatchadvice.RehydrateParams) { p.Version = 0 },
		func(p *despatchadvice.RehydrateParams) { p.Status = "OTHER" },
	} {
		p := ok
		mutate(&p)
		if _, err := despatchadvice.Rehydrate(p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}
