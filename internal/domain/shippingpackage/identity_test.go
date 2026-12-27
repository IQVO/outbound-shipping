package shippingpackage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

func TestAssignSSCCOnce(t *testing.T) {
	lines := []shippingpackage.Line{{SKU: "sku-1", Quantity: 2}}
	box := &shippingpackage.Container{Source: "OWN_CONTAINER", GTIN: "04012345000009", LengthMM: 1, WidthMM: 2, HeightMM: 3, WeightG: 4}
	p, err := shippingpackage.Expect(shippingpackage.ExpectInput{
		PackageID: "p1", Site: "SITE-1", At: time.Now(), Lines: lines, Container: box,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines[0].Quantity, box.GTIN = 99, "changed"
	if p.Lines()[0].Quantity != 2 || p.Container().GTIN != "04012345000009" || p.SSCC() != "" {
		t.Fatalf("aggregate shares state: %+v %+v", p.Lines(), p.Container())
	}
	if err := p.AssignSSCC(gs1.SSCC{}); !errors.Is(err, shippingpackage.ErrRequiredField) {
		t.Fatalf("zero sscc: %v", err)
	}
	first, _ := gs1.BuildSSCC(1, "4012345", "1")
	second, _ := gs1.BuildSSCC(1, "4012345", "2")
	if err := p.AssignSSCC(first); err != nil || p.SSCC() != first.String() || p.Version() != 2 || len(p.PullEvents()) != 0 {
		t.Fatalf("assign: %v %s v=%d", err, p.SSCC(), p.Version())
	}
	if err := p.AssignSSCC(second); err != nil || p.SSCC() != first.String() || p.Version() != 2 {
		t.Fatalf("second assignment must keep the first: %v %s v=%d", err, p.SSCC(), p.Version())
	}
}

func TestShortShippedPackageGetsNoSSCC(t *testing.T) {
	p, err := shippingpackage.Expect(shippingpackage.ExpectInput{PackageID: "p1", Site: "SITE-1", At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if p.Container() != nil || len(p.Lines()) != 0 {
		t.Fatal("unknown contents must stay empty")
	}
	if err := p.MarkShortShipped("DIVERTED", time.Now()); err != nil {
		t.Fatal(err)
	}
	code, _ := gs1.BuildSSCC(1, "4012345", "1")
	if err := p.AssignSSCC(code); !errors.Is(err, shippingpackage.ErrInvalidTransition) || p.SSCC() != "" {
		t.Fatalf("short-shipped: %v", err)
	}
}
