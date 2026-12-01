package transport

import (
	"context"
	"net/http"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func TestDecisionProbeRoutesForLoadBalancerAndDatabaseReads(t *testing.T) {
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{})
	project := ProjectScope{Product: routes.ProductVServer, Region: "hcm-3", ID: "project-1"}
	for _, tc := range []struct {
		name    string
		route   DecisionRouteID
		target  DecisionTarget
		url     string
		project bool
		want    bool
	}{
		{"load balancer", "vlb.lb.get", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1", true, true},
		{"listener", "vlb.listener.get", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "l-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/l-1", true, true},
		{"pool", "vlb.pool.get", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools/p-1", true, true},
		{"pool at listener path", "vlb.pool.get", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/p-1", true, false},
		{"listener list", "vlb.listener.list", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners", true, true},
		{"pool list", "vlb.pool.list", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools", true, true},
		{"pool list at listener path", "vlb.pool.list", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners", true, false},
		{"pool list for a child target", "vlb.pool.list", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools", true, true},
		{"database instance", "vdb.instance.get", DecisionTarget{Product: routes.ProductDatabase, Region: "hcm-3", ResourceID: "db-1"}, base.Database + "vdb-relational/v1/database-instances/id/db-1", false, true},
		{"database instance as vlb product", "vdb.instance.get", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "db-1"}, base.Database + "vdb-relational/v1/database-instances/id/db-1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := decisionProbeURL(tc.route, tc.target, CallerProbe); ok != (tc.target.Product == routes.ProductVLB && tc.route != "vdb.instance.get" || tc.target.Product == routes.ProductDatabase && tc.route == "vdb.instance.get") {
				t.Fatalf("caller probe ok=%v", ok)
			}
			if _, ok := decisionProbeURL(tc.route, tc.target, ProjectProbe); ok != (tc.project && tc.want || tc.project && tc.target.Product == routes.ProductVLB) {
				t.Fatalf("project probe ok=%v", ok)
			}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := decisionProbeResource(tc.route, tc.target, req); got != tc.want {
				t.Fatalf("resource match = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecisionProbeResourceForLoadBalancerAndDatabaseWrites(t *testing.T) {
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{})
	project := ProjectScope{Product: routes.ProductVServer, Region: "hcm-3", ID: "project-1"}
	for _, tc := range []struct {
		name   string
		route  DecisionRouteID
		target DecisionTarget
		method string
		url    string
		want   bool
	}{
		{"load balancer", "vlb.lb.delete", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, http.MethodDelete, base.VLB + "v2/project-1/loadBalancers/lb-1", true},
		{"load balancer with GET", "vlb.lb.delete", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "lb-1", Project: project}, http.MethodGet, base.VLB + "v2/project-1/loadBalancers/lb-1", false},
		{"listener", "vlb.listener.delete", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "l-1", ParentIDs: []string{"lb-1"}, Project: project}, http.MethodDelete, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/l-1", true},
		{"pool at listener path", "vlb.pool.delete", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, http.MethodDelete, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/p-1", false},
		{"pool without parent", "vlb.pool.delete", DecisionTarget{Product: routes.ProductVLB, Region: "hcm-3", ResourceID: "p-1", Project: project}, http.MethodDelete, base.VLB + "v2/project-1/loadBalancers/p-1/pools/p-1", false},
		{"database instance", "vdb.instance.delete", DecisionTarget{Product: routes.ProductDatabase, Region: "hcm-3", ResourceID: "db-1"}, http.MethodPost, base.Database + "vdb-relational/v1/database-instances/db-1/delete", true},
		{"database instance other id", "vdb.instance.delete", DecisionTarget{Product: routes.ProductDatabase, Region: "hcm-3", ResourceID: "db-2"}, http.MethodPost, base.Database + "vdb-relational/v1/database-instances/db-1/delete", false},
		{"database instance with DELETE", "vdb.instance.delete", DecisionTarget{Product: routes.ProductDatabase, Region: "hcm-3", ResourceID: "db-1"}, http.MethodDelete, base.Database + "vdb-relational/v1/database-instances/db-1/delete", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), tc.method, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := decisionProbeResource(tc.route, tc.target, req); got != tc.want {
				t.Fatalf("resource match = %v, want %v", got, tc.want)
			}
		})
	}
}
