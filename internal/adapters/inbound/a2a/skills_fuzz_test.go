package a2a

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// fzReads is a read side that never fails: the seeded loads and bills answer, every other id is the
// documented not-found, the review reads answer an empty review and the board is empty. With it every
// problem a skill answers is a request-shape or lookup problem (4xx), never an internal error.
type fzReads struct {
	loads map[shared.LoadID]*outboundload.OutboundLoad
	bols  map[shared.BolNumber]*billoflading.BillOfLading

	riskSite    shared.SiteID
	riskHorizon int
	riskLimit   int
	riskCalled  bool
}

func (r *fzReads) GetLoad(_ context.Context, id shared.LoadID) (*outboundload.OutboundLoad, error) {
	if l, ok := r.loads[id]; ok {
		return l, nil
	}
	return nil, repository.ErrLoadNotFound
}

func (r *fzReads) GetBillOfLading(_ context.Context, n shared.BolNumber) (*billoflading.BillOfLading, error) {
	if b, ok := r.bols[n]; ok {
		return b, nil
	}
	return nil, repository.ErrBolNotFound
}

func (r *fzReads) LoadsAtRisk(_ context.Context, site shared.SiteID, horizon, limit int) ([]repository.LoadBoardRow, error) {
	r.riskSite, r.riskHorizon, r.riskLimit, r.riskCalled = site, horizon, limit, true
	return nil, nil
}

func (*fzReads) AuditLoad(context.Context, shared.LoadID) (loadreview.Audit, error) {
	return loadreview.Audit{}, nil
}

func (*fzReads) ClosureChecklist(context.Context, shared.LoadID) (loadreview.Checklist, error) {
	return loadreview.Checklist{}, nil
}

func newFzReads(t *testing.T) *fzReads {
	t.Helper()
	return &fzReads{
		loads: map[shared.LoadID]*outboundload.OutboundLoad{
			"load-shipped": newLoad(t, "load-shipped", outboundload.StateShipConfirmed),
			"load-closed":  newLoad(t, "load-closed", outboundload.StateClosed),
		},
		bols: map[shared.BolNumber]*billoflading.BillOfLading{
			"BOL-1": newBol(t, "BOL-1", "load-shipped", billoflading.StateIssued),
		},
	}
}

// FuzzSkillRequest: ANY first-part text is either refused as a malformed request (400) or yields a
// request that names a skill; whatever the skill and arguments, running it answers a result or a 4xx
// problem (never the 500 internal-error, since the reads never fail) and never panics; the board read
// is only asked for a limit in 1..maxLimit and a non-negative horizon.
func FuzzSkillRequest(f *testing.F) {
	f.Add(`{"skill":"shipment_status","arguments":{"loadId":"load-shipped"}}`)
	f.Add(`{"skill":"shipment_status","arguments":{"bolNumber":"BOL-1","include":"audit"}}`)
	f.Add(`{"skill":"shipment_status","arguments":{"loadId":"load-closed","include":"checklist"}}`)
	f.Add(`{"skill":"shipment_status","arguments":{"loadId":"a","bolNumber":"b"}}`)
	f.Add(`{"skill":"cutoff_risk","arguments":{"siteId":"SITE-1","horizonHours":4,"limit":200}}`)
	f.Add(`{"skill":"cutoff_risk","arguments":{"horizonHours":-1}}`)
	f.Add(`{"skill":"cutoff_risk","arguments":{"limit":201}}`)
	f.Add(`{"skill":"nope"}`)
	f.Add(`{"arguments":{}}`)
	f.Add(``)
	f.Add(`{}}`)
	f.Fuzz(checkSkillRequest)
}

func checkSkillRequest(t *testing.T, text string) {
	ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
	req, p := parseSkillRequest(ec)
	if p != nil {
		if p.Status != 400 {
			t.Fatalf("a malformed request answered status %d, want 400 (%q)", p.Status, text)
		}
		return
	}
	if req.Skill == "" {
		t.Fatalf("parseSkillRequest accepted a request without a skill (%q)", text)
	}
	reads := newFzReads(t)
	dto, p := run(context.Background(), Deps{Reads: reads}, req)
	if p != nil {
		if p.Status < 400 || p.Status > 499 {
			t.Fatalf("skill %q answered problem status %d (%s) for never-failing reads (%q)", req.Skill, p.Status, p.Detail, text)
		}
		return
	}
	if dto.ShipmentStatus == nil && dto.CutoffRisk == nil {
		t.Fatalf("skill %q succeeded with no result (%q)", req.Skill, text)
	}
	if _, err := json.Marshal(dto); err != nil {
		t.Fatalf("the result of %q does not marshal: %v", req.Skill, err)
	}
	if reads.riskCalled && (reads.riskLimit < 1 || reads.riskLimit > maxLimit || reads.riskHorizon < 0) {
		t.Fatalf("LoadsAtRisk asked with limit %d horizon %d (%q)", reads.riskLimit, reads.riskHorizon, text)
	}
}
