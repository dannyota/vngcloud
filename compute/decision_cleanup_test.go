package compute

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
)

func TestServerCleanupVolumeAbsenceDecision(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		absent     bool
	}{
		{"proven", `{"message":"` + strings.Repeat("x", 45) + ` volume-1 not found"}`, true},
		{"unproven", `{"message":"not found"}`, false},
		{"wrong ID", `{"message":"` + strings.Repeat("x", 45) + ` volume-2 not found"}`, false},
		{"reflected credential", `{"message":"` + strings.Repeat("x", 45) + ` volume-1 synthetic-bearer"}`, false},
		{"oversized", `{"message":"` + strings.Repeat("x", 300) + ` volume-1"}`, false},
		{"extra field", `{"message":"` + strings.Repeat("x", 45) + ` volume-1","other":1}`, false},
		{"redirect", "redirect", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.body == "redirect" {
					w.Header().Set("Location", "/other")
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(tc.body))
			}))
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			c := New(cfg)
			out, err := core.Scoped(context.Background(), "compute.DeleteServer", core.WriteScope, func(ctx context.Context) (*bool, error) {
				value := c.volumeAbsentDecision(ctx, "project-1", "volume-1")
				return &value, nil
			})
			if err != nil || out == nil || *out != tc.absent {
				t.Fatalf("out=%v err=%v", out, err)
			}
		})
	}
}
