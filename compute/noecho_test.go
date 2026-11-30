package compute

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   CreateServerInput
	}{
		{"root", CreateServerInput{ZoneID: "zone", RootDiskSize: -12345}},
		{"data", CreateServerInput{ZoneID: "zone", DataDiskSize: -12345}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkServerShape("test", &tc.in)
			if !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), "12345") {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
