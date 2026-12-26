package errdesc

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type pgLike struct{}

func (pgLike) Error() string    { return `invalid input syntax for type uuid: "secret-value"` }
func (pgLike) SQLState() string { return "22P02" }

func TestDescribeNeverQuotesInput(t *testing.T) {
	var n struct {
		V int8 `json:"v"`
	}
	typeErr := json.Unmarshal([]byte(`{"v":987654321}`), &n)
	syntaxErr := json.Unmarshal([]byte(`{"v":secret`), &n)
	_, timeErr := time.Parse(time.RFC3339, "secret-value")

	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"nil":      {nil, ""},
		"postgres": {fmt.Errorf("save: %w", pgLike{}), "postgres error SQLSTATE 22P02"},
		"type":     {typeErr, "field v: cannot decode JSON number"},
		"syntax":   {syntaxErr, "invalid JSON"},
		"time":     {timeErr, "invalid timestamp"},
		"other":    {errors.New("a\r\nb"), "ab"},
	} {
		got := Describe(tc.err)
		if got != tc.want || strings.Contains(got, "secret") || strings.Contains(got, "987654321") {
			t.Errorf("%s: Describe = %q, want %q", name, got, tc.want)
		}
	}
}
