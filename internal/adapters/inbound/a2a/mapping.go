package a2a

import (
	"fmt"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
)

// Problem `type` values are the bare kebab-case slugs the REST adapter uses
// (internal/adapters/inbound/http/errors.go, apis/openapi.yaml: Problem), so a
// delegating agent sees the identifiers a REST caller would for the outcomes
// both surfaces share. The slugs malformed-skill-request, unknown-skill and
// invalid-argument belong to the A2A request shape only.

// problem is the RFC 7807-shaped rejection an agent client receives instead of
// a result: domain rejections and request-shape failures are business
// answers, not transport errors, so they travel in the message envelope.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
}

// summary renders the one-line form used for the reply's text part.
func (p *problem) summary() string {
	return fmt.Sprintf("%s (%d): %s", p.Title, p.Status, p.Detail)
}

func problemMalformedRequest(detail string) *problem {
	return &problem{Type: "malformed-skill-request", Title: "Malformed skill request", Detail: detail, Status: 400}
}

func problemUnknownSkill(skill string) *problem {
	return &problem{Type: "unknown-skill", Title: "Unknown skill", Detail: fmt.Sprintf("skill %q is not offered by this agent; the Agent Card lists the supported skills", skill), Status: 400}
}

func problemInvalidArgument(detail string) *problem {
	return &problem{Type: "invalid-argument", Title: "Invalid skill argument", Detail: detail, Status: 400}
}

func problemInvalidLimit() *problem {
	return &problem{Type: "invalid-limit", Title: "Invalid limit", Status: 400,
		Detail: fmt.Sprintf("limit must be 1 to %d (omit it for the default)", maxLimit)}
}

// envelope is the structured payload of every skill answer: exactly one of
// Data (a skill DTO) or Problem (why there is no result), plus the skill id
// the answer belongs to.
type envelope struct {
	Skill   string   `json:"skill"`
	Data    skillDTO `json:"data,omitempty"`
	Problem *problem `json:"problem,omitempty"`
}

// skillDTO is the union of the skill result DTOs. A2A parts are
// machine-readable JSON; each skill fills its own field, keeping the envelope
// flat and versioned as one contract.
type skillDTO struct {
	ShipmentStatus *shipmentStatusDTO `json:"shipmentStatus,omitempty"`
	CutoffRisk     *cutoffRiskDTO     `json:"cutoffRisk,omitempty"`
	summary        string
}

// Summary is the human-readable one-liner for the reply's text part.
func (s skillDTO) Summary() string { return s.summary }

type shortShipDTO struct {
	PackageID string `json:"packageId"`
	Reason    string `json:"reason"`
}

// loadDTO is the message-boundary representation of one load, the fields of
// GET /loads/{loadId}.
type loadDTO struct {
	LoadID        string         `json:"loadId"`
	SiteID        string         `json:"siteId"`
	CptID         string         `json:"cptId"`
	OperatingDate string         `json:"operatingDate"`
	ShipMethod    string         `json:"shipMethod"`
	Cutoff        time.Time      `json:"cutoff"`
	State         string         `json:"state"`
	DoorCode      string         `json:"doorCode,omitempty"`
	TrailerID     string         `json:"trailerId,omitempty"`
	AppointmentID string         `json:"appointmentId,omitempty"`
	ShortShips    []shortShipDTO `json:"shortShips"`
	PackageCount  int            `json:"packageCount"`
	Version       int64          `json:"version"`
}

// bolDTO is the message-boundary representation of one bill of lading, the
// fields of GET /bills-of-lading/{bolNumber}.
type bolDTO struct {
	BolNumber    string     `json:"bolNumber"`
	LoadID       string     `json:"loadId"`
	SiteID       string     `json:"siteId"`
	Carrier      string     `json:"carrier"`
	CarrierScac  string     `json:"carrierScac,omitempty"`
	TrailerID    string     `json:"trailerId"`
	SealNumber   string     `json:"sealNumber"`
	PackageCount int        `json:"packageCount"`
	TotalWeightG float64    `json:"totalWeightG"`
	IssuedAt     time.Time  `json:"issuedAt"`
	VoidedAt     *time.Time `json:"voidedAt,omitempty"`
	VoidReason   string     `json:"voidReason,omitempty"`
	State        string     `json:"state"`
	Version      int64      `json:"version"`
}

// shipmentStatusDTO answers shipment_status. Shipped is true exactly when the
// load is SHIP_CONFIRMED. ShippedAt is the departure instant: a bill of
// lading is issued at the trailer's departure, so it is the bill's issue time,
// reported only when a bill of lading was read AND its load is SHIP_CONFIRMED;
// it is omitted otherwise, never guessed.
type shipmentStatusDTO struct {
	Shipped      bool       `json:"shipped"`
	ShippedAt    *time.Time `json:"shippedAt,omitempty"`
	Load         loadDTO    `json:"load"`
	BillOfLading *bolDTO    `json:"billOfLading,omitempty"`
}

// riskRowDTO is one load of cutoff_risk, the fields of the loads_at_risk row.
type riskRowDTO struct {
	LoadID         string    `json:"loadId"`
	SiteID         string    `json:"siteId"`
	CptID          string    `json:"cptId"`
	OperatingDate  string    `json:"operatingDate"`
	ShipMethod     string    `json:"shipMethod"`
	Cutoff         time.Time `json:"cutoff"`
	MinutesLeft    float64   `json:"minutesLeft"`
	StagedCount    int64     `json:"stagedCount"`
	LoadedCount    int64     `json:"loadedCount"`
	PackagesMissed int64     `json:"packagesMissed"`
}

// cutoffRiskDTO answers cutoff_risk: the rows are always a list, never null.
type cutoffRiskDTO struct {
	Rows []riskRowDTO `json:"rows"`
}

func toLoadDTO(l *outboundload.OutboundLoad) loadDTO {
	shorts := make([]shortShipDTO, 0, len(l.ShortShips()))
	for _, s := range l.ShortShips() {
		shorts = append(shorts, shortShipDTO{PackageID: string(s.PackageID), Reason: s.Reason})
	}
	return loadDTO{
		LoadID: string(l.ID()), SiteID: string(l.SiteID()), CptID: string(l.CptID()),
		OperatingDate: string(l.OperatingDate()), ShipMethod: string(l.ShipMethod()),
		Cutoff: l.Cutoff().UTC(), State: string(l.State()),
		DoorCode: string(l.Door()), TrailerID: string(l.Trailer()), AppointmentID: string(l.Appointment()),
		ShortShips: shorts, PackageCount: l.PackageCount(), Version: l.Version(),
	}
}

func toBolDTO(b *billoflading.BillOfLading) bolDTO {
	dto := bolDTO{
		BolNumber: string(b.BolNumber()), LoadID: string(b.LoadID()), SiteID: string(b.SiteID()),
		Carrier: b.Carrier(), CarrierScac: b.CarrierScac(), TrailerID: string(b.TrailerID()),
		SealNumber: b.SealNumber(), PackageCount: b.PackageCount(), TotalWeightG: b.TotalWeightG(),
		IssuedAt: b.IssuedAt().UTC(), VoidReason: b.VoidReason(), State: string(b.State()), Version: b.Version(),
	}
	if !b.VoidedAt().IsZero() {
		voided := b.VoidedAt().UTC()
		dto.VoidedAt = &voided
	}
	return dto
}

func toRiskRows(rows []repository.LoadBoardRow, now time.Time) []riskRowDTO {
	out := make([]riskRowDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, riskRowDTO{
			LoadID: string(r.LoadID), SiteID: string(r.Site), CptID: string(r.Cpt),
			OperatingDate: string(r.OperatingDate), ShipMethod: string(r.ShipMethod),
			Cutoff: r.Cutoff.UTC(), MinutesLeft: r.Cutoff.Sub(now).Minutes(),
			StagedCount: r.StagedCount, LoadedCount: r.LoadedCount, PackagesMissed: r.PackagesMissed,
		})
	}
	return out
}

// summarizeShipment is the one-line text form of shipment_status.
func summarizeShipment(s shipmentStatusDTO) string {
	l := s.Load
	trailer := ""
	if l.TrailerID != "" {
		trailer = ", trailer " + l.TrailerID
	}
	switch {
	case s.BillOfLading != nil && s.Shipped && s.ShippedAt != nil:
		b := s.BillOfLading
		return fmt.Sprintf("%s: shipped %s on trailer %s under %s (%s)",
			l.LoadID, s.ShippedAt.Format(time.RFC3339), b.TrailerID, b.BolNumber, b.State)
	case s.BillOfLading != nil:
		return fmt.Sprintf("%s: %s, not shipped%s, %d packages (%s %s)",
			l.LoadID, l.State, trailer, l.PackageCount, s.BillOfLading.BolNumber, s.BillOfLading.State)
	case s.Shipped:
		return fmt.Sprintf("%s: %s, shipped%s, %d packages", l.LoadID, l.State, trailer, l.PackageCount)
	default:
		return fmt.Sprintf("%s: %s, not shipped%s, %d packages", l.LoadID, l.State, trailer, l.PackageCount)
	}
}

// summarizeRisk is the one-line text form of cutoff_risk.
func summarizeRisk(c cutoffRiskDTO) string {
	switch len(c.Rows) {
	case 0:
		return "no load at risk of its cutoff"
	case 1:
		first := c.Rows[0]
		return fmt.Sprintf("1 load at risk of its cutoff; first: %s (%.0f minutes left)", first.LoadID, first.MinutesLeft)
	default:
		first := c.Rows[0]
		return fmt.Sprintf("%d loads at risk of their cutoff; first: %s (%.0f minutes left)", len(c.Rows), first.LoadID, first.MinutesLeft)
	}
}
