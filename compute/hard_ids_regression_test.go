package compute

import (
	"errors"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestSSHKeyDeleteMessageIDExact(t *testing.T) {
	for _, tc := range []struct {
		message string
		found   bool
	}{
		{"Cannot get ssh key with id key-1", true},
		{"Cannot get ssh key with id key-10", false},
		{"Cannot get ssh key with id xkey-1", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			err := mapSSHKeyDeleteNotFound("op", "key-1", &core.APIError{StatusCode: 400, Message: tc.message})
			if errors.Is(err, core.ErrNotFound) != tc.found {
				t.Errorf("%q: %v", tc.message, err)
			}
		})
	}
}
