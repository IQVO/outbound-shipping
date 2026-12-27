// Package despatchadvice holds the DespatchAdvice aggregate (ADR 0019): the
// snapshot, per load and receiver, of what left: shipment, shipping unit
// (SSCC), lines. It is issued only when every unit is fully described;
// otherwise it is INCOMPLETE, names why, and publishes nothing. It is pure.
package despatchadvice

import (
	"errors"
	"slices"
	"time"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// Status is the advice's state.
type Status string

// The two states: INCOMPLETE -> ISSUED, and ISSUED never changes.
const (
	StatusIssued     Status = "ISSUED"
	StatusIncomplete Status = "INCOMPLETE"
)

// The reasons a package keeps an advice incomplete.
const (
	ReasonNoSSCC  = "NO_SSCC"
	ReasonNoLines = "NO_LINES"
)

var (
	// ErrRequiredField is returned when the advice's identity is incomplete.
	ErrRequiredField = errors.New("despatchadvice: load, site, receiver, departure and time are required")
	// ErrNoShippingUnits is returned when there is no shipped package to advise.
	ErrNoShippingUnits = errors.New("despatchadvice: an advice needs at least one shipped package")
)

// Header identifies an advice and the departure it reports.
type Header struct {
	LoadID      shared.LoadID
	Site        shared.SiteID
	ReceiverGLN string
	TrailerID   shared.TrailerID
	DepartedAt  time.Time
}

// Candidate is one shipped package of the receiver, as known now.
type Candidate struct {
	PackageID     shared.PackageID
	SourceOrderID string
	SSCC          string
	Lines         []shippingpackage.Line
}

// Unit is one shipping unit of an issued advice.
type Unit struct {
	SSCC          string
	PackageID     shared.PackageID
	SourceOrderID string
	Lines         []shippingpackage.Line
}

// Gap is one package that cannot be advised yet, with why.
type Gap struct {
	PackageID shared.PackageID
	Reasons   []string
}

// Issued is the DespatchAdviceIssued domain event.
type Issued struct {
	Header
	Units   []Unit
	Version int64
	At      time.Time
}

// Advice is the aggregate root, one per (load, receiver).
type Advice struct {
	header  Header
	status  Status
	units   []Unit
	gaps    []Gap
	version int64
	events  []Issued
}

// Assemble builds the advice of one receiver at version 1: ISSUED (raising
// Issued) when every candidate has an SSCC and lines, else INCOMPLETE.
func Assemble(h Header, candidates []Candidate, at time.Time) (*Advice, error) {
	if h.LoadID == "" || h.Site == "" || h.ReceiverGLN == "" || h.DepartedAt.IsZero() || at.IsZero() {
		return nil, ErrRequiredField
	}
	if len(candidates) == 0 {
		return nil, ErrNoShippingUnits
	}
	a := &Advice{header: h, version: 1}
	a.fill(candidates, at)
	return a, nil
}

// Complete re-evaluates an INCOMPLETE advice against what is known now and
// reports whether anything changed. An ISSUED advice never changes.
func (a *Advice) Complete(candidates []Candidate, at time.Time) (bool, error) {
	if a.status == StatusIssued {
		return false, nil
	}
	if len(candidates) == 0 {
		return false, ErrNoShippingUnits
	}
	if at.IsZero() {
		return false, ErrRequiredField
	}
	if _, gaps := split(candidates); slices.EqualFunc(gaps, a.gaps, sameGap) {
		return false, nil
	}
	a.version++
	a.fill(candidates, at)
	return true, nil
}

func sameGap(a, b Gap) bool {
	return a.PackageID == b.PackageID && slices.Equal(a.Reasons, b.Reasons)
}

func (a *Advice) fill(candidates []Candidate, at time.Time) {
	units, gaps := split(candidates)
	if len(gaps) > 0 {
		a.status, a.units, a.gaps = StatusIncomplete, nil, gaps
		return
	}
	a.status, a.units, a.gaps = StatusIssued, units, nil
	a.events = append(a.events, Issued{Header: a.header, Units: slices.Clone(units), Version: a.version, At: at.UTC()})
}

func split(candidates []Candidate) (units []Unit, gaps []Gap) {
	for _, c := range candidates {
		var reasons []string
		if c.SSCC == "" {
			reasons = append(reasons, ReasonNoSSCC)
		}
		if len(c.Lines) == 0 {
			reasons = append(reasons, ReasonNoLines)
		}
		if len(reasons) > 0 {
			gaps = append(gaps, Gap{PackageID: c.PackageID, Reasons: reasons})
			continue
		}
		units = append(units, Unit{SSCC: c.SSCC, PackageID: c.PackageID, SourceOrderID: c.SourceOrderID, Lines: slices.Clone(c.Lines)})
	}
	return units, gaps
}

// RehydrateParams is the persisted state of an advice.
type RehydrateParams struct {
	Header  Header
	Status  Status
	Units   []Unit
	Gaps    []Gap
	Version int64
}

// Rehydrate rebuilds a persisted advice without re-raising events.
func Rehydrate(p RehydrateParams) (*Advice, error) {
	if p.Header.LoadID == "" || p.Header.ReceiverGLN == "" || p.Version < 1 ||
		(p.Status != StatusIssued && p.Status != StatusIncomplete) {
		return nil, ErrRequiredField
	}
	return &Advice{header: p.Header, status: p.Status, units: slices.Clone(p.Units), gaps: slices.Clone(p.Gaps), version: p.Version}, nil
}

// Header returns the advice's identity and departure.
func (a *Advice) Header() Header { return a.header }

// Status returns ISSUED or INCOMPLETE.
func (a *Advice) Status() Status { return a.status }

// Units returns the shipping units (empty while INCOMPLETE).
func (a *Advice) Units() []Unit { return slices.Clone(a.units) }

// Gaps returns why the advice is incomplete (empty once ISSUED).
func (a *Advice) Gaps() []Gap { return slices.Clone(a.gaps) }

// Version returns the aggregate version.
func (a *Advice) Version() int64 { return a.version }

// PullEvents returns the recorded events once.
func (a *Advice) PullEvents() []Issued {
	out := a.events
	a.events = nil
	return out
}
