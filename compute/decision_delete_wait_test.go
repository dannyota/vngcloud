package compute

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
)

func TestServerDeleteDecisionWait(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		settles bool
	}{
		{"proven absence", 404, `{"message":"` + strings.Repeat("x", 45) + ` server-1 not found"}`, true},
		{"unproven absence", 404, `{"message":"not found"}`, false},
		{"different id", 404, `{"message":"` + strings.Repeat("x", 45) + ` server-2 not found"}`, false},
		{"reflected credential", 404, `{"message":"` + strings.Repeat("x", 45) + ` server-1 synthetic-bearer"}`, false},
		{"oversized", 404, `{"message":"` + strings.Repeat("x", 300) + ` server-1"}`, false},
		{"extra field", 404, `{"message":"` + strings.Repeat("x", 45) + ` server-1","other":1}`, false},
		{"deleted", 200, `{"data":{"uuid":"server-1","status":"DELETED"}}`, true},
		{"redirect", 307, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpClient := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 307 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(httpClient), vngcloud.WithRetry(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			c := New(cfg)
			_, err = core.Scoped(context.Background(), "compute.DeleteServer", core.WriteScope, func(ctx context.Context) (*struct{}, error) {
				return &struct{}{}, c.waitServerDeleted(ctx, "compute.DeleteServer", "project-1", "server-1", nil)
			})
			if tc.settles && err != nil || !tc.settles && !errors.Is(err, ErrNotSettled) {
				t.Fatalf("settles=%v err=%v", tc.settles, err)
			}
		})
	}
}
