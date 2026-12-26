package main

import (
	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/outbound-shipping/internal/adapters/inbound/http"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/system"
	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// shippingAdapters are the ADR 0019 repositories.
type shippingAdapters struct {
	serials      *postgres.SSCCSerials
	profiles     *postgres.ReceiverProfiles
	instructions *postgres.ShippingInstructions
	advices      *postgres.DespatchAdvices
}

// newShippingAdapters builds the repositories and hands the ship-confirmer its
// despatch issuer.
func newShippingAdapters(pool *pgxpool.Pool, sink ports.EventSink, confirmer *usecases.ShipConfirmer) shippingAdapters {
	a := shippingAdapters{
		serials: postgres.NewSSCCSerials(pool), profiles: postgres.NewReceiverProfiles(pool),
		instructions: postgres.NewShippingInstructions(pool), advices: postgres.NewDespatchAdvices(pool),
	}
	confirmer.Despatch = &usecases.DespatchIssuer{ReceiverLookup: a.lookup(), Advices: a.advices, Sink: sink}
	return a
}

func (a shippingAdapters) lookup() usecases.ReceiverLookup {
	return usecases.ReceiverLookup{Instructions: a.instructions, Profiles: a.profiles}
}

type shippingDeps struct {
	adapters  shippingAdapters
	cfg       shipperConfig
	uow       *postgres.UnitOfWork
	loads     *postgres.LoadRepo
	pkgs      *postgres.PackageRepo
	confirmer *usecases.ShipConfirmer
	clock     system.Clock
}

// wireShipping adds the ADR 0019 use cases to the REST server, and the close
// gate when SSCC_CLOSE_GATE=on.
func wireShipping(srv *inboundhttp.Server, d shippingDeps) {
	srv.AssignSSCC = &usecases.AssignSSCC{
		UoW: d.uow, Pkgs: d.pkgs, Serials: d.adapters.serials,
		Prefix: d.cfg.GS1CompanyPrefix, Extension: d.cfg.SSCCExtensionDigit,
	}
	srv.Profiles = &usecases.ReceiverProfiles{Profiles: d.adapters.profiles}
	srv.Instructions = &usecases.PutShippingInstructions{UoW: d.uow, Instructions: d.adapters.instructions, Shipments: d.pkgs}
	srv.Despatch = &usecases.CompleteDespatchAdvices{UoW: d.uow, Loads: d.loads, Pkgs: d.pkgs, Issuer: d.confirmer.Despatch, Clock: d.clock}
	if d.cfg.SSCCCloseGate {
		srv.Close.Gate = &usecases.LabelGate{ReceiverLookup: d.adapters.lookup()}
	}
}
