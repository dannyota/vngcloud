package volume

import (
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

func newDecisionVolumeTestClient(t *testing.T, handler http.Handler) *Client {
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
