package usecases

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Wire and repository side of the service model (service_model_prop_test.go): the CloudEvents
// the outbox recorded, the repository state, and the generator coverage counters.

// svcEvent is one published CloudEvent as the model sees it: its type and subject.
type svcEvent struct{ typ, subject string }

// The CloudEvents types, written out as the contract names them (asyncapi), not built with the
// encoder's helper.
const (
	svcTypeLoad = "com.warehouse.wms.outbound-shipping.outboundload."
	svcTypePkg  = "com.warehouse.wms.outbound-shipping.shippingpackage."
	svcTypeBol  = "com.warehouse.wms.outbound-shipping.billoflading."
)

// Subject placeholders: the event names an id the service mints (a new load, a new bill of
// lading); expectPublished captures it and checks it is fresh.
const (
	svcNewLoad = "<new load>"
	svcNewBol  = "<new bol>"
)

func loadEv(name string, id shared.LoadID) svcEvent { return svcEvent{svcTypeLoad + name, string(id)} }

func pkgEv(name string, id shared.PackageID) svcEvent { return svcEvent{svcTypePkg + name, string(id)} }

// published decodes the integration-topic messages recorded since the last call: every one is a
// valid CloudEvents 1.0 envelope whose id is the outbox row's, and every one has exactly one
// analytics twin with the same id.
func (m *svcModel) published(t *rapid.T) []svcEvent {
	t.Helper()
	all := m.r.rec.Messages()
	fresh := all[m.seen:]
	m.seen = len(all)
	var out []svcEvent
	twins := map[string]int{}
	for _, msg := range fresh {
		if msg.Topic == events.TopicAnalytics {
			twins[msg.EventID]++
			continue
		}
		if msg.Topic != events.TopicEvents {
			t.Fatalf("message on unexpected topic %q", msg.Topic)
		}
		ce, err := cloudevents.Decode(msg.Value)
		if err != nil || ce.ID() != msg.EventID || ce.Type() != msg.EventType || ce.Subject() != msg.Subject {
			t.Fatalf("outbox row is not the CloudEvent it claims (%v): %+v", err, msg)
		}
		if m.eventIDs[ce.ID()] {
			t.Fatalf("CloudEvents id %s published twice", ce.ID())
		}
		m.eventIDs[ce.ID()] = true
		twins[ce.ID()]--
		out = append(out, svcEvent{ce.Type(), ce.Subject()})
	}
	for id, n := range twins {
		if n != 0 {
			t.Fatalf("event %s: integration and analytics copies differ by %d", id, n)
		}
	}
	return out
}

// expectPublished compares the events a command published with want (in order). A placeholder
// subject captures the id the service minted, which must be new; the captured ids are returned.
func (m *svcModel) expectPublished(t *rapid.T, name string, want ...svcEvent) map[string]string {
	t.Helper()
	got := m.published(t)
	captured := map[string]string{}
	if len(got) == len(want) {
		for i, w := range want {
			if w.subject != svcNewLoad && w.subject != svcNewBol {
				continue
			}
			if prev, ok := captured[w.subject]; ok {
				want[i].subject = prev
				continue
			}
			captured[w.subject] = got[i].subject
			want[i].subject = got[i].subject
		}
	}
	if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
		t.Fatalf("%s published %v, want %v", name, got, want)
	}
	if id, ok := captured[svcNewLoad]; ok && (id == "" || m.loadByID(shared.LoadID(id)) != nil) {
		t.Fatalf("%s planned load %q, which is not a fresh id", name, id)
	}
	if id, ok := captured[svcNewBol]; ok && (id == "" || m.bols[shared.BolNumber(id)] != nil) {
		t.Fatalf("%s issued bill of lading %q, which is not a fresh number", name, id)
	}
	return captured
}

// svcLoadView / svcPkgView are what the repositories hold, compared with the model.
type svcLoadView struct {
	State   outboundload.State
	Door    shared.DoorCode
	Trailer shared.TrailerID
	Count   int
	Shorts  int
}

type svcPkgView struct {
	Load   shared.LoadID
	State  shippingpackage.State
	Missed bool
}

// check holds after every step: every load, package and bill of lading in the repositories equals
// the model, there are no others, at most one load is open (one cutoff key), and nothing was
// published outside a command.
func (m *svcModel) check(t *rapid.T) {
	ctx := context.Background()
	if evs := m.published(t); len(evs) != 0 {
		t.Fatalf("events published between commands: %v", evs)
	}
	open := 0
	for _, l := range m.loads {
		got, err := m.r.loads.Get(ctx, l.id)
		if err != nil {
			t.Fatalf("load %s: %v", l.id, err)
		}
		view := svcLoadView{got.State(), got.Door(), got.Trailer(), got.PackageCount(), len(got.ShortShips())}
		if want := (svcLoadView{l.state, l.door, l.trailer, l.count, l.shorts}); view != want {
			t.Fatalf("load %s = %+v, model %+v", l.id, view, want)
		}
		if l.isOpen() {
			open++
		}
		m.cov.reached("load:" + string(l.state))
	}
	all, _, err := m.r.queries.ListLoads(ctx, svcAllLoads, "", 200)
	if err != nil || len(all) != len(m.loads) || open > 1 {
		t.Fatalf("%d loads stored (%v), model has %d; %d open", len(all), err, len(m.loads), open)
	}
	m.checkPackages(t)
	m.checkBols(t)
}

func (m *svcModel) checkPackages(t *rapid.T) {
	ctx := context.Background()
	for _, id := range svcPkgPool {
		got, err := m.r.pkgs.Get(ctx, id)
		p := m.pkgs[id]
		if p == nil {
			if err == nil {
				t.Fatalf("package %s exists, the model has none", id)
			}
			continue
		}
		if err != nil {
			t.Fatalf("package %s: %v", id, err)
		}
		view := svcPkgView{got.LoadID(), got.State(), got.MissedFlagged()}
		if want := (svcPkgView{p.load, p.state, p.missed}); view != want {
			t.Fatalf("package %s = %+v, model %+v", id, view, want)
		}
		m.cov.reached("pkg:" + string(p.state))
	}
}

func (m *svcModel) checkBols(t *rapid.T) {
	ctx := context.Background()
	for n, b := range m.bols {
		got, err := m.r.bols.Get(ctx, n)
		if err != nil || got.LoadID() != b.load || got.PackageCount() != b.packages || (got.State() == billoflading.StateVoided) != b.voided {
			t.Fatalf("bill of lading %s = %+v (%v), model %+v", n, got, err, *b)
		}
		if b.voided {
			m.cov.reached("bol:VOIDED")
		}
	}
}

// svcCoverage counts actions, accepted outcomes and states across rapid runs; nil counts nothing.
type svcCoverage struct {
	counts map[string]int
}

func (c *svcCoverage) ran(name string) {
	if c != nil {
		c.counts[name]++
	}
}

func (c *svcCoverage) reached(s string) { c.ran("state " + s) }

func (c *svcCoverage) require(t *testing.T, labels ...string) {
	t.Helper()
	var missing []string
	for _, l := range labels {
		if c.counts[l] == 0 {
			missing = append(missing, l)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("the generator never reached %v\n(counts %v)", missing, c.counts)
	}
}

// svcErr checks a command's error against the model: errors.Is(err, want) for a predicted refusal
// (errSvcAny: any error that is not a dead-letter ErrInvalidEvent), nil when accepted.
func svcErr(t *rapid.T, name string, err, want error) bool {
	t.Helper()
	switch {
	case errors.Is(want, errSvcAny) && (err == nil || errors.Is(err, ErrInvalidEvent)):
		t.Fatalf("%s: err = %v, want a retryable error", name, err)
	case want != nil && !errors.Is(want, errSvcAny) && !errors.Is(err, want):
		t.Fatalf("%s: err = %v, want %v", name, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s refused: %v", name, err)
	}
	return want == nil
}

var errSvcAny = errors.New("any retryable error")

func svcSorted(ids []shared.PackageID) []shared.PackageID {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

func svcName(prefix string, n int) string { return fmt.Sprintf("%s-%d", prefix, n) }
