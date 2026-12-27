package memory

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// OrderShipped implements ports.OrderShipments.
func (r *PackageRepo) OrderShipped(_ context.Context, sourceOrderID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.pkg.SourceOrderID() == sourceOrderID && row.pkg.State() == shippingpackage.StateShipped {
			return true, nil
		}
	}
	return false, nil
}

// Shipping is the in-memory double of the SSCC serials, receiver profiles,
// shipping instructions and despatch advices (ADR 0019).
type Shipping struct {
	mu           sync.Mutex
	serials      map[string]int64
	profiles     map[string]receiverprofile.Profile
	instructions map[string]receiverprofile.Instruction
	advices      map[adviceKey]despatchadvice.RehydrateParams
}

type adviceKey struct {
	load shared.LoadID
	gln  string
}

// NewShipping constructs an empty store.
func NewShipping() *Shipping {
	return &Shipping{
		serials: map[string]int64{}, profiles: map[string]receiverprofile.Profile{},
		instructions: map[string]receiverprofile.Instruction{}, advices: map[adviceKey]despatchadvice.RehydrateParams{},
	}
}

// Next implements ports.SSCCSerials (a serial is never rolled back).
func (s *Shipping) Next(_ context.Context, prefix string, max int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serials[prefix] >= max {
		return 0, repository.ErrSSCCSerialExhausted
	}
	s.serials[prefix]++
	return s.serials[prefix], nil
}

// Profiles is the ports.ReceiverProfiles view of the store.
func (s *Shipping) Profiles() Profiles { return Profiles{s} }

// Instructions is the ports.ShippingInstructions view of the store.
func (s *Shipping) Instructions() Instructions { return Instructions{s} }

// Advices is the ports.DespatchAdvices view of the store.
func (s *Shipping) Advices() Advices { return Advices{s} }

// Snapshot implements Snapshotter.
func (s *Shipping) Snapshot() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles, instructions, advices := maps.Clone(s.profiles), maps.Clone(s.instructions), maps.Clone(s.advices)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.profiles, s.instructions, s.advices = profiles, instructions, advices
	}
}

// Profiles implements ports.ReceiverProfiles.
type Profiles struct{ s *Shipping }

// Get implements ports.ReceiverProfiles.
func (p Profiles) Get(_ context.Context, gln string) (receiverprofile.Profile, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	v, ok := p.s.profiles[gln]
	if !ok {
		return v, repository.ErrReceiverProfileNotFound
	}
	return v, nil
}

// Save implements ports.ReceiverProfiles.
func (p Profiles) Save(_ context.Context, v receiverprofile.Profile) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.profiles[v.GLN] = v
	return nil
}

// Instructions implements ports.ShippingInstructions.
type Instructions struct{ s *Shipping }

// Get implements ports.ShippingInstructions.
func (i Instructions) Get(_ context.Context, order string) (receiverprofile.Instruction, bool, error) {
	i.s.mu.Lock()
	defer i.s.mu.Unlock()
	v, ok := i.s.instructions[order]
	return v, ok, nil
}

// Save implements ports.ShippingInstructions.
func (i Instructions) Save(_ context.Context, v receiverprofile.Instruction) error {
	i.s.mu.Lock()
	defer i.s.mu.Unlock()
	i.s.instructions[v.SourceOrderID] = v
	return nil
}

// Advices implements ports.DespatchAdvices.
type Advices struct{ s *Shipping }

// ListByLoad implements ports.DespatchAdvices.
func (a Advices) ListByLoad(_ context.Context, load shared.LoadID) ([]*despatchadvice.Advice, error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	var glns []string
	for k := range a.s.advices {
		if k.load == load {
			glns = append(glns, k.gln)
		}
	}
	slices.Sort(glns)
	out := make([]*despatchadvice.Advice, 0, len(glns))
	for _, gln := range glns {
		v, err := despatchadvice.Rehydrate(a.s.advices[adviceKey{load, gln}])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Save implements ports.DespatchAdvices.
func (a Advices) Save(_ context.Context, v *despatchadvice.Advice, loadedVersion int64) error {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	k := adviceKey{v.Header().LoadID, v.Header().ReceiverGLN}
	if a.s.advices[k].Version != loadedVersion {
		return repository.ErrConcurrentModification
	}
	a.s.advices[k] = despatchadvice.RehydrateParams{
		Header: v.Header(), Status: v.Status(), Units: v.Units(), Gaps: v.Gaps(), Version: v.Version(),
	}
	return nil
}
