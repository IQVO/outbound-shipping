package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

const fzScheme = "warehouse://outbound-shipping/"

// FuzzSplitURI: any uri either splits into exactly the one id it names or is refused; an accepted
// uri is the scheme, the kind and a non-empty id without a slash, and rebuilding the uri from that
// id gives the input back (the parse never loses or invents a byte).
func FuzzSplitURI(f *testing.F) {
	for _, s := range []string{
		fzScheme + "load/load-1", fzScheme + "load/", fzScheme + "load", fzScheme + "load/a/b",
		fzScheme + "bol/x", "warehouse://other/load/x", "", "/", fzScheme + "/x",
	} {
		f.Add(s, "load")
	}
	f.Fuzz(func(t *testing.T, uri, kind string) {
		id, err := splitURI(uri, kind)
		if err != nil {
			return
		}
		if id == "" || strings.Contains(id, "/") {
			t.Fatalf("splitURI(%q, %q) accepted the id %q", uri, kind, id)
		}
		if got := fzScheme + kind + "/" + id; got != uri {
			t.Fatalf("splitURI(%q, %q) = %q, which rebuilds to %q", uri, kind, id, got)
		}
	})
}

// fzLoads is a never-failing load repository: it holds nothing, so every Get is the documented
// not-found and every List is an empty page; it records the limit and cursor the use case passed.
type fzLoads struct {
	ports.LoadRepo
	listed   bool
	gotLimit int
	gotAfter shared.LoadID
	gotState outboundload.State
}

func (f *fzLoads) Get(context.Context, shared.LoadID) (*outboundload.OutboundLoad, error) {
	return nil, repository.ErrLoadNotFound
}

func (f *fzLoads) List(_ context.Context, filter repository.LoadFilter, after shared.LoadID, limit int) ([]*outboundload.OutboundLoad, error) {
	f.listed, f.gotLimit, f.gotAfter, f.gotState = true, limit, after, filter.State
	return nil, nil
}

// FuzzListLoadsArgs: any list_loads arguments are either refused with exactly one of the two
// documented argument errors, or reach the repository with a state that is a real load state (or
// none), a limit that is the caller's (1..200) or the default, plus one (the look-ahead row), and the
// caller's cursor untouched. The page of an empty store is empty and has no next cursor.
func FuzzListLoadsArgs(f *testing.F) {
	f.Add("SITE-1", "PLANNED", "2026-12-02", 50, "load-9")
	f.Add("", "", "", 0, "")
	f.Add("", "BOGUS", "", 0, "")
	f.Add("", "", "2026-13-40", 0, "")
	f.Add("", "", "", 201, "")
	f.Add("", "", "", -1, "")
	f.Fuzz(checkListLoadsArgs)
}

func checkListLoadsArgs(t *testing.T, site, state, date string, limit int, cursor string) {
	repo := &fzLoads{}
	d := Deps{Queries: &usecases.Queries{Loads: repo}}
	page, err := d.listLoads(context.Background(), listLoadsInput{
		SiteID: site, State: state, OperatingDate: date, Limit: limit, Cursor: cursor,
	})
	if err != nil {
		if !errors.Is(err, errInvalidParameter) && !errors.Is(err, errInvalidLimit) {
			t.Fatalf("listLoads(%q,%q,%q,%d,%q) = %v, want an invalid-parameter or invalid-limit refusal", site, state, date, limit, cursor, err)
		}
		if repo.listed {
			t.Fatalf("a refused request still reached the repository")
		}
		return
	}
	checkListedArgs(t, repo, state, limit, cursor)
	if len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("an empty store answered a page: %+v", page)
	}
}

// checkListedArgs: an accepted request reached the repository with the caller's state, cursor and
// limit (or the default), plus the look-ahead row.
func checkListedArgs(t *testing.T, repo *fzLoads, state string, limit int, cursor string) {
	t.Helper()
	if !repo.listed {
		t.Fatalf("an accepted request never reached the repository")
	}
	want := limit
	if want == 0 {
		want = usecases.DefaultPageLimit
	}
	if want < 1 || want > usecases.MaxPageLimit || repo.gotLimit != want+1 {
		t.Fatalf("limit %d reached the repository as %d, want %d (look-ahead row included)", limit, repo.gotLimit, want+1)
	}
	if (state != "" && !validLoadState(state)) || string(repo.gotState) != state {
		t.Fatalf("state %q reached the repository as %q", state, repo.gotState)
	}
	if string(repo.gotAfter) != cursor {
		t.Fatalf("cursor %q reached the repository as %q", cursor, repo.gotAfter)
	}
}

// FuzzGetLoadArgs: a blank (or whitespace-only) load id is refused as invalid-load-id; any other id
// reaches the repository trimmed and, in an empty store, answers the documented load-not-found.
func FuzzGetLoadArgs(f *testing.F) {
	f.Add("load-1")
	f.Add("")
	f.Add(" \t")
	f.Add(" padded ")
	f.Fuzz(func(t *testing.T, id string) {
		d := Deps{Queries: &usecases.Queries{Loads: &fzLoads{}}}
		_, err := d.getLoad(context.Background(), getLoadInput{LoadID: id})
		switch {
		case strings.TrimSpace(id) == "":
			if !errors.Is(err, errInvalidLoadID) {
				t.Fatalf("getLoad(%q) = %v, want invalid-load-id", id, err)
			}
		case err == nil || !strings.HasPrefix(err.Error(), "load-not-found"):
			t.Fatalf("getLoad(%q) = %v, want load-not-found", id, err)
		}
	})
}
