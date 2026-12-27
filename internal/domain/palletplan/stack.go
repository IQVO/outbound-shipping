package palletplan

import (
	"slices"

	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
)

// stack is a pallet being built: layers from the deck up. Only the top layer
// takes more units.
type stack struct {
	stop   int
	weight int // gross, tare included
	layers []*layer
}

type layer struct {
	items   []Item
	shelves []shelf
}

// shelf is one row across the pallet: it runs along the base length and is
// depth deep along the base width.
type shelf struct {
	y     int
	depth int
	used  int
}

func newStack(policy palletpolicy.Policy, stop int, it Item) *stack {
	s := &stack{stop: stop, weight: policy.PalletTareG}
	// An item that passed refusal always fits an empty layer.
	l := &layer{}
	l.fit(policy, it)
	s.layers = []*layer{l}
	s.weight += it.WeightG
	return s
}

// accepts reports whether the item's hazard class may share the pallet.
func (s *stack) accepts(it Item) bool {
	for _, l := range s.layers {
		for _, other := range l.items {
			if incompatible(other.DOTClass, it.DOTClass) {
				return false
			}
		}
	}
	return true
}

// place puts the item on the top layer, or on a new layer above it, keeping
// the gross weight, height and load-on-top limits.
func (s *stack) place(policy palletpolicy.Policy, it Item) bool {
	if s.weight+it.WeightG > policy.MaxGrossWeightG {
		return false
	}
	top := s.layers[len(s.layers)-1]
	below := s.height() - top.height()
	if below+max(top.height(), it.HeightMM) <= policy.MaxHeightMM &&
		s.bears(len(s.layers)-1, it.WeightG) && top.fit(policy, it) {
		s.weight += it.WeightG
		return true
	}
	if s.height()+it.HeightMM > policy.MaxHeightMM || !s.bears(len(s.layers), it.WeightG) {
		return false
	}
	next := &layer{}
	next.fit(policy, it)
	s.layers = append(s.layers, next)
	s.weight += it.WeightG
	return true
}

// bears reports whether each of the first n layers still carries everything
// above it once extra grams are added on top of them.
func (s *stack) bears(n, extra int) bool {
	above := extra
	for i := len(s.layers) - 1; i >= 0; i-- {
		if i < n && above > s.layers[i].capacity() {
			return false
		}
		above += s.layers[i].weight()
	}
	return true
}

func (s *stack) height() int {
	total := 0
	for _, l := range s.layers {
		total += l.height()
	}
	return total
}

func (s *stack) pallet() Pallet {
	p := Pallet{StopSequence: s.stop, HeightMM: s.height(), WeightG: s.weight}
	for _, l := range s.layers {
		for _, it := range l.items {
			p.PackageIDs = append(p.PackageIDs, it.PackageID)
			if !it.Classified {
				p.Unclassified = append(p.Unclassified, it.PackageID)
			}
		}
	}
	slices.Sort(p.Unclassified)
	return p
}

func (l *layer) height() int {
	h := 0
	for _, it := range l.items {
		h = max(h, it.HeightMM)
	}
	return h
}

func (l *layer) weight() int {
	w := 0
	for _, it := range l.items {
		w += it.WeightG
	}
	return w
}

// capacity is what may rest on the layer: the sum over its tallest units (a
// shorter one touches nothing above). One unit that bears nothing makes the
// whole layer a top layer, because where the weight above lands is unknown.
func (l *layer) capacity() int {
	h, total := l.height(), 0
	for _, it := range l.items {
		if it.MaxLoadOnTopG == 0 {
			return 0
		}
		if it.HeightMM == h {
			total += it.MaxLoadOnTopG
		}
	}
	return total
}

// fit adds the item to the layer's footprint, turning it in the horizontal
// plane only; false when there is no room.
func (l *layer) fit(policy palletpolicy.Policy, it Item) bool {
	long, short := max(it.LengthMM, it.WidthMM), min(it.LengthMM, it.WidthMM)
	turns := [2][2]int{{long, short}, {short, long}} // along length, along width
	for i := range l.shelves {
		for _, t := range turns {
			if t[0] <= policy.BaseLengthMM-l.shelves[i].used && t[1] <= l.shelves[i].depth {
				l.shelves[i].used += t[0]
				l.items = append(l.items, it)
				return true
			}
		}
	}
	y := 0
	if n := len(l.shelves); n > 0 {
		y = l.shelves[n-1].y + l.shelves[n-1].depth
	}
	// A new shelf takes the shallowest turn that fits.
	for _, t := range turns {
		if t[0] <= policy.BaseLengthMM && t[1] <= policy.BaseWidthMM-y {
			l.shelves = append(l.shelves, shelf{y: y, depth: t[1], used: t[0]})
			l.items = append(l.items, it)
			return true
		}
	}
	return false
}
