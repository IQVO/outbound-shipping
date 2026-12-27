package repository

import "errors"

var (
	// ErrReceiverProfileNotFound is returned when a GLN has no profile.
	ErrReceiverProfileNotFound = errors.New("receiver profile not found")
	// ErrSSCCSerialExhausted is returned when a company prefix has no serial
	// reference left: a serial is never reused.
	ErrSSCCSerialExhausted = errors.New("the sscc serial references of this company prefix are used up")
)
