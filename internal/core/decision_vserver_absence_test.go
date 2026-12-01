package core

import (
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

func TestVServerDetailDecisionRoutes(t *testing.T) {
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).VServer
	rows := decisionRoutes("hcm-3")
	for _, tc := range []struct {
		route    transport.DecisionRouteID
		resource string
	}{{"vserver.server.get", "servers"}, {"vserver.volume.get", "volumes"}} {
		t.Run(tc.resource, func(t *testing.T) {
			row, ok := rows[tc.route]
			if !ok || row.Absence == nil || row.Policy != transport.VerifyPrincipal {
				t.Fatal("missing route or absence rule")
			}
			target := transport.DecisionTarget{Product: routes.ProductVServer, Region: "hcm-3", ResourceID: "id-1", Project: transport.ProjectScope{Product: routes.ProductVServer, Region: "hcm-3", ID: "project-1"}}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"v2/project-1/"+tc.resource+"/id-1", nil)
			if err != nil || !row.Match(target, req) {
				t.Fatal("matching request refused", err)
			}
			body := `{"message":"` + strings.Repeat("x", 45) + ` id-1 not found"}`
			if row.Absence.Match(404, "application/json", []byte(body), target) != transport.Absent {
				t.Fatal("absence not recognized")
			}
			target.ResourceID = "id-2"
			if row.Match(target, req) {
				t.Fatal("different resource accepted")
			}
		})
	}
}
