package events

import (
	"context"

	"github.com/claudioed/outbound-shipping/internal/application/outbox"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
)

// EntityDespatchAdvice is the `type` entity segment of the despatch advice.
const EntityDespatchAdvice = "despatchadvice"

type despatchLine struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

type despatchUnit struct {
	SSCC          string         `json:"sscc"`
	PackageID     string         `json:"package_id"`
	SourceOrderID string         `json:"source_order_id"`
	Lines         []despatchLine `json:"lines"`
}

type despatchAdviceIssuedData struct {
	LoadID        string         `json:"load_id"`
	SiteID        string         `json:"site_id"`
	ReceiverGLN   string         `json:"receiver_gln"`
	TrailerID     string         `json:"trailer_id"`
	DepartedAt    string         `json:"departed_at"`
	ShippingUnits []despatchUnit `json:"shipping_units"`
	Version       int64          `json:"version"`
}

// EncodeDespatchEvent maps one DespatchAdviceIssued to its outbox messages.
// The aggregate is (load, receiver), so subject and key are
// "<load_id>:<receiver_gln>".
func EncodeDespatchEvent(id string, e despatchadvice.Issued) ([]outbox.Message, error) {
	units := make([]despatchUnit, 0, len(e.Units))
	for _, u := range e.Units {
		lines := make([]despatchLine, 0, len(u.Lines))
		for _, l := range u.Lines {
			lines = append(lines, despatchLine{SKU: l.SKU, Quantity: l.Quantity})
		}
		units = append(units, despatchUnit{SSCC: u.SSCC, PackageID: string(u.PackageID), SourceOrderID: u.SourceOrderID, Lines: lines})
	}
	data := despatchAdviceIssuedData{
		LoadID: string(e.LoadID), SiteID: string(e.Site), ReceiverGLN: e.ReceiverGLN,
		TrailerID: string(e.TrailerID), DepartedAt: ts(e.DepartedAt),
		ShippingUnits: units, Version: e.Version,
	}
	subject := string(e.LoadID) + ":" + e.ReceiverGLN
	return encodeBoth(id, EntityDespatchAdvice, "DespatchAdviceIssued", subject, e.At, data)
}

// PublishDespatchEvents enqueues the facts a DespatchAdvice raised.
func (s *Sink) PublishDespatchEvents(ctx context.Context, evs ...despatchadvice.Issued) error {
	return s.publish(ctx, len(evs), func(i int) ([]outbox.Message, error) {
		return EncodeDespatchEvent(s.id(), evs[i])
	})
}
