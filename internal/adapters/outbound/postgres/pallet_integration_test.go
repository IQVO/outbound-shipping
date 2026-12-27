//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

func TestMigration0005DownRestoresTheSchemaOf0004(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m, err := postgres.Migrator(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(4); err != nil {
		t.Fatalf("migrate to 4: %v", err)
	}
	v4 := pgtest.Schema(t, url)
	if err := m.Migrate(5); err != nil {
		t.Fatalf("migrate to 5: %v", err)
	}
	if pgtest.Schema(t, url) == v4 {
		t.Fatal("0005 changed nothing")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0005: %v", err)
	}
	if got := pgtest.Schema(t, url); got != v4 {
		t.Fatalf("down 0005 did not restore the 0004 schema:\n--- want\n%s\n--- got\n%s", v4, got)
	}
}

func TestPalletPolicyPlanAndStopRoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)

	policies := postgres.NewPalletPolicies(pool)
	if _, err := policies.Get(ctx, "SITE-1"); !errors.Is(err, repository.ErrPalletPolicyNotFound) {
		t.Fatalf("err = %v", err)
	}
	policy := palletpolicy.Policy{Site: "SITE-1", BaseLengthMM: 1, BaseWidthMM: 2, MaxHeightMM: 3, MaxGrossWeightG: 5, PalletTareG: 4, DefaultMaxLoadOnTopG: 6}
	for range 2 {
		if err := policies.Save(ctx, policy); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := policies.Get(ctx, "SITE-1"); err != nil || got != policy {
		t.Fatalf("policy = %+v %v", got, err)
	}

	plans := postgres.NewPalletPlans(pool)
	if _, err := plans.Latest(ctx, "load-1"); !errors.Is(err, repository.ErrPalletPlanNotFound) {
		t.Fatalf("err = %v", err)
	}
	plan := palletplan.Plan{
		LoadID: "load-1", Site: "SITE-1", Version: 1, InputRevision: "r1", PlannedAt: time.Date(2026, 11, 6, 13, 0, 0, 0, time.UTC),
		Pallets:  []palletplan.Pallet{{Sequence: 1, StopSequence: 1, HeightMM: 3, WeightG: 5, PackageIDs: []shared.PackageID{"a"}, Unclassified: []shared.PackageID{"a"}}},
		Unplaced: []palletplan.Unplaced{{PackageID: "b", Reason: palletplan.ReasonTooLarge}},
	}
	if err := plans.Save(ctx, plan, 0); err != nil {
		t.Fatal(err)
	}
	if err := plans.Save(ctx, plan, 0); !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("second insert: %v", err)
	}
	plan.Version = 2
	if err := plans.Save(ctx, plan, 1); err != nil {
		t.Fatal(err)
	}
	if err := plans.Save(ctx, plan, 1); !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("stale update: %v", err)
	}
	if got, err := plans.Latest(ctx, "load-1"); err != nil || !reflect.DeepEqual(got, plan) {
		t.Fatalf("plan = %+v %v", got, err)
	}

	instructions := postgres.NewShippingInstructions(pool)
	in := receiverprofile.Instruction{SourceOrderID: "ord-1", ReceiverGLN: "4012345000009", StopSequence: 3}
	if err := instructions.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := instructions.Get(ctx, "ord-1"); err != nil || !ok || got != in {
		t.Fatalf("instruction = %+v %v %v", got, ok, err)
	}
}

func TestProductCopyIsVersionGuarded(t *testing.T) {
	ctx := context.Background()
	products := postgres.NewProductCopy(pgtest.NewPool(t))
	applied := func(want bool) func(bool, error) {
		return func(got bool, err error) {
			t.Helper()
			if err != nil || got != want {
				t.Fatalf("applied = %v %v, want %v", got, err, want)
			}
		}
	}

	pack := repository.PackRef{SKU: "s", Level: "CASE", GTIN: "g", Version: 2}
	applied(true)(products.SavePack(ctx, pack))
	applied(false)(products.SavePack(ctx, pack))
	pack.Version, pack.Retired = 3, true
	applied(true)(products.SavePack(ctx, pack))
	if got, ok, err := products.PackByGTIN(ctx, "g"); err != nil || !ok || got != pack {
		t.Fatalf("pack = %+v %v %v", got, ok, err)
	}
	// An active level wins over a retired one of the same GTIN.
	active := repository.PackRef{SKU: "t", Level: "CASE", GTIN: "g", Version: 1}
	applied(true)(products.SavePack(ctx, active))
	if got, _, _ := products.PackByGTIN(ctx, "g"); got != active {
		t.Fatalf("pack = %+v", got)
	}

	stacking := repository.Stacking{SKU: "s", Level: "CASE", Declared: true, Orientation: "ANY", MaxLoadOnTopG: 7, Version: 4}
	applied(true)(products.SaveStacking(ctx, stacking))
	applied(false)(products.SaveStacking(ctx, stacking))
	if got, ok, err := products.Stacking(ctx, "s", "CASE"); err != nil || !ok || got != stacking {
		t.Fatalf("stacking = %+v %v %v", got, ok, err)
	}

	class := repository.Classification{SKU: "s", TemperatureClass: "Frozen", DOTHazardClass: 3, HandlingTags: []string{"Hazmat"}, Version: 5}
	applied(true)(products.SaveClassification(ctx, class))
	applied(false)(products.SaveClassification(ctx, class))
	applied(true)(products.SaveClassification(ctx, repository.Classification{SKU: "u", Version: 1}))
	if got, ok, err := products.Classification(ctx, "s"); err != nil || !ok || !reflect.DeepEqual(got, class) {
		t.Fatalf("class = %+v %v %v", got, ok, err)
	}
	for _, missing := range []func() (bool, error){
		func() (bool, error) { _, ok, err := products.PackByGTIN(ctx, "x"); return ok, err },
		func() (bool, error) { _, ok, err := products.Stacking(ctx, "x", "CASE"); return ok, err },
		func() (bool, error) { _, ok, err := products.Classification(ctx, "x"); return ok, err },
	} {
		applied(false)(missing())
	}
}
