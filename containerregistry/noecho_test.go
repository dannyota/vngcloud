package containerregistry

import (
	"context"
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	canary := -12345
	tests := []struct {
		name  string
		check func() error
	}{
		{"duration", func() error {
			_, err := (*Client)(nil).CreateUser(context.Background(), &CreateUserInput{Name: "name", DurationDays: &canary, Permissions: []UserPermission{{RepositoryID: "repo", Actions: []string{"read"}}}})
			return err
		}},
		{"quota", func() error {
			_, err := (*Client)(nil).CreateRepository(context.Background(), &CreateRepositoryInput{Name: "name", QuotaLimitGB: canary})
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
