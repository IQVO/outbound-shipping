package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

var departure = time.Date(2026, 12, 2, 17, 42, 0, 0, time.UTC)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newLoad(t *testing.T, id string, state outboundload.State) *outboundload.OutboundLoad {
	t.Helper()
	l, err := outboundload.Rehydrate(outboundload.RehydrateParams{
		ID: shared.LoadID(id), Site: "SITE-1", Cpt: "CPT-18", OperatingDate: "2026-12-02",
		ShipMethod: "GROUND", Cutoff: time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC), State: state,
		Door: "D-07", Trailer: "TRL-9", Appointment: "APT-3",
		ShortShips:   []shared.ShortShip{{PackageID: "pkg-9", Reason: "damaged"}},
		PackageCount: 12, Version: 5,
	})
	must(t, err)
	return l
}

func newBol(t *testing.T, number, loadID string, state billoflading.State) *billoflading.BillOfLading {
	t.Helper()
	p := billoflading.RehydrateParams{
		BolNumber: shared.BolNumber(number), LoadID: shared.LoadID(loadID), Site: "SITE-1", Carrier: "Acme Freight",
		CarrierScac: "ACME", TrailerID: "TRL-9", SealNumber: "SEAL-77", PackageCount: 12,
		TotalWeightG: 4200.5, IssuedAt: departure, State: state, Version: 1,
	}
	if state == billoflading.StateVoided {
		p.VoidedAt, p.VoidReason, p.Version = departure.Add(time.Hour), "wrong trailer", 2
	}
	b, err := billoflading.Rehydrate(p)
	must(t, err)
	return b
}

// stubReads is the in-test read side: it records what cutoff_risk asked and
// answers the seeded world, or fails every read with err.
type stubReads struct {
	loads map[shared.LoadID]*outboundload.OutboundLoad
	bols  map[shared.BolNumber]*billoflading.BillOfLading
	risk  []repository.LoadBoardRow
	err   error

	riskSite    shared.SiteID
	riskHorizon int
	riskLimit   int

	// the review reads (ADR 0014): canned answers, the ids asked, and an
	// error only they raise.
	audits     map[shared.LoadID]loadreview.Audit
	checklists map[shared.LoadID]loadreview.Checklist
	reviewed   []shared.LoadID
	reviewErr  error
}

func (s *stubReads) GetLoad(_ context.Context, id shared.LoadID) (*outboundload.OutboundLoad, error) {
	if s.err != nil {
		return nil, s.err
	}
	if l, ok := s.loads[id]; ok {
		return l, nil
	}
	return nil, repository.ErrLoadNotFound
}

func (s *stubReads) GetBillOfLading(_ context.Context, n shared.BolNumber) (*billoflading.BillOfLading, error) {
	if s.err != nil {
		return nil, s.err
	}
	if b, ok := s.bols[n]; ok {
		return b, nil
	}
	return nil, repository.ErrBolNotFound
}

func (s *stubReads) LoadsAtRisk(_ context.Context, site shared.SiteID, horizon, limit int) ([]repository.LoadBoardRow, error) {
	s.riskSite, s.riskHorizon, s.riskLimit = site, horizon, limit
	if s.err != nil {
		return nil, s.err
	}
	return s.risk, nil
}

// seeded is the world every skill test reads: a shipped load with an issued
// bill of lading, a voided one, a closed (not yet shipped) load with a bill of
// lading, and a bill of lading whose load is missing from the store.
func seeded(t *testing.T) *stubReads {
	t.Helper()
	return &stubReads{
		loads: map[shared.LoadID]*outboundload.OutboundLoad{
			"load-shipped": newLoad(t, "load-shipped", outboundload.StateShipConfirmed),
			"load-closed":  newLoad(t, "load-closed", outboundload.StateClosed),
		},
		bols: map[shared.BolNumber]*billoflading.BillOfLading{
			"BOL-1":      newBol(t, "BOL-1", "load-shipped", billoflading.StateIssued),
			"BOL-VOID":   newBol(t, "BOL-VOID", "load-shipped", billoflading.StateVoided),
			"BOL-EARLY":  newBol(t, "BOL-EARLY", "load-closed", billoflading.StateIssued),
			"BOL-ORPHAN": newBol(t, "BOL-ORPHAN", "load-gone", billoflading.StateIssued),
		},
	}
}

// ---- the wire: JSON-RPC over HTTP, driven by the SDK's own client ----------

// wireProblem and wireEnvelope are a TEST-LOCAL copy of the answer contract.
// If the adapter's envelope drifts, this suite fails instead of silently
// following it.
type wireProblem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
}

type wireLoad struct {
	LoadID        string          `json:"loadId"`
	SiteID        string          `json:"siteId"`
	State         string          `json:"state"`
	DoorCode      string          `json:"doorCode"`
	TrailerID     string          `json:"trailerId"`
	AppointmentID string          `json:"appointmentId"`
	Cutoff        string          `json:"cutoff"`
	PackageCount  int             `json:"packageCount"`
	ShortShips    []wireShortShip `json:"shortShips"`
}

type wireShortShip struct {
	PackageID string `json:"packageId"`
	Reason    string `json:"reason"`
}

type wireRiskRow struct {
	LoadID         string  `json:"loadId"`
	SiteID         string  `json:"siteId"`
	CptID          string  `json:"cptId"`
	OperatingDate  string  `json:"operatingDate"`
	ShipMethod     string  `json:"shipMethod"`
	Cutoff         string  `json:"cutoff"`
	MinutesLeft    float64 `json:"minutesLeft"`
	StagedCount    int64   `json:"stagedCount"`
	LoadedCount    int64   `json:"loadedCount"`
	PackagesMissed int64   `json:"packagesMissed"`
}

type wireBol struct {
	BolNumber    string  `json:"bolNumber"`
	LoadID       string  `json:"loadId"`
	Carrier      string  `json:"carrier"`
	CarrierScac  string  `json:"carrierScac"`
	TrailerID    string  `json:"trailerId"`
	SealNumber   string  `json:"sealNumber"`
	PackageCount int     `json:"packageCount"`
	TotalWeightG float64 `json:"totalWeightG"`
	IssuedAt     string  `json:"issuedAt"`
	VoidedAt     string  `json:"voidedAt"`
	VoidReason   string  `json:"voidReason"`
	State        string  `json:"state"`
}

type wireEnvelope struct {
	Skill string `json:"skill"`
	Data  struct {
		ShipmentStatus *struct {
			Shipped      bool           `json:"shipped"`
			ShippedAt    string         `json:"shippedAt"`
			Load         wireLoad       `json:"load"`
			BillOfLading *wireBol       `json:"billOfLading"`
			Audit        *wireAudit     `json:"audit"`
			Checklist    *wireChecklist `json:"checklist"`
		} `json:"shipmentStatus"`
		CutoffRisk *struct {
			Rows []wireRiskRow `json:"rows"`
		} `json:"cutoffRisk"`
	} `json:"data"`
	Problem *wireProblem `json:"problem"`
}

type wire struct {
	client *a2aclient.Client
}

func newWire(t *testing.T, deps Deps) *wire {
	t.Helper()
	srv := httptest.NewServer(Handler(NewExecutor(deps)))
	t.Cleanup(srv.Close)
	card := Card(Config{AgentURL: srv.URL + "/", Version: "test"})
	client, err := a2aclient.NewFromCard(context.Background(), card)
	must(t, err)
	return &wire{client: client}
}

// call sends one message part and returns the decoded envelope, the one-line
// text summary and the raw JSON of the data part.
func (w *wire) call(t *testing.T, part *a2a.Part) (wireEnvelope, string, string) {
	t.Helper()
	resp, err := w.client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) != 2 {
		t.Fatalf("reply = %T, want a message with a data and a text part", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first reply part is %T, want data", msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var env wireEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("reply is not the skill envelope: %v (%s)", err, raw)
	}
	text, _ := msg.Parts[1].Content.(a2a.Text)
	return env, string(text), string(raw)
}

func (w *wire) skill(t *testing.T, skill string, args map[string]any) (wireEnvelope, string) {
	t.Helper()
	env, text, _ := w.call(t, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
	return env, text
}

// eq fails with both values when got and want differ.
func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %+v, want %+v", what, got, want)
	}
}

func wantProblem(t *testing.T, env wireEnvelope, status int, slug string) {
	t.Helper()
	if env.Problem == nil {
		t.Fatalf("expected a %d %s problem, got data: %+v", status, slug, env.Data)
	}
	if env.Problem.Status != status || env.Problem.Type != slug {
		t.Fatalf("problem = %+v, want %d %s", env.Problem, status, slug)
	}
}

func TestWireShipmentStatusByLoadAnswersTheLoad(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})

	env, text := wr.skill(t, skillShipmentStatus, map[string]any{"loadId": "load-shipped"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || env.Skill != skillShipmentStatus {
		t.Fatalf("envelope = %+v", env)
	}
	// A load alone is shipped but carries no bill of lading and no instant.
	eq(t, "shipped, no bol, shippedAt", []any{s.Shipped, s.BillOfLading == nil, s.ShippedAt}, []any{true, true, ""})
	eq(t, "load", s.Load, wireLoad{
		LoadID: "load-shipped", SiteID: "SITE-1", State: "SHIP_CONFIRMED", DoorCode: "D-07", TrailerID: "TRL-9",
		AppointmentID: "APT-3", Cutoff: "2026-12-02T18:00:00Z", PackageCount: 12,
		ShortShips: []wireShortShip{{PackageID: "pkg-9", Reason: "damaged"}},
	})
	eq(t, "summary", text, "load-shipped: SHIP_CONFIRMED, shipped, trailer TRL-9, 12 packages")
}

func TestWireShipmentStatusOfAnUnshippedLoad(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	env, text := wr.skill(t, skillShipmentStatus, map[string]any{"loadId": "load-closed"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.Shipped || s.Load.State != "CLOSED" {
		t.Fatalf("envelope = %+v", env)
	}
	if want := "load-closed: CLOSED, not shipped, trailer TRL-9, 12 packages"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireShipmentStatusByBillOfLadingAnswersWhenAndWhich(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})

	env, text := wr.skill(t, skillShipmentStatus, map[string]any{"bolNumber": "BOL-1"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.BillOfLading == nil {
		t.Fatalf("envelope = %+v", env)
	}
	eq(t, "shipped, shippedAt, load", []any{s.Shipped, s.ShippedAt, s.Load.LoadID}, []any{true, "2026-12-02T17:42:00Z", "load-shipped"})
	eq(t, "bill of lading", *s.BillOfLading, wireBol{
		BolNumber: "BOL-1", LoadID: "load-shipped", Carrier: "Acme Freight", CarrierScac: "ACME", TrailerID: "TRL-9",
		SealNumber: "SEAL-77", PackageCount: 12, TotalWeightG: 4200.5, IssuedAt: "2026-12-02T17:42:00Z", State: "ISSUED",
	})
	eq(t, "summary", text, "load-shipped: shipped 2026-12-02T17:42:00Z on trailer TRL-9 under BOL-1 (ISSUED)")
}

func TestWireShipmentStatusVoidedBillOfLadingIsStillReported(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	env, text := wr.skill(t, skillShipmentStatus, map[string]any{"bolNumber": "BOL-VOID"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.BillOfLading == nil {
		t.Fatalf("envelope = %+v", env)
	}
	b := s.BillOfLading
	if b.State != "VOIDED" || b.VoidedAt != "2026-12-02T18:42:00Z" || b.VoidReason != "wrong trailer" {
		t.Fatalf("bill of lading = %+v", b)
	}
	if want := "load-shipped: shipped 2026-12-02T17:42:00Z on trailer TRL-9 under BOL-VOID (VOIDED)"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

// A bill of lading whose load has not shipped must not claim a shipment: the
// departure instant is reported only for a SHIP_CONFIRMED load.
func TestWireShipmentStatusNeverClaimsAShipmentTheLoadDoesNotShow(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	env, text := wr.skill(t, skillShipmentStatus, map[string]any{"bolNumber": "BOL-EARLY"})
	s := env.Data.ShipmentStatus
	if env.Problem != nil || s == nil || s.Shipped || s.ShippedAt != "" || s.BillOfLading == nil || s.Load.State != "CLOSED" {
		t.Fatalf("envelope = %+v", env)
	}
	if want := "load-closed: CLOSED, not shipped, trailer TRL-9, 12 packages (BOL-EARLY ISSUED)"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireCutoffRiskAnswersTheBoard(t *testing.T) {
	stub := seeded(t)
	cutoff := time.Now().Add(90 * time.Minute).Truncate(time.Second)
	stub.risk = []repository.LoadBoardRow{{
		LoadID: "load-risk", Site: "SITE-1", Cpt: "CPT-18", OperatingDate: "2026-12-02", ShipMethod: "GROUND",
		Cutoff: cutoff, StagedCount: 7, LoadedCount: 3, PackagesMissed: 1,
	}}
	wr := newWire(t, Deps{Reads: stub})

	env, text := wr.skill(t, skillCutoffRisk, map[string]any{"siteId": "SITE-1", "horizonHours": 2, "limit": 10})
	c := env.Data.CutoffRisk
	if env.Problem != nil || c == nil || len(c.Rows) != 1 || env.Skill != skillCutoffRisk {
		t.Fatalf("envelope = %+v", env)
	}
	eq(t, "use case arguments", []any{stub.riskSite, stub.riskHorizon, stub.riskLimit}, []any{shared.SiteID("SITE-1"), 2, 10})
	row := c.Rows[0]
	minutes := row.MinutesLeft
	row.MinutesLeft = 0
	eq(t, "row", row, wireRiskRow{
		LoadID: "load-risk", SiteID: "SITE-1", CptID: "CPT-18", OperatingDate: "2026-12-02", ShipMethod: "GROUND",
		Cutoff: cutoff.UTC().Format(time.RFC3339), StagedCount: 7, LoadedCount: 3, PackagesMissed: 1,
	})
	eq(t, "minutesLeft is about 90", minutes > 88 && minutes < 91, true)
	if want := "1 load at risk of its cutoff; first: load-risk"; !strings.HasPrefix(text, want) {
		t.Fatalf("summary = %q, want prefix %q", text, want)
	}
}

func TestWireCutoffRiskDefaultsAndEmptyBoard(t *testing.T) {
	stub := seeded(t)
	wr := newWire(t, Deps{Reads: stub})
	env, text, raw := wr.call(t, a2a.NewDataPart(map[string]any{"skill": skillCutoffRisk}))
	if env.Problem != nil || env.Data.CutoffRisk == nil || len(env.Data.CutoffRisk.Rows) != 0 {
		t.Fatalf("envelope = %+v", env)
	}
	if !strings.Contains(raw, `"rows":[]`) {
		t.Errorf("an empty board must answer rows: [] never null: %s", raw)
	}
	if stub.riskSite != "" || stub.riskHorizon != 0 || stub.riskLimit != usecases.DefaultPageLimit {
		t.Errorf("defaults: site=%q horizon=%d limit=%d, want every site, the use case default horizon, limit %d", stub.riskSite, stub.riskHorizon, stub.riskLimit, usecases.DefaultPageLimit)
	}
	if want := "no load at risk of its cutoff"; text != want {
		t.Fatalf("summary = %q, want %q", text, want)
	}
}

func TestWireCutoffRiskSummaryPluralizes(t *testing.T) {
	stub := seeded(t)
	soon := time.Now().Add(time.Hour)
	stub.risk = []repository.LoadBoardRow{{LoadID: "a", Site: "S", Cutoff: soon}, {LoadID: "b", Site: "S", Cutoff: soon}}
	_, text := newWire(t, Deps{Reads: stub}).skill(t, skillCutoffRisk, map[string]any{})
	if !strings.HasPrefix(text, "2 loads at risk of their cutoff; first: a") {
		t.Fatalf("summary = %q", text)
	}
}

// A skill request may also arrive as a Text part holding the same JSON, and
// the reply is always the data part + one-line text part.
func TestWireAcceptsATextPartHoldingTheSkillJSON(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	env, _, _ := wr.call(t, a2a.NewTextPart(`{"skill":"shipment_status","arguments":{"loadId":"load-shipped"}}`))
	if env.Problem != nil || env.Data.ShipmentStatus == nil || env.Data.ShipmentStatus.Load.LoadID != "load-shipped" {
		t.Fatalf("envelope = %+v", env)
	}
}

// ---- argument validation and in-band problems -------------------------------

func TestWireArgumentValidationIsAnsweredInBand(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	for name, tc := range map[string]struct {
		skill  string
		args   map[string]any
		status int
		slug   string
	}{
		"shipment_status: no id":                 {skillShipmentStatus, map[string]any{}, 400, "invalid-argument"},
		"shipment_status: blank ids":             {skillShipmentStatus, map[string]any{"loadId": " ", "bolNumber": ""}, 400, "invalid-argument"},
		"shipment_status: both ids":              {skillShipmentStatus, map[string]any{"loadId": "load-shipped", "bolNumber": "BOL-1"}, 400, "invalid-argument"},
		"shipment_status: unknown argument":      {skillShipmentStatus, map[string]any{"loadId": "load-shipped", "packageId": "pkg-1"}, 400, "invalid-argument"},
		"shipment_status: loadId wrong type":     {skillShipmentStatus, map[string]any{"loadId": 7}, 400, "invalid-argument"},
		"shipment_status: unknown load":          {skillShipmentStatus, map[string]any{"loadId": "load-404"}, 404, "load-not-found"},
		"shipment_status: unknown bol":           {skillShipmentStatus, map[string]any{"bolNumber": "BOL-404"}, 404, "bol-not-found"},
		"shipment_status: bol of a missing load": {skillShipmentStatus, map[string]any{"bolNumber": "BOL-ORPHAN"}, 404, "load-not-found"},
		"cutoff_risk: unknown argument":          {skillCutoffRisk, map[string]any{"site": "SITE-1"}, 400, "invalid-argument"},
		"cutoff_risk: siteId wrong type":         {skillCutoffRisk, map[string]any{"siteId": 3}, 400, "invalid-argument"},
		"cutoff_risk: horizon wrong type":        {skillCutoffRisk, map[string]any{"horizonHours": "4"}, 400, "invalid-argument"},
		"cutoff_risk: negative horizon":          {skillCutoffRisk, map[string]any{"horizonHours": -1}, 400, "invalid-argument"},
		"cutoff_risk: limit above the maximum":   {skillCutoffRisk, map[string]any{"limit": usecases.MaxPageLimit + 1}, 400, "invalid-limit"},
		"cutoff_risk: negative limit":            {skillCutoffRisk, map[string]any{"limit": -5}, 400, "invalid-limit"},
		"unknown skill (a REST write)":           {"close_load", map[string]any{"loadId": "load-1"}, 400, "unknown-skill"},
		"unknown skill (an MCP tool)":            {"get_load", map[string]any{"load_id": "load-1"}, 400, "unknown-skill"},
		"unknown skill (the other MCP read)":     {"loads_at_risk", map[string]any{}, 400, "unknown-skill"},
	} {
		t.Run(name, func(t *testing.T) {
			env, text := wr.skill(t, tc.skill, tc.args)
			wantProblem(t, env, tc.status, tc.slug)
			if env.Skill != tc.skill {
				t.Errorf("envelope skill = %q, want %q", env.Skill, tc.skill)
			}
			if !strings.Contains(text, env.Problem.Title) {
				t.Errorf("summary %q does not carry the problem title %q", text, env.Problem.Title)
			}
		})
	}
}

func TestWireMalformedRequestsAreProblemsNotRPCErrors(t *testing.T) {
	wr := newWire(t, Deps{Reads: seeded(t)})
	for name, part := range map[string]*a2a.Part{
		"text part that is not JSON":        a2a.NewTextPart("did load-shipped ship?"),
		"text part with trailing data":      a2a.NewTextPart(`{"skill":"cutoff_risk","arguments":{}} {"x":1}`),
		"no skill field":                    a2a.NewDataPart(map[string]any{"arguments": map[string]any{"loadId": "load-shipped"}}),
		"unknown request field":             a2a.NewDataPart(map[string]any{"skill": "cutoff_risk", "args": map[string]any{}}),
		"raw (non-JSON) part":               a2a.NewRawPart([]byte{0x01, 0x02}),
		"data part that is not an object":   a2a.NewDataPart([]string{"cutoff_risk"}),
		"text part with a string as skills": a2a.NewTextPart(`"cutoff_risk"`),
	} {
		t.Run(name, func(t *testing.T) {
			env, _, _ := wr.call(t, part)
			wantProblem(t, env, 400, "malformed-skill-request")
		})
	}
}

func TestParseSkillRequestRefusesAMissingMessage(t *testing.T) {
	// The SDK client refuses to send an empty message, so exercise the parser directly.
	if _, p := parseSkillRequest(nil); p == nil || p.Type != "malformed-skill-request" {
		t.Fatalf("a missing message must be a malformed-skill-request problem, got %+v", p)
	}
}

func TestWireUnexpectedFailuresAreAnswered500WithoutLeakingDetail(t *testing.T) {
	wr := newWire(t, Deps{Reads: &stubReads{err: errors.New("dial tcp 10.0.0.9:5432: password authentication failed for user svc_os")}})
	for skill, args := range map[string]map[string]any{
		skillShipmentStatus: {"loadId": "load-1"},
		skillCutoffRisk:     {},
	} {
		env, text, raw := wr.call(t, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
		wantProblem(t, env, 500, "internal-error")
		for _, leak := range []string{"10.0.0.9", "password", "svc_os"} {
			if strings.Contains(raw+text, leak) {
				t.Errorf("%s: the answer leaks %q: %s / %s", skill, leak, raw, text)
			}
		}
	}
}

// An invalid list query from the use case is the REST adapter's 400
// invalid-parameter, not an internal error.
func TestWireInvalidListQueryIsA400(t *testing.T) {
	wr := newWire(t, Deps{Reads: &stubReads{err: usecases.ErrInvalidListQuery}})
	env, _ := wr.skill(t, skillCutoffRisk, map[string]any{})
	wantProblem(t, env, 400, "invalid-parameter")
}

// Each skill run is one OTel span named "a2a.skill <id>" carrying the
// a2a.skill attribute, like the MCP adapter's mcp.tool spans.
func TestSkillRunEmitsASpanWithTheSkillAttribute(t *testing.T) {
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

	wr := newWire(t, Deps{Reads: seeded(t)})
	wr.skill(t, skillShipmentStatus, map[string]any{"loadId": "load-shipped"})

	var found bool
	for _, span := range recorder.Ended() {
		if span.Name() != "a2a.skill "+skillShipmentStatus {
			continue
		}
		found = true
		for _, attr := range span.Attributes() {
			if string(attr.Key) == "a2a.skill" && attr.Value.AsString() == skillShipmentStatus {
				return
			}
		}
		t.Fatalf("span %q lacks the a2a.skill attribute: %v", span.Name(), span.Attributes())
	}
	if !found {
		t.Fatal("no a2a.skill span recorded")
	}
}

// A client-chosen skill id reaches neither the span name nor its status.
func TestUnknownSkillSpanCarriesNoClientText(t *testing.T) {
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

	wr := newWire(t, Deps{Reads: seeded(t)})
	wr.skill(t, "secret-value", map[string]any{})

	for _, span := range recorder.Ended() {
		dump := fmt.Sprint(span.Name(), span.Status().Description, span.Attributes())
		if strings.Contains(dump, "secret-value") {
			t.Errorf("span quotes the client: %s", dump)
		}
	}
}
