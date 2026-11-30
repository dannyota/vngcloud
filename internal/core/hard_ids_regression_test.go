package core

import (
	"errors"
	"strings"
	"testing"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check func(string, string, string) error
	}{{"path", CheckPathID}, {"type", CheckTypeID}, {"date", CheckDate}} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check("op", "field", "private/value")
			if !errors.Is(err, ErrInvalidInput) || strings.Contains(err.Error(), "private/value") {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestMessageIDByteExact(t *testing.T) {
	for _, tc := range []struct {
		name, message, id string
		want              bool
	}{
		{"case", "prefix Key-1", "key-1", false},
		{"unicode", "prefix Key-1", "key-1", false},
		{"exact", "PREFIX key-1", "key-1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchMessageID(tc.message, "prefix ", "", tc.id); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}
