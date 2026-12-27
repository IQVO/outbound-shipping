package receiverprofile

import (
	"errors"
	"testing"
)

func TestWithStop(t *testing.T) {
	base := Instruction{SourceOrderID: "ord-1", ReceiverGLN: "4012345000009"}
	if got, err := base.WithStop(nil); err != nil || got != base {
		t.Fatalf("absent: %+v %v", got, err)
	}
	for _, n := range []int{1, MaxStopSequence} {
		if got, err := base.WithStop(&n); err != nil || got.StopSequence != n {
			t.Fatalf("stop %d: %+v %v", n, got, err)
		}
	}
	for _, n := range []int{0, -1, MaxStopSequence + 1} {
		if _, err := base.WithStop(&n); !errors.Is(err, ErrInvalidStopSequence) {
			t.Fatalf("stop %d: %v", n, err)
		}
	}
}
