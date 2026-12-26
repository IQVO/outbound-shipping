package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// ErrShippingUnitLabelMissing: with SSCC_CLOSE_GATE=on, a load does not close
// while a loaded package of an advice-requiring receiver has no SSCC.
var ErrShippingUnitLabelMissing = errors.New("usecases: a shipping unit of a receiver that requires a despatch advice has no SSCC")

// LabelGate is the optional close gate (ADR 0019).
type LabelGate struct {
	ReceiverLookup
}

// check refuses when an unlabelled LOADED package needs a label. A nil gate
// (the default) never refuses.
func (g *LabelGate) check(ctx context.Context, pkgs []*shippingpackage.ShippingPackage) error {
	if g == nil {
		return nil
	}
	for _, p := range pkgs {
		if p.State() != shippingpackage.StateLoaded || p.SSCC() != "" {
			continue
		}
		gln, err := g.adviceReceiver(ctx, p)
		if err != nil {
			return err
		}
		if gln != "" {
			return ErrShippingUnitLabelMissing
		}
	}
	return nil
}
