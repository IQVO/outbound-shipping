package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// FuzzListLoadsQuery: ANY raw query string on GET /loads answers 200 or a 400 problem, never a 5xx
// and never a panic (the recoverer would answer 500). An answer of 200 means the query was legal:
// only the five documented parameters, a limit of 1..200 when given, a known state, a valid
// operating date; its body is a page (an empty store has no items and a null nextCursor). The
// request goes through the router and the recorder, no listener.
func FuzzListLoadsQuery(f *testing.F) {
	for _, s := range []string{
		"", "limit=50", "limit=0", "limit=201", "limit=abc", "state=PLANNED", "state=nope", "operating_date=2026-12-02",
		"operating_date=2026-13-45", "site_id=S1&cursor=load-1", "bogus=1", "limit=%zz", "limit=5&limit=6", ";limit=1", "state=",
	} {
		f.Add(s)
	}
	router := NewRouter(&Server{Queries: &usecases.Queries{Loads: memory.NewLoadRepo()}}, slog.New(slog.DiscardHandler), "outbound-shipping")
	f.Fuzz(func(t *testing.T, rawQuery string) {
		req := httptest.NewRequest(http.MethodGet, "/loads", nil)
		req.URL.RawQuery = rawQuery
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusBadRequest:
			return
		case http.StatusOK:
		default:
			t.Fatalf("GET /loads?%q answered %d: %s", rawQuery, rec.Code, rec.Body)
		}
		checkLegalListQuery(t, rawQuery)
		var page struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor *string           `json:"nextCursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 0 || page.NextCursor != nil {
			t.Fatalf("GET /loads?%q answered 200 with %s (%v), want an empty page", rawQuery, rec.Body, err)
		}
	})
}

// checkLegalListQuery fails when a query that was answered 200 breaks the documented parameter
// rules (what the handler must have verified).
func checkLegalListQuery(t *testing.T, rawQuery string) {
	t.Helper()
	q := (&url.URL{RawQuery: rawQuery}).Query() // the parse the handler itself relies on
	for name := range q {
		switch name {
		case "site_id", "state", "operating_date", "limit", "cursor":
		default:
			t.Fatalf("GET /loads?%q answered 200 with the unknown parameter %q", rawQuery, name)
		}
	}
	if l := q.Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err != nil || n < 1 || n > usecases.MaxPageLimit {
			t.Fatalf("GET /loads?%q answered 200 with limit %q", rawQuery, l)
		}
	}
	if s := q.Get("state"); s != "" && !validLoadState(s) {
		t.Fatalf("GET /loads?%q answered 200 with state %q", rawQuery, s)
	}
}
