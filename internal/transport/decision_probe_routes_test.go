package transport

import (
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func TestDecisionProbeRoutes(t *testing.T) {
	target := DecisionTarget{Product: routes.ProductVServer, Region: "han-1"}
	url, ok := decisionProbeURL("vserver.projects.get", target, CallerProbe)
	if !ok || url != endpoints.DefaultDashboard+"accounts-api/v1/auth/userinfo" {
		t.Fatalf("caller probe = %q, %v", url, ok)
	}
	url, ok = decisionProbeURL("vserver.projects.get", target, ProjectProbe)
	if !ok || url != endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VServer+"v1/projects" {
		t.Fatalf("project probe = %q, %v", url, ok)
	}
	if _, ok := decisionProbeURL("foreign", target, CallerProbe); ok {
		t.Fatal("foreign route accepted")
	}
	if _, ok := decisionProbeURL("monitor.synthetic.get", DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}, ProjectProbe); ok {
		t.Fatal("unsupported probe accepted")
	}
	for _, tc := range []struct {
		route   DecisionRouteID
		product routes.Product
		project bool
	}{
		{"vserver.projects.get", routes.ProductVServer, true},
		{"vserver.volume.get", routes.ProductVServer, true},
		{"vserver.volume.delete", routes.ProductVServer, true},
		{"monitor.synthetic.get", routes.ProductMonitor, false},
		{"monitor.synthetic.delete", routes.ProductMonitor, false},
		{"vks.cluster.get", routes.ProductVKS, false},
		{"vks.cluster.delete", routes.ProductVKS, false},
		{"glb.lb.get", routes.ProductGLB, false},
		{"glb.pool.list", routes.ProductGLB, false},
		{"glb.pool.get", routes.ProductGLB, false},
		{"glb.group.list", routes.ProductGLB, false},
		{"glb.listener.list", routes.ProductGLB, false},
		{"glb.listener.get", routes.ProductGLB, false},
		{"glb.lb.delete", routes.ProductGLB, false},
		{"glb.pool.delete", routes.ProductGLB, false},
		{"glb.listener.delete", routes.ProductGLB, false},
	} {
		t.Run(string(tc.route), func(t *testing.T) {
			target := DecisionTarget{Product: tc.product, Region: "han-1"}
			if _, ok := decisionProbeURL(tc.route, target, CallerProbe); !ok {
				t.Fatal("caller probe refused")
			}
			if _, ok := decisionProbeURL(tc.route, target, ProjectProbe); ok != tc.project {
				t.Fatalf("project probe allowed = %v", ok)
			}
			if _, ok := decisionProbeURL(tc.route, target, ProbeKind(99)); ok {
				t.Fatal("unknown probe accepted")
			}
			target.Region = "invalid/region"
			if _, ok := decisionProbeURL(tc.route, target, CallerProbe); ok {
				t.Fatal("invalid region accepted")
			}
		})
	}
}
