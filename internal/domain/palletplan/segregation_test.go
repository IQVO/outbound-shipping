package palletplan

import "testing"

func TestSegregationIsSymmetricAndMatchesTheClassTable(t *testing.T) {
	// Rows 1..9 of the fleet's class table: '1' = may not share a pallet.
	want := []string{
		"111111111", "101111110", "110011000", "110001010", "111001010",
		"111110010", "110000000", "110111000", "100000000",
	}
	for a := 1; a <= 9; a++ {
		for b := 1; b <= 9; b++ {
			if got := incompatible(a, b); got != (want[a-1][b-1] == '1') {
				t.Errorf("incompatible(%d,%d) = %v", a, b, got)
			}
			if incompatible(a, b) != incompatible(b, a) {
				t.Errorf("asymmetric at %d,%d", a, b)
			}
		}
		if incompatible(a, 0) || incompatible(0, a) {
			t.Errorf("no class is incompatible with %d", a)
		}
	}
}
