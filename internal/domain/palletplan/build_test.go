package palletplan

import (
	"slices"
	"strings"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/domain/palletpolicy"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

var policy = palletpolicy.Policy{
	Site: "SITE-1", BaseLengthMM: 1000, BaseWidthMM: 600, MaxHeightMM: 900,
	MaxGrossWeightG: 1000, PalletTareG: 100,
}

// box is a classified 500x300x300 unit that bears capacity grams.
func box(id string, weight, capacity int) Item {
	return Item{PackageID: shared.PackageID(id), LengthMM: 500, WidthMM: 300, HeightMM: 300, WeightG: weight, MaxLoadOnTopG: capacity, Classified: true}
}

// layout renders pallets as "stop:height:weight:ids" lines.
func layout(pallets []Pallet) []string {
	var out []string
	for _, p := range pallets {
		ids := make([]string, len(p.PackageIDs))
		for i, id := range p.PackageIDs {
			ids[i] = string(id)
		}
		out = append(out, strings.Join([]string{itoa(p.Sequence), itoa(p.StopSequence), itoa(p.HeightMM), itoa(p.WeightG), strings.Join(ids, "+")}, ":"))
	}
	return out
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + itoa(n%10)
}

func assertLayout(t *testing.T, p palletpolicy.Policy, items []Item, want ...string) {
	t.Helper()
	pallets, unplaced := Build(p, items)
	if got := layout(pallets); !slices.Equal(got, want) || len(unplaced) != 0 {
		t.Fatalf("got %v unplaced %v, want %v", got, unplaced, want)
	}
}

func TestNothingOnTopKeepsOneLayer(t *testing.T) {
	// Four footprints fill a 1000x600 layer; the fifth starts a pallet.
	items := []Item{box("a", 10, 0), box("b", 10, 0), box("c", 10, 0), box("d", 10, 0), box("e", 10, 0)}
	assertLayout(t, policy, items, "1:1:300:140:a+b+c+d", "2:1:300:110:e")
}

func TestLoadOnTopIsTheSumOfTheCapacitiesBelow(t *testing.T) {
	var items []Item
	// Four bear 10 g each (40 g); the layer above weighs exactly 40 g.
	for _, id := range []string{"a", "b", "c", "d"} {
		items = append(items, box(id, 100, 10))
	}
	items = append(items, box("y", 40, 0), box("z", 1, 0))
	assertLayout(t, policy, items, "1:1:600:540:a+b+c+d+y", "2:1:300:101:z")
}

func TestEveryLayerBearsEverythingAboveIt(t *testing.T) {
	p := policy
	p.BaseLengthMM, p.BaseWidthMM = 500, 300
	// The bottom bears 90: the middle (50) and one more of 40, not 41.
	assertLayout(t, p, []Item{box("a", 100, 90), box("b", 50, 100), box("c", 40, 0)}, "1:1:900:290:a+b+c")
	assertLayout(t, p, []Item{box("a", 100, 90), box("b", 50, 100), box("c", 41, 0)},
		"1:1:600:250:a+b", "2:1:300:141:c")
}

func TestAShorterUnitSupportsNothing(t *testing.T) {
	short := box("b", 90, 500)
	short.HeightMM = 200
	p := policy
	p.BaseWidthMM = 300 // one shelf: a and b side by side
	// Only the tall unit (bears 10) carries: 11 g cannot go on top.
	assertLayout(t, p, []Item{box("a", 100, 10), short, box("c", 11, 1)}, "1:1:300:290:a+b", "2:1:300:111:c")
}

func TestGrossWeightAndHeightLimits(t *testing.T) {
	p := policy
	p.BaseLengthMM, p.BaseWidthMM = 500, 300
	// 100 tare + 500 + 400 = 1000 fits exactly; one gram more does not.
	assertLayout(t, p, []Item{box("a", 500, 1000), box("b", 400, 1000)}, "1:1:600:1000:a+b")
	assertLayout(t, p, []Item{box("a", 500, 1000), box("b", 401, 1000)}, "1:1:300:600:a", "2:1:300:501:b")
	// Three layers of 300 reach 900; the fourth starts a pallet.
	assertLayout(t, p, []Item{box("a", 4, 99), box("b", 3, 99), box("c", 2, 99), box("d", 1, 99)},
		"1:1:900:109:a+b+c", "2:1:300:101:d")
}

func TestUnplacedReasons(t *testing.T) {
	noDims := Item{PackageID: "n", WeightG: 1}
	wide := box("w", 1, 0)
	wide.LengthMM, wide.WidthMM = 700, 700
	long := box("l", 1, 0)
	long.LengthMM = 1001
	tall := box("t", 1, 0)
	tall.HeightMM = 901
	heavy := box("h", 901, 0)
	turned := box("r", 900, 0)
	turned.LengthMM, turned.WidthMM, turned.HeightMM = 600, 1000, 900

	pallets, unplaced := Build(policy, []Item{wide, tall, noDims, heavy, long, turned})
	want := []Unplaced{{"h", ReasonTooHeavy}, {"l", ReasonTooLarge}, {"n", ReasonNoDimensions}, {"t", ReasonTooLarge}, {"w", ReasonTooLarge}}
	if !slices.Equal(unplaced, want) {
		t.Fatalf("unplaced = %v", unplaced)
	}
	if got := layout(pallets); !slices.Equal(got, []string{"1:1:900:1000:r"}) {
		t.Fatalf("pallets = %v", got)
	}
}

func TestGroupsNeverMix(t *testing.T) {
	ambientDefault := box("a", 9, 0)
	ambientNamed := box("b", 8, 0)
	ambientNamed.TemperatureClass = "Ambient"
	frozen := box("c", 7, 0)
	frozen.TemperatureClass = "Frozen"
	receiver := box("d", 6, 0)
	receiver.Receiver = "4012345000009"
	oxidiser := box("e", 5, 0)
	oxidiser.DOTClass = 5
	flammable := box("f", 4, 0)
	flammable.DOTClass = 3

	// a, b and e share; frozen, the receiver and the flammable do not.
	assertLayout(t, policy, []Item{ambientDefault, ambientNamed, frozen, receiver, oxidiser, flammable},
		"1:1:300:122:a+b+e", "2:1:300:107:c", "3:1:300:106:d", "4:1:300:104:f")
}

func TestPalletsLoadInReverseStopOrderHeaviestFirst(t *testing.T) {
	one, none, two, twoHeavy := box("a", 5, 0), box("b", 6, 0), box("c", 1, 0), box("d", 50, 0)
	one.Stop, two.Stop, twoHeavy.Stop = 1, 2, 2
	two.Receiver = "other"
	// No stop is stop 1.
	assertLayout(t, policy, []Item{one, none, two, twoHeavy}, "1:2:300:150:d", "2:2:300:101:c", "3:1:300:111:b+a")
}

func TestUnclassifiedUnitsAreFlagged(t *testing.T) {
	general := box("b", 1, 0)
	general.Classified = false
	pallets, _ := Build(policy, []Item{box("a", 2, 0), general})
	if len(pallets) != 1 || !slices.Equal(pallets[0].Unclassified, []shared.PackageID{"b"}) {
		t.Fatalf("pallets = %+v", pallets)
	}
}

func TestLayersTurnUnitsHorizontally(t *testing.T) {
	p := policy
	p.BaseLengthMM, p.BaseWidthMM = 300, 1000
	// A 500x300 unit fits a 300 mm long base only turned; two rows of 500.
	assertLayout(t, p, []Item{box("a", 2, 0), box("b", 1, 0)}, "1:1:300:103:a+b")
}

func TestOneMillimetreUnitsHaveDimensions(t *testing.T) {
	tiny := box("a", 1, 0)
	tiny.LengthMM, tiny.WidthMM, tiny.HeightMM = 1, 1, 1
	assertLayout(t, policy, []Item{tiny}, "1:1:1:101:a")
	for name, edit := range map[string]func(*Item){
		"length": func(i *Item) { i.LengthMM = 0 },
		"width":  func(i *Item) { i.WidthMM = 0 },
		"height": func(i *Item) { i.HeightMM = 0 },
	} {
		it := tiny
		edit(&it)
		if _, unplaced := Build(policy, []Item{it}); len(unplaced) != 1 || unplaced[0].Reason != ReasonNoDimensions {
			t.Errorf("%s: unplaced = %v", name, unplaced)
		}
	}
}

// A taller unit joining the top layer raises it: the height limit counts the
// layers below plus the raised layer.
func TestATallerUnitRaisesTheTopLayerWithinTheHeightLimit(t *testing.T) {
	p := policy
	p.BaseWidthMM = 300 // one shelf of two
	bottom1, bottom2 := box("a", 90, 500), box("b", 80, 500)
	low, tall := box("c", 2, 1), box("d", 1, 1)
	low.HeightMM, tall.HeightMM = 100, 600
	// 300 below + 600 = 900 is the limit exactly.
	assertLayout(t, p, []Item{bottom1, bottom2, low, tall}, "1:1:900:273:a+b+c+d")
	tall.HeightMM = 601
	assertLayout(t, p, []Item{bottom1, bottom2, low, tall}, "1:1:400:272:a+b+c", "2:1:601:101:d")
}

// Each new shelf starts below the previous ones.
func TestShelvesDoNotOverlap(t *testing.T) {
	p := policy
	p.BaseLengthMM, p.BaseWidthMM = 500, 900
	items := []Item{box("a", 4, 0), box("b", 3, 0), box("c", 2, 0), box("d", 1, 0)}
	assertLayout(t, p, items, "1:1:300:109:a+b+c", "2:1:300:101:d")
}

// A unit deeper than a shelf never joins it: that would overhang the pallet.
func TestAShelfTakesNoDeeperUnit(t *testing.T) {
	p := policy
	p.BaseWidthMM = 300
	shallow := box("a", 2, 0)
	shallow.WidthMM = 200
	assertLayout(t, p, []Item{shallow, box("b", 1, 0)}, "1:1:300:102:a", "2:1:300:101:b")
}
