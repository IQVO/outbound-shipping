package palletpolicy

import (
	"errors"
	"testing"
)

func valid() Policy {
	return Policy{Site: "SITE-1", BaseLengthMM: 1200, BaseWidthMM: 1000, MaxHeightMM: 1600, MaxGrossWeightG: 900_000, PalletTareG: 25_000}
}

func TestNewAcceptsTheBounds(t *testing.T) {
	p := valid()
	p.BaseLengthMM, p.BaseWidthMM, p.MaxHeightMM = 1, MaxDimensionMM, 1
	p.PalletTareG, p.MaxGrossWeightG, p.DefaultMaxLoadOnTopG = 0, 1, MaxWeightG
	if got, err := New(p); err != nil || got != p {
		t.Fatalf("New = %+v, %v", got, err)
	}
	p.MaxGrossWeightG, p.DefaultMaxLoadOnTopG = MaxWeightG, 0
	if _, err := New(p); err != nil {
		t.Fatal(err)
	}
}

func TestNewRefusesOutOfBounds(t *testing.T) {
	for name, edit := range map[string]func(*Policy){
		"site":          func(p *Policy) { p.Site = "" },
		"length":        func(p *Policy) { p.BaseLengthMM = 0 },
		"width":         func(p *Policy) { p.BaseWidthMM = MaxDimensionMM + 1 },
		"height":        func(p *Policy) { p.MaxHeightMM = 0 },
		"tare":          func(p *Policy) { p.PalletTareG = -1 },
		"gross at tare": func(p *Policy) { p.MaxGrossWeightG = p.PalletTareG },
		"gross too big": func(p *Policy) { p.MaxGrossWeightG = MaxWeightG + 1 },
		"default":       func(p *Policy) { p.DefaultMaxLoadOnTopG = -1 },
		"default big":   func(p *Policy) { p.DefaultMaxLoadOnTopG = MaxWeightG + 1 },
	} {
		p := valid()
		edit(&p)
		if _, err := New(p); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
