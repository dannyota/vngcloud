package monitor

import (
	"errors"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestChannelDeleteMessageIDExact(t *testing.T) {
	for _, tc := range []struct {
		message string
		found   bool
	}{
		{"Notification with id key-1 is not found", true},
		{"Notification with id key-10 is not found", false},
		{"Notification with id xkey-1 is not found", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			err := mapChannelDeleteNotFound("op", "key-1", &core.APIError{StatusCode: 400, Message: tc.message})
			if errors.Is(err, core.ErrNotFound) != tc.found {
				t.Errorf("%q: %v", tc.message, err)
			}
		})
	}
}

func TestLogProjectQuantityOverflow(t *testing.T) {
	classes := []LogProjectClass{{Name: LogProjectClassBasic, Status: LogProjectClassStatusActive, Retentions: []LogProjectRetention{{Amount: 2, MinSize: 1, PackageID: "pkg"}}}}
	_, err := buildLogProjectOrderBody("op", &CreateLogProjectInput{Name: "app", GBPerDay: int(^uint(0) >> 1)}, classes)
	if !errors.Is(err, core.ErrInvalidInput) {
		t.Fatalf("overflow: %v", err)
	}
}
