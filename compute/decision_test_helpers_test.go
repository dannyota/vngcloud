package compute

import (
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

func newDecisionServerTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		copy := r.Clone(r.Context())
		copy.URL.Path = strings.TrimPrefix(copy.URL.Path, "/vserver/iam-vserver-gateway")
		handler.ServeHTTP(w, copy)
	}))
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	return New(cfg)
}

func decisionMissingBody(id string) string {
	return `{"message":"` + strings.Repeat("x", 45) + ` ` + id + ` not found"}`
}
