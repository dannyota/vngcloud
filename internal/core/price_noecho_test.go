package core

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckMaxPriceDoesNotEchoInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		value  float64
		canary string
	}{
		{"negative", -12345, "12345"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckMaxPrice("test operation", tc.value)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if strings.Contains(err.Error(), tc.canary) {
				t.Fatalf("error contains rejected input: %v", err)
			}
		})
	}
}

func TestProfileValidationDoesNotEchoInput(t *testing.T) {
	for _, profile := range []string{"canary98765"} {
		err := checkProfileExists(profile, nil, nil)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig: %v", err)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), profile) {
				t.Fatalf("error contains input: %v", e)
			}
		}
	}
}

func TestSelectedProfileCredentialsDoNotEchoInput(t *testing.T) {
	for _, key := range []string{envAccessToken, envClientID, envClientSecret, envRootEmail, envUsername, envPassword, envTOTPSecret} {
		t.Setenv(key, "")
	}
	for _, tc := range []struct {
		name     string
		explicit bool
		fields   map[string]string
	}{
		{"partial-iam", true, map[string]string{"username": "user"}},
		{"partial-service-account", true, map[string]string{"client_id": "id"}},
		{"missing-explicit", true, nil},
		{"missing-default", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := resolveCredentials(&clientConfig{}, tc.explicit, "canary98765", tc.fields)
			if !errors.Is(err, ErrNoCredentials) {
				t.Fatalf("expected ErrNoCredentials: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), "canary98765") {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
