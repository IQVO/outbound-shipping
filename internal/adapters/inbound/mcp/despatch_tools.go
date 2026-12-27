package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// list_despatch_advices is read parity with GET
// /loads/{loadId}/despatch-advices (ADR 0019).

type listDespatchAdvicesInput struct {
	// LoadID is the outbound load id; required.
	LoadID string `json:"load_id"`
}

type despatchGapView struct {
	PackageID string   `json:"package_id"`
	Reasons   []string `json:"reasons"`
}

type despatchUnitView struct {
	SSCC          string `json:"sscc"`
	PackageID     string `json:"package_id"`
	SourceOrderID string `json:"source_order_id"`
}

type despatchAdviceView struct {
	ReceiverGLN   string             `json:"receiver_gln"`
	Status        string             `json:"status"`
	DepartedAt    string             `json:"departed_at"`
	ShippingUnits []despatchUnitView `json:"shipping_units"`
	Missing       []despatchGapView  `json:"missing"`
}

type despatchAdvicesView struct {
	Items []despatchAdviceView `json:"items"`
}

func toDespatchView(a *despatchadvice.Advice) despatchAdviceView {
	v := despatchAdviceView{
		ReceiverGLN: a.Header().ReceiverGLN, Status: string(a.Status()),
		DepartedAt:    a.Header().DepartedAt.UTC().Format(time.RFC3339),
		ShippingUnits: []despatchUnitView{}, Missing: []despatchGapView{},
	}
	for _, u := range a.Units() {
		v.ShippingUnits = append(v.ShippingUnits, despatchUnitView{SSCC: u.SSCC, PackageID: string(u.PackageID), SourceOrderID: u.SourceOrderID})
	}
	for _, g := range a.Gaps() {
		v.Missing = append(v.Missing, despatchGapView{PackageID: string(g.PackageID), Reasons: g.Reasons})
	}
	return v
}

func (d Deps) listDespatchAdvices(ctx context.Context, in listDespatchAdvicesInput) (despatchAdvicesView, error) {
	id := strings.TrimSpace(in.LoadID)
	if id == "" {
		return despatchAdvicesView{}, errInvalidLoadID
	}
	advices, err := d.Queries.DespatchAdvices(ctx, shared.LoadID(id))
	if err != nil {
		return despatchAdvicesView{}, mapError(err)
	}
	out := despatchAdvicesView{Items: []despatchAdviceView{}}
	for _, a := range advices {
		out.Items = append(out.Items, toDespatchView(a))
	}
	return out, nil
}

func (d Deps) registerDespatchTools(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "list_despatch_advices",
		Description: "The despatch advices of one outbound load, one per receiver that requires one, as GET " +
			"/loads/{loadId}/despatch-advices returns them: receiver GLN, status (ISSUED or INCOMPLETE), departure " +
			"instant, shipping units (SSCC, package, source order) and, when incomplete, the packages missing an " +
			"SSCC or lines. Read-only; fails with load-not-found for an unknown id and invalid-load-id for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listDespatchAdvices)
}
