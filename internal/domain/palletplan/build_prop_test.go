package palletplan

import (
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

func drawPolicy(t *rapid.T) palletpolicy.Policy {
	tare := rapid.IntRange(0, 50).Draw(t, "tare")
	return palletpolicy.Policy{
		Site:         "SITE-1",
		BaseLengthMM: rapid.IntRange(1, 1200).Draw(t, "length"), BaseWidthMM: rapid.IntRange(1, 1200).Draw(t, "width"),
		MaxHeightMM: rapid.IntRange(1, 1500).Draw(t, "height"), PalletTareG: tare,
		MaxGrossWeightG: tare + rapid.IntRange(1, 3000).Draw(t, "payload"),
	}
}

func drawItems(t *rapid.T) []Item {
	n := rapid.IntRange(0, 30).Draw(t, "n")
	items := make([]Item, n)
	for i := range items {
		items[i] = Item{
			PackageID: shared.PackageID(itoa(i)), Stop: rapid.IntRange(0, 2).Draw(t, "stop"),
			Receiver:         rapid.SampledFrom([]string{"", "r"}).Draw(t, "receiver"),
			TemperatureClass: rapid.SampledFrom([]string{"", "Frozen"}).Draw(t, "temp"),
			DOTClass:         rapid.IntRange(0, 9).Draw(t, "dot"),
			LengthMM:         rapid.IntRange(0, 700).Draw(t, "l"), WidthMM: rapid.IntRange(1, 700).Draw(t, "w"),
			HeightMM: rapid.IntRange(1, 700).Draw(t, "h"), WeightG: rapid.IntRange(0, 900).Draw(t, "g"),
			MaxLoadOnTopG: rapid.IntRange(0, 2000).Draw(t, "cap"),
		}
	}
	return items
}

// Every package is placed exactly once or listed unplaced, no pallet exceeds
// the limits or mixes groups, and the order of the input changes nothing.
func TestBuildProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, items := drawPolicy(t), drawItems(t)
		pallets, unplaced := Build(p, items)

		checkPlan(t, p, items, pallets, unplaced)

		again, againUnplaced := Build(p, rapid.Permutation(items).Draw(t, "permutation"))
		if !reflect.DeepEqual(pallets, again) || !reflect.DeepEqual(unplaced, againUnplaced) {
			t.Fatalf("not deterministic: %+v vs %+v", pallets, again)
		}
	})
}

// checkPlan: every package is on one pallet or unplaced, and the pallets come
// in loading order within the limits.
func checkPlan(t *rapid.T, p palletpolicy.Policy, items []Item, pallets []Pallet, unplaced []Unplaced) {
	byID := map[shared.PackageID]Item{}
	for _, it := range items {
		byID[it.PackageID] = it
	}
	seen := map[shared.PackageID]int{}
	for i, pl := range pallets {
		checkPallet(t, p, pl, byID)
		if pl.Sequence != i+1 || (i > 0 && pallets[i-1].StopSequence < pl.StopSequence) {
			t.Fatalf("sequence: %+v", pallets)
		}
		for _, id := range pl.PackageIDs {
			seen[id]++
		}
	}
	for _, u := range unplaced {
		seen[u.PackageID]++
	}
	for _, it := range items {
		if seen[it.PackageID] != 1 {
			t.Fatalf("package %s seen %d times", it.PackageID, seen[it.PackageID])
		}
	}
}

func checkPallet(t *rapid.T, p palletpolicy.Policy, pl Pallet, byID map[shared.PackageID]Item) {
	if pl.HeightMM > p.MaxHeightMM || pl.WeightG > p.MaxGrossWeightG {
		t.Fatalf("over the limits: %+v", pl)
	}
	weight, key := p.PalletTareG, keyOf(byID[pl.PackageIDs[0]])
	for _, a := range pl.PackageIDs {
		weight += byID[a].WeightG
		if keyOf(byID[a]) != key {
			t.Fatalf("mixed group on %+v", pl)
		}
		for _, b := range pl.PackageIDs {
			if a != b && incompatible(byID[a].DOTClass, byID[b].DOTClass) {
				t.Fatalf("incompatible goods on %+v", pl)
			}
		}
	}
	if weight != pl.WeightG {
		t.Fatalf("weight %d, want %d", pl.WeightG, weight)
	}
}
