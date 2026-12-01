package transport

import (
	"net/http"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func TestServerDecisionProbeRoute(t *testing.T) {
	target := DecisionTarget{Product: routes.ProductVServer, Region: "hcm-3", ResourceID: "server-1", Project: ProjectScope{Product: routes.ProductVServer, Region: "hcm-3", ID: "project-1"}}
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).VServer
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"v2/project-1/servers/server-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := decisionProbeURL("vserver.server.get", target, ProjectProbe); !ok || !decisionProbeResource("vserver.server.get", target, req) {
		t.Fatal("matching server probe route refused")
	}
	target.ResourceID = "server-2"
	if decisionProbeResource("vserver.server.get", target, req) {
		t.Fatal("different resource accepted")
	}
	target.ResourceID = "server-1"
	target.Project.ID = "project-2"
	if decisionProbeResource("vserver.server.get", target, req) {
		t.Fatal("different project accepted")
	}
	target.Project.ID = "project-1"
	target.Project.Region = "han-1"
	if decisionProbeResource("vserver.server.get", target, req) {
		t.Fatal("different project region accepted")
	}
	target.Project.Region = "hcm-3"
	target.Region = "han-1"
	if decisionProbeResource("vserver.server.get", target, req) {
		t.Fatal("different target region accepted")
	}
}
