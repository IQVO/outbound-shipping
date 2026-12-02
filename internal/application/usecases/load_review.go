package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/loadreview"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

// ErrReviewNotWired is returned by AuditLoad and ClosureChecklist when the
// Queries was built without the appointment copy reader: a configuration
// error of the composition root, never a user error.
var ErrReviewNotWired = errors.New("usecases: Queries.Appointments is not wired; the load review reads need the appointment copy")

// reviewPageSize is the page the review reads use to walk a load's packages.
const reviewPageSize = MaxPageLimit

// AuditLoad is the pre-departure consistency audit (YF-39, L2): it gathers
// the load's facts from the LOCAL copies (the load, its packages, its bill of
// lading when one exists and the appointment copy naming the carrier) and
// hands them to the pure loadreview.AuditLoad. It reads only; it never
// changes the load, raises an event or calls a sibling context. The three
// reads are not one snapshot: a departure landing between them can show a
// load as CLOSED with its bill already issued, and the next call is exact.
func (uc *Queries) AuditLoad(ctx context.Context, id shared.LoadID) (loadreview.Audit, error) {
	f, err := uc.reviewFacts(ctx, id)
	if err != nil {
		return loadreview.Audit{}, err
	}
	return loadreview.AuditLoad(f), nil
}

// ClosureChecklist is the closure checklist (YF-40, L1): what the load still
// lacks to be closed out, from the same gathered facts and the pure
// loadreview.ClosureChecklist.
func (uc *Queries) ClosureChecklist(ctx context.Context, id shared.LoadID) (loadreview.Checklist, error) {
	f, err := uc.reviewFacts(ctx, id)
	if err != nil {
		return loadreview.Checklist{}, err
	}
	return loadreview.ClosureChecklist(f), nil
}

// reviewFacts reads everything one review needs.
func (uc *Queries) reviewFacts(ctx context.Context, id shared.LoadID) (loadreview.Facts, error) {
	if uc.Appointments == nil {
		return loadreview.Facts{}, ErrReviewNotWired
	}
	load, err := uc.Loads.Get(ctx, id)
	if err != nil {
		return loadreview.Facts{}, err
	}
	f := loadreview.Facts{Load: loadFacts(load)}
	if f.Packages, err = uc.packageFacts(ctx, id); err != nil {
		return loadreview.Facts{}, err
	}
	if f.Bol, err = uc.bolFacts(ctx, id); err != nil {
		return loadreview.Facts{}, err
	}
	if f.Appointment, err = uc.appointmentFacts(ctx, load.Appointment()); err != nil {
		return loadreview.Facts{}, err
	}
	return f, nil
}

func loadFacts(l *outboundload.OutboundLoad) loadreview.LoadFacts {
	shorts := l.ShortShips()
	ids := make([]shared.PackageID, 0, len(shorts))
	for _, s := range shorts {
		ids = append(ids, s.PackageID)
	}
	return loadreview.LoadFacts{
		ID: l.ID(), State: l.State(), Door: l.Door(), Trailer: l.Trailer(),
		Appointment: l.Appointment(), PackageCount: l.PackageCount(), ShortShips: ids,
	}
}

// packageFacts pages through every package of the load.
func (uc *Queries) packageFacts(ctx context.Context, load shared.LoadID) ([]loadreview.PackageFacts, error) {
	var out []loadreview.PackageFacts
	after := shared.PackageID("")
	for {
		page, err := uc.Pkgs.ListByLoad(ctx, load, repository.PackageFilter{}, after, reviewPageSize)
		if err != nil {
			return nil, err
		}
		for _, p := range page {
			out = append(out, loadreview.PackageFacts{ID: p.ID(), State: p.State(), WeightG: p.WeightG()})
		}
		if len(page) < reviewPageSize {
			return out, nil
		}
		after = page[len(page)-1].ID()
	}
}

// bolFacts returns the load's bill of lading, nil while none exists.
func (uc *Queries) bolFacts(ctx context.Context, load shared.LoadID) (*loadreview.BolFacts, error) {
	b, err := uc.Bols.GetByLoad(ctx, load)
	if err != nil {
		if errors.Is(err, repository.ErrBolNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &loadreview.BolFacts{
		Number: b.BolNumber(), State: b.State(), Carrier: b.Carrier(), CarrierScac: b.CarrierScac(),
		Trailer: b.TrailerID(), Seal: b.SealNumber(), PackageCount: b.PackageCount(),
		TotalWeightG: b.TotalWeightG(), IssuedAt: b.IssuedAt(),
	}, nil
}

// appointmentFacts returns the copy of the load's appointment, nil when the
// load names none or the copy never saw it.
func (uc *Queries) appointmentFacts(ctx context.Context, id shared.AppointmentID) (*loadreview.AppointmentFacts, error) {
	if id == "" {
		return nil, nil
	}
	a, ok, err := uc.Appointments.Get(ctx, id)
	if err != nil || !ok {
		return nil, err
	}
	return &loadreview.AppointmentFacts{ID: a.AppointmentID, Carrier: a.Carrier, CarrierScac: a.CarrierScac}, nil
}
