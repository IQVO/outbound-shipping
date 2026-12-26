// Package errdesc describes an error for a log line or a span without quoting
// the data that caused it. Postgres, JSON and time-parsing errors all carry
// input values in their text.
package errdesc

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var lineBreaks = strings.NewReplacer("\r", "", "\n", "")

// Describe returns err's text with CR and LF removed, or a value-free
// description for the errors whose text quotes input. "" for nil.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	// pgconn.PgError, matched by method so the inbound adapters need no driver.
	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) {
		return "postgres error SQLSTATE " + sqlState.SQLState()
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		// Value is "number 12345" for a number out of range: keep the kind only.
		kind, _, _ := strings.Cut(typeErr.Value, " ")
		return lineBreaks.Replace("field " + typeErr.Field + ": cannot decode JSON " + kind)
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return "invalid JSON"
	}
	var timeErr *time.ParseError
	if errors.As(err, &timeErr) {
		return "invalid timestamp"
	}
	return lineBreaks.Replace(redact(err))
}

// redact rewrites the value-quoting causes whose wrapping context is worth
// keeping: number parsing and a request URL's query and userinfo.
func redact(err error) string {
	msg := err.Error()
	var numErr *strconv.NumError
	if errors.As(err, &numErr) {
		msg = strings.ReplaceAll(msg, numErr.Error(), "invalid number: "+numErr.Err.Error())
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		bare := "redacted"
		if u, parseErr := url.Parse(urlErr.URL); parseErr == nil {
			u.RawQuery, u.Fragment, u.User = "", "", nil
			bare = u.String()
		}
		msg = strings.ReplaceAll(msg, strconv.Quote(urlErr.URL), strconv.Quote(bare))
	}
	return msg
}
