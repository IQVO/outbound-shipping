package main

import (
	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/outbound-shipping/internal/adapters/inbound/http"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/system"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

type palletDeps struct {
	pool         *pgxpool.Pool
	intake       usecases.Intake
	uow          *postgres.UnitOfWork
	loads        *postgres.LoadRepo
	pkgs         *postgres.PackageRepo
	instructions *postgres.ShippingInstructions
	sink         *events.Sink
	clock        system.Clock
}

// wirePallets adds the ADR 0020 use cases to the REST server and the product
// consumer's policy.
func wirePallets(srv *inboundhttp.Server, consumers *wiredPolicies, d palletDeps) {
	products := postgres.NewProductCopy(d.pool)
	consumers.applyProduct = &usecases.ApplyProductFacts{Intake: d.intake, Products: products}
	policies, plans := postgres.NewPalletPolicies(d.pool), postgres.NewPalletPlans(d.pool)
	inputs := usecases.PalletInputs{Pkgs: d.pkgs, Instructions: d.instructions, Products: products}
	srv.PalletPolicy = &usecases.PutPalletPolicy{Policies: policies}
	srv.BuildPallets = &usecases.BuildPalletPlan{
		PalletInputs: inputs, UoW: d.uow, Loads: d.loads, Policies: policies, Plans: plans,
		Sink: d.sink, Clock: d.clock,
	}
	srv.PalletPlans = &usecases.PalletPlanQuery{PalletInputs: inputs, Loads: d.loads, Policies: policies, Plans: plans}
}
