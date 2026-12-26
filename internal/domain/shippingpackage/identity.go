package shippingpackage

import (
	"slices"

	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
)

// Line is one SKU quantity inside a package, as PackageManifested stated it
// (ADR 0019). A package whose lines the producer did not know has none.
type Line struct {
	SKU      string
	Quantity int
}

// Container is the own container a package ships in (PackageManifested,
// own-container packs only). It is kept for pallet planning.
type Container struct {
	Source   string
	GTIN     string
	LengthMM int
	WidthMM  int
	HeightMM int
	WeightG  float64
}

// SSCC returns the package's shipping-unit identity ("" before assignment).
func (p *ShippingPackage) SSCC() string { return p.sscc }

// Lines returns the manifested lines (a copy; empty when unknown).
func (p *ShippingPackage) Lines() []Line { return slices.Clone(p.lines) }

// Container returns the own container, or nil when the package has none.
func (p *ShippingPackage) Container() *Container { return cloneContainer(p.container) }

func cloneContainer(c *Container) *Container {
	if c == nil {
		return nil
	}
	out := *c
	return &out
}

// AssignSSCC gives the package its shipping-unit identity, once: a package
// that already has one keeps it (nothing changes). A short-shipped package is
// not a shipping unit (ErrInvalidTransition); a shipped one may still be
// assigned, so an incomplete despatch advice can be completed. It raises no
// event; the version moves so two concurrent assignments cannot both win.
func (p *ShippingPackage) AssignSSCC(code gs1.SSCC) error {
	if p.sscc != "" {
		return nil
	}
	if code.IsZero() {
		return ErrRequiredField
	}
	if p.state == StateShortShipped {
		return ErrInvalidTransition
	}
	p.sscc = code.String()
	p.version++
	return nil
}
