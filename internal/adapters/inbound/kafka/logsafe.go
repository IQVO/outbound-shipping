package kafka

import (
	"errors"
	"strings"

	"github.com/claudioed/outbound-shipping/internal/application/errdesc"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line.

// sanitizeLog strips CR and LF from s before it is logged.
func sanitizeLog(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
}

// describeErr is err's text for a log line or a span ("" for a nil error),
// without the payload values that domain, Postgres, JSON and time errors
// quote. The full cause goes only to the dead letter's x-dlq-error.
func describeErr(err error) string {
	if errors.Is(err, usecases.ErrInvalidEvent) {
		return usecases.ErrInvalidEvent.Error()
	}
	return sanitizeLog(errdesc.Describe(err))
}
