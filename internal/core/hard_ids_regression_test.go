package core

import (
	"errors"
	"strings"
	"testing"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	for _, check := range []func(string, string, string) error{CheckPathID, CheckTypeID, CheckDate} {
		err := check("op", "field", "private/value")
		if !errors.Is(err, ErrInvalidInput) || strings.Contains(err.Error(), "private/value") {
			t.Errorf("unexpected error: %v", err)
		}
	}
}
