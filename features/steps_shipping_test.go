package features_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/cucumber/godog"

	"github.com/claudioed/outbound-shipping/internal/application/usecases"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Steps of sscc_assignment.feature and despatch_advice.feature (ADR 0019):
// every command goes through the real router.

func registerShippingSteps(sc *godog.ScenarioContext, w *world) {
	registerShippingGivens(sc, w)
	registerShippingWhens(sc, w)
	registerShippingThens(sc, w)
}

func registerShippingGivens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the shipper's GS1 company prefix is "([^"]*)"$`, func(prefix string) error {
		w.svc.assignSSCC.Prefix = prefix
		return nil
	})
	sc.Step(`^the SSCC close gate is on$`, func() error {
		w.svc.closeCmd.Gate = &usecases.LabelGate{ReceiverLookup: w.svc.lookup}
		return nil
	})
	sc.Step(`^receiver "([^"]*)" requires a despatch advice$`, func(gln string) error {
		return w.call(http.MethodPut, "/receiver-profiles/"+gln,
			`{"despatch_advice_required":true,"label_format":"GS1_128_SSCC"}`, http.StatusOK)
	})
	sc.Step(`^order "([^"]*)" ships to receiver "([^"]*)"( over REST)?$`, func(order, gln, raw string) error {
		w.send(http.MethodPut, "/orders/"+order+"/shipping-instructions", `{"receiver_gln":"`+gln+`"}`, nil)
		if raw != "" {
			return nil
		}
		return w.assertStatus(http.StatusOK)
	})
	sc.Step(`^package "([^"]*)" of order "([^"]*)" is manifested with (\d+) units of "([^"]*)"$`,
		func(pkg, order string, qty int, sku string) error {
			w.nextLines = []shippingpackage.Line{{SKU: sku, Quantity: qty}}
			defer func() { w.nextLines = nil }()
			return w.manifest(w.ctx, pkg, order)
		})
}

func registerShippingWhens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^package "([^"]*)" is assigned an SSCC$`, func(pkg string) error {
		w.send(http.MethodPost, "/packages/"+pkg+"/sscc-assignments", "",
			map[string]string{"Idempotency-Key": "sscc-" + strconv.Itoa(w.nextSeq())})
		var body struct {
			SSCC string `json:"sscc"`
		}
		if w.rules.resp.Code == http.StatusOK {
			if err := json.Unmarshal(w.rules.resp.Body.Bytes(), &body); err != nil {
				return err
			}
			w.ssccs = append(w.ssccs, body.SSCC)
		}
		return nil
	})
	sc.Step(`^the load ships$`, func() error {
		if err := w.shipLoad(); err != nil {
			return err
		}
		return w.applyDeparture(w.ctx, "fx-depart-ship", usecases.Departure{
			TrailerID: "trl-91", SealNumber: "SEAL-1", DepartedAt: bddDepart,
		})
	})
	sc.Step(`^the supervisor closes the load over REST$`, func() error {
		if err := w.resolveLoad(w.ctx); err != nil {
			return err
		}
		w.send(http.MethodPost, "/loads/"+string(w.loadID)+"/closures", `{}`,
			map[string]string{"Idempotency-Key": "close-" + strconv.Itoa(w.nextSeq())})
		return nil
	})
	sc.Step(`^the load's despatch advices are completed$`, func() error {
		return w.call(http.MethodPost, "/loads/"+string(w.loadID)+"/despatch-advices", "", http.StatusOK)
	})
}

// shipLoad loads every package still waiting and closes the load.
func (w *world) shipLoad() error {
	if err := w.resolveLoad(w.ctx); err != nil {
		return err
	}
	for pkg := range w.manifested {
		p, err := w.svc.pkgs.Get(w.ctx, shared.PackageID(pkg))
		if err != nil {
			return err
		}
		if p.State() != shippingpackage.StateExpected {
			continue
		}
		if _, err := w.svc.loadPkg.Handle(w.ctx, p.ID(), w.loadID, "D04"); err != nil {
			return err
		}
	}
	_, err := w.svc.closeCmd.Handle(w.ctx, w.loadID, nil)
	return err
}

// call sends one request and requires the status.
func (w *world) call(method, path, body string, status int) error {
	w.send(method, path, body, map[string]string{"Idempotency-Key": "call-" + strconv.Itoa(w.nextSeq())})
	return w.assertStatus(status)
}

func registerShippingThens(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the answer is (\d{3}) "([^"]*)"$`, func(status int, slug string) error {
		return w.assertProblem(slug, status)
	})
	sc.Step(`^every assignment returned the same SSCC with a valid check digit and extension digit (\d)$`, func(digit int) error {
		if len(w.ssccs) < 2 || w.ssccs[0] != w.ssccs[len(w.ssccs)-1] {
			return fmt.Errorf("ssccs = %v", w.ssccs)
		}
		code, err := gs1.ParseSSCC(w.ssccs[0])
		if err != nil || code.ExtensionDigit() != digit {
			return fmt.Errorf("sscc %q: %v", w.ssccs[0], err)
		}
		return nil
	})
	sc.Step(`^every advised shipping unit has an SSCC with a valid check digit$`, func() error {
		for _, data := range w.dataOf("DespatchAdviceIssued") {
			units, _ := data["shipping_units"].([]any)
			if len(units) != 1 {
				return fmt.Errorf("units = %v", units)
			}
			unit, _ := units[0].(map[string]any)
			code, _ := unit["sscc"].(string)
			if _, err := gs1.ParseSSCC(code); err != nil {
				return err
			}
		}
		return nil
	})
	sc.Step(`^the advice of receiver "([^"]*)" is "([^"]*)"(?: missing "([^"]*)")?$`, func(gln, status, reason string) error {
		return w.assertAdvice(gln, status, reason)
	})
}

func (w *world) assertAdvice(gln, status, reason string) error {
	advices, err := w.svc.queries.DespatchAdvices(w.ctx, w.loadID)
	if err != nil {
		return err
	}
	for _, a := range advices {
		if a.Header().ReceiverGLN != gln {
			continue
		}
		if string(a.Status()) != status {
			return fmt.Errorf("status = %s, want %s", a.Status(), status)
		}
		if reason != "" && (len(a.Gaps()) != 1 || a.Gaps()[0].Reasons[0] != reason) {
			return fmt.Errorf("gaps = %+v, want %s", a.Gaps(), reason)
		}
		return nil
	}
	return fmt.Errorf("no advice for %s", gln)
}
