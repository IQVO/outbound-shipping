package a2a

import (
	"fmt"
	"strings"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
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
	// Audit and Checklist are set only when the caller asked for them with
	// include (ADR 0014).
	Audit     *auditDTO     `json:"audit,omitempty"`
	Checklist *checklistDTO `json:"checklist,omitempty"`
}

type evidenceDTO struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type findingDTO struct {
	Code         string        `json:"code"`
	Severity     string        `json:"severity"`
	Message      string        `json:"message"`
	Expected     string        `json:"expected"`
	Actual       string        `json:"actual"`
	Evidence     []evidenceDTO `json:"evidence"`
	MoreEvidence int           `json:"moreEvidence,omitempty"`
}

type reasonDTO struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// auditDTO is the include=audit answer: the pre-departure consistency audit.
type auditDTO struct {
	LoadID     string       `json:"loadId"`
	State      string       `json:"state"`
	Phase      string       `json:"phase"`
	Verdict    string       `json:"verdict"`
	Findings   []findingDTO `json:"findings"`
	Checked    []string     `json:"checked"`
	NotChecked []reasonDTO  `json:"notChecked"`
}

type factDTO struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Detail string `json:"detail"`
}

type itemDTO struct {
	Order       int      `json:"order"`
	Code        string   `json:"code"`
	Description string   `json:"description"`
	Met         bool     `json:"met"`
	Fact        *factDTO `json:"fact,omitempty"`
	Missing     string   `json:"missing,omitempty"`
}

// checklistDTO is the include=checklist answer: the closure checklist.
type checklistDTO struct {
	LoadID      string      `json:"loadId"`
	State       string      `json:"state"`
	Status      string      `json:"status"`
	Unmet       int         `json:"unmet"`
	Next        string      `json:"next,omitempty"`
	Note        string      `json:"note,omitempty"`
	Items       []itemDTO   `json:"items"`
	NotModelled []reasonDTO `json:"notModelled"`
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

func toAuditDTO(a loadreview.Audit) auditDTO {
	dto := auditDTO{
		LoadID: string(a.LoadID), State: string(a.State), Phase: string(a.Phase), Verdict: string(a.Verdict),
		Findings: make([]findingDTO, 0, len(a.Findings)), Checked: append([]string{}, a.Checked...),
		NotChecked: make([]reasonDTO, 0, len(a.NotChecked)),
	}
	for _, f := range a.Findings {
		ev := make([]evidenceDTO, 0, len(f.Evidence))
		for _, e := range f.Evidence {
			ev = append(ev, evidenceDTO{Kind: e.Kind, ID: e.ID})
		}
		dto.Findings = append(dto.Findings, findingDTO{
			Code: f.Code, Severity: string(f.Severity), Message: f.Message,
			Expected: f.Expected, Actual: f.Actual, Evidence: ev, MoreEvidence: f.MoreEvidence,
		})
	}
	for _, n := range a.NotChecked {
		dto.NotChecked = append(dto.NotChecked, reasonDTO{Code: n.Code, Reason: n.Reason})
	}
	return dto
}

func toChecklistDTO(c loadreview.Checklist) checklistDTO {
	dto := checklistDTO{
		LoadID: string(c.LoadID), State: string(c.State), Status: string(c.Status), Unmet: c.Unmet,
		Next: c.Next, Note: c.Note, Items: make([]itemDTO, 0, len(c.Items)),
		NotModelled: make([]reasonDTO, 0, len(c.NotModelled)),
	}
	for _, it := range c.Items {
		item := itemDTO{Order: it.Order, Code: it.Code, Description: it.Description, Met: it.Met, Missing: it.Missing}
		if it.Fact != nil {
			item.Fact = &factDTO{Kind: it.Fact.Kind, ID: it.Fact.ID, Detail: it.Fact.Detail}
		}
		dto.Items = append(dto.Items, item)
	}
	for _, n := range c.NotModelled {
		dto.NotModelled = append(dto.NotModelled, reasonDTO{Code: n.Code, Reason: n.Reason})
	}
	return dto
}

// summarizeAudit is the one-line text form of include=audit, appended to the
// shipment summary.
func summarizeAudit(a auditDTO) string {
	if len(a.Findings) == 0 {
		return "audit: " + a.Verdict
	}
	codes := make([]string, 0, len(a.Findings))
	for _, f := range a.Findings {
		codes = append(codes, f.Code)
	}
	noun := "findings"
	if len(a.Findings) == 1 {
		noun = "finding"
	}
	return fmt.Sprintf("audit: %s, %d %s (%s)", a.Verdict, len(a.Findings), noun, strings.Join(codes, ", "))
}

// summarizeChecklist is the one-line text form of include=checklist.
func summarizeChecklist(c checklistDTO) string {
	if c.Unmet == 0 {
		return "checklist: " + c.Status
	}
	return fmt.Sprintf("checklist: %s, %d unmet, next %s", c.Status, c.Unmet, c.Next)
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
