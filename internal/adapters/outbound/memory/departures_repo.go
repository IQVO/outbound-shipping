package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// Departures is the in-memory ports.DepartureCopy, mirroring the Postgres
// adapter (idempotent per (site, trailer, departed_at); the latest by
// departed_at wins; rolls back with the unit of work).
type Departures struct {
	mu    sync.Mutex
	facts []repository.DepartureFact
}

// NewDepartures constructs an empty Departures copy.
func NewDepartures() *Departures { return &Departures{} }

func sameDeparture(a, b repository.DepartureFact) bool {
	return a.Site == b.Site && a.TrailerID == b.TrailerID && a.DepartedAt.Equal(b.DepartedAt)
}

// Record implements ports.DepartureCopy.
func (d *Departures) Record(_ context.Context, f repository.DepartureFact) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, existing := range d.facts {
		if sameDeparture(existing, f) {
			return nil
		}
	}
	f.DepartedAt = f.DepartedAt.UTC()
	f.ConsumedAt = time.Time{}
	d.facts = append(d.facts, f)
	return nil
}

// Latest implements ports.DepartureCopy.
func (d *Departures) Latest(_ context.Context, site shared.SiteID, trailer shared.TrailerID) (repository.DepartureFact, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var best repository.DepartureFact
	found := false
	for _, f := range d.facts {
		if f.Site != site || f.TrailerID != trailer {
			continue
		}
		if !found || f.DepartedAt.After(best.DepartedAt) {
			best, found = f, true
		}
	}
	return best, found, nil
}

// MarkConsumed implements ports.DepartureCopy.
func (d *Departures) MarkConsumed(_ context.Context, f repository.DepartureFact, at time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.facts {
		if sameDeparture(d.facts[i], f) && !d.facts[i].Consumed() {
			d.facts[i].ConsumedAt = at.UTC()
		}
	}
	return nil
}

// All returns every remembered departure (a test helper).
func (d *Departures) All() []repository.DepartureFact {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.facts)
}

// Snapshot implements Snapshotter (the copy rolls back with the unit of
// work).
func (d *Departures) Snapshot() func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	saved := slices.Clone(d.facts)
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.facts = saved
	}
}
