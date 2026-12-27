package usecases

import (
	"context"
	"time"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// ShipConfirmer is ConfirmOnDeparture, shared by its two triggers (ADR 0015):
// OnDeparture (a TrailerDeparted that finds the load CLOSED) and CloseLoad (a
// close that finds a departure of the load's trailer already remembered).
// It never opens a unit of work: both callers run it inside theirs, so the
// confirmation commits or rolls back with whatever triggered it.
type ShipConfirmer struct {
	Loads    ports.LoadRepo
	Packages ports.PackageRepo
	Bols     ports.BolRepo
	Copies   ports.AppointmentCopy
	Sink     ports.EventSink
	IDs      ports.LoadIDs
	// Despatch snapshots the despatch advices in the same unit of work
	// (ADR 0019); nil issues none.
	Despatch *DespatchIssuer
}

// Confirm ships a CLOSED load: ShipmentConfirmed with the departure's seal and
// time and the distinct source orders of the shipped packages, every LOADED
// package marked SHIPPED, and the bill of lading issued. `at` stamps the load
// transition, the packages and the document (the departure's time for a
// departure that finds the load closed, the close's time for a remembered one:
// events never run backwards). A departure without a seal confirms NOTHING
// (false, nil): the load stays CLOSED until a departure carrying a seal
// arrives, because the document must certify the seal the yard recorded.
func (c *ShipConfirmer) Confirm(ctx context.Context, load *outboundload.OutboundLoad, d Departure, at time.Time) (bool, error) {
	if d.SealNumber == "" {
		return false, nil
	}
	pkgs, err := listLoadPackages(ctx, c.Packages, load.ID())
	if err != nil {
		return false, err
	}
	shipped, weight, orders, err := c.markShipped(ctx, pkgs, at)
	if err != nil {
		return false, err
	}
	carrier, scac := c.carrierOf(ctx, load)
	if err := load.ConfirmShipment(outboundload.ConfirmInput{
		Departure: outboundload.Departure{
			TrailerID: d.TrailerID, SealNumber: d.SealNumber, DepartedAt: d.DepartedAt,
		},
		Carrier: carrier, Orders: orders, At: at,
	}); err != nil {
		return false, err
	}
	if err := c.Loads.Save(ctx, load, load.Version()-1); err != nil {
		return false, err
	}
	if err := c.Sink.PublishLoadEvents(ctx, load.PullEvents()...); err != nil {
		return false, err
	}
	bol, events, err := billoflading.Issue(billoflading.IssueInput{
		BolNumber: c.IDs.NewBolNumber(load.OperatingDate()), LoadID: load.ID(),
		Site: load.SiteID(), LoadConfirmed: true, Carrier: carrier,
		CarrierScac: scac, TrailerID: d.TrailerID, SealNumber: d.SealNumber,
		PackageCount: shipped, TotalWeightG: weight, At: at,
	})
	if err != nil {
		return false, err
	}
	if err := c.Bols.Save(ctx, bol, 0); err != nil {
		return false, err
	}
	if err := c.Sink.PublishBolEvents(ctx, events...); err != nil {
		return false, err
	}
	if err := c.Despatch.issue(ctx, load, d, pkgs, at); err != nil {
		return false, err
	}
	return true, nil
}

// markShipped moves every LOADED package to SHIPPED (a SHIPPED one is a
// partial crash between the package saves: it is only counted) and reports
// the confirm's inputs: the shipped count, the total weight and the distinct
// source orders of the shipped packages.
func (c *ShipConfirmer) markShipped(ctx context.Context, pkgs []*shippingpackage.ShippingPackage, at time.Time) (shipped int, weight float64, orders []string, err error) {
	orders = make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		switch p.State() {
		case shippingpackage.StateLoaded:
			loaded := p.Version() // MarkShipped raises no event, bumps nothing
			if err := p.MarkShipped(at); err != nil {
				return 0, 0, nil, err
			}
			if err := c.Packages.Save(ctx, p, loaded); err != nil {
				return 0, 0, nil, err
			}
		case shippingpackage.StateShipped:
			// Counted below with the already-shipped weight and order.
		default:
			continue
		}
		shipped++
		weight += p.WeightG()
		if p.SourceOrderID() != "" {
			orders = append(orders, p.SourceOrderID())
		}
	}
	return shipped, weight, orders, nil
}

// carrierOf reads the carrier the load's appointment named from the local
// copy ("" when the appointment is unknown: the BOL then carries an empty
// carrier, which the domain refuses — the confirm surfaces that refusal).
func (c *ShipConfirmer) carrierOf(ctx context.Context, load *outboundload.OutboundLoad) (carrier, scac string) {
	if load.Appointment() == "" {
		return "", ""
	}
	a, ok, err := c.Copies.Get(ctx, load.Appointment())
	if err != nil || !ok {
		return "", ""
	}
	return a.Carrier, a.CarrierScac
}

// listLoadPackages pages through every package of the load.
func listLoadPackages(ctx context.Context, pkgs ports.PackageRepo, load shared.LoadID) ([]*shippingpackage.ShippingPackage, error) {
	var out []*shippingpackage.ShippingPackage
	after := shared.PackageID("")
	for {
		page, err := pkgs.ListByLoad(ctx, load, repository.PackageFilter{}, after, 200)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return out, nil
		}
		out = append(out, page...)
		after = page[len(page)-1].ID()
		if len(page) < 200 {
			return out, nil
		}
	}
}
