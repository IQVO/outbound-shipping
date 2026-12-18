package usecases

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// TestParseLimitProp: ParseLimit accepts exactly the integers 1..MaxPageLimit (and "" as the
// default) and refuses everything else with ErrInvalidListQuery; whatever it accepts is what
// strconv.Atoi reads.
func TestParseLimitProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(-5, MaxPageLimit+5).Draw(t, "n")
		got, err := ParseLimit(strconv.Itoa(n))
		if inRange := n >= 1 && n <= MaxPageLimit; inRange {
			if err != nil || got != n {
				t.Fatalf("ParseLimit(%d) = %d, %v, want %d", n, got, err, n)
			}
		} else if !errors.Is(err, ErrInvalidListQuery) {
			t.Fatalf("ParseLimit(%d) = %d, %v, want ErrInvalidListQuery", n, got, err)
		}
		s := rapid.String().Draw(t, "s")
		got, err = ParseLimit(s)
		if err != nil {
			return
		}
		if want, aerr := strconv.Atoi(s); s != "" && (aerr != nil || want != got || got < 1 || got > MaxPageLimit) {
			t.Fatalf("ParseLimit(%q) accepted %d (Atoi %d, %v)", s, got, want, aerr)
		}
	})
}

// seedLoads saves n loads, each with its own cutoff key (so the one-open-load rule never fires),
// a drawn site and operating date, and a drawn state (PLANNED or CANCELLED).
func seedLoads(t *rapid.T, repo *memory.LoadRepo, n int) {
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	for i := range n {
		l, _, err := outboundload.Plan(outboundload.PlanInput{
			LoadID: shared.LoadID(fmt.Sprintf("load-%02d", i)), Cpt: shared.CptID(fmt.Sprintf("cpt-%02d", i)),
			Site:          rapid.SampledFrom([]shared.SiteID{"S1", "S2"}).Draw(t, "site"),
			OperatingDate: rapid.SampledFrom([]outboundload.OperatingDate{"2026-12-02", "2026-12-03"}).Draw(t, "date"),
			ShipMethod:    "GROUND", Cutoff: at.Add(10 * time.Hour), At: at,
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if rapid.Bool().Draw(t, "cancel") {
			if err := l.CancelLoad("test", at); err != nil {
				t.Fatalf("CancelLoad: %v", err)
			}
		}
		if err := repo.Save(ctx, l, 0); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
}

// listAll walks ListLoads page by page and returns the ids in the order served; it fails when a page is
// longer than limit, when a page with a next cursor is not full, or when the walk never ends.
func listAll(t *rapid.T, q *Queries, filter repository.LoadFilter, limit, bound int) []shared.LoadID {
	t.Helper()
	var got []shared.LoadID
	cursor := ""
	for pages := 0; pages <= bound+1; pages++ {
		page, next, err := q.ListLoads(context.Background(), filter, cursor, limit)
		if err != nil {
			t.Fatalf("ListLoads(cursor=%q): %v", cursor, err)
		}
		if len(page) > limit || (next != "" && len(page) != limit) {
			t.Fatalf("a page of %d (limit %d) with next cursor %q", len(page), limit, next)
		}
		for _, l := range page {
			got = append(got, l.ID())
		}
		if next == "" {
			return got
		}
		cursor = next
	}
	t.Fatalf("pagination never ended for %d loads", bound)
	return nil
}

// TestListLoadsPaginationProp: walking ListLoads page by page with the cursor each page returned
// yields exactly the filtered loads once each, in the order of one unpaged read; no page is longer
// than the limit, every page but the last is full, and the last page (including a page that is
// exactly full with nothing after it) returns no next cursor.
func TestListLoadsPaginationProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		repo := memory.NewLoadRepo()
		seedLoads(t, repo, rapid.IntRange(0, 25).Draw(t, "loads"))
		q := &Queries{Loads: repo}
		filter := repository.LoadFilter{
			Site:          rapid.SampledFrom([]shared.SiteID{"", "S1", "S2"}).Draw(t, "filterSite"),
			State:         rapid.SampledFrom([]outboundload.State{"", outboundload.StatePlanned, outboundload.StateCancelled}).Draw(t, "filterState"),
			OperatingDate: rapid.SampledFrom([]outboundload.OperatingDate{"", "2026-12-02"}).Draw(t, "filterDate"),
		}
		all, next, err := q.ListLoads(context.Background(), filter, "", MaxPageLimit)
		if err != nil || next != "" {
			t.Fatalf("unpaged read: next=%q err=%v (at most 25 loads fit one page)", next, err)
		}
		got := listAll(t, q, filter, rapid.IntRange(1, 8).Draw(t, "limit"), len(all))
		if len(got) != len(all) {
			t.Fatalf("pages gave %d loads, one unpaged read gives %d", len(got), len(all))
		}
		for i, l := range all {
			if got[i] != l.ID() {
				t.Fatalf("pages gave %v, unpaged read has %s at %d", got, l.ID(), i)
			}
		}
	})
}
