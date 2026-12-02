package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// The review tools (docs/adr/0014-load-audit-and-closure-checklist.md):
// audit_load (YF-39, L2: it recommends, returns findings, changes nothing) and
// get_closure_checklist (YF-40, L1). Both wrap Queries use cases that read the
// local copies through the pure loadreview functions; neither adds a write.

// reviewInput selects the load to review.
type reviewInput struct {
	// LoadID is the outbound load id; required.
	LoadID string `json:"load_id"`
}

type evidenceView struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type findingView struct {
	Code         string         `json:"code"`
	Severity     string         `json:"severity"`
	Message      string         `json:"message"`
	Expected     string         `json:"expected"`
	Actual       string         `json:"actual"`
	Evidence     []evidenceView `json:"evidence"`
	MoreEvidence int            `json:"more_evidence,omitempty"`
}

type reasonView struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// auditView is the audit_load answer.
type auditView struct {
	LoadID     string        `json:"load_id"`
	State      string        `json:"state"`
	Phase      string        `json:"phase"`
	Verdict    string        `json:"verdict"`
	Findings   []findingView `json:"findings"`
	Checked    []string      `json:"checked"`
	NotChecked []reasonView  `json:"not_checked"`
}

type factView struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Detail string `json:"detail"`
}

type itemView struct {
	Order       int       `json:"order"`
	Code        string    `json:"code"`
	Description string    `json:"description"`
	Met         bool      `json:"met"`
	Fact        *factView `json:"fact,omitempty"`
	Missing     string    `json:"missing,omitempty"`
}

// checklistView is the get_closure_checklist answer.
type checklistView struct {
	LoadID      string       `json:"load_id"`
	State       string       `json:"state"`
	Status      string       `json:"status"`
	Unmet       int          `json:"unmet"`
	Next        string       `json:"next,omitempty"`
	Note        string       `json:"note,omitempty"`
	Items       []itemView   `json:"items"`
	NotModelled []reasonView `json:"not_modelled"`
}

func toAuditView(a loadreview.Audit) auditView {
	v := auditView{
		LoadID: string(a.LoadID), State: string(a.State), Phase: string(a.Phase), Verdict: string(a.Verdict),
		Findings: make([]findingView, 0, len(a.Findings)), Checked: append([]string{}, a.Checked...),
		NotChecked: make([]reasonView, 0, len(a.NotChecked)),
	}
	for _, f := range a.Findings {
		ev := make([]evidenceView, 0, len(f.Evidence))
		for _, e := range f.Evidence {
			ev = append(ev, evidenceView{Kind: e.Kind, ID: e.ID})
		}
		v.Findings = append(v.Findings, findingView{
			Code: f.Code, Severity: string(f.Severity), Message: f.Message,
			Expected: f.Expected, Actual: f.Actual, Evidence: ev, MoreEvidence: f.MoreEvidence,
		})
	}
	for _, n := range a.NotChecked {
		v.NotChecked = append(v.NotChecked, reasonView{Code: n.Code, Reason: n.Reason})
	}
	return v
}

func toChecklistView(c loadreview.Checklist) checklistView {
	v := checklistView{
		LoadID: string(c.LoadID), State: string(c.State), Status: string(c.Status), Unmet: c.Unmet,
		Next: c.Next, Note: c.Note, Items: make([]itemView, 0, len(c.Items)),
		NotModelled: make([]reasonView, 0, len(c.NotModelled)),
	}
	for _, it := range c.Items {
		iv := itemView{Order: it.Order, Code: it.Code, Description: it.Description, Met: it.Met, Missing: it.Missing}
		if it.Fact != nil {
			iv.Fact = &factView{Kind: it.Fact.Kind, ID: it.Fact.ID, Detail: it.Fact.Detail}
		}
		v.Items = append(v.Items, iv)
	}
	for _, n := range c.NotModelled {
		v.NotModelled = append(v.NotModelled, reasonView{Code: n.Code, Reason: n.Reason})
	}
	return v
}

// auditLoad runs the pre-departure consistency audit through Queries.AuditLoad.
func (d Deps) auditLoad(ctx context.Context, in reviewInput) (auditView, error) {
	id := strings.TrimSpace(in.LoadID)
	if id == "" {
		return auditView{}, errInvalidLoadID
	}
	a, err := d.Queries.AuditLoad(ctx, shared.LoadID(id))
	if err != nil {
		return auditView{}, mapError(err)
	}
	return toAuditView(a), nil
}

// getClosureChecklist reads the closure checklist through
// Queries.ClosureChecklist.
func (d Deps) getClosureChecklist(ctx context.Context, in reviewInput) (checklistView, error) {
	id := strings.TrimSpace(in.LoadID)
	if id == "" {
		return checklistView{}, errInvalidLoadID
	}
	c, err := d.Queries.ClosureChecklist(ctx, shared.LoadID(id))
	if err != nil {
		return checklistView{}, mapError(err)
	}
	return toChecklistView(c), nil
}

// registerReviewTools adds the two review tools. Both are annotated
// read-only, idempotent and closed-world; audit_load declares L2 (it returns
// a recommendation: findings to act on elsewhere) and get_closure_checklist
// L1. governance_test.go pins the set and the levels.
func (d Deps) registerReviewTools(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "audit_load",
		Description: "Pre-departure consistency audit of one outbound load, from the local copies only. Before ship-confirm " +
			"no bill of lading exists, so it checks what the bill will be built from: the recorded package count against the " +
			"packages scanned LOADED, packages still EXPECTED or STAGED, short-ships against SHORT_SHIPPED packages, the " +
			"attached trailer, the carrier and SCAC of the load's appointment copy and packages without a manifested weight. " +
			"After ship-confirm it compares the issued bill of lading with the facts: package count, total weight, trailer and " +
			"carrier. Returns a verdict (consistent, review, inconsistent or not_applicable for a cancelled load) and findings, " +
			"each with a stable code, a severity (error or warning), the two sides compared and evidence ids (load, package, " +
			"bill_of_lading, appointment, trailer; package ids capped at 25 with more_evidence counting the rest), plus the " +
			"codes checked and the checks the model cannot support (seal_reference, hazmat_flag, and before departure the " +
			"bill comparison). Recommends only: it changes nothing. Fails with load-not-found for an unknown id and " +
			"invalid-load-id for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.auditLoad)

	addTool(server, &mcp.Tool{
		Name: "get_closure_checklist",
		Description: "The ordered checklist of what one outbound load still lacks to be closed out: door assigned, trailer " +
			"docked, loading started, every package accounted for, load closed, carrier known, ship confirmed, departure " +
			"recorded and bill of lading issued. Each item is met with the fact that satisfies it (kind, id, detail) or unmet " +
			"with what is missing; status is open, complete or not_applicable (cancelled), unmet counts the open items and " +
			"next names the first. Signed bills of lading and proof of delivery are not modelled and are listed in " +
			"not_modelled. Read-only; fails with load-not-found for an unknown id and invalid-load-id for a blank one.",
		// The annotations stay inline: the authority fitness sensor reads
		// ReadOnlyHint statically, and a shared variable would hide it.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getClosureChecklist)
}
