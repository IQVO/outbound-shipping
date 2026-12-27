package usecases

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
)

// ProductConsumer names the product-master consumer in the inbox.
const ProductConsumer = "product"

// The pack levels product-master declares stacking for.
const (
	packLevelInner = "INNER"
	packLevelCase  = "CASE"
)

// ApplyProductFacts keeps the local copy of product-master's pack levels,
// stacking and classification (ADR 0020). An older version changes nothing.
type ApplyProductFacts struct {
	Intake
	Products ports.ProductFacts
}

// HandlePack applies ProductPackLevelDeclared (Retired false) or
// ProductPackLevelRetired (Retired true); a retirement also drops the level's
// stacking.
func (uc *ApplyProductFacts) HandlePack(ctx context.Context, eventID string, p repository.PackRef) (Outcome, error) {
	return uc.apply(ctx, ProductConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if p.SKU == "" || p.Level == "" || p.GTIN == "" || p.Version < 1 {
			return "", invalidf("pack level fact needs sku, level, gtin and version")
		}
		if _, err := uc.Products.SavePack(ctx, p); err != nil {
			return "", err
		}
		if p.Retired && (p.Level == packLevelInner || p.Level == packLevelCase) {
			drop := repository.Stacking{SKU: p.SKU, Level: p.Level, Version: p.Version}
			if _, err := uc.Products.SaveStacking(ctx, drop); err != nil {
				return "", err
			}
		}
		return OutcomeApplied, nil
	})
}

// HandleStacking applies ProductStackingDeclared.
func (uc *ApplyProductFacts) HandleStacking(ctx context.Context, eventID string, s repository.Stacking) (Outcome, error) {
	return uc.apply(ctx, ProductConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if s.SKU == "" || s.Level == "" || s.Version < 1 || s.MaxLoadOnTopG < 0 {
			return "", invalidf("stacking fact needs sku, level, a non-negative max load and version")
		}
		s.Declared = true
		if _, err := uc.Products.SaveStacking(ctx, s); err != nil {
			return "", err
		}
		return OutcomeApplied, nil
	})
}

// HandleClassification applies ProductClassified.
func (uc *ApplyProductFacts) HandleClassification(ctx context.Context, eventID string, c repository.Classification) (Outcome, error) {
	return uc.apply(ctx, ProductConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if c.SKU == "" || c.Version < 1 {
			return "", invalidf("classification needs sku and version")
		}
		if _, err := uc.Products.SaveClassification(ctx, c); err != nil {
			return "", err
		}
		return OutcomeApplied, nil
	})
}
