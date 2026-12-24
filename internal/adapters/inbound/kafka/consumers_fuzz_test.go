package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// The six consumers run their REAL handler maps over the in-memory ports (the rig the contract tests
// use), so a payload reaches the use case and its domain guards, not just the decoder. The memory
// ports never fail, so every outcome of HandleMessage is a deterministic one (not a CloudEvent, an
// unknown type, a payload the use case refuses) and the consumer contract (consumer.go) is that
// those are logged and returned as nil: a non-nil error would retry a poison message until the
// attempt cap, a panic would kill the process.

// fuzzedConsumers returns one Consumer per handler map of a fresh rig.
func fuzzedConsumers(t *testing.T) []*Consumer {
	t.Helper()
	rig := newContractRig(t)
	maps := map[string]map[string]HandlerFunc{
		"fulfillment": rig.fulfillment, "dock": rig.dock, "yard": rig.yard,
		"cpt": rig.cpt, "layout": rig.layout, "analytics": rig.analytics,
	}
	names := make([]string, 0, len(maps))
	for name := range maps {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]*Consumer, 0, len(maps))
	for _, name := range names {
		out = append(out, &Consumer{Name: name, Topic: "fuzz", Handlers: maps[name], Logger: discardLogger()})
	}
	return out
}

// fuzzedEventTypes are every CloudEvents type the consumers dispatch on, plus one they must ignore.
// The fuzzer picks one by index so a mutated payload reaches every decode path and use case, not just
// the "unknown type" early return.
func fuzzedEventTypes(t *testing.T, consumers []*Consumer) []string {
	t.Helper()
	var types []string
	for _, c := range consumers {
		for typ := range c.Handlers {
			types = append(types, typ)
		}
	}
	slices.Sort(types)
	return append(types, "com.warehouse.wms.somebody.else.Unrelated")
}

// fuzzCloudEvent wraps data in a valid CloudEvents 1.0 structured-mode envelope.
func fuzzCloudEvent(id, typ string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ,
		"time": "2026-09-30T11:00:00Z", "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY data payload never
// panics a consumer and never makes it return an error.
func FuzzConsumersHandleEventData(f *testing.F) {
	f.Add(uint8(0), "ev-1", []byte(`{"package_id":"p1","site_id":"s1","source_order_id":"o1","cpt":"2026-09-30T15:30:00Z","weight_g":120}`))
	f.Add(uint8(1), "ev-2", []byte(`{"appointment_id":"a1","site_id":"s1","door_code":"D1","cpt_id":"c1","window_start":"x","version":-1}`))
	f.Add(uint8(2), "ev-3", []byte(`{"site_id":"s1","timezone":"Nope/Zone","cutoffs":[{"cpt_id":"c","local_time":"25:61","days_of_week":["X"]}]}`))
	f.Add(uint8(3), "ev-4", []byte(`{"trailer_id":"t","site_id":"s1","departed_at":"2026-09-30T16:00:00Z","seal_number":"S"}`))
	f.Add(uint8(4), "ev-5", []byte(`null`))
	f.Add(uint8(5), "ev-6", []byte(`[]`))
	f.Add(uint8(6), "", []byte(`{"load_id":{}}`))
	f.Add(uint8(7), "ev-8", []byte(`{"zoneId":"z","siteCode":"s","zoneCode":"c","locationCode":"l","role":"Staging"}`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id string, data []byte) {
		consumers := fuzzedConsumers(t)
		types := fuzzedEventTypes(t, consumers)
		typ := types[int(typeIdx)%len(types)]
		raw := fuzzCloudEvent(id, typ, data)
		if raw == nil {
			t.Skip()
		}
		for _, c := range consumers {
			if err := c.HandleMessage(context.Background(), raw); err != nil {
				t.Fatalf("%s consumer returned %v for never-failing ports (type %s, id %q, data %q)", c.Name, err, typ, id, data)
			}
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes at all on the topic never panic a consumer and never make
// it return an error (a non-CloudEvent is logged and skipped).
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"` + TypePackageManifested + `"}`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, c := range fuzzedConsumers(t) {
			if err := c.HandleMessage(context.Background(), raw); err != nil {
				t.Fatalf("%s consumer returned %v for raw %q", c.Name, err, raw)
			}
		}
	})
}

// FuzzConsumersDeadLetterOnlyPoison: with a dead-letter queue configured (DeadLetterInvalid, as
// newConsumer sets it) the only error HandleMessage may return is errPoison, the class the run
// loop dead-letters at once; anything else would be retried as a transient failure.
func FuzzConsumersDeadLetterOnlyPoison(f *testing.F) {
	f.Add(uint8(0), "ev-1", []byte(`{"package_id":1}`))
	f.Add(uint8(3), "ev-2", []byte(`{"trailer_id":"t"}`))
	f.Add(uint8(5), "", []byte(`{}`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id string, data []byte) {
		consumers := fuzzedConsumers(t)
		types := fuzzedEventTypes(t, consumers)
		typ := types[int(typeIdx)%len(types)]
		raw := fuzzCloudEvent(id, typ, data)
		if raw == nil {
			t.Skip()
		}
		for _, c := range consumers {
			c.DeadLetterInvalid, c.DLQ = true, nopDLQ{}
			if err := c.HandleMessage(context.Background(), raw); err != nil && !errors.Is(err, errPoison) {
				t.Fatalf("%s consumer returned %v, want nil or errPoison (type %s, id %q, data %q)", c.Name, err, typ, id, data)
			}
		}
	})
}

// nopDLQ is a dead-letter writer that is never called (HandleMessage does not write to it; the run
// loop does) and only marks the consumer as dead-lettering.
type nopDLQ struct{ DeadLetterWriter }

func (nopDLQ) Close() error { return nil }
