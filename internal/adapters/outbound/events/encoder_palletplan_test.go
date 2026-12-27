package events_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"
	"github.com/claudioed/outbound-shipping/internal/domain/palletplan"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

func TestPalletBuildPlannedPayload(t *testing.T) {
	msgs, err := events.EncodePalletPlanEvent("id-1", palletplan.Planned{
		LoadID: "load-1", Site: "SITE-1", Version: 2, At: time.Date(2026, 11, 6, 13, 0, 0, 0, time.UTC),
		Pallets:  []palletplan.Pallet{{Sequence: 1, StopSequence: 2, HeightMM: 300, WeightG: 500, PackageIDs: []shared.PackageID{"a"}, Unclassified: []shared.PackageID{"a"}}},
		Unplaced: []palletplan.Unplaced{{PackageID: "b", Reason: palletplan.ReasonTooHeavy}},
	})
	if err != nil || len(msgs) != 2 || msgs[0].Subject != "load-1" || string(msgs[0].Key) != "load-1" {
		t.Fatalf("msgs = %+v %v", msgs, err)
	}
	if msgs[0].EventType != "com.warehouse.wms.outbound-shipping.palletbuildplan.PalletBuildPlanned" ||
		msgs[0].DataSchema != "urn:warehouse:outbound-shipping:events:PalletBuildPlanned:v1" {
		t.Fatalf("type %s schema %s", msgs[0].EventType, msgs[0].DataSchema)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(msgs[0].Value, &env); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(`{"load_id":"load-1","site_id":"SITE-1","version":2,
		"pallets":[{"sequence":1,"stop_sequence":2,"height_mm":300,"weight_g":500,"package_ids":["a"]}],
		"unplaced":[{"package_id":"b","reason":"TOO_HEAVY"}]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(env.Data, want) {
		t.Fatalf("data = %v", env.Data)
	}
}
