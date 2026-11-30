package cdn

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	const canary = "CANARY98765"
	for _, tc := range []struct {
		name string
		in   UpdateWebAcceleratorInput
	}{
		{"duplicate", UpdateWebAcceleratorInput{RemoveRuleActions: []string{canary, canary}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.check("test")
			if !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), canary) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
