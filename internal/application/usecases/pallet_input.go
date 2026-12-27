package usecases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// packagePage is how many packages of a load one read takes.
const packagePage = 500

// PalletInputs assembles what a pallet plan is built from: the load's
// packages, their typed stop and receiver, and the local product copy.
type PalletInputs struct {
	Pkgs         ports.PackageRepo
	Instructions ports.ShippingInstructions
	Products     ports.ProductFactReader
}

// revisionOf assembles the load's items and the revision of everything the
// plan depends on: the load, its packages, the resolved facts and the policy.
// Short-shipped packages have left the load's freight and are not planned.
func (in PalletInputs) revisionOf(ctx context.Context, load *outboundload.OutboundLoad, policy palletpolicy.Policy) ([]palletplan.Item, string, error) {
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "load %d policy %+v\n", load.Version(), policy) // a hash never fails
	var items []palletplan.Item
	after := ""
	for {
		page, err := in.Pkgs.ListByLoad(ctx, load.ID(), repository.PackageFilter{}, shared.PackageID(after), packagePage)
		if err != nil {
			return nil, "", err
		}
		for _, p := range page {
			if p.State() == shippingpackage.StateShortShipped {
				continue
			}
			item, err := in.item(ctx, p, policy)
			if err != nil {
				return nil, "", err
			}
			items = append(items, item)
			_, _ = fmt.Fprintf(hash, "%d %+v\n", p.Version(), item)
		}
		if len(page) < packagePage {
			return items, hex.EncodeToString(hash.Sum(nil)), nil
		}
		after = string(page[len(page)-1].ID())
	}
}

func (in PalletInputs) item(ctx context.Context, p *shippingpackage.ShippingPackage, policy palletpolicy.Policy) (palletplan.Item, error) {
	item := palletplan.Item{PackageID: p.ID(), MaxLoadOnTopG: policy.DefaultMaxLoadOnTopG}
	if err := in.destination(ctx, p, &item); err != nil {
		return item, err
	}
	sku := ""
	if lines := p.Lines(); len(lines) == 1 {
		sku = lines[0].SKU
	}
	weight := p.WeightG()
	if c := p.Container(); c != nil {
		item.LengthMM, item.WidthMM, item.HeightMM = c.LengthMM, c.WidthMM, c.HeightMM
		if weight <= 0 {
			weight = c.WeightG
		}
		packSKU, err := in.stacking(ctx, c.GTIN, &item)
		if err != nil {
			return item, err
		}
		if packSKU != "" {
			sku = packSKU
		}
	}
	item.WeightG = int(math.Ceil(max(weight, 0)))
	return item, in.classify(ctx, sku, &item)
}

func (in PalletInputs) destination(ctx context.Context, p *shippingpackage.ShippingPackage, item *palletplan.Item) error {
	if p.SourceOrderID() == "" {
		return nil
	}
	instruction, ok, err := in.Instructions.Get(ctx, p.SourceOrderID())
	if err != nil || !ok {
		return err
	}
	item.Receiver, item.Stop = instruction.ReceiverGLN, instruction.StopSequence
	return nil
}

// stacking applies the declaration of the case's level while its GTIN is
// active, and returns the SKU the GTIN names ("" = unknown GTIN).
func (in PalletInputs) stacking(ctx context.Context, gtin string, item *palletplan.Item) (string, error) {
	ref, ok, err := in.Products.PackByGTIN(ctx, gtin)
	if err != nil || !ok || ref.Retired {
		return ref.SKU, err
	}
	s, ok, err := in.Products.Stacking(ctx, ref.SKU, ref.Level)
	if err != nil {
		return "", err
	}
	if ok && s.Declared {
		item.MaxLoadOnTopG = s.MaxLoadOnTopG
	}
	return ref.SKU, nil
}

func (in PalletInputs) classify(ctx context.Context, sku string, item *palletplan.Item) error {
	if sku == "" {
		return nil
	}
	c, ok, err := in.Products.Classification(ctx, sku)
	if err != nil || !ok {
		return err
	}
	item.Classified, item.TemperatureClass, item.DOTClass = true, c.TemperatureClass, c.DOTHazardClass
	return nil
}

// isNoPlan reports a missing pallet plan.
func isNoPlan(err error) bool { return errors.Is(err, repository.ErrPalletPlanNotFound) }
