package palletplan

import (
	"cmp"
	"slices"

	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// ambient is the temperature class of goods that declare none.
const ambient = "Ambient"

// groupKey is what one pallet never mixes, besides DOT-incompatible goods.
type groupKey struct {
	stop        int
	receiver    string
	temperature string
}

func keyOf(it Item) groupKey {
	return groupKey{stop: max(it.Stop, 1), receiver: it.Receiver, temperature: cmp.Or(it.TemperatureClass, ambient)}
}

// Build places the items on pallets. Every item is on exactly one pallet or
// listed unplaced, and the same items give the same answer whatever their
// order. Pallets come in loading order: reverse stop order, heaviest first
// within a stop.
func Build(policy palletpolicy.Policy, items []Item) ([]Pallet, []Unplaced) {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, compareItems)

	var unplaced []Unplaced
	groups := map[groupKey][]*stack{}
	var all []*stack
	for _, it := range sorted {
		if reason := refusal(policy, it); reason != "" {
			unplaced = append(unplaced, Unplaced{PackageID: it.PackageID, Reason: reason})
			continue
		}
		key := keyOf(it)
		if !placeOnAny(policy, groups[key], it) {
			s := newStack(policy, key.stop, it)
			groups[key] = append(groups[key], s)
			all = append(all, s)
		}
	}
	slices.SortFunc(unplaced, func(a, b Unplaced) int { return cmp.Compare(a.PackageID, b.PackageID) })
	return sequence(all), unplaced
}

// compareItems orders the units for placement: those that may carry weight
// first (the others belong on top), then heaviest, then largest, then by id.
func compareItems(a, b Item) int {
	return cmp.Or(
		cmp.Compare(min(b.MaxLoadOnTopG, 1), min(a.MaxLoadOnTopG, 1)),
		cmp.Compare(b.WeightG, a.WeightG),
		cmp.Compare(volume(b), volume(a)),
		cmp.Compare(a.PackageID, b.PackageID),
	)
}

func volume(it Item) int { return it.LengthMM * it.WidthMM * it.HeightMM }

// refusal says why an item fits no pallet at all ("" = it fits an empty one).
func refusal(policy palletpolicy.Policy, it Item) Reason {
	if it.LengthMM < 1 || it.WidthMM < 1 || it.HeightMM < 1 {
		return ReasonNoDimensions
	}
	long, short := max(it.LengthMM, it.WidthMM), min(it.LengthMM, it.WidthMM)
	if long > max(policy.BaseLengthMM, policy.BaseWidthMM) ||
		short > min(policy.BaseLengthMM, policy.BaseWidthMM) ||
		it.HeightMM > policy.MaxHeightMM {
		return ReasonTooLarge
	}
	if it.WeightG > policy.MaxGrossWeightG-policy.PalletTareG {
		return ReasonTooHeavy
	}
	return ""
}

func placeOnAny(policy palletpolicy.Policy, stacks []*stack, it Item) bool {
	for _, s := range stacks {
		if s.accepts(it) && s.place(policy, it) {
			return true
		}
	}
	return false
}

// sequence turns the stacks into pallets in loading order.
func sequence(stacks []*stack) []Pallet {
	out := make([]Pallet, 0, len(stacks))
	for _, s := range stacks {
		out = append(out, s.pallet())
	}
	slices.SortFunc(out, func(a, b Pallet) int {
		return cmp.Or(
			cmp.Compare(b.StopSequence, a.StopSequence),
			cmp.Compare(b.WeightG, a.WeightG),
			cmp.Compare(first(a.PackageIDs), first(b.PackageIDs)),
		)
	})
	for i := range out {
		out[i].Sequence = i + 1
	}
	return out
}

func first(ids []shared.PackageID) shared.PackageID { return slices.Min(ids) }
