package memory

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

type packKey struct{ sku, level, gtin string }

type levelKey struct{ sku, level string }

// Pallets is the in-memory double of the pallet policies, plans and the
// product copy (ADR 0020).
type Pallets struct {
	mu       sync.Mutex
	policies map[shared.SiteID]palletpolicy.Policy
	plans    map[shared.LoadID]palletplan.Plan
	packs    map[packKey]repository.PackRef
	stacking map[levelKey]repository.Stacking
	classes  map[string]repository.Classification
}

// NewPallets returns an empty store.
func NewPallets() *Pallets {
	return &Pallets{
		policies: map[shared.SiteID]palletpolicy.Policy{}, plans: map[shared.LoadID]palletplan.Plan{},
		packs: map[packKey]repository.PackRef{}, stacking: map[levelKey]repository.Stacking{},
		classes: map[string]repository.Classification{},
	}
}

// Snapshot implements Snapshotter.
func (s *Pallets) Snapshot() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	policies, plans := maps.Clone(s.policies), maps.Clone(s.plans)
	packs, stacking, classes := maps.Clone(s.packs), maps.Clone(s.stacking), maps.Clone(s.classes)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.policies, s.plans, s.packs, s.stacking, s.classes = policies, plans, packs, stacking, classes
	}
}

// Policies is the ports.PalletPolicies view.
func (s *Pallets) Policies() PalletPolicies { return PalletPolicies{s} }

// Plans is the ports.PalletPlans view.
func (s *Pallets) Plans() PalletPlans { return PalletPlans{s} }

// PalletPolicies implements ports.PalletPolicies.
type PalletPolicies struct{ s *Pallets }

// Get implements ports.PalletPolicies.
func (p PalletPolicies) Get(_ context.Context, site shared.SiteID) (palletpolicy.Policy, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	v, ok := p.s.policies[site]
	if !ok {
		return v, repository.ErrPalletPolicyNotFound
	}
	return v, nil
}

// Save implements ports.PalletPolicies.
func (p PalletPolicies) Save(_ context.Context, v palletpolicy.Policy) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.policies[v.Site] = v
	return nil
}

// PalletPlans implements ports.PalletPlans.
type PalletPlans struct{ s *Pallets }

// Latest implements ports.PalletPlans.
func (p PalletPlans) Latest(_ context.Context, load shared.LoadID) (palletplan.Plan, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	v, ok := p.s.plans[load]
	if !ok {
		return v, repository.ErrPalletPlanNotFound
	}
	return v, nil
}

// Save implements ports.PalletPlans.
func (p PalletPlans) Save(_ context.Context, v palletplan.Plan, loadedVersion int64) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.s.plans[v.LoadID].Version != loadedVersion {
		return repository.ErrConcurrentModification
	}
	p.s.plans[v.LoadID] = v
	return nil
}

// PackByGTIN implements ports.ProductFactReader.
func (s *Pallets) PackByGTIN(_ context.Context, gtin string) (repository.PackRef, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []repository.PackRef
	for k, v := range s.packs {
		if k.gtin == gtin {
			found = append(found, v)
		}
	}
	if len(found) == 0 {
		return repository.PackRef{}, false, nil
	}
	return slices.MinFunc(found, comparePacks), true, nil
}

// comparePacks prefers an active level, then the newest, like the SQL order.
func comparePacks(a, b repository.PackRef) int {
	retired := func(p repository.PackRef) int {
		if p.Retired {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(retired(a), retired(b)), cmp.Compare(b.Version, a.Version),
		cmp.Compare(a.SKU, b.SKU), cmp.Compare(a.Level, b.Level))
}

// Stacking implements ports.ProductFactReader.
func (s *Pallets) Stacking(_ context.Context, sku, level string) (repository.Stacking, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.stacking[levelKey{sku, level}]
	return v, ok, nil
}

// Classification implements ports.ProductFactReader.
func (s *Pallets) Classification(_ context.Context, sku string) (repository.Classification, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.classes[sku]
	return v, ok, nil
}

// SavePack implements ports.ProductFacts.
func (s *Pallets) SavePack(_ context.Context, p repository.PackRef) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := packKey{p.SKU, p.Level, p.GTIN}
	if s.packs[k].Version >= p.Version {
		return false, nil
	}
	s.packs[k] = p
	return true, nil
}

// SaveStacking implements ports.ProductFacts.
func (s *Pallets) SaveStacking(_ context.Context, v repository.Stacking) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := levelKey{v.SKU, v.Level}
	if s.stacking[k].Version >= v.Version {
		return false, nil
	}
	s.stacking[k] = v
	return true, nil
}

// SaveClassification implements ports.ProductFacts.
func (s *Pallets) SaveClassification(_ context.Context, c repository.Classification) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.classes[c.SKU].Version >= c.Version {
		return false, nil
	}
	s.classes[c.SKU] = c
	return true, nil
}
