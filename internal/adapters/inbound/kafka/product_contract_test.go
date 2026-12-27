package kafka

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/memory"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

const productPin = "../../../../contracts/product-master.asyncapi.yaml"

// Every consumed product-master type is on the producer's integration channel
// and its own example feeds the local copy through the real handlers.
func TestProductExamplesFeedTheCopy(t *testing.T) {
	doc := loadPin(t, productPin)
	store := memory.NewPallets()
	handlers := ProductHandlers(ProductUseCases{Apply: &usecases.ApplyProductFacts{
		Intake:   usecases.Intake{UoW: memory.NewUnitOfWork(store), Processed: memory.NewProcessedEventRepo()},
		Products: store,
	}}, nil)
	for _, eventType := range []string{
		TypeProductPackLevelDeclared, TypeProductStackingDeclared,
		TypeProductClassified, TypeProductPackLevelRetired,
	} {
		// product-master names the type on the message, not as a schema const.
		name := eventType[strings.LastIndex(eventType, ".")+1:]
		if !slices.Contains(doc.channelMessages(ProductTopic), name) {
			t.Fatalf("%s is not on %s", name, ProductTopic)
		}
		ev := goldenEvent(t, productPin, eventType, doc.Components.Messages[name])
		if err := handlers[eventType](context.Background(), ev); err != nil {
			t.Fatalf("%s: %v", eventType, err)
		}
	}

	ctx := context.Background()
	pack, ok, err := store.PackByGTIN(ctx, "24006381333935")
	if err != nil || !ok || pack.SKU != "SKU-1" || pack.Level != "CASE" || !pack.Retired {
		t.Fatalf("pack = %+v %v %v", pack, ok, err)
	}
	if _, ok, _ := store.Classification(ctx, "SKU-1"); !ok {
		t.Fatal("no classification")
	}
	if s, ok, _ := store.Stacking(ctx, "SKU-1", "CASE"); !ok || s.Version < 1 {
		t.Fatalf("stacking = %+v", s)
	}
}

// An older fact changes nothing, and a retired level drops its stacking.
func TestProductFactsAreVersionGuarded(t *testing.T) {
	store := memory.NewPallets()
	uc := &usecases.ApplyProductFacts{
		Intake:   usecases.Intake{UoW: memory.NewUnitOfWork(store), Processed: memory.NewProcessedEventRepo()},
		Products: store,
	}
	ctx := context.Background()
	must := func(_ usecases.Outcome, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	stack := repository.Stacking{SKU: "s", Level: "CASE", Orientation: "ANY", MaxLoadOnTopG: 10, Version: 2}
	must(uc.HandleStacking(ctx, "e1", stack))
	must(uc.HandlePack(ctx, "e2", repository.PackRef{SKU: "s", Level: "CASE", GTIN: "g", Version: 3, Retired: true}))
	must(uc.HandleStacking(ctx, "e3", stack))
	if s, _, _ := store.Stacking(ctx, "s", "CASE"); s.Declared || s.Version != 3 {
		t.Fatalf("stacking = %+v", s)
	}
	for name, err := range map[string]error{
		"pack":     second(uc.HandlePack(ctx, "b1", repository.PackRef{SKU: "s"})),
		"stacking": second(uc.HandleStacking(ctx, "b2", repository.Stacking{SKU: "s", Level: "CASE", Version: 1, MaxLoadOnTopG: -1})),
		"class":    second(uc.HandleClassification(ctx, "b3", repository.Classification{SKU: "s"})),
	} {
		if err == nil {
			t.Errorf("%s: an unusable fact was accepted", name)
		}
	}
}

func second(_ usecases.Outcome, err error) error { return err }
