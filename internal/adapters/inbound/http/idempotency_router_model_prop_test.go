package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	inboundhttp "github.com/claudioed/outbound-shipping/internal/adapters/inbound/http"
	"github.com/claudioed/outbound-shipping/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Model-based test of the Idempotency-Key contract on the REAL router (fleet standard section
// 2.8): the POST commands run the real use cases over the in-memory repositories, the memory
// idempotency store and one rolling-back unit of work, as cmd/api wires them over Postgres. The
// model is the key table: key -> (method, path, body) of its first request and the answer that was
// stored. Every step sends a command with a key drawn from a small pool (so keys are reused, with
// the same or another request) or without one:
//   - no key: 400 idempotency-key-required, nothing changes;
//   - a stored key with the same request: the byte-identical status and body again, with
//     Idempotency-Replayed: true, and no new outbox row, no aggregate change;
//   - a stored key with another request: 409 idempotency-key-reused, nothing changes;
//   - a fresh key: the command runs; a 2xx is stored and its outbox rows are valid CloudEvents
//     about the resource of the path; a 4xx changes nothing and is stored exactly when its
//     problem type declares the FINAL replay class.

var irmNow = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

type irmClock struct{}

func (irmClock) Now() time.Time { return irmNow }

// irmAnswer is a stored answer as the model remembers it.
type irmAnswer struct {
	request string // method + path + body
	status  int
	body    string
}

type irmRig struct {
	router http.Handler
	store  *memory.IdempotencyStore
	loads  *memory.LoadRepo
	pkgs   *memory.PackageRepo
	rec    *memory.OutboxRecorder
}

func newIrmRig(t *testing.T) *irmRig {
	t.Helper()
	ctx := context.Background()
	loads := memory.NewLoadRepo()
	pkgs := memory.NewPackageRepo(loads)
	copies, departures, bols, rec := memory.NewCopies(), memory.NewDepartures(), memory.NewBolRepo(), memory.NewOutboxRecorder()
	uow := memory.NewUnitOfWork(copies, departures, bols, rec, loads, pkgs)
	sink, clock := events.NewSink(rec), irmClock{}
	if err := copies.SaveZone(ctx, repository.Zone{ZoneID: "z1", SiteCode: "SITE-1", ZoneCode: "DOCK"}); err != nil {
		t.Fatal(err)
	}
	if err := copies.SaveLocation(ctx, repository.Location{Code: "STG-1", ZoneID: "z1", Role: repository.RoleStaging}); err != nil {
		t.Fatal(err)
	}
	load, err := outboundload.Rehydrate(outboundload.RehydrateParams{
		ID: "load-1", Site: "SITE-1", Cpt: "cpt-1", OperatingDate: "2026-12-02", ShipMethod: "GROUND",
		Cutoff: irmNow.Add(6 * time.Hour), State: outboundload.StateLoading, Door: "D1", Trailer: "T1", Version: 3, CreatedAt: irmNow,
	})
	if err != nil || loads.Save(ctx, load, 0) != nil {
		t.Fatalf("seed load: %v", err)
	}
	for _, id := range []shared.PackageID{"pkg-1", "pkg-2"} {
		p, err := shippingpackage.Rehydrate(shippingpackage.RehydrateParams{ID: id, Site: "SITE-1", LoadID: "load-1",
			State: shippingpackage.StateExpected, Version: 1, SourceOrderID: "o-" + string(id), WeightG: 100})
		if err != nil || pkgs.Save(ctx, p, 0) != nil {
			t.Fatalf("seed package %s: %v", id, err)
		}
	}
	store := memory.NewIdempotencyStoreWithClock(clock)
	confirmer := &usecases.ShipConfirmer{Loads: loads, Packages: pkgs, Bols: bols, Copies: memory.NewAppointments(), Sink: sink}
	server := &inboundhttp.Server{
		Stage:   &usecases.StagePackage{UoW: uow, Pkgs: pkgs, Layout: copies, Sink: sink, Clock: clock},
		Load:    &usecases.LoadPackage{UoW: uow, Pkgs: pkgs, Loads: loads, Sink: sink, Clock: clock},
		Unload:  &usecases.UnloadPackage{UoW: uow, Pkgs: pkgs, Sink: sink, Clock: clock},
		Close:   &usecases.CloseLoad{UoW: uow, Loads: loads, Pkgs: pkgs, Departures: departures, Confirmer: confirmer, Sink: sink, Clock: clock},
		Reopen:  &usecases.ReopenLoad{UoW: uow, Loads: loads, Sink: sink, Clock: clock},
		Cancel:  &usecases.CancelLoad{UoW: uow, Loads: loads, Pkgs: pkgs, Sink: sink, Clock: clock},
		VoidBol: &usecases.VoidBillOfLading{UoW: uow, Bols: bols, Sink: sink, Clock: clock},
		Queries: &usecases.Queries{Loads: loads, Pkgs: pkgs, Bols: bols, Clock: clock},
	}
	server.Idempotency = inboundhttp.NewIdempotency(store, uow, clock).Middleware
	return &irmRig{router: inboundhttp.NewRouter(server, nil, "outbound-shipping"), store: store, loads: loads, pkgs: pkgs, rec: rec}
}

// irmCommand is one POST: path, body and the resource id its events are about.
type irmCommand struct {
	path, body, subject string
}

func irmDrawCommand(t *rapid.T) irmCommand {
	pkg := rapid.SampledFrom([]string{"pkg-1", "pkg-2", "pkg-9"}).Draw(t, "package")
	switch rapid.IntRange(0, 5).Draw(t, "command") {
	case 0:
		loc := rapid.SampledFrom([]string{"STG-1", "STG-1", "NOPE"}).Draw(t, "location")
		return irmCommand{"/packages/" + pkg + "/stagings", `{"staging_location":"` + loc + `"}`, pkg}
	case 1:
		door := rapid.SampledFrom([]string{"D1", "D1", "D2"}).Draw(t, "door")
		return irmCommand{"/packages/" + pkg + "/loadings", `{"load_id":"load-1","door_code":"` + door + `"}`, pkg}
	case 2:
		return irmCommand{"/packages/" + pkg + "/unloadings", `{"reason":"damaged"}`, pkg}
	case 3:
		return irmCommand{"/loads/load-1/closures", rapid.SampledFrom([]string{`{}`, `{"short_ships":[{"package_id":"pkg-2","reason":"DAMAGED"}]}`}).Draw(t, "closeBody"), "load-1"}
	case 4:
		return irmCommand{"/loads/load-1/reopenings", `{}`, "load-1"}
	default:
		return irmCommand{"/loads/load-1/cancellations", `{"reason":"x"}`, "load-1"}
	}
}

// irmState is the observable effect of the commands: aggregate versions and outbox length.
type irmState struct {
	load   int64
	pkgs   [2]int64
	outbox int
}

func (r *irmRig) state(t *rapid.T) irmState {
	ctx := context.Background()
	l, err := r.loads.Get(ctx, "load-1")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	s := irmState{load: l.Version(), outbox: len(r.rec.Messages())}
	for i, id := range []shared.PackageID{"pkg-1", "pkg-2"} {
		p, err := r.pkgs.Get(ctx, id)
		if err != nil {
			t.Fatalf("package %s: %v", id, err)
		}
		s.pkgs[i] = p.Version()
	}
	return s
}

type irmModel struct {
	r      *irmRig
	stored map[string]irmAnswer
	cov    map[string]int
}

func (m *irmModel) send(cmd irmCommand, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, cmd.path, strings.NewReader(cmd.body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set(inboundhttp.IdempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	m.r.router.ServeHTTP(rec, req)
	return rec
}

// step sends one command and checks it against the key table.
func (m *irmModel) step(t *rapid.T) {
	cmd := irmDrawCommand(t)
	key := rapid.SampledFrom([]string{"", "k1", "k2", "k3", "k4", "k5"}).Draw(t, "key")
	before := m.r.state(t)
	res := m.send(cmd, key)
	request := http.MethodPost + " " + cmd.path + " " + cmd.body
	prev, known := m.stored[key]
	switch {
	case key == "":
		m.unchanged(t, "no key", res, before, http.StatusBadRequest, "idempotency-key-required")
	case known && prev.request == request:
		m.checkReplay(t, res, prev, before)
	case known:
		m.unchanged(t, "reused key", res, before, http.StatusConflict, "idempotency-key-reused")
		m.cov["reused"]++
	default:
		m.fresh(t, cmd, key, request, res, before)
	}
}

func (m *irmModel) unchanged(t *rapid.T, name string, res *httptest.ResponseRecorder, before irmState, status int, code string) {
	t.Helper()
	if res.Code != status || !strings.Contains(res.Body.String(), `"code":"`+code+`"`) {
		t.Fatalf("%s: %d %s, want %d %s", name, res.Code, res.Body, status, code)
	}
	if after := m.r.state(t); after != before {
		t.Fatalf("%s changed state %+v -> %+v", name, before, after)
	}
}

func (m *irmModel) checkReplay(t *rapid.T, res *httptest.ResponseRecorder, prev irmAnswer, before irmState) {
	t.Helper()
	if res.Code != prev.status || res.Body.String() != prev.body || res.Header().Get(inboundhttp.IdempotencyReplayedHeader) != "true" {
		t.Fatalf("replay = %d %q (replayed %q), want %d %q", res.Code, res.Body, res.Header().Get(inboundhttp.IdempotencyReplayedHeader), prev.status, prev.body)
	}
	if after := m.r.state(t); after != before {
		t.Fatalf("a replay changed state %+v -> %+v (a second event or write)", before, after)
	}
	m.cov["replay"]++
	if prev.status < 300 {
		m.cov["replay2xx"]++
	}
}

// fresh: a new key runs the command. A 2xx is stored and its outbox rows (integration + analytics
// twin per event) are CloudEvents about the path's resource; a 4xx changes nothing and is stored
// exactly when its problem type is FINAL; no 5xx.
func (m *irmModel) fresh(t *rapid.T, cmd irmCommand, key, request string, res *httptest.ResponseRecorder, before irmState) {
	t.Helper()
	after := m.r.state(t)
	_, isStored, err := m.r.store.Lookup(context.Background(), key)
	if err != nil {
		t.Fatalf("lookup %s: %v", key, err)
	}
	switch {
	case res.Code >= 500:
		t.Fatalf("%s answered %d %s", request, res.Code, res.Body)
	case res.Code < 300:
		m.checkOutbox(t, cmd, before.outbox, after.outbox)
		if !isStored {
			t.Fatalf("a 2xx answer of %s was not stored under %s", request, key)
		}
		m.cov["fresh2xx"]++
	default:
		if after != before {
			t.Fatalf("a %d answer of %s changed state %+v -> %+v", res.Code, request, before, after)
		}
		if isStored != irmFinal(t, res) {
			t.Fatalf("%d answer %s stored=%v, want stored exactly for a FINAL problem", res.Code, res.Body, isStored)
		}
		m.cov["fresh4xx"]++
	}
	if isStored {
		m.stored[key] = irmAnswer{request: request, status: res.Code, body: res.Body.String()}
	}
}

func irmFinal(t *rapid.T, res *httptest.ResponseRecorder) bool {
	body := res.Body.String()
	i := strings.Index(body, `"code":"`)
	if i < 0 {
		t.Fatalf("4xx without a problem code: %s", body)
	}
	slug := body[i+8:]
	slug = slug[:strings.IndexByte(slug, '"')]
	classes := inboundhttp.ClassesOfSlug(slug)
	if len(classes) == 0 {
		t.Fatalf("problem %q is not in the catalogue", slug)
	}
	return slices.Contains(classes, "FINAL")
}

func (m *irmModel) checkOutbox(t *rapid.T, cmd irmCommand, from, to int) {
	t.Helper()
	rows := m.r.rec.Messages()[from:to]
	if len(rows)%2 != 0 {
		t.Fatalf("%s wrote %d outbox rows, want an analytics twin per event", cmd.path, len(rows))
	}
	for _, row := range rows {
		ce, err := cloudevents.Decode(row.Value)
		if err != nil || ce.ID() != row.EventID {
			t.Fatalf("%s wrote a row that is not a CloudEvent (%v): %+v", cmd.path, err, row)
		}
		if ce.Subject() != cmd.subject && !strings.HasPrefix(ce.Subject(), "BOL-") {
			t.Fatalf("%s published %s about %q, want %q", cmd.path, ce.Type(), ce.Subject(), cmd.subject)
		}
	}
}

func runIdempotencyRouterModel(tt *testing.T, cov map[string]int) {
	rapid.Check(tt, func(t *rapid.T) {
		m := &irmModel{r: newIrmRig(tt), stored: map[string]irmAnswer{}, cov: cov}
		for range rapid.IntRange(1, 40).Draw(t, "steps") {
			m.step(t)
		}
	})
}

// TestIdempotencyRouterModelProp: random POST sequences on the real router keep the
// Idempotency-Key contract (see the file comment): a replay returns the byte-identical answer
// with Idempotency-Replayed: true and produces no second event or write; a reused key with another
// request is 409; a request without a key is 400; a fresh key runs the command once.
func TestIdempotencyRouterModelProp(t *testing.T) {
	runIdempotencyRouterModel(t, map[string]int{})
}

// TestIdempotencyRouterModelPropCoverage: the generator produced replays of a 2xx and of a stored
// 4xx, reused keys, fresh 2xx and fresh 4xx answers.
func TestIdempotencyRouterModelPropCoverage(t *testing.T) {
	cov := map[string]int{}
	runIdempotencyRouterModel(t, cov)
	for _, k := range []string{"replay", "replay2xx", "reused", "fresh2xx", "fresh4xx"} {
		if cov[k] == 0 {
			t.Errorf("never generated %s (%v)", k, cov)
		}
	}
}
