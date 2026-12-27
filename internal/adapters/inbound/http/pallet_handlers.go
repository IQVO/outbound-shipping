package http

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// The wire shapes of ADR 0020 (snake_case).

type palletPolicyRequest struct {
	BaseLengthMM         int `json:"base_length_mm"`
	BaseWidthMM          int `json:"base_width_mm"`
	MaxHeightMM          int `json:"max_height_mm"`
	MaxGrossWeightG      int `json:"max_gross_weight_g"`
	PalletTareG          int `json:"pallet_tare_g"`
	DefaultMaxLoadOnTopG int `json:"default_max_load_on_top_g"`
}

type palletPolicyResponse struct {
	SiteID string `json:"site_id"`
	palletPolicyRequest
}

type palletResponse struct {
	Sequence               int      `json:"sequence"`
	StopSequence           int      `json:"stop_sequence"`
	HeightMM               int      `json:"height_mm"`
	WeightG                int      `json:"weight_g"`
	PackageIDs             []string `json:"package_ids"`
	UnclassifiedPackageIDs []string `json:"unclassified_package_ids"`
}

type unplacedResponse struct {
	PackageID string `json:"package_id"`
	Reason    string `json:"reason"`
}

type palletPlanResponse struct {
	LoadID    string             `json:"load_id"`
	SiteID    string             `json:"site_id"`
	Version   int64              `json:"version"`
	PlannedAt string             `json:"planned_at"`
	Stale     bool               `json:"stale"`
	Pallets   []palletResponse   `json:"pallets"`
	Unplaced  []unplacedResponse `json:"unplaced"`
}

// handlePutPalletPolicy is PUT /pallet-policies/{siteId}.
func (s *Server) handlePutPalletPolicy(w http.ResponseWriter, r *http.Request) {
	var req palletPolicyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	p, err := s.PalletPolicy.Handle(r.Context(), palletpolicy.Policy{
		Site: shared.SiteID(chi.URLParam(r, "siteId")), BaseLengthMM: req.BaseLengthMM,
		BaseWidthMM: req.BaseWidthMM, MaxHeightMM: req.MaxHeightMM, MaxGrossWeightG: req.MaxGrossWeightG,
		PalletTareG: req.PalletTareG, DefaultMaxLoadOnTopG: req.DefaultMaxLoadOnTopG,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, palletPolicyResponse{SiteID: string(p.Site), palletPolicyRequest: req})
}

// handleBuildPalletPlan is POST /loads/{loadId}/pallet-plans.
func (s *Server) handleBuildPalletPlan(w http.ResponseWriter, r *http.Request) {
	plan, err := s.BuildPallets.Handle(r.Context(), shared.LoadID(chi.URLParam(r, "loadId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPalletPlanResponse(usecases.PalletPlanView{Plan: plan}))
}

// handleLatestPalletPlan is GET /loads/{loadId}/pallet-plans/latest.
func (s *Server) handleLatestPalletPlan(w http.ResponseWriter, r *http.Request) {
	view, err := s.PalletPlans.Latest(r.Context(), shared.LoadID(chi.URLParam(r, "loadId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPalletPlanResponse(view))
}

func toPalletPlanResponse(v usecases.PalletPlanView) palletPlanResponse {
	out := palletPlanResponse{
		LoadID: string(v.Plan.LoadID), SiteID: string(v.Plan.Site), Version: v.Plan.Version,
		PlannedAt: v.Plan.PlannedAt.UTC().Format(time.RFC3339Nano), Stale: v.Stale,
		Pallets: []palletResponse{}, Unplaced: []unplacedResponse{},
	}
	for _, p := range v.Plan.Pallets {
		out.Pallets = append(out.Pallets, toPalletResponse(p))
	}
	for _, u := range v.Plan.Unplaced {
		out.Unplaced = append(out.Unplaced, unplacedResponse{PackageID: string(u.PackageID), Reason: string(u.Reason)})
	}
	return out
}

func toPalletResponse(p palletplan.Pallet) palletResponse {
	out := palletResponse{
		Sequence: p.Sequence, StopSequence: p.StopSequence, HeightMM: p.HeightMM, WeightG: p.WeightG,
		PackageIDs: []string{}, UnclassifiedPackageIDs: []string{},
	}
	for _, id := range p.PackageIDs {
		out.PackageIDs = append(out.PackageIDs, string(id))
	}
	for _, id := range p.Unclassified {
		out.UnclassifiedPackageIDs = append(out.UnclassifiedPackageIDs, string(id))
	}
	return out
}
