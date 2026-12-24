package kafka

import (
	"context"
	"errors"
	"testing"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// The producer's own Rescheduled and Cancelled examples, dispatched through
// the real handler map after a booking of the same appointment, update the
// copy (the extra producer fields are ignored); a re-delivery is claimed
// once.
func TestDockRescheduleAndCancelExamplesUpdateTheCopy(t *testing.T) {
	ctx := context.Background()
	rig := newContractRig(t)
	resched := pinnedEvent(t, dockPin, dockIntegrationChannel, TypeDockAppointmentRescheduled)
	d := rescheduledExample(t, resched)
	if _, err := rig.appts.Save(ctx, repository.Appointment{AppointmentID: shared.AppointmentID(d.AppointmentID),
		Site: shared.SiteID(d.SiteID), Direction: "OUTBOUND", DoorCode: "OLD", CptID: "cpt-1", Version: d.Version - 1}); err != nil {
		t.Fatal(err)
	}
	if err := dispatch(t, rig.dock, "dock", DockTopic, rawEvent(t, nil, resched)); err != nil {
		t.Fatalf("dispatch Rescheduled: %v", err)
	}
	got, _, _ := rig.appts.Get(ctx, shared.AppointmentID(d.AppointmentID))
	if string(got.DoorCode) != d.DoorCode || got.Version != d.Version {
		t.Fatalf("copy after Rescheduled = %+v, want door %s v%d", got, d.DoorCode, d.Version)
	}

	cancel := pinnedEvent(t, dockPin, dockIntegrationChannel, TypeDockAppointmentCancelled)
	cancelledExample(t, cancel)
	// The example's version equals the reschedule's: bump it so it is newer.
	bump := func(p map[string]any) map[string]any {
		p = withID("e1e2e3e4-1111-4aaa-9bbb-cancel000001")(p)
		data := p["data"].(map[string]any)
		data["version"] = d.Version + 1
		data["reason"] = "DOOR_RETIRED" // free text, not an enum
		return p
	}
	if err := dispatch(t, rig.dock, "dock", DockTopic, rawEvent(t, bump, cancel)); err != nil {
		t.Fatalf("dispatch Cancelled: %v", err)
	}
	if ap, ok, _ := rig.appts.LatestLiveOutboundForCpt(ctx, shared.SiteID(d.SiteID), "cpt-1", got.WindowStart, got.WindowEnd); ok {
		t.Fatalf("a cancelled copy is still found: %+v", ap)
	}
}

func rescheduledExample(t *testing.T, e ce.Event) dockAppointmentRescheduledData {
	t.Helper()
	var d dockAppointmentRescheduledData
	if err := e.DataAs(&d); err != nil {
		t.Fatal(err)
	}
	if d.AppointmentID == "" || d.DoorCode == "" || d.WindowStart == "" || d.WindowEnd == "" || d.Version < 2 {
		t.Fatalf("the producer's Rescheduled example leaves an acted-on field empty: %+v", d)
	}
	return d
}

func cancelledExample(t *testing.T, e ce.Event) {
	t.Helper()
	var d dockAppointmentCancelledData
	if err := e.DataAs(&d); err != nil {
		t.Fatal(err)
	}
	if d.AppointmentID == "" || d.Reason == "" || d.Version < 1 {
		t.Fatalf("the producer's Cancelled example leaves an acted-on field empty: %+v", d)
	}
}

// A Rescheduled or Cancelled whose data can never be applied is poison for
// the DLQ path, like every other handled type.
func TestDockRescheduleAndCancelUnappliablePayloadsArePoison(t *testing.T) {
	rig := newContractRig(t)
	for _, tc := range []struct{ name, eventType, id string }{
		{"rescheduled", TypeDockAppointmentRescheduled, "d1d2d3d4-8888-4aaa-9bbb-poisonresch1"},
		{"cancelled", TypeDockAppointmentCancelled, "d1d2d3d4-8888-4aaa-9bbb-poisoncance1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			golden := pinnedEvent(t, dockPin, dockIntegrationChannel, tc.eventType)
			breakData := func(p map[string]any) map[string]any {
				p = withID(tc.id)(p)
				p["data"] = map[string]any{"appointment_id": 123, "version": "two"}
				return p
			}
			c := &Consumer{Name: "dock", Topic: DockTopic, Handlers: rig.dock, Logger: discardLogger(),
				DLQ: &recordingDLQ{}, DeadLetterInvalid: true}
			if err := c.HandleMessage(context.Background(), rawEvent(t, breakData, golden)); !errors.Is(err, errPoison) {
				t.Fatalf("an unappliable %s must surface errPoison, got %v", tc.name, err)
			}
		})
	}
}
