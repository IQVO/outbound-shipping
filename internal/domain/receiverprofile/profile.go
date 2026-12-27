// Package receiverprofile holds what this context knows about a receiver: the
// ReceiverProfile keyed by its GLN, and the ShippingInstruction that names the
// receiver of one source order (ADR 0019). No name, address or contact data
// is ever held. It is pure.
package receiverprofile

import (
	"errors"

	"github.com/claudioed/outbound-shipping/internal/domain/shared/gs1"
)

// LabelGS1128SSCC is the one label format v1 knows.
const LabelGS1128SSCC = "GS1_128_SSCC"

// The invariant errors. An invalid GLN is gs1.ErrInvalidGLN.
var (
	ErrInvalidLabelFormat = errors.New("receiverprofile: labelFormat must be GS1_128_SSCC")
	ErrRequiredField      = errors.New("receiverprofile: the source order id is required")
)

// Profile states what a receiver requires.
type Profile struct {
	GLN                    string
	DespatchAdviceRequired bool
	LabelFormat            string
}

// NewProfile validates the GLN and the label format.
func NewProfile(gln string, adviceRequired bool, labelFormat string) (Profile, error) {
	g, err := gs1.ParseGLN(gln)
	if err != nil {
		return Profile{}, err
	}
	if labelFormat != LabelGS1128SSCC {
		return Profile{}, ErrInvalidLabelFormat
	}
	return Profile{GLN: g.String(), DespatchAdviceRequired: adviceRequired, LabelFormat: labelFormat}, nil
}

// Instruction names the receiver of one source order.
type Instruction struct {
	SourceOrderID string
	ReceiverGLN   string
	// StopSequence is the order's typed stop on a multi-stop load (ADR 0020);
	// 0 means none was typed.
	StopSequence int
}

// MaxStopSequence bounds a typed stop sequence.
const MaxStopSequence = 9999

// ErrInvalidStopSequence: a typed stop sequence outside 1..MaxStopSequence.
var ErrInvalidStopSequence = errors.New("receiverprofile: invalid stop sequence")

// WithStop returns i with the typed stop sequence; nil leaves it absent.
func (i Instruction) WithStop(stop *int) (Instruction, error) {
	if stop == nil {
		return i, nil
	}
	if *stop < 1 || *stop > MaxStopSequence {
		return Instruction{}, ErrInvalidStopSequence
	}
	i.StopSequence = *stop
	return i, nil
}

// NewInstruction validates the order id and the GLN.
func NewInstruction(sourceOrderID, receiverGLN string) (Instruction, error) {
	if sourceOrderID == "" {
		return Instruction{}, ErrRequiredField
	}
	g, err := gs1.ParseGLN(receiverGLN)
	if err != nil {
		return Instruction{}, err
	}
	return Instruction{SourceOrderID: sourceOrderID, ReceiverGLN: g.String()}, nil
}
