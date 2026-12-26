package receiverprofile_test

import (
	"errors"
	"testing"

	"github.com/claudioed/outbound-shipping/internal/domain/receiverprofile"
	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
)

const gln = "4012345000009"

func TestNewProfile(t *testing.T) {
	p, err := receiverprofile.NewProfile(gln, true, receiverprofile.LabelGS1128SSCC)
	if err != nil || p != (receiverprofile.Profile{GLN: gln, DespatchAdviceRequired: true, LabelFormat: "GS1_128_SSCC"}) {
		t.Fatalf("profile = %+v, %v", p, err)
	}
	if _, err := receiverprofile.NewProfile("4012345000000", true, receiverprofile.LabelGS1128SSCC); !errors.Is(err, gs1.ErrInvalidGLN) {
		t.Fatalf("bad check digit: %v", err)
	}
	if _, err := receiverprofile.NewProfile(gln, false, "ZPL"); !errors.Is(err, receiverprofile.ErrInvalidLabelFormat) {
		t.Fatalf("bad format: %v", err)
	}
}

func TestNewInstruction(t *testing.T) {
	i, err := receiverprofile.NewInstruction("ord-1", gln)
	if err != nil || i != (receiverprofile.Instruction{SourceOrderID: "ord-1", ReceiverGLN: gln}) {
		t.Fatalf("instruction = %+v, %v", i, err)
	}
	if _, err := receiverprofile.NewInstruction("", gln); !errors.Is(err, receiverprofile.ErrRequiredField) {
		t.Fatalf("no order: %v", err)
	}
	if _, err := receiverprofile.NewInstruction("ord-1", "1"); !errors.Is(err, gs1.ErrInvalidGLN) {
		t.Fatalf("bad gln: %v", err)
	}
}
