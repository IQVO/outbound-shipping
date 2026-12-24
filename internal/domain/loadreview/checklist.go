package loadreview

import (
	"fmt"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/billoflading"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// The checklist item codes, in checklist order.
const (
	ItemDoorAssigned      = "door_assigned"
	ItemTrailerDocked     = "trailer_docked"
	ItemLoadingStarted    = "loading_started"
	ItemPackagesAccounted = "packages_accounted"
	ItemLoadClosed        = "load_closed"
	ItemCarrierKnown      = "carrier_known"
	ItemShipConfirmed     = "ship_confirmed"
	ItemDepartureRecorded = "departure_recorded"
	ItemBolIssued         = "bol_issued"
)

// Status is the checklist's one-word answer.
type Status string

// The statuses.
const (
	StatusOpen          Status = "open"           // at least one item unmet
	StatusComplete      Status = "complete"       // every item met
	StatusNotApplicable Status = "not_applicable" // a CANCELLED load is never closed out
)

// The documents the model does not hold, by code (NotModelled entries).
const (
	NotModelledSignedBol       = "signed_bill_of_lading"
	NotModelledProofOfDelivery = "proof_of_delivery"
)

// Fact is the fact that satisfies a checklist item: what it is, its id and a
// short human detail.
type Fact struct {
	Kind   string
	ID     string
	Detail string
}

// Item is one step of closing a load out. Fact is set exactly when the item
// is met, Missing exactly when it is not.
type Item struct {
	Order       int
	Code        string
	Description string
	Met         bool
	Fact        *Fact
	Missing     string
}

// NotModelledItem names a closure step the model has no fact for, and why.
type NotModelledItem struct {
	Code   string
	Reason string
}

// Checklist is the result of ClosureChecklist.
type Checklist struct {
	LoadID shared.LoadID
	State  outboundload.State
	Status Status
	Items  []Item
	// Unmet counts the items not met; Next is the code of the first one
	// ("" when none).
	Unmet int
	Next  string
	// Note explains a not-applicable checklist.
	Note        string
	NotModelled []NotModelledItem
}

// ClosureChecklist lists, in order, what the load still lacks to be closed
// out. It is pure and deterministic: the same facts give the same Checklist
// and the facts are not modified. "Closed out" is the model's own sequence:
// door and trailer, loading, every package accounted for, the load closed,
// the carrier known, the ship-confirm that follows the physical departure
// (ADR 0002), the departure fact and the issued bill of lading. Signed
// documents and proof of delivery are not modelled and are listed as such.
func ClosureChecklist(f Facts) Checklist {
	c := Checklist{LoadID: f.Load.ID, State: f.Load.State, NotModelled: notModelled()}
	if f.Load.State == outboundload.StateCancelled {
		c.Status = StatusNotApplicable
		c.Note = "the load is CANCELLED: it is never closed out"
		return c
	}
	c.Items = []Item{
		doorItem(f), trailerItem(f), loadingItem(f), packagesItem(f), closedItem(f),
		carrierItem(f), shipConfirmedItem(f), departureItem(f), bolItem(f),
	}
	for i := range c.Items {
		c.Items[i].Order = i + 1
		if !c.Items[i].Met {
			c.Unmet++
			if c.Next == "" {
				c.Next = c.Items[i].Code
			}
		}
	}
	c.Status = StatusOpen
	if c.Unmet == 0 {
		c.Status = StatusComplete
	}
	return c
}

func notModelled() []NotModelledItem {
	return []NotModelledItem{
		{NotModelledSignedBol, "the bill of lading carries no signature or signer: it is issued at the trailer's departure and nothing records that anyone signed it"},
		{NotModelledProofOfDelivery, "proof of delivery belongs to the last-mile contexts; outbound-shipping never learns of it"},
	}
}

// met and unmet build the two shapes of an item.
func met(code, description string, fact Fact) Item {
	return Item{Code: code, Description: description, Met: true, Fact: &fact}
}

func unmet(code, description, missing string) Item {
	return Item{Code: code, Description: description, Missing: missing}
}

// started reports whether the load has begun loading or is past it.
func started(s outboundload.State) bool {
	return s == outboundload.StateLoading || s == outboundload.StateClosed || s == outboundload.StateShipConfirmed
}

func closedOut(s outboundload.State) bool {
	return s == outboundload.StateClosed || s == outboundload.StateShipConfirmed
}

func doorItem(f Facts) Item {
	const desc = "A door is assigned to the load by a dock appointment"
	if f.Load.Door == "" {
		return unmet(ItemDoorAssigned, desc, "no door yet: a dock appointment naming the load's cpt assigns it")
	}
	fact := Fact{Kind: EvidenceLoad, ID: string(f.Load.ID), Detail: "door " + string(f.Load.Door)}
	if f.Load.Appointment != "" {
		fact = Fact{Kind: EvidenceAppointment, ID: string(f.Load.Appointment), Detail: "door " + string(f.Load.Door)}
	}
	return met(ItemDoorAssigned, desc, fact)
}

func trailerItem(f Facts) Item {
	const desc = "A trailer is docked at the door and attached to the load"
	if f.Load.Trailer == "" {
		return unmet(ItemTrailerDocked, desc, "no trailer is attached: yard-management's TrailerDocked at the load's door attaches it")
	}
	return met(ItemTrailerDocked, desc, Fact{Kind: EvidenceTrailer, ID: string(f.Load.Trailer), Detail: "docked and attached"})
}

func loadingItem(f Facts) Item {
	const desc = "Loading has started"
	if !started(f.Load.State) {
		return unmet(ItemLoadingStarted, desc, "the load is "+string(f.Load.State)+": loading starts when a trailer docks at its door")
	}
	return met(ItemLoadingStarted, desc, Fact{Kind: EvidenceLoad, ID: string(f.Load.ID), Detail: "state " + string(f.Load.State)})
}

func packagesItem(f Facts) Item {
	const desc = "Every package is loaded, shipped or short-shipped with a reason"
	if !started(f.Load.State) {
		return unmet(ItemPackagesAccounted, desc, "loading has not started")
	}
	out := count(f.Packages, shippingpackage.StateExpected, shippingpackage.StateStaged)
	if out > 0 {
		return unmet(ItemPackagesAccounted, desc, fmt.Sprintf("%d packages are still EXPECTED or STAGED", out))
	}
	onTrailer := count(f.Packages, shippingpackage.StateLoaded, shippingpackage.StateShipped)
	short := count(f.Packages, shippingpackage.StateShortShipped)
	return met(ItemPackagesAccounted, desc, Fact{
		Kind: EvidenceLoad, ID: string(f.Load.ID),
		Detail: fmt.Sprintf("%d on the trailer, %d short-shipped", onTrailer, short),
	})
}

func closedItem(f Facts) Item {
	const desc = "The load is closed"
	if !closedOut(f.Load.State) {
		return unmet(ItemLoadClosed, desc, "the load is "+string(f.Load.State)+": it closes once every package is loaded or short-shipped")
	}
	return met(ItemLoadClosed, desc, Fact{
		Kind: EvidenceLoad, ID: string(f.Load.ID),
		Detail: fmt.Sprintf("closed with %d packages loaded", f.Load.PackageCount),
	})
}

func carrierItem(f Facts) Item {
	const desc = "The carrier the bill of lading will certify is known"
	if why := carrierProblem(f); why != "" {
		return unmet(ItemCarrierKnown, desc, why)
	}
	return met(ItemCarrierKnown, desc, Fact{
		Kind: EvidenceAppointment, ID: string(f.Load.Appointment), Detail: carrierText(f.Appointment.Carrier, f.Appointment.CarrierScac),
	})
}

func shipConfirmedItem(f Facts) Item {
	const desc = "The shipment is confirmed"
	if f.Load.State != outboundload.StateShipConfirmed {
		return unmet(ItemShipConfirmed, desc, "the load is "+string(f.Load.State)+": ShipmentConfirmed is raised only from the trailer's TrailerDeparted: when it arrives for a CLOSED load, or when the load closes and finds that departure already remembered (ADR 0002, ADR 0015)")
	}
	return met(ItemShipConfirmed, desc, Fact{Kind: EvidenceLoad, ID: string(f.Load.ID), Detail: "state SHIP_CONFIRMED"})
}

func departureItem(f Facts) Item {
	const desc = "The departure is recorded: trailer, seal and instant"
	if f.Load.State != outboundload.StateShipConfirmed {
		return unmet(ItemDepartureRecorded, desc, "the trailer has not departed")
	}
	if f.Bol == nil {
		return unmet(ItemDepartureRecorded, desc, "the load is ship-confirmed but no bill of lading holds the departure's seal and instant")
	}
	return met(ItemDepartureRecorded, desc, Fact{
		Kind: EvidenceBillOfLading, ID: string(f.Bol.Number),
		Detail: fmt.Sprintf("trailer %s departed %s under seal %s", f.Bol.Trailer, f.Bol.IssuedAt.UTC().Format(time.RFC3339), f.Bol.Seal),
	})
}

func bolItem(f Facts) Item {
	const desc = "A bill of lading is issued and in force"
	if f.Load.State != outboundload.StateShipConfirmed {
		return unmet(ItemBolIssued, desc, "no bill of lading is issued before ship-confirm")
	}
	if f.Bol == nil {
		return unmet(ItemBolIssued, desc, "no bill of lading exists for the load")
	}
	if f.Bol.State != billoflading.StateIssued {
		return unmet(ItemBolIssued, desc, fmt.Sprintf("bill of lading %s is %s", f.Bol.Number, f.Bol.State))
	}
	return met(ItemBolIssued, desc, Fact{Kind: EvidenceBillOfLading, ID: string(f.Bol.Number), Detail: "state " + string(f.Bol.State)})
}
