package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
)

// ErrShippingInstructionsFrozen: a package of the order has shipped.
var ErrShippingInstructionsFrozen = errors.New("usecases: the order's package has shipped; its shipping instructions are frozen")

// ReceiverProfiles is PUT and GET /receiver-profiles/{gln}.
type ReceiverProfiles struct {
	Profiles ports.ReceiverProfiles
}

// Put creates or replaces a profile.
func (uc *ReceiverProfiles) Put(ctx context.Context, gln string, adviceRequired bool, labelFormat string) (receiverprofile.Profile, error) {
	p, err := receiverprofile.NewProfile(gln, adviceRequired, labelFormat)
	if err != nil {
		return receiverprofile.Profile{}, err
	}
	return p, uc.Profiles.Save(ctx, p)
}

// Get returns a profile.
func (uc *ReceiverProfiles) Get(ctx context.Context, gln string) (receiverprofile.Profile, error) {
	p, err := receiverprofile.NewProfile(gln, false, receiverprofile.LabelGS1128SSCC)
	if err != nil {
		return receiverprofile.Profile{}, err
	}
	return uc.Profiles.Get(ctx, p.GLN)
}

// PutShippingInstructions is PUT /orders/{sourceOrderId}/shipping-instructions.
// It is allowed before the order's manifest arrives.
type PutShippingInstructions struct {
	UoW          ports.UnitOfWork
	Instructions ports.ShippingInstructions
	Shipments    ports.OrderShipments
}

// Handle records the order's receiver, refusing once the order has shipped.
func (uc *PutShippingInstructions) Handle(ctx context.Context, sourceOrderID, receiverGLN string, stop *int) (receiverprofile.Instruction, error) {
	in, err := receiverprofile.NewInstruction(sourceOrderID, receiverGLN)
	if err == nil {
		in, err = in.WithStop(stop)
	}
	if err != nil {
		return receiverprofile.Instruction{}, err
	}
	err = uc.UoW.Do(ctx, func(ctx context.Context) error {
		shipped, err := uc.Shipments.OrderShipped(ctx, in.SourceOrderID)
		if err != nil {
			return err
		}
		if shipped {
			return ErrShippingInstructionsFrozen
		}
		return uc.Instructions.Save(ctx, in)
	})
	if err != nil {
		return receiverprofile.Instruction{}, err
	}
	return in, nil
}
