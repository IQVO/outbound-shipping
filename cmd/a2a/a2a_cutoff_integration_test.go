//go:build integration

package main

// Sources: docs/adr/0013-agent-surfaces.md section 2 (cutoff_risk: the open
// loads inside the risk window with their staged, loaded and missed counts;
// siteId, horizonHours, limit all optional; default horizon 4 h, default limit
// 50, maximum 200; a 400 problem for a limit above 200 or a negative horizon)
// and the Agent Card text of internal/adapters/inbound/a2a/server.go
// ("ordered by cutoff, with the minutes left").

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

const (
	rows = "data.cutoffRisk.rows"
	row0 = rows + ".0."
)

func checkCutoffRisk(t *testing.T, c *a2aclient.Client, s *seeded) {
	t.Helper()

	// Defaults: every site, 4 h horizon. The 90-minute load is inside it, the
	// 6-hour one outside it, and the shipped load is not on the board.
	r := ask(t, c, "cutoff_risk", map[string]any{})
	r.expect(map[string]any{
		row0 + "loadId": s.openLoad, row0 + "siteId": seedSite, row0 + "cptId": "cpt-open", row0 + "shipMethod": "STDOUT-2DAY",
		row0 + "stagedCount": 0.0, row0 + "loadedCount": 0.0, row0 + "packagesMissed": 0.0,
	})
	if listLen(r.at(rows)) != 1 {
		t.Fatalf("only the load inside the 4 h horizon is at risk: %s", r.dump())
	}
	r.wantTime(r.at(row0+"cutoff"), s.openCutoff, "row cutoff")
	if m, _ := r.at(row0 + "minutesLeft").(float64); m <= 0 || m > 90 {
		t.Fatalf("minutesLeft = %v, want within (0, 90]: %s", m, r.dump())
	}

	// A wider horizon adds the later load, ordered by cutoff; limit caps rows.
	r = ask(t, c, "cutoff_risk", map[string]any{"siteId": seedSite, "horizonHours": 8})
	r.expect(map[string]any{row0 + "loadId": s.openLoad, rows + ".1.loadId": s.laterLoad})
	if listLen(r.at(rows)) != 2 {
		t.Fatalf("an 8 h horizon must list both open loads: %s", r.dump())
	}
	r = ask(t, c, "cutoff_risk", map[string]any{"horizonHours": 8, "limit": 1})
	r.expect(map[string]any{row0 + "loadId": s.openLoad})
	if listLen(r.at(rows)) != 1 {
		t.Fatalf("limit 1 must keep the earliest cutoff: %s", r.dump())
	}

	// Another site: the rows are an empty list, never null.
	r = ask(t, c, "cutoff_risk", map[string]any{"siteId": "SITE-NONE", "horizonHours": 8})
	if listLen(r.at(rows)) != 0 || r.summary != "no load at risk of its cutoff" {
		t.Fatalf("an unknown site answers an empty list: %s / %q", r.dump(), r.summary)
	}

	// The documented rejections.
	ask(t, c, "cutoff_risk", map[string]any{"limit": 201}).wantProblem("invalid-limit", 400)
	ask(t, c, "cutoff_risk", map[string]any{"horizonHours": -1}).wantProblem("invalid-argument", 400)
	ask(t, c, "cutoff_risk", map[string]any{"horizon": 2}).wantProblem("invalid-argument", 400) // misspelt: rejected, not defaulted
}
