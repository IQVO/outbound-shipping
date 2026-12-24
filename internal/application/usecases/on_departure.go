package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// OnDeparture applies TrailerDeparted (ADR 0002: ship-confirm follows the
// physical departure; ADR 0015: a departure is remembered, so the order of
// departure and close no longer matters). Every departure of a trailer this
// service attached to a load is first recorded in the departure copy, in the
// same unit of work as the inbox claim, then split on the load's state:
//
//   - CLOSED: ConfirmOnDeparture (ShipConfirmer) — ShipmentConfirmed with the
//     departure's seal and the distinct source orders of the shipped
//     packages, every LOADED package SHIPPED, the bill of lading issued, and
//     the remembered fact consumed.
//   - LOADING (or PLANNED with the trailer attached — a departure that
//     arrived BEFORE LoadClosed): FlagDepartureWithoutClose — the load is
//     NEVER confirmed by the departure itself; every package not loaded
//     raises PackageMissedLoad once and the load is left for a supervisor.
//     The remembered fact confirms it when CloseLoad later closes it. The load
//     row is held at its version, so a CloseLoad racing this transaction
//     either sees the fact or makes this one retry (ErrConcurrentModification)
//     and find the load CLOSED.
//   - SHIP_CONFIRMED / CANCELLED: nothing to do (not even recorded).
//
// Idempotency is four layers deep: the inbox claim (same CloudEvents id), the
// recorded fact (one row per site, trailer and departure time), the
// SHIP_CONFIRMED refusal (any later departure), and the BOL's
// exactly-once-per-load invariant.
type OnDeparture struct {
	Intake
	Loads      ports.LoadRepo
	Packages   ports.PackageRepo
	Departures ports.DepartureCopy
	Confirmer  *ShipConfirmer
	Sink       ports.EventSink
	Clock      ports.Clock
}

// Departure is one TrailerDeparted (yard fixture contract), decoded from the
// producer's payload. SealNumber empty means the yard recorded none.
type Departure struct {
	TrailerID  shared.TrailerID
	Site       shared.SiteID
	SealNumber string
	DepartedAt time.Time
}

// Handle applies one departure.
func (uc *OnDeparture) Handle(ctx context.Context, eventID string, d Departure) (Outcome, error) {
	return uc.apply(ctx, YardConsumer, eventID, func(ctx context.Context) (Outcome, error) {
		if d.TrailerID == "" || d.Site == "" {
			return "", invalidf("departure needs trailer id and site")
		}
		at := atOr(d.DepartedAt, uc.Clock.Now())
		load, err := uc.Loads.FindLatestByTrailer(ctx, d.Site, d.TrailerID)
		if err != nil {
			if errors.Is(err, repository.ErrLoadNotFound) {
				// A trailer this service never attached: not ours to confirm.
				return OutcomeIgnored, nil
			}
			return "", err
		}
		switch load.State() {
		case outboundload.StateClosed:
			fact := uc.fact(eventID, d, at)
			if err := uc.Departures.Record(ctx, fact); err != nil {
				return "", err
			}
			return uc.confirmClosed(ctx, load, d, at, fact)
		case outboundload.StateLoading, outboundload.StatePlanned:
			// Hold the load row at the version we read: a CloseLoad that
			// commits in between fails this write (retried by redelivery and
			// finding the load CLOSED); one that has not yet written waits for
			// this transaction and then finds the fact.
			if err := uc.Loads.Save(ctx, load, load.Version()); err != nil {
				return "", err
			}
			if err := uc.Departures.Record(ctx, uc.fact(eventID, d, at)); err != nil {
				return "", err
			}
			return uc.flagWithoutClose(ctx, load, at)
		default: // SHIP_CONFIRMED, CANCELLED
			return OutcomeIgnored, nil
		}
	})
}

func (uc *OnDeparture) fact(eventID string, d Departure, at time.Time) repository.DepartureFact {
	return repository.DepartureFact{
		Site: d.Site, TrailerID: d.TrailerID, SealNumber: d.SealNumber,
		DepartedAt: at, EventID: eventID,
	}
}

// confirmClosed confirms a CLOSED load with the departure's own seal and time
// and consumes the recorded fact. A departure without a seal confirms
// nothing (the load waits for a sealed departure).
func (uc *OnDeparture) confirmClosed(ctx context.Context, load *outboundload.OutboundLoad, d Departure, at time.Time, fact repository.DepartureFact) (Outcome, error) {
	d.DepartedAt = at
	confirmed, err := uc.Confirmer.Confirm(ctx, load, d, at)
	if err != nil {
		return "", err
	}
	if !confirmed {
		return OutcomeIgnored, nil
	}
	if err := uc.Departures.MarkConsumed(ctx, fact, at); err != nil {
		return "", err
	}
	return OutcomeApplied, nil
}

// flagWithoutClose runs FlagDepartureWithoutClose (the out-of-order case
// included): no confirmation, no BOL; every package not loaded raises
// PackageMissedLoad once and the load stays for a supervisor (ADR 0002's
// note records the ordering).
func (uc *OnDeparture) flagWithoutClose(ctx context.Context, load *outboundload.OutboundLoad, at time.Time) (Outcome, error) {
	if load.Trailer() == "" {
		// The trailer was never attached to this load: the departure is
		// about another door's work.
		return OutcomeIgnored, nil
	}
	pkgs, err := listLoadPackages(ctx, uc.Packages, load.ID())
	if err != nil {
		return "", err
	}
	flagged := 0
	for _, p := range pkgs {
		before := p.MissedFlagged()
		loaded := p.Version() // a re-flag bumps nothing (the once-guard)
		if err := p.FlagMissedLoad(load.Cutoff(), at); err != nil {
			// LOADED or SHIPPED packages are exactly what did make it.
			continue
		}
		if err := uc.Packages.Save(ctx, p, loaded); err != nil {
			return "", err
		}
		if !before {
			flagged++
		}
		if err := uc.Sink.PublishPackageEvents(ctx, p.PullEvents()...); err != nil {
			return "", err
		}
	}
	return OutcomeApplied, nil
}
