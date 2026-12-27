package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/outbound-shipping/internal/application/ports"
	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// ReceiverLookup answers which advice-requiring receiver a package goes to.
type ReceiverLookup struct {
	Instructions ports.ShippingInstructions
	Profiles     ports.ReceiverProfiles
}

// adviceReceiver returns the receiver's GLN when the package's order has an
// instruction naming a receiver whose profile requires a despatch advice,
// else "".
func (l ReceiverLookup) adviceReceiver(ctx context.Context, p *shippingpackage.ShippingPackage) (string, error) {
	if p.SourceOrderID() == "" {
		return "", nil
	}
	in, ok, err := l.Instructions.Get(ctx, p.SourceOrderID())
	if err != nil || !ok {
		return "", err
	}
	profile, err := l.Profiles.Get(ctx, in.ReceiverGLN)
	if errors.Is(err, repository.ErrReceiverProfileNotFound) {
		return "", nil
	}
	if err != nil || !profile.DespatchAdviceRequired {
		return "", err
	}
	return profile.GLN, nil
}
