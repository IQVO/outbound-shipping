package usecases

import (
	"context"
	"slices"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// DespatchIssuer snapshots the despatch advices of a ship-confirmed load. It
// never opens a unit of work: its callers run it inside theirs.
type DespatchIssuer struct {
	ReceiverLookup
	Advices ports.DespatchAdvices
	Sink    ports.EventSink
}

// issue creates one advice per receiver of the load's SHIPPED packages whose
// profile requires it; a receiver that already has one is left alone. Missing
// data makes the advice INCOMPLETE and never fails the ship-confirm. A nil
// issuer does nothing.
func (s *DespatchIssuer) issue(ctx context.Context, load *outboundload.OutboundLoad, d Departure,
	pkgs []*shippingpackage.ShippingPackage, at time.Time,
) error {
	if s == nil {
		return nil
	}
	byReceiver, err := s.candidates(ctx, pkgs)
	if err != nil || len(byReceiver) == 0 {
		return err
	}
	existing, err := s.Advices.ListByLoad(ctx, load.ID())
	if err != nil {
		return err
	}
	for _, a := range existing {
		delete(byReceiver, a.Header().ReceiverGLN)
	}
	receivers := make([]string, 0, len(byReceiver))
	for gln := range byReceiver {
		receivers = append(receivers, gln)
	}
	slices.Sort(receivers)
	for _, gln := range receivers {
		a, err := despatchadvice.Assemble(despatchadvice.Header{
			LoadID: load.ID(), Site: load.SiteID(), ReceiverGLN: gln,
			TrailerID: d.TrailerID, DepartedAt: d.DepartedAt.UTC(),
		}, byReceiver[gln], at)
		if err != nil {
			return err
		}
		if err := s.save(ctx, a, 0); err != nil {
			return err
		}
	}
	return nil
}

func (s *DespatchIssuer) save(ctx context.Context, a *despatchadvice.Advice, loadedVersion int64) error {
	if err := s.Advices.Save(ctx, a, loadedVersion); err != nil {
		return err
	}
	return s.Sink.PublishDespatchEvents(ctx, a.PullEvents()...)
}

// candidates groups the SHIPPED packages by advice-requiring receiver:
// short-shipped and unloaded packages are not part of any advice.
func (s *DespatchIssuer) candidates(ctx context.Context, pkgs []*shippingpackage.ShippingPackage) (map[string][]despatchadvice.Candidate, error) {
	out := map[string][]despatchadvice.Candidate{}
	for _, p := range pkgs {
		if p.State() != shippingpackage.StateShipped {
			continue
		}
		gln, err := s.adviceReceiver(ctx, p)
		if err != nil {
			return nil, err
		}
		if gln == "" {
			continue
		}
		out[gln] = append(out[gln], despatchadvice.Candidate{
			PackageID: p.ID(), SourceOrderID: p.SourceOrderID(), SSCC: p.SSCC(), Lines: p.Lines(),
		})
	}
	return out, nil
}

// CompleteDespatchAdvices is POST /loads/{loadId}/despatch-advices: it
// re-evaluates the load's INCOMPLETE advices (after SSCCs were assigned).
type CompleteDespatchAdvices struct {
	UoW    ports.UnitOfWork
	Loads  ports.LoadRepo
	Pkgs   ports.PackageRepo
	Issuer *DespatchIssuer
	Clock  ports.Clock
}

// Handle returns every advice of the load afterwards. A load that is not
// ship-confirmed refuses with outboundload.ErrInvalidTransition.
func (uc *CompleteDespatchAdvices) Handle(ctx context.Context, loadID shared.LoadID) ([]*despatchadvice.Advice, error) {
	var out []*despatchadvice.Advice
	err := uc.UoW.Do(ctx, func(ctx context.Context) error {
		load, err := uc.Loads.Get(ctx, loadID)
		if err != nil {
			return err
		}
		if load.State() != outboundload.StateShipConfirmed {
			return outboundload.ErrInvalidTransition
		}
		out, err = uc.complete(ctx, loadID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (uc *CompleteDespatchAdvices) complete(ctx context.Context, loadID shared.LoadID) ([]*despatchadvice.Advice, error) {
	advices, err := uc.Issuer.Advices.ListByLoad(ctx, loadID)
	if err != nil {
		return nil, err
	}
	pkgs, err := listLoadPackages(ctx, uc.Pkgs, loadID)
	if err != nil {
		return nil, err
	}
	byReceiver, err := uc.Issuer.candidates(ctx, pkgs)
	if err != nil {
		return nil, err
	}
	for _, a := range advices {
		candidates := byReceiver[a.Header().ReceiverGLN]
		// A receiver whose profile no longer requires an advice keeps its
		// incomplete one as it is.
		if a.Status() == despatchadvice.StatusIssued || len(candidates) == 0 {
			continue
		}
		loaded := a.Version()
		changed, err := a.Complete(candidates, uc.Clock.Now())
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		if err := uc.Issuer.save(ctx, a, loaded); err != nil {
			return nil, err
		}
	}
	return advices, nil
}
