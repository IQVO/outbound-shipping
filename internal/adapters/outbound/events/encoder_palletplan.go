package events

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/outbox"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// EntityPalletBuildPlan is the `type` entity segment of the pallet build plan.
const EntityPalletBuildPlan = "palletbuildplan"

type plannedPallet struct {
	Sequence     int      `json:"sequence"`
	StopSequence int      `json:"stop_sequence"`
	HeightMM     int      `json:"height_mm"`
	WeightG      int      `json:"weight_g"`
	PackageIDs   []string `json:"package_ids"`
}

type unplacedPackage struct {
	PackageID string `json:"package_id"`
	Reason    string `json:"reason"`
}

type palletBuildPlannedData struct {
	LoadID   string            `json:"load_id"`
	SiteID   string            `json:"site_id"`
	Pallets  []plannedPallet   `json:"pallets"`
	Unplaced []unplacedPackage `json:"unplaced"`
	Version  int64             `json:"version"`
}

// EncodePalletPlanEvent maps one PalletBuildPlanned to its outbox messages;
// subject and key are the load id.
func EncodePalletPlanEvent(id string, e palletplan.Planned) ([]outbox.Message, error) {
	data := palletBuildPlannedData{
		LoadID: string(e.LoadID), SiteID: string(e.Site), Version: e.Version,
		Pallets: make([]plannedPallet, 0, len(e.Pallets)), Unplaced: make([]unplacedPackage, 0, len(e.Unplaced)),
	}
	for _, p := range e.Pallets {
		data.Pallets = append(data.Pallets, plannedPallet{
			Sequence: p.Sequence, StopSequence: p.StopSequence, HeightMM: p.HeightMM,
			WeightG: p.WeightG, PackageIDs: idStrings(p.PackageIDs),
		})
	}
	for _, u := range e.Unplaced {
		data.Unplaced = append(data.Unplaced, unplacedPackage{PackageID: string(u.PackageID), Reason: string(u.Reason)})
	}
	return encodeBoth(id, EntityPalletBuildPlan, "PalletBuildPlanned", string(e.LoadID), e.At, data)
}

func idStrings(ids []shared.PackageID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return out
}

// PublishPalletPlanEvents enqueues the pallet build plans built.
func (s *Sink) PublishPalletPlanEvents(ctx context.Context, evs ...palletplan.Planned) error {
	return s.publish(ctx, len(evs), func(i int) ([]outbox.Message, error) {
		return EncodePalletPlanEvent(s.id(), evs[i])
	})
}
