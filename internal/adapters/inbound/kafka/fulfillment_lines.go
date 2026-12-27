package kafka

import "github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"

type manifestLine struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

type manifestContainer struct {
	Source   string  `json:"source"`
	GTIN     string  `json:"gtin"`
	LengthMM int     `json:"length_mm"`
	WidthMM  int     `json:"width_mm"`
	HeightMM int     `json:"height_mm"`
	WeightG  float64 `json:"weight_g"`
}

// toLines maps the manifested lines. One unusable entry makes them ALL
// unknown: a partial list would advise a receiver of less than it gets.
func toLines(in []manifestLine) []shippingpackage.Line {
	out := make([]shippingpackage.Line, 0, len(in))
	for _, l := range in {
		if l.SKU == "" || l.Quantity < 1 {
			return nil
		}
		out = append(out, shippingpackage.Line{SKU: l.SKU, Quantity: l.Quantity})
	}
	return out
}

func toContainer(c *manifestContainer) *shippingpackage.Container {
	if c == nil {
		return nil
	}
	return &shippingpackage.Container{
		Source: c.Source, GTIN: c.GTIN, LengthMM: c.LengthMM, WidthMM: c.WidthMM,
		HeightMM: c.HeightMM, WeightG: c.WeightG,
	}
}
