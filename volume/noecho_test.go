package volume

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	tests := []struct {
		name  string
		check func() error
	}{
		{"create", func() error { return checkVolumeShape("test", &CreateVolumeInput{Size: -12345}) }},
		{"resize", func() error {
			_, err := buildResizeVolumeBody("test", &ResizeVolumeInput{VolumeID: "volume", Size: 12345}, Volume{Size: 12346})
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check()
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
