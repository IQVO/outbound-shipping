package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// The read-parity tools (docs/adr/0013-agent-surfaces.md): get_load,
// list_loads and get_bill_of_lading, each wrapping the Queries use case that
// already backs a REST GET (GetLoad, ListLoads, GetBillOfLading). They add no
// read model and no write path.

// --- tool inputs and views ---------------------------------------------------

// getLoadInput selects one load (GET /loads/{loadId}).
type getLoadInput struct {
	// LoadID is the outbound load id; required.
	LoadID string `json:"load_id"`
}

// listLoadsInput narrows list_loads (GET /loads). Every optional field
// carries omitempty (TestMCPOptionalToolInputsCarryOmitempty).
type listLoadsInput struct {
	// SiteID narrows to one site; empty means every site.
	SiteID string `json:"site_id,omitempty"`
	// State narrows to one load state (PLANNED, LOADING, CLOSED,
	// SHIP_CONFIRMED, CANCELLED).
	State string `json:"state,omitempty"`
	// OperatingDate narrows to one operating date (YYYY-MM-DD).
	OperatingDate string `json:"operating_date,omitempty"`
	// Limit caps the page; default 50, max 200.
	Limit int `json:"limit,omitempty"`
	// Cursor is the next_cursor of the previous page.
	Cursor string `json:"cursor,omitempty"`
}

// getBillOfLadingInput selects one bill of lading (GET
// /bills-of-lading/{bolNumber}).
type getBillOfLadingInput struct {
	// BolNumber is the bill of lading number; required.
	BolNumber string `json:"bol_number"`
}

type shortShipView struct {
	PackageID string `json:"package_id"`
	Reason    string `json:"reason"`
}

// loadView is the load as GET /loads/{loadId} returns it.
type loadView struct {
	ID            string          `json:"id"`
	SiteID        string          `json:"site_id"`
	CptID         string          `json:"cpt_id"`
	OperatingDate string          `json:"operating_date"`
	ShipMethod    string          `json:"ship_method"`
	Cutoff        string          `json:"cutoff"`
	State         string          `json:"state"`
	DoorCode      string          `json:"door_code,omitempty"`
	TrailerID     string          `json:"trailer_id,omitempty"`
	AppointmentID string          `json:"appointment_id,omitempty"`
	ShortShips    []shortShipView `json:"short_ships"`
	PackageCount  int             `json:"package_count"`
	Version       int64           `json:"version"`
}

// loadPageView is one page of GET /loads; next_cursor is absent on the last
// page.
type loadPageView struct {
	Items      []loadView `json:"items"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// bolView is the bill of lading as GET /bills-of-lading/{bolNumber} returns it.
type bolView struct {
	BolNumber    string  `json:"bol_number"`
	LoadID       string  `json:"load_id"`
	SiteID       string  `json:"site_id"`
	Carrier      string  `json:"carrier"`
	CarrierScac  string  `json:"carrier_scac,omitempty"`
	TrailerID    string  `json:"trailer_id"`
	SealNumber   string  `json:"seal_number"`
	PackageCount int     `json:"package_count"`
	TotalWeightG float64 `json:"total_weight_g"`
	IssuedAt     string  `json:"issued_at"`
	VoidedAt     string  `json:"voided_at,omitempty"`
	VoidReason   string  `json:"void_reason,omitempty"`
	State        string  `json:"state"`
	Version      int64   `json:"version"`
}

func toLoadView(l *outboundload.OutboundLoad) loadView {
	shorts := make([]shortShipView, 0, len(l.ShortShips()))
	for _, s := range l.ShortShips() {
		shorts = append(shorts, shortShipView{PackageID: string(s.PackageID), Reason: s.Reason})
	}
	return loadView{
		ID: string(l.ID()), SiteID: string(l.SiteID()), CptID: string(l.CptID()),
		OperatingDate: string(l.OperatingDate()), ShipMethod: string(l.ShipMethod()),
		Cutoff: l.Cutoff().UTC().Format(time.RFC3339), State: string(l.State()),
		DoorCode: string(l.Door()), TrailerID: string(l.Trailer()),
		AppointmentID: string(l.Appointment()), ShortShips: shorts,
		PackageCount: l.PackageCount(), Version: l.Version(),
	}
}

func toBolView(b *billoflading.BillOfLading) bolView {
	v := bolView{
		BolNumber: string(b.BolNumber()), LoadID: string(b.LoadID()), SiteID: string(b.SiteID()),
		Carrier: b.Carrier(), CarrierScac: b.CarrierScac(), TrailerID: string(b.TrailerID()),
		SealNumber: b.SealNumber(), PackageCount: b.PackageCount(), TotalWeightG: b.TotalWeightG(),
		IssuedAt:   b.IssuedAt().UTC().Format(time.RFC3339),
		VoidReason: b.VoidReason(), State: string(b.State()), Version: b.Version(),
	}
	if !b.VoidedAt().IsZero() {
		v.VoidedAt = b.VoidedAt().UTC().Format(time.RFC3339)
	}
	return v
}

// validLoadState reports whether s is a load state (the REST adapter's
// GET /loads state filter accepts exactly these).
func validLoadState(s string) bool {
	switch outboundload.State(s) {
	case outboundload.StatePlanned, outboundload.StateLoading, outboundload.StateClosed,
		outboundload.StateShipConfirmed, outboundload.StateCancelled:
		return true
	}
	return false
}

// --- handlers (read parity with the REST GETs) --------------------------------

// getLoad is GET /loads/{loadId}, through the same Queries.GetLoad.
func (d Deps) getLoad(ctx context.Context, in getLoadInput) (loadView, error) {
	id := strings.TrimSpace(in.LoadID)
	if id == "" {
		return loadView{}, errInvalidLoadID
	}
	load, err := d.Queries.GetLoad(ctx, shared.LoadID(id))
	if err != nil {
		return loadView{}, mapError(err)
	}
	return toLoadView(load), nil
}

// listLoads is GET /loads, through the same Queries.ListLoads and the same
// filter validation.
func (d Deps) listLoads(ctx context.Context, in listLoadsInput) (loadPageView, error) {
	if in.State != "" && !validLoadState(in.State) {
		return loadPageView{}, fmt.Errorf("%w: state must be one of PLANNED, LOADING, CLOSED, SHIP_CONFIRMED, CANCELLED", errInvalidParameter)
	}
	date := outboundload.OperatingDate(in.OperatingDate)
	if date != "" && !date.Valid() {
		return loadPageView{}, fmt.Errorf("%w: operating_date must be YYYY-MM-DD", errInvalidParameter)
	}
	limit := in.Limit
	if limit == 0 {
		limit = usecases.DefaultPageLimit
	}
	if limit < 1 || limit > usecases.MaxPageLimit {
		return loadPageView{}, errInvalidLimit
	}
	page, next, err := d.Queries.ListLoads(ctx, repository.LoadFilter{
		Site: shared.SiteID(in.SiteID), State: outboundload.State(in.State), OperatingDate: date,
	}, in.Cursor, limit)
	if err != nil {
		return loadPageView{}, mapError(err)
	}
	out := loadPageView{Items: make([]loadView, 0, len(page)), NextCursor: next}
	for _, l := range page {
		out.Items = append(out.Items, toLoadView(l))
	}
	return out, nil
}

// getBillOfLading is GET /bills-of-lading/{bolNumber}, through the same
// Queries.GetBillOfLading.
func (d Deps) getBillOfLading(ctx context.Context, in getBillOfLadingInput) (bolView, error) {
	n := strings.TrimSpace(in.BolNumber)
	if n == "" {
		return bolView{}, errInvalidBolNumber
	}
	bol, err := d.Queries.GetBillOfLading(ctx, shared.BolNumber(n))
	if err != nil {
		return bolView{}, mapError(err)
	}
	return toBolView(bol), nil
}

// registerReadParityTools adds the three read-parity tools. Each is annotated
// read-only, idempotent and closed-world and declares authority L1;
// governance_test.go pins the set.
func (d Deps) registerReadParityTools(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "get_load",
		Description: "One outbound load by id, as GET /loads/{loadId} returns it: its cutoff key (site, cpt, operating " +
			"date, ship method), cutoff instant, state (PLANNED, LOADING, CLOSED, SHIP_CONFIRMED or CANCELLED), door, " +
			"trailer, appointment, short-ships and loaded package count. A load in SHIP_CONFIRMED has shipped. " +
			"Read-only; fails with load-not-found for an unknown id and invalid-load-id for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getLoad)

	addTool(server, &mcp.Tool{
		Name: "list_loads",
		Description: "One page of outbound loads, newest first, as GET /loads returns it: optionally narrowed by site_id, " +
			"state and operating_date (YYYY-MM-DD), with a limit (default 50, max 200) and the next_cursor of the " +
			"previous page. next_cursor is absent on the last page. Read-only; fails with invalid-parameter for an " +
			"unknown state or a malformed date and invalid-limit for a limit outside 1 to 200.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listLoads)

	addTool(server, &mcp.Tool{
		Name: "get_bill_of_lading",
		Description: "One bill of lading by its number, as GET /bills-of-lading/{bolNumber} returns it: the load, site, " +
			"carrier and SCAC, trailer, seal number, package count, total weight, issue instant and, when voided, the " +
			"void instant and reason, with the document state (ISSUED or VOIDED). Read-only; fails with bol-not-found " +
			"for an unknown number and invalid-bol-number for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getBillOfLading)
}
