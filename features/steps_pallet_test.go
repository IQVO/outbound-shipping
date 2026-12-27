package features_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Steps of pallet_plan.feature (ADR 0020): product facts go through the use
// case the product consumer calls, everything else through the real router.

type palletPlanBody struct {
	Stale   bool `json:"stale"`
	Pallets []struct {
		StopSequence int      `json:"stop_sequence"`
		PackageIDs   []string `json:"package_ids"`
	} `json:"pallets"`
	Unplaced []struct {
		PackageID string `json:"package_id"`
		Reason    string `json:"reason"`
	} `json:"unplaced"`
}

// palletState is what the pallet steps remember.
type palletState struct {
	gtins   []string
	weights map[string]int
}

func (w *world) planBody() (palletPlanBody, error) {
	var body palletPlanBody
	if w.rules.resp.Code != http.StatusOK {
		return body, fmt.Errorf("status %d: %s", w.rules.resp.Code, w.rules.resp.Body)
	}
	return body, json.Unmarshal(w.rules.resp.Body.Bytes(), &body)
}

func (w *world) productCase(gtin, sku string) error {
	w.pallet.gtins = append(w.pallet.gtins, gtin)
	_, err := w.svc.productFacts.HandlePack(w.ctx, "fx-pack-"+gtin, repository.PackRef{SKU: sku, Level: "CASE", GTIN: gtin, Version: 1})
	return err
}

func (w *world) manifestCase(n int, gtin string, grams int) error {
	pkg := "pkg-" + strconv.Itoa(n)
	w.nextWeight = float64(grams)
	w.nextContainer = &shippingpackage.Container{Source: "CASE", GTIN: gtin, LengthMM: 400, WidthMM: 300, HeightMM: 300, WeightG: float64(grams)}
	defer func() { w.nextWeight, w.nextContainer = 0, nil }()
	if w.pallet.weights == nil {
		w.pallet.weights = map[string]int{}
	}
	w.pallet.weights[pkg] = grams
	return w.manifest(w.ctx, pkg, "ord-"+strconv.Itoa(n))
}

func registerPalletSteps(sc *godog.ScenarioContext, w *world) {
	registerPalletGivens(sc, w)
	registerPalletWhens(sc, w)
	registerPalletThens(sc, w)
	registerPalletContentThens(sc, w)
	registerPalletPlacementThens(sc, w)
	registerPalletOrderThens(sc, w)
	registerPalletStaleThens(sc, w)
}

func registerPalletGivens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the pallet policy of "([^"]*)" holds six cases$`, func(site string) error {
		return w.call(http.MethodPut, "/pallet-policies/"+site,
			`{"base_length_mm":800,"base_width_mm":300,"max_height_mm":900,"max_gross_weight_g":1000000,"pallet_tare_g":25000}`, http.StatusOK)
	})
	sc.Step(`^case "([^"]*)" of "([^"]*)" carries (\d+) g on top$`, func(gtin, sku string, grams int) error {
		if err := w.productCase(gtin, sku); err != nil {
			return err
		}
		_, err := w.svc.productFacts.HandleStacking(w.ctx, "fx-stack-"+gtin, repository.Stacking{SKU: sku, Level: "CASE", Orientation: "ANY", MaxLoadOnTopG: grams, Version: 2})
		return err
	})
	sc.Step(`^case "([^"]*)" of "([^"]*)" is "([^"]*)" with hazard class (\d+)$`, func(gtin, sku, temperature string, dot int) error {
		if err := w.productCase(gtin, sku); err != nil {
			return err
		}
		_, err := w.svc.productFacts.HandleClassification(w.ctx, "fx-class-"+sku, repository.Classification{SKU: sku, TemperatureClass: temperature, DOTHazardClass: dot, Version: 2})
		return err
	})
	sc.Step(`^(\d+) one-case packages of "([^"]*)" are manifested, 1 to (\d+) kg$`, func(n int, gtin string, _ int) error {
		for i := 1; i <= n; i++ {
			if err := w.manifestCase(i, gtin, i*1000); err != nil {
				return err
			}
		}
		return nil
	})
	sc.Step(`^one one-case package of each of those cases is manifested$`, func() error {
		for i, gtin := range w.pallet.gtins {
			if err := w.manifestCase(i+1, gtin, 1000); err != nil {
				return err
			}
		}
		return nil
	})
	sc.Step(`^the orders of packages (\d+) and (\d+) ship at stop (\d+)$`, func(a, b, stop int) error {
		for _, n := range []int{a, b} {
			body := fmt.Sprintf(`{"receiver_gln":"4012345000009","stop_sequence":%d}`, stop)
			if err := w.call(http.MethodPut, "/orders/ord-"+strconv.Itoa(n)+"/shipping-instructions", body, http.StatusOK); err != nil {
				return err
			}
		}
		return nil
	})
}

func registerPalletWhens(sc *godog.ScenarioContext, w *world) {
	request := func() error {
		if err := w.resolveLoad(w.ctx); err != nil {
			return err
		}
		w.send(http.MethodPost, "/loads/"+string(w.loadID)+"/pallet-plans", "",
			map[string]string{"Idempotency-Key": "plan-" + strconv.Itoa(w.nextSeq())})
		return nil
	}
	sc.Step(`^the pallet plan is requested$`, request)
	sc.Step(`^the pallet plan is built$`, func() error {
		if err := request(); err != nil {
			return err
		}
		return w.assertStatus(http.StatusOK)
	})
}

func registerPalletThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the plan has (\d+) pallets(?: of (\d+) and (\d+) packages)?$`, func(n int, a, b string) error {
		body, err := w.planBody()
		if err != nil {
			return err
		}
		if len(body.Pallets) != n {
			return fmt.Errorf("pallets = %+v", body.Pallets)
		}
		for i, want := range []string{a, b} {
			if want != "" && strconv.Itoa(len(body.Pallets[i].PackageIDs)) != want {
				return fmt.Errorf("pallet %d = %v", i+1, body.Pallets[i].PackageIDs)
			}
		}
		return nil
	})
}

func registerPalletOrderThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^every pallet lists its packages heaviest first from the bottom$`, func() error {
		body, err := w.planBody()
		if err != nil {
			return err
		}
		for _, p := range body.Pallets {
			for i := 1; i < len(p.PackageIDs); i++ {
				if w.pallet.weights[p.PackageIDs[i]] > w.pallet.weights[p.PackageIDs[i-1]] {
					return fmt.Errorf("heavier on top: %v", p.PackageIDs)
				}
			}
		}
		return nil
	})
}

func registerPalletContentThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^no pallet holds more than one package$`, func() error {
		body, err := w.planBody()
		if err != nil {
			return err
		}
		for _, p := range body.Pallets {
			if len(p.PackageIDs) != 1 {
				return fmt.Errorf("mixed pallet: %v", p.PackageIDs)
			}
		}
		return nil
	})
}

func registerPalletPlacementThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^pallet (\d+) is stop (\d+) with "([^"]*)"$`, func(n, stop int, ids string) error {
		body, err := w.planBody()
		if err != nil {
			return err
		}
		if n > len(body.Pallets) || body.Pallets[n-1].StopSequence != stop || strings.Join(body.Pallets[n-1].PackageIDs, ",") != ids {
			return fmt.Errorf("pallets = %+v", body.Pallets)
		}
		return nil
	})
	sc.Step(`^package "([^"]*)" is unplaced because "([^"]*)"$`, func(pkg, reason string) error {
		body, err := w.planBody()
		if err != nil {
			return err
		}
		for _, u := range body.Unplaced {
			if u.PackageID == pkg && u.Reason == reason {
				return nil
			}
		}
		return fmt.Errorf("unplaced = %+v", body.Unplaced)
	})
}

func registerPalletStaleThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the latest pallet plan is( not)? stale$`, func(not string) error {
		w.send(http.MethodGet, "/loads/"+string(w.loadID)+"/pallet-plans/latest", "", nil)
		body, err := w.planBody()
		if err != nil {
			return err
		}
		if body.Stale != (not == "") {
			return fmt.Errorf("stale = %v", body.Stale)
		}
		return nil
	})
}
