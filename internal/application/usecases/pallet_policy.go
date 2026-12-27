package usecases

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
)

// PutPalletPolicy is PUT /pallet-policies/{siteId}.
type PutPalletPolicy struct {
	Policies ports.PalletPolicies
}

// Handle creates or replaces the site's policy.
func (uc *PutPalletPolicy) Handle(ctx context.Context, p palletpolicy.Policy) (palletpolicy.Policy, error) {
	valid, err := palletpolicy.New(p)
	if err != nil {
		return palletpolicy.Policy{}, err
	}
	return valid, uc.Policies.Save(ctx, valid)
}
