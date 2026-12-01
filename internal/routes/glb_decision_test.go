package routes

import "testing"

func TestGLBDecisionPath(t *testing.T) {
	for _, tc := range []struct {
		name     string
		route    string
		parents  []string
		resource string
		want     string
	}{
		{"parent", "glb.lb.get", nil, "g1", "v1/global-load-balancers/g1"},
		{"pool list", "glb.pool.list", []string{"g1"}, "", "v1/global-load-balancers/g1/global-pools"},
		{"pool", "glb.pool.get", []string{"g1"}, "p1", "v1/global-load-balancers/g1/global-pools/p1"},
		{"group list", "glb.group.list", []string{"g1", "p1"}, "", "v1/global-load-balancers/g1/global-pools/p1/pool-members"},
		{"listener list", "glb.listener.list", []string{"g1"}, "", "v1/global-load-balancers/g1/global-listeners"},
		{"listener", "glb.listener.get", []string{"g1"}, "l1", "v1/global-load-balancers/g1/global-listeners/l1"},
		{"parent delete", "glb.lb.delete", nil, "g1", "v1/global-load-balancers/g1"},
		{"pool delete", "glb.pool.delete", []string{"g1"}, "p1", "v1/global-load-balancers/g1/global-pools/p1"},
		{"listener delete", "glb.listener.delete", []string{"g1"}, "l1", "v1/global-load-balancers/g1/global-listeners/l1"},
		{"delete without resource", "glb.pool.delete", []string{"g1"}, "", ""},
		{"escaped", "glb.lb.get", nil, "a b", "v1/global-load-balancers/a%20b"},
		{"parent with parent", "glb.lb.get", []string{"g1"}, "g2", ""},
		{"parent without resource", "glb.lb.get", nil, "", ""},
		{"list with resource", "glb.pool.list", []string{"g1"}, "p1", ""},
		{"detail without resource", "glb.pool.get", []string{"g1"}, "", ""},
		{"empty parent", "glb.pool.list", []string{""}, "", ""},
		{"missing pool parent", "glb.group.list", []string{"g1"}, "", ""},
		{"unknown route", "glb.other", []string{"g1"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := GLBDecisionPath(tc.route, tc.parents, tc.resource)
			if ok != (tc.want != "") || got != tc.want {
				t.Fatalf("got %q, %v", got, ok)
			}
		})
	}
}
