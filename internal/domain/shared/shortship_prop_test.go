package shared

import (
	"errors"
	"testing"

	"pgregory.net/rapid"
)

// TestShortShipValidProp: a short-ship entry is valid exactly when it names a package and a
// reason; the package is checked first (an entry missing both reports the package), and the error
// is one of the two documented ones.
func TestShortShipValidProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := ShortShip{
			PackageID: PackageID(rapid.SampledFrom([]string{"", "pkg-1", " "}).Draw(t, "pkg")),
			Reason:    rapid.SampledFrom([]string{"", "DIVERTED", " "}).Draw(t, "reason"),
		}
		err := s.Valid()
		switch {
		case s.PackageID == "":
			if !errors.Is(err, ErrShortShipPackageRequired) {
				t.Fatalf("Valid(%+v) = %v, want ErrShortShipPackageRequired", s, err)
			}
		case s.Reason == "":
			if !errors.Is(err, ErrShortShipReasonRequired) {
				t.Fatalf("Valid(%+v) = %v, want ErrShortShipReasonRequired", s, err)
			}
		case err != nil:
			t.Fatalf("Valid(%+v) = %v, want nil", s, err)
		}
	})
}
