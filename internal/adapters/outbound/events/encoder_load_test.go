package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/claudioed/outbound-shipping/internal/application/outbox"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
)

// requiredDataKeys reads the `data.required` list of a schema of the
// service's own AsyncAPI (components.schemas.<name>.allOf[*].properties.data).
func requiredDataKeys(t *testing.T, schema string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.FromSlash("../../../../apis/asyncapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				AllOf []struct {
					Properties struct {
						Data struct {
							Required []string `yaml:"required"`
						} `yaml:"data"`
					} `yaml:"properties"`
				} `yaml:"allOf"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, part := range doc.Components.Schemas[schema].AllOf {
		if req := part.Properties.Data.Required; len(req) > 0 {
			return req
		}
	}
	t.Fatalf("schema %s documents no data.required", schema)
	return nil
}

// The LoadDoorUnassigned encoder writes exactly the documented data keys,
// with the event's values, under the documented type, subject, key and
// dataschema on both streams.
func TestLoadDoorUnassignedEncodesTheDocumentedPayload(t *testing.T) {
	at := time.Date(2026, 11, 6, 13, 40, 0, 0, time.UTC)
	ev := outboundload.LoadDoorUnassigned{
		Header:        outboundload.Header{Load: "load-7f3a", Site: "SITE-1", Version: 3, At: at},
		CptID:         "cpt-1600",
		PreviousDoor:  "D04",
		AppointmentID: "appt-2211",
		Reason:        outboundload.UnassignAppointmentCancelled,
	}
	msgs, err := EncodeLoadEvent("3f1d2c3b-4a5e-4b7c-8d9e-0a1b2c3d4e0b", ev)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Topic != TopicEvents || msgs[1].Topic != TopicAnalytics {
		t.Fatalf("messages = %d on %v", len(msgs), msgs)
	}
	want := map[string]any{
		"load_id": "load-7f3a", "site_id": "SITE-1", "cpt_id": "cpt-1600", "previous_door_code": "D04",
		"appointment_id": "appt-2211", "reason": "APPOINTMENT_CANCELLED",
		"unassigned_at": "2026-11-06T13:40:00Z", "version": float64(3),
	}
	required := requiredDataKeys(t, "LoadDoorUnassignedEvent")
	for i, stream := range []string{"events", "analytics"} {
		checkUnassignedMessage(t, stream, msgs[i], required, want)
	}
}

func checkUnassignedMessage(t *testing.T, stream string, m outbox.Message, required []string, want map[string]any) {
	t.Helper()
	if m.EventType != "com.warehouse.wms.outbound-shipping.outboundload.LoadDoorUnassigned" ||
		m.Subject != "load-7f3a" || string(m.Key) != "load-7f3a" ||
		m.DataSchema != "urn:warehouse:outbound-shipping:"+stream+":LoadDoorUnassigned:v1" {
		t.Fatalf("%s envelope: type=%s subject=%s key=%s dataschema=%s", stream, m.EventType, m.Subject, m.Key, m.DataSchema)
	}
	var env struct {
		Type, Subject, DataSchema string
		Data                      map[string]any `json:"data"`
	}
	if err := json.Unmarshal(m.Value, &env); err != nil {
		t.Fatal(err)
	}
	if env.Type != m.EventType || env.Subject != m.Subject || env.DataSchema != m.DataSchema {
		t.Fatalf("%s CloudEvent attributes %+v disagree with the outbox row", stream, env)
	}
	keys := make([]string, 0, len(env.Data))
	for k := range env.Data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	req := slices.Sorted(slices.Values(required))
	if !slices.Equal(keys, req) {
		t.Fatalf("%s data keys %v, the AsyncAPI requires %v", stream, keys, req)
	}
	for k, v := range want {
		if env.Data[k] != v {
			t.Errorf("%s data[%s] = %v, want %v", stream, k, env.Data[k], v)
		}
	}
}
