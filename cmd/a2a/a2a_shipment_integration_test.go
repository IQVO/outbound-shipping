//go:build integration

package main

// The documented shipment_status skill, answered over the real JSON-RPC router
// from state the application layer wrote. Sources, per assertion group:
//   - arguments, answers and problem slugs: docs/adr/0013-agent-surfaces.md,
//     section 2 (and the Agent Card text of internal/adapters/inbound/a2a/server.go),
//   - include=audit / include=checklist, the check table, the ordered
//     checklist, the not_checked reasons: docs/adr/0014-load-audit-and-closure-checklist.md,
//     sections 4 to 6 (and docs/docs/ddd/use-cases.md, AuditLoad / ClosureChecklist rows).

import (
	"strconv"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// ADR 0014, section 5, "Runs on" column: the checks that run on a PLANNED
// load and on a SHIP_CONFIRMED one, in table order.
var (
	checkedPlanned = []string{"carrier_unresolved", "packages_outstanding"}
	checkedShipped = []string{
		"carrier_unresolved", "carrier_scac_missing", "package_count_mismatch", "packages_outstanding",
		"package_loaded_not_shipped", "short_ship_mismatch", "package_weight_missing", "bol_missing",
		"bol_voided", "bol_package_count_mismatch", "bol_weight_mismatch", "bol_trailer_mismatch", "bol_carrier_mismatch",
	}
	// ADR 0014, section 5: the nine ordered checklist items.
	checklistCodes = []string{
		"door_assigned", "trailer_docked", "loading_started", "packages_accounted", "load_closed",
		"carrier_known", "ship_confirmed", "departure_recorded", "bol_issued",
	}
)

// listLen is the length of a JSON list, -1 when the value is not a list
// (null counts as not a list: the contract is an empty list).
func listLen(v any) int {
	l, ok := v.([]any)
	if !ok {
		return -1
	}
	return len(l)
}

// pluck returns the string field of every element of a JSON list of objects
// (the elements themselves when field is empty).
func pluck(v any, field string) []string {
	var out []string
	l, _ := v.([]any)
	for _, e := range l {
		if field == "" {
			s, _ := e.(string)
			out = append(out, s)
			continue
		}
		m, _ := e.(map[string]any)
		s, _ := m[field].(string)
		out = append(out, s)
	}
	return out
}

func sameStrings(got, want []string) bool {
	return strings.Join(got, ",") == strings.Join(want, ",")
}

// hasEvidence reports whether a finding's evidence list cites the fact.
func hasEvidence(list any, kind, id string) bool {
	l, _ := list.([]any)
	for _, e := range l {
		if m, _ := e.(map[string]any); m["kind"] == kind && m["id"] == id {
			return true
		}
	}
	return false
}

const (
	status    = "data.shipmentStatus."
	audit     = status + "audit."
	checklist = status + "checklist."
)

// checkShipmentStatus: "did this load ship, when, on which trailer, under which bill".
func checkShipmentStatus(t *testing.T, c *a2aclient.Client, s *seeded) {
	t.Helper()

	// By loadId: SHIP_CONFIRMED means shipped=true; a load id alone carries no
	// bill of lading number, so no bill and no shippedAt ("reported only when a
	// bill of lading was read", ADR 0013).
	r := ask(t, c, "shipment_status", map[string]any{"loadId": s.shipLoad})
	r.expect(map[string]any{
		"problem": nil, status + "shipped": true, status + "shippedAt": nil, status + "billOfLading": nil,
		status + "load.loadId": s.shipLoad, status + "load.state": "SHIP_CONFIRMED",
		status + "load.trailerId": seedTrailer, status + "load.doorCode": seedDoor, status + "load.appointmentId": seedAppt,
		status + "load.packageCount": 2.0, status + "load.siteId": seedSite, status + "load.cptId": "cpt-ship",
	})
	r.wantTime(r.at(status+"load.cutoff"), s.shipCutoff, "load cutoff")
	if listLen(r.at(status+"load.shortShips")) != 0 {
		t.Fatalf("shortShips must be an empty list: %s", r.dump())
	}

	// By bolNumber: the bill, the load it certifies and shippedAt = the bill's
	// issue time = the departure instant (ConfirmOnDeparture).
	r = ask(t, c, "shipment_status", map[string]any{"bolNumber": s.bolNumber})
	b := status + "billOfLading."
	r.expect(map[string]any{
		status + "shipped": true, status + "load.loadId": s.shipLoad,
		b + "bolNumber": s.bolNumber, b + "loadId": s.shipLoad, b + "siteId": seedSite, b + "carrier": seedCarrier,
		b + "carrierScac": seedScac, b + "trailerId": seedTrailer, b + "sealNumber": seedSeal,
		b + "packageCount": 2.0, b + "totalWeightG": 2400.0, b + "state": "ISSUED",
	})
	r.wantTime(r.at(status+"shippedAt"), s.departedAt, "shippedAt")
	r.wantTime(r.at(b+"issuedAt"), s.departedAt, "bill issuedAt")
	if !strings.Contains(r.summary, s.bolNumber) || !strings.Contains(r.summary, seedTrailer) {
		t.Fatalf("the text part must summarise the bill and trailer, got %q", r.summary)
	}

	// A still-open load: shipped=false, no shippedAt. The load's package count
	// is the count recorded when the load is closed (ADR 0014, section 5), so a
	// PLANNED load reports 0 although a package is already assigned to it.
	ask(t, c, "shipment_status", map[string]any{"loadId": s.openLoad}).expect(map[string]any{
		status + "shipped": false, status + "load.state": "PLANNED", status + "load.packageCount": 0.0, status + "shippedAt": nil,
	})

	// The same request as a Text part holding the skill JSON (the adapter
	// accepts both part shapes).
	send(t, c, "shipment_status", a2a.NewTextPart(`{"skill":"shipment_status","arguments":{"loadId":"`+s.shipLoad+`"}}`)).
		expect(map[string]any{status + "shipped": true})
}

// checkShipmentStatusProblems: rejections are answered in-band with the REST
// slugs and status classes (ADR 0013, section 2).
func checkShipmentStatusProblems(t *testing.T, c *a2aclient.Client, s *seeded) {
	t.Helper()
	ask(t, c, "shipment_status", map[string]any{"loadId": "load-ghost"}).wantProblem("load-not-found", 404)
	ask(t, c, "shipment_status", map[string]any{"bolNumber": "BOL-ghost"}).wantProblem("bol-not-found", 404)
	ask(t, c, "shipment_status", map[string]any{}).wantProblem("invalid-argument", 400) // exactly one id
	ask(t, c, "shipment_status", map[string]any{"loadId": s.shipLoad, "bolNumber": s.bolNumber}).wantProblem("invalid-argument", 400)
	ask(t, c, "shipment_status", map[string]any{"loadId": s.shipLoad, "include": "everything"}).wantProblem("invalid-argument", 400)
	ask(t, c, "shipment_status", map[string]any{"loadId": s.shipLoad, "horizon": 3}).wantProblem("invalid-argument", 400) // unknown field, never ignored
	ask(t, c, "no_such_skill", map[string]any{}).wantProblem("unknown-skill", 400)
	send(t, c, "malformed", a2a.NewDataPart(map[string]any{"arguments": map[string]any{}})).wantProblem("malformed-skill-request", 400)
	send(t, c, "malformed", a2a.NewTextPart("not json")).wantProblem("malformed-skill-request", 400)
}

// checkAudit: include=audit (ADR 0014, sections 4 to 6).
func checkAudit(t *testing.T, c *a2aclient.Client, s *seeded) {
	t.Helper()

	// A shipped load whose facts all agree: post-departure, consistent, no
	// finding, every post check ran; the unsupported checks are listed so
	// silence is never read as a pass (section 6).
	r := ask(t, c, "shipment_status", map[string]any{"loadId": s.shipLoad, "include": "audit"})
	r.expect(map[string]any{audit + "loadId": s.shipLoad, audit + "phase": "post_departure", audit + "verdict": "consistent"})
	if listLen(r.at(audit+"findings")) != 0 || !sameStrings(pluck(r.at(audit+"checked"), ""), checkedShipped) ||
		!sameStrings(pluck(r.at(audit+"notChecked"), "code"), []string{"seal_reference", "hazmat_flag"}) {
		t.Fatalf("audit of the shipped load = %s", r.dump())
	}
	if !strings.Contains(r.summary, "audit: consistent") {
		t.Fatalf("the summary gains the audit line, got %q", r.summary)
	}

	// An open load: pre-departure; only warnings (no appointment names a
	// carrier, a package is still EXPECTED) so the verdict is "review", with
	// the evidence ids and the bill comparison listed as not checked.
	r = ask(t, c, "shipment_status", map[string]any{"loadId": s.openLoad, "include": "audit"})
	r.expect(map[string]any{
		audit + "phase": "pre_departure", audit + "verdict": "review",
		audit + "findings.0.code": "carrier_unresolved", audit + "findings.0.severity": "warning",
		audit + "findings.1.code": "packages_outstanding", audit + "findings.1.severity": "warning",
	})
	if listLen(r.at(audit+"findings")) != 2 || !sameStrings(pluck(r.at(audit+"checked"), ""), checkedPlanned) ||
		!sameStrings(pluck(r.at(audit+"notChecked"), "code"), []string{"seal_reference", "hazmat_flag", "bill_of_lading_comparison"}) ||
		!hasEvidence(r.at(audit+"findings.1.evidence"), "package", "pkg-a2a-open") {
		t.Fatalf("audit of the open load = %s", r.dump())
	}
}

// checkChecklist: include=checklist (ADR 0014, sections 4 and 5).
func checkChecklist(t *testing.T, c *a2aclient.Client, s *seeded) {
	t.Helper()

	// By bolNumber the review is of the load the bill certifies.
	r := ask(t, c, "shipment_status", map[string]any{"bolNumber": s.bolNumber, "include": "checklist"})
	r.expect(map[string]any{checklist + "loadId": s.shipLoad, checklist + "status": "complete", checklist + "unmet": 0.0, checklist + "next": nil})
	if !sameStrings(pluck(r.at(checklist+"items"), "code"), checklistCodes) || listLen(r.at(checklist+"notModelled")) != 2 {
		t.Fatalf("checklist of the shipped load = %s", r.dump())
	}
	for i := range checklistCodes {
		item := checklist + "items." + strconv.Itoa(i) + "."
		r.expect(map[string]any{item + "met": true, item + "order": float64(i + 1)})
		if r.at(item+"fact.kind") == nil || r.at(item+"missing") != nil {
			t.Fatalf("checklist item %d must carry the fact that satisfies it: %s", i, r.dump())
		}
	}
	// departure_recorded holds the trailer and seal the bill holds.
	detail, _ := r.at(checklist + "items.7.fact.detail").(string)
	if !strings.Contains(detail, seedTrailer) || !strings.Contains(detail, seedSeal) {
		t.Fatalf("departure_recorded detail = %q", detail)
	}

	// The open load lacks everything: open, all nine unmet, the door first.
	r = ask(t, c, "shipment_status", map[string]any{"loadId": s.openLoad, "include": "checklist"})
	r.expect(map[string]any{
		checklist + "status": "open", checklist + "unmet": 9.0, checklist + "next": "door_assigned",
		checklist + "items.0.met": false, checklist + "items.0.fact": nil,
	})
	if r.at(checklist+"items.0.missing") == nil || !strings.Contains(r.summary, "checklist: open, 9 unmet, next door_assigned") {
		t.Fatalf("an unmet item says what is missing and the summary gains the checklist line: %s / %q", r.dump(), r.summary)
	}
}
