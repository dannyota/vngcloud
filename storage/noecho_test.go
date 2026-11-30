package storage

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	const canary = "canary98765"
	tests := []struct {
		name  string
		check func() error
	}{
		{"policy-member", func() error { return checkPolicyDocument("test", `{"sTaTeMeNt":[]}`) }},
		{"configured-region", func() error {
			cfg, err := core.NewConfig(core.WithRegion(canary), core.WithIAMUser(&core.IAMUserAuth{RootEmail: "root@example.test", Username: "user", Password: "pass"}))
			if err != nil {
				return err
			}
			_, err = New(cfg).regionID(context.Background(), "test", "")
			return err
		}},
		{"storage-region", func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"success":true,"datas":[{"regionId":"region-1","regionName":"OTHER"}]}`))
			}))
			_, err := c.regionID(context.Background(), "test", canary)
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
				if strings.Contains(e.Error(), canary) || (tc.name == "policy-member" && strings.Contains(e.Error(), "sTaTeMeNt")) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
