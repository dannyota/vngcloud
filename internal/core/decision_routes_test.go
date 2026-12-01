package core

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

func TestDecisionVolumeRoutePinsTargetAndPolicy(t *testing.T) {
	rows := decisionRoutes("hcm-3")
	row, ok := rows[DecisionVolumeDelete]
	if !ok || !row.NeedsGuard || row.Once || row.Policy != transport.VerifyPrincipal {
		t.Fatal("invalid volume delete route")
	}
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: "hcm-3", ResourceID: "vol-1", Project: transport.ProjectScope{Product: routes.ProductVServer, Region: "hcm-3", ID: "project-1"}}
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).VServer
	req, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, base+"v2/project-1/volumes/vol-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !row.Match(target, req) {
		t.Fatal("rejected matching route")
	}
	withBody, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, base+"v2/project-1/volumes/vol-1", strings.NewReader(`{"project":"other"}`))
	if err != nil {
		t.Fatal(err)
	}
	if row.Match(target, withBody) {
		t.Fatal("accepted an unexpected body")
	}
	target.ResourceID = "vol-2"
	if row.Match(target, req) {
		t.Fatal("accepted another volume")
	}
}
