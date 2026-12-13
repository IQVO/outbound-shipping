//go:build integration

package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/outbound-shipping/internal/testing/kafkatest"
	"github.com/claudioed/outbound-shipping/internal/testing/pgtest"
)

// TestE2EAppointmentBookedBeforeTheLoadGivesItsDoor drives the binary as
// wire() builds it: a DockAppointmentBooked that arrives before any load of
// its cpt is only kept in the Postgres copy; the first PackageManifested of
// that cutoff then plans the load WITH the appointment's door (ADR 0016).
// It fails if the composition root does not hand ExpectPackage the
// appointment copy. The file name sorts after the other e2e files on
// purpose: TestE2EShipConfirmJourney counts the integration topic from
// offset 0, and this test's LoadPlanned/LoadDoorAssigned must come later.
func TestE2EAppointmentBookedBeforeTheLoadGivesItsDoor(t *testing.T) {
	env, group := apiEnv(t, pgtest.URL(t))
	svc := bootAPI(t, env, group)

	tomorrow16 := time.Now().UTC().AddDate(0, 0, 1).Truncate(24 * time.Hour).Add(16 * time.Hour)
	cptStr := tomorrow16.Format(time.RFC3339)
	windowStart := tomorrow16.Add(-2 * time.Hour).Format(time.RFC3339)

	kafkatest.Produce(t, "warehouse.process-path-management.events",
		fixtureEvent("it-early-cpt-1", "/warehouse/process-path-management", typCptChanged, "SITE-7",
			`{"site_id":"SITE-7","timezone":"UTC","cutoffs":[`+
				`{"cpt_id":"cpt-1600","local_time":"16:00","days_of_week":[],"ship_method":"STDOUT-2DAY"}]}`))
	kafkatest.Produce(t, "warehouse.dock-scheduling.events",
		fixtureEvent("it-early-appt-1", "/warehouse/dock-scheduling", typAppt, "appt-early-1",
			fmt.Sprintf(`{"appointment_id":"appt-early-1","site_id":"SITE-7","direction":"OUTBOUND",`+
				`"door_code":"D-21","carrier":"Northern Freight","carrier_scac":"NFRT","cpt_id":"cpt-1600",`+
				`"window_start":%q,"window_end":%q,"version":1}`, windowStart, cptStr)))
	// This boot's fresh groups replay the shared topics' history first, so
	// wait until each has committed past this test's own fixture.
	svc.waitCommitted(t, "cpt", "warehouse.process-path-management.events",
		kafkatest.EndOffset(t, "warehouse.process-path-management.events"))
	svc.waitCommitted(t, "dock", "warehouse.dock-scheduling.events",
		kafkatest.EndOffset(t, "warehouse.dock-scheduling.events"))

	kafkatest.Produce(t, "warehouse.fulfillment.events",
		fixtureEvent("it-early-man-1", "/warehouse/fulfillment-execution", typManifested, "pkg-early-1",
			fmt.Sprintf(`{"package_id":"pkg-early-1","order_ref":"W-7001","site_id":"SITE-7",`+
				`"source_order_id":"ord-early-1","cpt":%q,"weight_g":900}`, cptStr)))

	eventually(t, 60*time.Second, "the planned load to carry the early appointment's door", func() bool {
		r := svc.call(t, "GET", "/loads?site_id=SITE-7", "", "")
		if r.status != 200 {
			return false
		}
		items, _ := r.json(t)["items"].([]any)
		for _, it := range items {
			if l, _ := it.(map[string]any); l["door_code"] == "D-21" {
				return true
			}
		}
		return false
	})
}
