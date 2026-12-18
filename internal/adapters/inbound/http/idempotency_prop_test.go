package http

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
)

type idemClock struct{}

func (idemClock) Now() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }

// idemModel is the oracle of the Idempotency-Key middleware: for each key the first accepted
// (method, path, body) and the answer it got.
type idemModel struct {
	h     http.Handler
	calls *int
	seen  map[string]idemAnswer
}

type idemAnswer struct {
	fp   string
	code int
	body string
}

// idemKeys mixes the legal keys with the illegal ones: empty, one rune over the 128-rune cap, and
// multi-byte keys whose rune count (not byte count) is what the cap counts.
func idemKeys() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{
		"", "k1", "k2", "k3", strings.Repeat("k", 128), strings.Repeat("k", 129),
		strings.Repeat("é", 128), strings.Repeat("é", 129),
	})
}

func idemValid(key string) bool {
	n := len([]rune(key))
	return n >= 1 && n <= maxIdempotencyKeyLen
}

func (m *idemModel) post(t *rapid.T) {
	key := idemKeys().Draw(t, "key")
	path := rapid.SampledFrom([]string{"/loads/l1/closures", "/loads/l2/closures"}).Draw(t, "path")
	body := rapid.SampledFrom([]string{`{}`, `{"a":1}`}).Draw(t, "body")
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set(IdempotencyKeyHeader, key)
	rec := httptest.NewRecorder()
	before := *m.calls
	m.h.ServeHTTP(rec, req)
	ran := *m.calls - before

	fp := path + "\n" + body
	prior, seen := m.seen[key]
	switch {
	case !idemValid(key):
		m.want(t, key, rec, ran, http.StatusBadRequest, 0)
	case !seen:
		m.want(t, key, rec, ran, http.StatusCreated, 1)
		m.seen[key] = idemAnswer{fp, rec.Code, rec.Body.String()}
	case prior.fp != fp:
		m.want(t, key, rec, ran, http.StatusConflict, 0)
	default:
		m.want(t, key, rec, ran, prior.code, 0)
		if rec.Body.String() != prior.body {
			t.Fatalf("replay of key %q answered %q, want the first answer %q", key, rec.Body.String(), prior.body)
		}
	}
}

// want checks the status, the number of handler executions the request caused and the replay
// marker (present exactly on a replay of a stored answer).
func (m *idemModel) want(t *rapid.T, key string, rec *httptest.ResponseRecorder, ran, status, wantRan int) {
	t.Helper()
	replayed := rec.Header().Get(IdempotencyReplayedHeader) == "true"
	_, seen := m.seen[key]
	isReplay := seen && status != http.StatusConflict && status != http.StatusBadRequest
	if rec.Code != status || ran != wantRan || replayed != isReplay {
		t.Fatalf("key %q (%d runes): status %d (want %d), handler ran %d times (want %d), replayed=%v (want %v)",
			key, len([]rune(key)), rec.Code, status, ran, wantRan, replayed, isReplay)
	}
}

// TestIdempotencyMiddlewareProp: against a handler that counts its executions, random POST sequences
// over a few keys, paths and bodies behave as the contract says: a key that is empty or longer than
// 128 runes is refused (400) without running the handler; the first use of a key runs the handler
// once and answers 201; the same key with the same method, path and body replays the first answer
// byte for byte (marked Idempotency-Replayed) without running the handler again; the same key with
// another path or body is a 409 and runs nothing.
func TestIdempotencyMiddlewareProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		calls := 0
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"call":` + strconv.Itoa(calls) + `}`))
		})
		uow := memory.NewUnitOfWork(memory.NewCopies(), memory.NewProcessedEventRepo(), memory.NewOutboxRecorder())
		mw := NewIdempotency(memory.NewIdempotencyStoreWithClock(idemClock{}), uow, idemClock{})
		m := &idemModel{h: mw.Middleware(next), calls: &calls, seen: map[string]idemAnswer{}}
		t.Repeat(map[string]func(*rapid.T){"post": m.post})
	})
}
