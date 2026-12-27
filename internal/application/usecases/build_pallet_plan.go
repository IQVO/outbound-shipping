package usecases

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// BuildPalletPlan is POST /loads/{loadId}/pallet-plans. The plan is advice:
// it changes neither the load nor its packages.
type BuildPalletPlan struct {
	PalletInputs
	UoW      ports.UnitOfWork
	Loads    ports.LoadRepo
	Policies ports.PalletPolicies
	Plans    ports.PalletPlans
	Sink     ports.EventSink
	Clock    ports.Clock
}

// Handle builds, stores and publishes the load's plan. A site without a policy
// is refused (repository.ErrPalletPolicyNotFound) and a load that is neither
// PLANNED nor LOADING too (outboundload.ErrInvalidTransition).
func (uc *BuildPalletPlan) Handle(ctx context.Context, id shared.LoadID) (palletplan.Plan, error) {
	var out palletplan.Plan
	err := uc.UoW.Do(ctx, func(ctx context.Context) error {
		load, err := uc.Loads.Get(ctx, id)
		if err != nil {
			return err
		}
		policy, err := uc.Policies.Get(ctx, load.SiteID())
		if err != nil {
			return err
		}
		if load.State() != outboundload.StatePlanned && load.State() != outboundload.StateLoading {
			return outboundload.ErrInvalidTransition
		}
		previous, err := uc.Plans.Latest(ctx, id)
		if err != nil && !isNoPlan(err) {
			return err
		}
		items, revision, err := uc.revisionOf(ctx, load, policy)
		if err != nil {
			return err
		}
		pallets, unplaced := palletplan.Build(policy, items)
		out = palletplan.Plan{
			LoadID: id, Site: load.SiteID(), Version: previous.Version + 1, InputRevision: revision,
			PlannedAt: uc.Clock.Now().UTC(), Pallets: pallets, Unplaced: unplaced,
		}
		if err := uc.Plans.Save(ctx, out, previous.Version); err != nil {
			return err
		}
		return uc.Sink.PublishPalletPlanEvents(ctx, out.Event())
	})
	if err != nil {
		return palletplan.Plan{}, err
	}
	return out, nil
}

// PalletPlanQuery is GET /loads/{loadId}/pallet-plans/latest and its MCP read.
type PalletPlanQuery struct {
	PalletInputs
	Loads    ports.LoadRepo
	Policies ports.PalletPolicies
	Plans    ports.PalletPlanReader
}

// PalletPlanView is a stored plan and whether its inputs changed since.
type PalletPlanView struct {
	Plan  palletplan.Plan
	Stale bool
}

// Latest returns the load's latest plan.
func (uc *PalletPlanQuery) Latest(ctx context.Context, id shared.LoadID) (PalletPlanView, error) {
	load, err := uc.Loads.Get(ctx, id)
	if err != nil {
		return PalletPlanView{}, err
	}
	plan, err := uc.Plans.Latest(ctx, id)
	if err != nil {
		return PalletPlanView{}, err
	}
	policy, err := uc.Policies.Get(ctx, load.SiteID())
	if err != nil {
		return PalletPlanView{}, err
	}
	_, revision, err := uc.revisionOf(ctx, load, policy)
	if err != nil {
		return PalletPlanView{}, err
	}
	return PalletPlanView{Plan: plan, Stale: revision != plan.InputRevision}, nil
}
