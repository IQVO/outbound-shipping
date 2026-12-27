package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// get_pallet_plan is read parity with GET /loads/{loadId}/pallet-plans/latest
// (ADR 0020).

type getPalletPlanInput struct {
	// LoadID is the outbound load id; required.
	LoadID string `json:"load_id"`
}

type palletView struct {
	Sequence     int      `json:"sequence"`
	StopSequence int      `json:"stop_sequence"`
	HeightMM     int      `json:"height_mm"`
	WeightG      int      `json:"weight_g"`
	PackageIDs   []string `json:"package_ids"`
}

type unplacedView struct {
	PackageID string `json:"package_id"`
	Reason    string `json:"reason"`
}

type palletPlanView struct {
	LoadID    string         `json:"load_id"`
	Version   int64          `json:"version"`
	PlannedAt string         `json:"planned_at"`
	Stale     bool           `json:"stale"`
	Pallets   []palletView   `json:"pallets"`
	Unplaced  []unplacedView `json:"unplaced"`
}

func (d Deps) getPalletPlan(ctx context.Context, in getPalletPlanInput) (palletPlanView, error) {
	id := strings.TrimSpace(in.LoadID)
	if id == "" {
		return palletPlanView{}, errInvalidLoadID
	}
	v, err := d.PalletPlans.Latest(ctx, shared.LoadID(id))
	if err != nil {
		return palletPlanView{}, mapError(err)
	}
	out := palletPlanView{
		LoadID: id, Version: v.Plan.Version, PlannedAt: v.Plan.PlannedAt.UTC().Format(time.RFC3339), Stale: v.Stale,
		Pallets: []palletView{}, Unplaced: []unplacedView{},
	}
	for _, p := range v.Plan.Pallets {
		ids := []string{}
		for _, pkg := range p.PackageIDs {
			ids = append(ids, string(pkg))
		}
		out.Pallets = append(out.Pallets, palletView{
			Sequence: p.Sequence, StopSequence: p.StopSequence, HeightMM: p.HeightMM, WeightG: p.WeightG, PackageIDs: ids,
		})
	}
	for _, u := range v.Plan.Unplaced {
		out.Unplaced = append(out.Unplaced, unplacedView{PackageID: string(u.PackageID), Reason: string(u.Reason)})
	}
	return out, nil
}

func (d Deps) registerPalletTools(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "get_pallet_plan",
		Description: "The latest advisory pallet build plan of one outbound load, as GET " +
			"/loads/{loadId}/pallet-plans/latest returns it: pallets in loading order (stop, height, gross weight, " +
			"packages), the packages left unplaced with their reason, and whether the inputs changed since (stale). " +
			"Read-only; fails with load-not-found, pallet-plan-not-found for a load never planned, and " +
			"invalid-load-id for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getPalletPlan)
}
