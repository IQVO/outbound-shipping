package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/claudioed/outbound-shipping/internal/application/errdesc"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// tracerName is the OTel instrumentation scope for A2A skill spans, mirroring
// the MCP adapter's tool spans.
const tracerName = "github.com/claudioed/outbound-shipping/internal/adapters/inbound/a2a"

// Skill ids advertised on the Agent Card (see Card). They are goal-shaped, not
// endpoint-shaped: shipment_status answers GetLoad or GetBillOfLading by the id
// it is given, and cutoff_risk answers LoadsAtRisk (the MCP tool loads_at_risk)
// (ADR 0013).
const (
	skillShipmentStatus = "shipment_status"
	skillCutoffRisk     = "cutoff_risk"
)

// contentTypeJSON is the only content type the skills consume; it is
// advertised on the Agent Card as the default input/output mode and as the
// input mode of every skill.
const contentTypeJSON = "application/json"

// maxLimit is the largest page the board read serves (the fleet bound, R7).
const maxLimit = usecases.MaxPageLimit

// now is the clock of minutesLeft; a variable so the tests can pin it.
var now = time.Now

// skillRequest is the wire contract of every skill call: the first message
// part carries (as a Data part, or a Text part holding the same JSON) the
// skill id and its arguments. Strict on purpose: an agent client is
// machine-to-machine, so unknown fields are rejected, never ignored, and a
// misspelled name like "horizon" must not silently fall back to the default.
// (Go's encoding/json matches field names case-insensitively, so "loadid"
// still reaches loadId; only genuinely unknown names are refused.)
type skillRequest struct {
	Skill     string          `json:"skill"`
	Arguments json.RawMessage `json:"arguments"`
}

// shipmentStatusArgs and cutoffRiskArgs are the per-skill argument shapes.
type shipmentStatusArgs struct {
	LoadID    string `json:"loadId"`
	BolNumber string `json:"bolNumber"`
	// Include optionally adds a review of the load: "audit" or "checklist"
	// (ADR 0014). Empty means none.
	Include string `json:"include"`
}

// The values of shipmentStatusArgs.Include.
const (
	includeAudit     = "audit"
	includeChecklist = "checklist"
)

type cutoffRiskArgs struct {
	SiteID       string `json:"siteId"`
	HorizonHours int    `json:"horizonHours"`
	Limit        int    `json:"limit"`
}

// answer maps one incoming message to a skill and returns the agent's reply
// Message. It is the whole executor body: this is a message-only agent, so a
// skill run is exactly one request mapped to one answer (ADR 0013).
func answer(ctx context.Context, deps Deps, ec *a2asrv.ExecutorContext) a2a.Event {
	req, problem := parseSkillRequest(ec)
	skill := spanSkill(req.Skill)
	ctx, span := otel.Tracer(tracerName).Start(ctx, "a2a.skill "+skill)
	defer span.End()
	span.SetAttributes(attribute.String("a2a.skill", skill))
	if problem != nil {
		span.SetStatus(codes.Error, problem.Title)
		return reply(ec, envelope{Skill: "", Problem: problem}, problem.summary())
	}

	dto, problem := run(ctx, deps, req)
	if problem != nil {
		// Title, never Detail: the detail echoes client-chosen text.
		span.SetStatus(codes.Error, problem.Title)
		return reply(ec, envelope{Skill: req.Skill, Problem: problem}, problem.summary())
	}
	return reply(ec, envelope{Skill: req.Skill, Data: dto}, dto.Summary())
}

// spanSkill bounds the client-chosen skill id to the advertised set.
func spanSkill(id string) string {
	switch id {
	case skillShipmentStatus, skillCutoffRisk:
		return id
	}
	return "unknown"
}

// run dispatches one validated request to its skill.
func run(ctx context.Context, deps Deps, req skillRequest) (skillDTO, *problem) {
	switch req.Skill {
	case skillShipmentStatus:
		return deps.shipmentStatus(ctx, req.Arguments)
	case skillCutoffRisk:
		return deps.cutoffRisk(ctx, req.Arguments)
	default:
		return skillDTO{}, problemUnknownSkill(req.Skill)
	}
}

// reply builds the agent Message for one skill run: a Data part carrying the
// structured envelope and a Text part carrying the one-line summary, bound to
// the caller's context (and task, when the client referenced one).
func reply(ec *a2asrv.ExecutorContext, env envelope, summary string) a2a.Event {
	return a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewDataPart(env), a2a.NewTextPart(summary))
}

// parseSkillRequest extracts the skillRequest from the message's first part.
// A Data part (or a Text part holding the same JSON object) is accepted;
// anything else is a request-shape problem, answered, not raised, because a
// malformed delegation is a business answer for the calling agent, not a
// transport failure.
func parseSkillRequest(ec *a2asrv.ExecutorContext) (skillRequest, *problem) {
	if ec == nil || ec.Message == nil || len(ec.Message.Parts) == 0 {
		return skillRequest{}, problemMalformedRequest("the message carries no parts")
	}
	raw, err := partJSON(ec.Message.Parts[0])
	if err != nil {
		return skillRequest{}, problemMalformedRequest(fmt.Sprintf("the first message part is not a skill request: %v", err))
	}
	var req skillRequest
	if err := decodeStrict(raw, &req); err != nil {
		return skillRequest{}, problemMalformedRequest(fmt.Sprintf("the skill request is not valid: %v", err))
	}
	if req.Skill == "" {
		return skillRequest{}, problemMalformedRequest(`the skill request carries no "skill" field`)
	}
	return req, nil
}

// partJSON renders one part's content as the JSON bytes of a skill request.
func partJSON(part *a2a.Part) ([]byte, error) {
	switch content := part.Content.(type) {
	case a2a.Data:
		return json.Marshal(content.Value)
	case a2a.Text:
		return []byte(string(content)), nil
	default:
		return nil, errors.New("expected a data part (or a text part holding the skill JSON)")
	}
}

// decodeStrict decodes one JSON document into dst, rejecting unknown fields
// and trailing data. Absent arguments decode as the empty object so each
// skill's own required-field checks produce the specific problem.
func decodeStrict(raw []byte, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON document")
	}
	return nil
}

// shipmentStatus is the "did it ship" skill: loadId reads one load through
// GetLoad, bolNumber reads one bill of lading through GetBillOfLading and then
// the load it certifies through GetLoad. Exactly one id is required. The
// optional include adds the audit (AuditLoad) or the closure checklist
// (ClosureChecklist) of that load (ADR 0014); both are reads.
func (d Deps) shipmentStatus(ctx context.Context, rawArgs json.RawMessage) (skillDTO, *problem) {
	var args shipmentStatusArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("arguments: %v", err))
	}
	loadID, bolNumber := strings.TrimSpace(args.LoadID), strings.TrimSpace(args.BolNumber)
	if args.Include != "" && args.Include != includeAudit && args.Include != includeChecklist {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("include must be %q or %q (or omitted)", includeAudit, includeChecklist))
	}
	var (
		out skillDTO
		p   *problem
	)
	switch {
	case loadID == "" && bolNumber == "":
		return skillDTO{}, problemInvalidArgument("exactly one of loadId or bolNumber is required")
	case loadID != "" && bolNumber != "":
		return skillDTO{}, problemInvalidArgument("pass either loadId or bolNumber, not both")
	case bolNumber != "":
		out, p = d.statusByBol(ctx, bolNumber)
	default:
		out, p = d.statusByLoad(ctx, loadID)
	}
	if p != nil || args.Include == "" {
		return out, p
	}
	return d.withReview(ctx, out, args.Include)
}

// withReview adds the requested review of the load the status answered about
// and extends the one-line summary.
func (d Deps) withReview(ctx context.Context, out skillDTO, include string) (skillDTO, *problem) {
	dto := out.ShipmentStatus
	id := shared.LoadID(dto.Load.LoadID)
	at := lookup{what: "outbound load", idName: "loadId", id: string(id)}
	if include == includeAudit {
		a, err := d.Reads.AuditLoad(ctx, id)
		if err != nil {
			return skillDTO{}, problemFromUseCase(ctx, err, at)
		}
		audit := toAuditDTO(a)
		dto.Audit = &audit
		out.summary += "; " + summarizeAudit(audit)
		return out, nil
	}
	c, err := d.Reads.ClosureChecklist(ctx, id)
	if err != nil {
		return skillDTO{}, problemFromUseCase(ctx, err, at)
	}
	checklist := toChecklistDTO(c)
	dto.Checklist = &checklist
	out.summary += "; " + summarizeChecklist(checklist)
	return out, nil
}

func (d Deps) statusByLoad(ctx context.Context, loadID string) (skillDTO, *problem) {
	load, err := d.Reads.GetLoad(ctx, shared.LoadID(loadID))
	if err != nil {
		return skillDTO{}, problemFromUseCase(ctx, err, lookup{what: "outbound load", idName: "loadId", id: loadID})
	}
	dto := shipmentStatusDTO{Shipped: load.State() == outboundload.StateShipConfirmed, Load: toLoadDTO(load)}
	return skillDTO{ShipmentStatus: &dto, summary: summarizeShipment(dto)}, nil
}

func (d Deps) statusByBol(ctx context.Context, bolNumber string) (skillDTO, *problem) {
	bol, err := d.Reads.GetBillOfLading(ctx, shared.BolNumber(bolNumber))
	if err != nil {
		return skillDTO{}, problemFromUseCase(ctx, err, lookup{what: "bill of lading", idName: "bolNumber", id: bolNumber})
	}
	load, err := d.Reads.GetLoad(ctx, bol.LoadID())
	if err != nil {
		return skillDTO{}, problemFromUseCase(ctx, err, lookup{what: "outbound load", idName: "loadId", id: string(bol.LoadID())})
	}
	bolDTO := toBolDTO(bol)
	dto := shipmentStatusDTO{
		Shipped: load.State() == outboundload.StateShipConfirmed, Load: toLoadDTO(load), BillOfLading: &bolDTO,
	}
	if dto.Shipped {
		// The bill of lading is issued at the trailer's departure
		// (ConfirmOnDeparture), so its issue time is the departure instant.
		at := bolDTO.IssuedAt
		dto.ShippedAt = &at
	}
	return skillDTO{ShipmentStatus: &dto, summary: summarizeShipment(dto)}, nil
}

// cutoffRisk is the cutoff skill, through the same LoadsAtRisk use case the
// MCP tool loads_at_risk calls. horizonHours and limit default inside the use
// case (4 hours, 50 rows).
func (d Deps) cutoffRisk(ctx context.Context, rawArgs json.RawMessage) (skillDTO, *problem) {
	var args cutoffRiskArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("arguments: %v", err))
	}
	if args.HorizonHours < 0 {
		return skillDTO{}, problemInvalidArgument("horizonHours must not be negative (omit it for 4)")
	}
	limit := args.Limit
	switch {
	case limit == 0:
		limit = usecases.DefaultPageLimit
	case limit < 1 || limit > maxLimit:
		return skillDTO{}, problemInvalidLimit()
	}
	rows, err := d.Reads.LoadsAtRisk(ctx, shared.SiteID(strings.TrimSpace(args.SiteID)), args.HorizonHours, limit)
	if err != nil {
		return skillDTO{}, problemFromUseCase(ctx, err, lookup{})
	}
	dto := cutoffRiskDTO{Rows: toRiskRows(rows, now())}
	return skillDTO{CutoffRisk: &dto, summary: summarizeRisk(dto)}, nil
}

// lookup names what a skill was asked to read, so a problem can speak about
// it in adapter-owned words.
type lookup struct {
	what, idName, id string
}

// problemFromUseCase maps a use-case error to a problem answer, using the SAME
// classification as the REST adapter (internal/adapters/inbound/http
// problemCatalogue) for the errors a read can raise: a missing load is 404
// load-not-found, a missing bill of lading 404 bol-not-found, an invalid list
// query 400 invalid-parameter, and anything unrecognised 500 internal-error.
// (The REST adapter's 409 classes belong to writes this read-only agent does
// not offer.) The detail is adapter-owned text, so shared error text never
// reaches an agent client; the 500 never leaks the internal error.
func problemFromUseCase(ctx context.Context, err error, l lookup) *problem {
	switch {
	case errors.Is(err, repository.ErrLoadNotFound):
		return &problem{Type: "load-not-found", Title: "Outbound load not found", Status: 404,
			Detail: fmt.Sprintf("no %s exists with %s %q", orWhat(l, "outbound load"), orIDName(l, "loadId"), l.id)}
	case errors.Is(err, repository.ErrBolNotFound):
		return &problem{Type: "bol-not-found", Title: "Bill of lading not found", Status: 404,
			Detail: fmt.Sprintf("no %s exists with %s %q", orWhat(l, "bill of lading"), orIDName(l, "bolNumber"), l.id)}
	case errors.Is(err, usecases.ErrInvalidListQuery):
		return &problem{Type: "invalid-parameter", Title: "Parameter is invalid", Status: 400,
			Detail: "a skill argument is outside what the read accepts"}
	default:
		slog.ErrorContext(ctx, "a2a skill failed", "error", logReplacer.Replace(errdesc.Describe(err)))
		return &problem{Type: "internal-error", Title: "Internal server error", Status: 500,
			Detail: "the skill failed; see server logs (trace id in the response metadata)"}
	}
}

func orWhat(l lookup, fallback string) string {
	if l.what != "" {
		return l.what
	}
	return fallback
}

func orIDName(l lookup, fallback string) string {
	if l.idName != "" {
		return l.idName
	}
	return fallback
}
