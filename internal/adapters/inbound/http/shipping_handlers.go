package http

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
)

// The wire shapes of ADR 0019 (snake_case).

type receiverProfileRequest struct {
	DespatchAdviceRequired *bool  `json:"despatch_advice_required"`
	LabelFormat            string `json:"label_format"`
}

type receiverProfileResponse struct {
	GLN                    string `json:"gln"`
	DespatchAdviceRequired bool   `json:"despatch_advice_required"`
	LabelFormat            string `json:"label_format"`
}

type shippingInstructionsRequest struct {
	ReceiverGLN  string `json:"receiver_gln"`
	StopSequence *int   `json:"stop_sequence,omitempty"`
}

type shippingInstructionsResponse struct {
	SourceOrderID string `json:"source_order_id"`
	ReceiverGLN   string `json:"receiver_gln"`
	StopSequence  int    `json:"stop_sequence,omitempty"`
}

type ssccResponse struct {
	PackageID        string `json:"package_id"`
	SSCC             string `json:"sscc"`
	HumanReadable    string `json:"human_readable"`
	GS1ElementString string `json:"gs1_element_string"`
}

type adviceLineResponse struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

type adviceUnitResponse struct {
	SSCC          string               `json:"sscc"`
	PackageID     string               `json:"package_id"`
	SourceOrderID string               `json:"source_order_id"`
	Lines         []adviceLineResponse `json:"lines"`
}

type adviceGapResponse struct {
	PackageID string   `json:"package_id"`
	Reasons   []string `json:"reasons"`
}

type adviceResponse struct {
	LoadID        string               `json:"load_id"`
	SiteID        string               `json:"site_id"`
	ReceiverGLN   string               `json:"receiver_gln"`
	TrailerID     string               `json:"trailer_id"`
	DepartedAt    string               `json:"departed_at"`
	Status        string               `json:"status"`
	ShippingUnits []adviceUnitResponse `json:"shipping_units"`
	Missing       []adviceGapResponse  `json:"missing"`
	Version       int64                `json:"version"`
}

type adviceList struct {
	Items []adviceResponse `json:"items"`
}

// handleAssignSSCC is POST /packages/{packageId}/sscc-assignments.
func (s *Server) handleAssignSSCC(w http.ResponseWriter, r *http.Request) {
	p, err := s.AssignSSCC.Handle(r.Context(), shared.PackageID(chi.URLParam(r, "packageId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	code, err := gs1.ParseSSCC(p.SSCC())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ssccResponse{
		PackageID: string(p.ID()), SSCC: code.String(),
		HumanReadable: code.HumanReadable(), GS1ElementString: "00" + code.String(),
	})
}

// handlePutReceiverProfile is PUT /receiver-profiles/{gln}.
func (s *Server) handlePutReceiverProfile(w http.ResponseWriter, r *http.Request) {
	var req receiverProfileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if req.DespatchAdviceRequired == nil {
		writeProblem(w, r, badRequest, "despatch_advice_required is required")
		return
	}
	p, err := s.Profiles.Put(r.Context(), chi.URLParam(r, "gln"), *req.DespatchAdviceRequired, req.LabelFormat)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileResponse(p))
}

// handleGetReceiverProfile is GET /receiver-profiles/{gln}.
func (s *Server) handleGetReceiverProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.Profiles.Get(r.Context(), chi.URLParam(r, "gln"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileResponse(p))
}

func toProfileResponse(p receiverprofile.Profile) receiverProfileResponse {
	return receiverProfileResponse{GLN: p.GLN, DespatchAdviceRequired: p.DespatchAdviceRequired, LabelFormat: p.LabelFormat}
}

// handlePutShippingInstructions is PUT /orders/{sourceOrderId}/shipping-instructions.
func (s *Server) handlePutShippingInstructions(w http.ResponseWriter, r *http.Request) {
	var req shippingInstructionsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	in, err := s.Instructions.Handle(r.Context(), chi.URLParam(r, "sourceOrderId"), req.ReceiverGLN, req.StopSequence)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, shippingInstructionsResponse{SourceOrderID: in.SourceOrderID, ReceiverGLN: in.ReceiverGLN, StopSequence: in.StopSequence})
}

// handleListDespatchAdvices is GET /loads/{loadId}/despatch-advices.
func (s *Server) handleListDespatchAdvices(w http.ResponseWriter, r *http.Request) {
	advices, err := s.Queries.DespatchAdvices(r.Context(), shared.LoadID(chi.URLParam(r, "loadId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdviceList(advices))
}

// handleCompleteDespatchAdvices is POST /loads/{loadId}/despatch-advices.
func (s *Server) handleCompleteDespatchAdvices(w http.ResponseWriter, r *http.Request) {
	advices, err := s.Despatch.Handle(r.Context(), shared.LoadID(chi.URLParam(r, "loadId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdviceList(advices))
}

func toAdviceList(advices []*despatchadvice.Advice) adviceList {
	out := adviceList{Items: make([]adviceResponse, 0, len(advices))}
	for _, a := range advices {
		out.Items = append(out.Items, toAdviceResponse(a))
	}
	return out
}

func toAdviceResponse(a *despatchadvice.Advice) adviceResponse {
	h := a.Header()
	out := adviceResponse{
		LoadID: string(h.LoadID), SiteID: string(h.Site), ReceiverGLN: h.ReceiverGLN,
		TrailerID: string(h.TrailerID), DepartedAt: h.DepartedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		Status: string(a.Status()), Version: a.Version(),
		ShippingUnits: []adviceUnitResponse{}, Missing: []adviceGapResponse{},
	}
	for _, u := range a.Units() {
		unit := adviceUnitResponse{SSCC: u.SSCC, PackageID: string(u.PackageID), SourceOrderID: u.SourceOrderID}
		for _, l := range u.Lines {
			unit.Lines = append(unit.Lines, adviceLineResponse{SKU: l.SKU, Quantity: l.Quantity})
		}
		out.ShippingUnits = append(out.ShippingUnits, unit)
	}
	for _, g := range a.Gaps() {
		out.Missing = append(out.Missing, adviceGapResponse{PackageID: string(g.PackageID), Reasons: g.Reasons})
	}
	return out
}
