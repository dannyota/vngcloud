package cdn

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestRangeDateDoesNotEcho(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{{"from", "private/value", "2026-01-01"}, {"to", "2026-01-01", "private/value"}} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rangeBody("op", &Range{CDNDomains: []string{"example.test"}, From: tc.from, To: tc.to})
			if !errors.Is(err, core.ErrInvalidInput) || strings.Contains(err.Error(), "private/value") {
				t.Fatalf("error: %v", err)
			}
		})
	}
}
