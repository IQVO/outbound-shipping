package usecases

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// DespatchAdvices returns the load's despatch advices, ordered by receiver
// (GET /loads/{loadId}/despatch-advices and the MCP read).
func (uc *Queries) DespatchAdvices(ctx context.Context, load shared.LoadID) ([]*despatchadvice.Advice, error) {
	if _, err := uc.Loads.Get(ctx, load); err != nil {
		return nil, err
	}
	return uc.Advices.ListByLoad(ctx, load)
}
