package loadbalancer

import (
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	const canary = "CANARY98765"
	tests := []struct {
		name, leak string
		check      func() error
	}{
		{"cidr", canary, func() error { return checkAllowedCIDR("test", canary) }},
		{"cidr-host", "10.0.0.1/8", func() error { return checkAllowedCIDR("test", "10.0.0.1/8") }},
		{"listener-protocol", canary, func() error { return checkListenerCertificateFields("test", canary, []string{"cert"}, "", "") }},
		{"pool-protocol", canary, func() error { return checkPoolHTTPFields("test", canary, "/", "", "", "", "") }},
		{"scheme", canary, func() error { return checkScheme("test", canary) }},
		{"address", canary, func() error { return checkPoolMemberAddress("test", canary) }},
		{"port", "98765", func() error { return checkPoolMemberPort("test", "Port", 98765) }},
		{"max-price", "12345", func() error { return checkMaxPrice("test", -12345) }},
		{"certificate", canary, func() error {
			return checkPEMCertificateBlocks("test", "Certificate", "-----BEGIN "+canary+"-----\nYQ==\n-----END "+canary+"-----\n")
		}},
		{"key", canary, func() error {
			return checkPrivateKeyPEM("test", "-----BEGIN "+canary+"-----\nYQ==\n-----END "+canary+"-----\n")
		}},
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
