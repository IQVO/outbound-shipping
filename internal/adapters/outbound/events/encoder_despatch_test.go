package events_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/domain/despatchadvice"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// TestDespatchAdviceOf2000UnitsFitsTheBroker: one event per load and receiver
// stays under Kafka's 1 MB default message size (ADR 0019).
func TestDespatchAdviceOf2000UnitsFitsTheBroker(t *testing.T) {
	units := make([]despatchadvice.Unit, 2000)
	for i := range units {
		units[i] = despatchadvice.Unit{
			SSCC: "140123450000000013", PackageID: shared.PackageID("pkg-3f1d2c3b-4a5e-4b7c-" + strconv.Itoa(i)),
			SourceOrderID: "ord-3f1d2c3b-4a5e-4b7c-8d9e-0a1b2c3d4e0f",
			Lines:         []shippingpackage.Line{{SKU: "sku-0001234567", Quantity: 12}},
		}
	}
	msgs, err := events.EncodeDespatchEvent("id-1", despatchadvice.Issued{
		Header: despatchadvice.Header{LoadID: "load-1", Site: "SITE-1", ReceiverGLN: "4012345000009", TrailerID: "trl-1", DepartedAt: time.Now()},
		Units:  units, Version: 1, At: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Topic != events.TopicEvents || msgs[1].Topic != events.TopicAnalytics {
		t.Fatalf("want the integration message and its analytics twin, got %d", len(msgs))
	}
	if msgs[0].Subject != "load-1:4012345000009" ||
		msgs[0].EventType != "com.warehouse.wms.outbound-shipping.despatchadvice.DespatchAdviceIssued" {
		t.Fatalf("subject/type = %s %s", msgs[0].Subject, msgs[0].EventType)
	}
	if n := len(msgs[0].Value); n > 1_000_000 {
		t.Fatalf("message is %d bytes", n)
	}
}
