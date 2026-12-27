package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

type lineRow struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

type containerRow struct {
	Source   string  `json:"source"`
	GTIN     string  `json:"gtin"`
	LengthMM int     `json:"length_mm"`
	WidthMM  int     `json:"width_mm"`
	HeightMM int     `json:"height_mm"`
	WeightG  float64 `json:"weight_g"`
}

func toLineRows(in []shippingpackage.Line) []lineRow {
	var out []lineRow
	for _, l := range in {
		out = append(out, lineRow(l))
	}
	return out
}

func fromLineRows(in []lineRow) []shippingpackage.Line {
	var out []shippingpackage.Line
	for _, l := range in {
		out = append(out, shippingpackage.Line(l))
	}
	return out
}

// encodeContents renders the lines and container columns (NULL when unknown).
func encodeContents(p *shippingpackage.ShippingPackage) (lines, container []byte, err error) {
	if rows := toLineRows(p.Lines()); len(rows) > 0 {
		if lines, err = json.Marshal(rows); err != nil {
			return nil, nil, fmt.Errorf("encode package lines: %w", err)
		}
	}
	if c := p.Container(); c != nil {
		if container, err = json.Marshal(containerRow(*c)); err != nil {
			return nil, nil, fmt.Errorf("encode package container: %w", err)
		}
	}
	return lines, container, nil
}

func decodeContents(lines, container []byte) ([]shippingpackage.Line, *shippingpackage.Container, error) {
	var rows []lineRow
	if len(lines) > 0 {
		if err := json.Unmarshal(lines, &rows); err != nil {
			return nil, nil, fmt.Errorf("decode package lines: %w", err)
		}
	}
	var out *shippingpackage.Container
	if len(container) > 0 {
		var c containerRow
		if err := json.Unmarshal(container, &c); err != nil {
			return nil, nil, fmt.Errorf("decode package container: %w", err)
		}
		v := shippingpackage.Container(c)
		out = &v
	}
	return fromLineRows(rows), out, nil
}

// OrderShipped implements ports.OrderShipments.
func (r *PackageRepo) OrderShipped(ctx context.Context, sourceOrderID string) (bool, error) {
	var shipped bool
	err := queryFor(ctx, r.pool).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM shipping_packages WHERE source_order_id=$1 AND state='SHIPPED')`,
		sourceOrderID).Scan(&shipped)
	if err != nil {
		return false, fmt.Errorf("query order shipped: %w", err)
	}
	return shipped, nil
}
