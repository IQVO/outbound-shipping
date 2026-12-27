package usecases

import (
	"context"
	"errors"
	"math"
	"strconv"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// ErrSSCCPrefixNotConfigured: no GS1 company prefix is configured, so no SSCC
// can be allocated (SHIPPER_GS1_COMPANY_PREFIX has no default).
var ErrSSCCPrefixNotConfigured = errors.New("usecases: no GS1 company prefix is configured")

// AssignSSCC is POST /packages/{packageId}/sscc-assignments, idempotent per
// package.
type AssignSSCC struct {
	UoW     ports.UnitOfWork
	Pkgs    ports.PackageRepo
	Serials ports.SSCCSerials
	// Prefix is the shipper's GS1 company prefix ("" = not configured).
	Prefix string
	// Extension is the SSCC extension digit (never 0: receiving uses it).
	Extension int
}

// Handle returns the package with its SSCC, allocating one when it has none.
func (uc *AssignSSCC) Handle(ctx context.Context, id shared.PackageID) (*shippingpackage.ShippingPackage, error) {
	var out *shippingpackage.ShippingPackage
	err := uc.UoW.Do(ctx, func(ctx context.Context) error {
		p, err := uc.Pkgs.Get(ctx, id)
		if err != nil {
			return err
		}
		out = p
		if p.SSCC() != "" {
			return nil
		}
		return uc.assign(ctx, p)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (uc *AssignSSCC) assign(ctx context.Context, p *shippingpackage.ShippingPackage) error {
	if uc.Prefix == "" {
		return ErrSSCCPrefixNotConfigured
	}
	serial, err := uc.Serials.Next(ctx, uc.Prefix, maxSerial(uc.Prefix))
	if err != nil {
		return err
	}
	if serial > maxSerial(uc.Prefix) {
		return repository.ErrSSCCSerialExhausted
	}
	code, err := gs1.BuildSSCC(uc.Extension, uc.Prefix, strconv.FormatInt(serial, 10))
	if err != nil {
		return err
	}
	loaded := p.Version()
	if err := p.AssignSSCC(code); err != nil {
		return err
	}
	return uc.Pkgs.Save(ctx, p, loaded)
}

// maxSerial is the largest serial reference that fits beside the extension
// digit, the prefix and the check digit of an 18-digit SSCC.
func maxSerial(prefix string) int64 {
	return int64(math.Pow10(16-len(prefix))) - 1
}
