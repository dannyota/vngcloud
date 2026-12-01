package network

import (
	"net/http"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

const decisionGatewayPrefix = "/vserver/iam-vserver-gateway"

func newDecisionTestClient(t *testing.T, project string, handler http.Handler) *Client {
	t.Helper()
	options := []vngcloud.LoadOption{
		vngcloud.WithRegion("hcm-3"),
		vngcloud.WithStaticToken("decision-test-token"),
		vngcloud.WithHTTPClient(testutil.DecisionHTTPClient(t, "project-1", http.StripPrefix(decisionGatewayPrefix, handler))),
	}
	if project != "" {
		options = append(options, vngcloud.WithProjectID(project))
	}
	cfg, err := vngcloud.NewConfig(options...)
	if err != nil {
		t.Fatal(err)
	}
	return withInstantSleep(New(cfg))
}

func absenceBody(id string) string {
	return `{"message":"Resource with uuid ` + id + ` was not found in project project-1, check the ID again"}`
}
