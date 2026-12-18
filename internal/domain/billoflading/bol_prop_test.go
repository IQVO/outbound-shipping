package billoflading

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

var bolT0 = time.Date(2026, 12, 2, 17, 0, 0, 0, time.FixedZone("BRT", -3*3600))

// bolGuard is one precondition in the order Issue checks it: when fail is true Issue must refuse with err.
type bolGuard struct {
	fail bool
	err  error
}

func bolFirst(guards ...bolGuard) error {
	for _, g := range guards {
		if g.fail {
			return g.err
		}
	}
	return nil
}

func drawIssueInput(t *rapid.T) IssueInput {
	str := func(label string) string { return rapid.SampledFrom([]string{"", "x", "x", "x"}).Draw(t, label) }
	return IssueInput{
		BolNumber:          shared.BolNumber(str("bol")),
		LoadID:             shared.LoadID(str("load")),
		Site:               shared.SiteID(str("site")),
		LoadConfirmed:      rapid.SampledFrom([]bool{false, true, true, true}).Draw(t, "confirmed"),
		ExistingBolForLoad: rapid.SampledFrom([]bool{false, false, false, true}).Draw(t, "existing"),
		Carrier:            str("carrier"),
		CarrierScac:        rapid.SampledFrom([]string{"", "ACME"}).Draw(t, "scac"),
		TrailerID:          shared.TrailerID(str("trailer")),
		SealNumber:         str("seal"),
		PackageCount:       rapid.IntRange(-1, 40).Draw(t, "packages"),
		TotalWeightG:       rapid.SampledFrom([]float64{-1, 0, 120.5, 4200}).Draw(t, "weight"),
		At:                 rapid.SampledFrom([]time.Time{{}, bolT0, bolT0}).Draw(t, "at"),
	}
}

// TestIssueProp: Issue succeeds exactly when every guard holds (the required fields, a timestamp, at
// least one package, a non-negative weight, the seal, no existing document for the load, a
// ship-confirmed load) and otherwise refuses with the first failing guard's error and no document
// and no event; an issued document is ISSUED at version 1, echoes its input, carries one
// BillOfLadingIssued event with that version, and rehydrates to an equal document.
func TestIssueProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := drawIssueInput(t)
		want := bolFirst(
			bolGuard{in.BolNumber == "" || in.LoadID == "" || in.Site == "" || in.Carrier == "" || in.TrailerID == "", ErrRequiredField},
			bolGuard{in.At.IsZero(), ErrNoTimestamp},
			bolGuard{in.PackageCount < 1, ErrInvalidPackageCount},
			bolGuard{in.TotalWeightG < 0, ErrInvalidWeight},
			bolGuard{in.SealNumber == "", ErrSealMissing},
			bolGuard{in.ExistingBolForLoad || !in.LoadConfirmed, ErrBolAlreadyIssued},
		)
		b, evs, err := Issue(in)
		if want != nil {
			if !errors.Is(err, want) || b != nil || len(evs) != 0 {
				t.Fatalf("Issue(%+v) = %v, %d events, err %v; want refusal %v", in, b, len(evs), err, want)
			}
			return
		}
		if err != nil {
			t.Fatalf("Issue(%+v) refused: %v", in, err)
		}
		checkIssued(t, in, b, evs)
	})
}

func checkIssued(t *rapid.T, in IssueInput, b *BillOfLading, evs []Event) {
	if b.State() != StateIssued || b.Version() != 1 || len(evs) != 1 || evs[0].EventName() != "BillOfLadingIssued" || evs[0].BolVersion() != 1 {
		t.Fatalf("issued: state=%s version=%d events=%v", b.State(), b.Version(), evs)
	}
	if !issuedEchoes(in, b) {
		t.Fatalf("issued document %+v does not echo %+v", b, in)
	}
	back, err := Rehydrate(RehydrateParams{
		BolNumber: b.BolNumber(), LoadID: b.LoadID(), Site: b.SiteID(), Carrier: b.Carrier(), CarrierScac: b.CarrierScac(),
		TrailerID: b.TrailerID(), SealNumber: b.SealNumber(), PackageCount: b.PackageCount(), TotalWeightG: b.TotalWeightG(),
		IssuedAt: b.IssuedAt(), State: b.State(), Version: b.Version(),
	})
	if err != nil || !issuedEchoes(in, back) || back.Version() != b.Version() {
		t.Fatalf("rehydrate(issued) = %v, %v", back, err)
	}
}

// issuedEchoes reports whether the document carries exactly the input it was issued from, with the
// instant in UTC.
func issuedEchoes(in IssueInput, b *BillOfLading) bool {
	return b.BolNumber() == in.BolNumber && b.LoadID() == in.LoadID && b.SiteID() == in.Site && b.Carrier() == in.Carrier &&
		b.CarrierScac() == in.CarrierScac && b.TrailerID() == in.TrailerID && b.SealNumber() == in.SealNumber &&
		b.PackageCount() == in.PackageCount && b.TotalWeightG() == in.TotalWeightG &&
		b.IssuedAt().Equal(in.At) && b.IssuedAt().Location() == time.UTC
}

// voidWalk tracks what the first successful void set, so every later call can be checked against it.
type voidWalk struct {
	b      *BillOfLading
	reason string
	at     time.Time
}

// call runs one Void and checks it against the documented order of refusals.
func (w *voidWalk) call(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"", "wrong trailer", "typo"}).Draw(t, "reason")
	at := rapid.SampledFrom([]time.Time{{}, bolT0.Add(time.Hour)}).Draw(t, "at")
	err := w.b.Void(reason, at)
	b := w.b
	switch {
	case w.reason != "":
		if !errors.Is(err, ErrBolAlreadyVoided) || b.VoidReason() != w.reason || !b.VoidedAt().Equal(w.at) || b.Version() != 2 {
			t.Fatalf("second void(%q): err=%v reason=%q version=%d", reason, err, b.VoidReason(), b.Version())
		}
	case reason == "":
		w.wantRefused(t, err, ErrVoidReasonRequired)
	case at.IsZero():
		w.wantRefused(t, err, ErrNoTimestamp)
	default:
		if err != nil || b.State() != StateVoided || b.Version() != 2 || b.VoidReason() != reason {
			t.Fatalf("void(%q): err=%v state=%s version=%d", reason, err, b.State(), b.Version())
		}
		w.reason, w.at = reason, at
	}
}

func (w *voidWalk) wantRefused(t *rapid.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) || w.b.State() != StateIssued || w.b.Version() != 1 {
		t.Fatalf("void: err=%v state=%s version=%d, want %v and an untouched document", err, w.b.State(), w.b.Version(), want)
	}
}

// TestVoidProp: a bill of lading voids at most once. Any sequence of Void calls: the first one with a
// reason and an instant succeeds (VOIDED, version 2), a call without reason or instant on an ISSUED
// document refuses and changes nothing, and every call on a VOIDED document refuses with
// ErrBolAlreadyVoided whatever its arguments, leaving reason, instant and version as the first void
// set them.
func TestVoidProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		b, _, err := Issue(IssueInput{
			BolNumber: "BOL-1", LoadID: "load-1", Site: "SITE-1", LoadConfirmed: true, Carrier: "ACME", TrailerID: "T1",
			SealNumber: "S1", PackageCount: 3, TotalWeightG: 10, At: bolT0,
		})
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		w := &voidWalk{b: b}
		for range rapid.IntRange(1, 6).Draw(t, "calls") {
			w.call(t)
		}
	})
}
