package pricecatalog

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	tests := []struct {
		name, leak string
		check      func() error
	}{
		{"below", "12345", func() error {
			_, err := (&StorageCatalog{MinQuota: 12346, MaxQuota: 20000}).Resolve("test", "name", 12345)
			return err
		}},
		{"above", "12345", func() error {
			_, err := (&StorageCatalog{MinQuota: 1, MaxQuota: 12344}).Resolve("test", "name", 12345)
			return err
		}},
		{"region", "CANARY98765", func() error { return ValidateStorageRegion("test", "CANARY98765", "") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check()
			if !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), tc.leak) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
