//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

func TestMigration0004DownRestoresTheSchemaOf0003(t *testing.T) {
	url := pgtest.EmptyURL(t)
	m, err := postgres.Migrator(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(3); err != nil {
		t.Fatalf("migrate to 3: %v", err)
	}
	v3 := pgtest.Schema(t, url)
	if err := m.Migrate(4); err != nil {
		t.Fatalf("migrate to 4: %v", err)
	}
	if pgtest.Schema(t, url) == v3 {
		t.Fatal("0004 changed nothing")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0004: %v", err)
	}
	if got := pgtest.Schema(t, url); got != v3 {
		t.Fatalf("down 0004 did not restore the 0003 schema:\n--- want\n%s\n--- got\n%s", v3, got)
	}
}

func TestSSCCSerialsNeverRepeatAndExhaust(t *testing.T) {
	ctx := context.Background()
	serials := postgres.NewSSCCSerials(pgtest.NewPool(t))
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen = map[int64]bool{}
	)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := serials.Next(ctx, "4012345", 999)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || seen[n] {
				t.Errorf("serial %d: %v (seen %v)", n, err, seen[n])
			}
			seen[n] = true
		}()
	}
	wg.Wait()
	for i := range 2 {
		if _, err := serials.Next(ctx, "4012346789", 2); err != nil {
			t.Fatalf("serial %d: %v", i, err)
		}
	}
	if _, err := serials.Next(ctx, "4012346789", 2); !errors.Is(err, repository.ErrSSCCSerialExhausted) {
		t.Fatalf("exhausted: %v", err)
	}
	if _, err := serials.Next(ctx, "4012345; DROP", 2); err == nil {
		t.Fatal("a non-numeric prefix must be refused")
	}
}

func TestShippingUnitAndReceiverRoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	pkgs := postgres.NewPackageRepo(pool)
	p, err := shippingpackage.Expect(shippingpackage.ExpectInput{
		PackageID: "p1", Site: "SITE-1", SourceOrderID: "ord-1", At: itDepart,
		Lines:     []shippingpackage.Line{{SKU: "sku-1", Quantity: 2}},
		Container: &shippingpackage.Container{Source: "OWN_CONTAINER", GTIN: "g", LengthMM: 1, WidthMM: 2, HeightMM: 3, WeightG: 4.5},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pkgs.Save(ctx, p, 0); err != nil {
		t.Fatal(err)
	}
	code, _ := gs1.BuildSSCC(1, "4012345", "1")
	if err := p.AssignSSCC(code); err != nil {
		t.Fatal(err)
	}
	if err := pkgs.Save(ctx, p, 1); err != nil {
		t.Fatal(err)
	}
	got, err := pkgs.Get(ctx, "p1")
	if err != nil || got.SSCC() != code.String() || got.Lines()[0].Quantity != 2 || *got.Container() != *p.Container() {
		t.Fatalf("round trip: %v %+v", err, got)
	}
	if shipped, err := pkgs.OrderShipped(ctx, "ord-1"); err != nil || shipped {
		t.Fatalf("not shipped yet: %v %v", shipped, err)
	}

	profiles, instructions := postgres.NewReceiverProfiles(pool), postgres.NewShippingInstructions(pool)
	if _, err := profiles.Get(ctx, "4012345000009"); !errors.Is(err, repository.ErrReceiverProfileNotFound) {
		t.Fatalf("unknown profile: %v", err)
	}
	profile := receiverprofile.Profile{GLN: "4012345000009", LabelFormat: receiverprofile.LabelGS1128SSCC}
	for _, required := range []bool{false, true} {
		profile.DespatchAdviceRequired = required
		if err := profiles.Save(ctx, profile); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := profiles.Get(ctx, profile.GLN); err != nil || got != profile {
		t.Fatalf("profile: %+v %v", got, err)
	}
	if _, ok, err := instructions.Get(ctx, "ord-1"); ok || err != nil {
		t.Fatalf("no instruction: %v %v", ok, err)
	}
	want := receiverprofile.Instruction{SourceOrderID: "ord-1", ReceiverGLN: profile.GLN}
	if err := instructions.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := instructions.Get(ctx, "ord-1"); !ok || err != nil || got != want {
		t.Fatalf("instruction: %+v %v %v", got, ok, err)
	}
}

func TestDespatchAdviceRoundTripAndVersionGuard(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewDespatchAdvices(pgtest.NewPool(t))
	header := despatchadvice.Header{LoadID: "load-1", Site: "SITE-1", ReceiverGLN: "4012345000009", TrailerID: "trl-1", DepartedAt: itDepart}
	candidate := despatchadvice.Candidate{PackageID: "p1", SourceOrderID: "ord-1", Lines: []shippingpackage.Line{{SKU: "s", Quantity: 1}}}
	a, err := despatchadvice.Assemble(header, []despatchadvice.Candidate{candidate}, itDepart)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, a, 0); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListByLoad(ctx, "load-1")
	if err != nil || len(got) != 1 || got[0].Status() != despatchadvice.StatusIncomplete || got[0].Gaps()[0].PackageID != "p1" {
		t.Fatalf("incomplete: %v %+v", err, got)
	}
	candidate.SSCC = "140123450000000013"
	if _, err := got[0].Complete([]despatchadvice.Candidate{candidate}, itDepart); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, got[0], 1); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, got[0], 1); !errors.Is(err, repository.ErrConcurrentModification) {
		t.Fatalf("stale save: %v", err)
	}
	again, err := repo.ListByLoad(ctx, "load-1")
	if err != nil || again[0].Status() != despatchadvice.StatusIssued || again[0].Units()[0].Lines[0].SKU != "s" ||
		again[0].Header() != header || again[0].Version() != 2 {
		t.Fatalf("issued: %v %+v", err, again[0])
	}
}
