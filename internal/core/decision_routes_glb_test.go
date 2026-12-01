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

func TestGLBDecisionRowsPinTargetAndPath(t *testing.T) {
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).GLB + "v1/global-load-balancers/g1"
	rows := decisionRoutes("hcm-3")
	for _, tc := range []struct {
		id      transport.DecisionRouteID
		parents []string
		res     string
		path    string
		absence bool
	}{
		{DecisionGLBGet, nil, "g1", "", true},
		{DecisionGLBPoolList, []string{"g1"}, "", "/global-pools", false},
		{DecisionGLBPoolGet, []string{"g1"}, "p1", "/global-pools/p1", false},
		{DecisionGLBGroupList, []string{"g1", "p1"}, "", "/global-pools/p1/pool-members", false},
		{DecisionGLBListenerList, []string{"g1"}, "", "/global-listeners", false},
		{DecisionGLBListenerGet, []string{"g1"}, "l1", "/global-listeners/l1", false},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			row, ok := rows[tc.id]
			if !ok || row.Policy != transport.VerifyPrincipal || row.NeedsGuard || row.Once || (row.Absence != nil) != tc.absence || len(row.Probes) != 1 || row.Probes[0] != transport.CallerProbe {
				t.Fatalf("row=%+v ok=%v", row, ok)
			}
			target := transport.DecisionTarget{Product: routes.ProductGLB, Region: "hcm-3", ParentIDs: tc.parents, ResourceID: tc.res}
			newRequest := func(method, url string) *http.Request {
				req, err := http.NewRequestWithContext(context.Background(), method, url, nil)
				if err != nil {
					t.Fatal(err)
				}
				return req
			}
			if !row.Match(target, newRequest(http.MethodGet, base+tc.path)) {
				t.Fatal("rejected the exact route")
			}
			for name, req := range map[string]*http.Request{
				"method": newRequest(http.MethodDelete, base+tc.path),
				"query":  newRequest(http.MethodGet, base+tc.path+"?x=1"),
				"path":   newRequest(http.MethodGet, base+tc.path+"/x"),
				"parent": newRequest(http.MethodGet, endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).GLB+"v1/global-load-balancers/g2"+tc.path),
				"host":   newRequest(http.MethodGet, "https://example.test/glb-controller/v1/global-load-balancers/g1"+tc.path),
			} {
				if row.Match(target, req) {
					t.Fatalf("accepted a different %s", name)
				}
			}
			wrong := target
			wrong.Region = "han-1"
			if row.Match(wrong, newRequest(http.MethodGet, base+tc.path)) {
				t.Fatal("accepted another region")
			}
			wrong = target
			wrong.Product = routes.ProductVServer
			if row.Match(wrong, newRequest(http.MethodGet, base+tc.path)) {
				t.Fatal("accepted another product")
			}
		})
	}
}

func TestGLBParentAbsenceRule(t *testing.T) {
	const good = `{"code":"global_load_balancer_not_found","error":"missing"}`
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		want        transport.AbsenceMatch
	}{
		{"evidenced shape", 404, "application/json", good, transport.Absent},
		{"charset parameter", 404, "application/json; charset=utf-8", good, transport.Absent},
		{"mixed case media type", 404, "Application/JSON", good, transport.Absent},
		{"empty error text", 404, "application/json", `{"code":"global_load_balancer_not_found","error":""}`, transport.Absent},
		{"success", 200, "application/json", `{"id":"g1"}`, transport.NoAbsence},
		{"server error", 500, "application/json", good, transport.NoAbsence},
		{"empty", 404, "application/json", ``, transport.AbsenceCandidate},
		{"no content type", 404, "", good, transport.AbsenceCandidate},
		{"text", 404, "text/plain", good, transport.AbsenceCandidate},
		{"jsonx media type", 404, "application/jsonx", good, transport.AbsenceCandidate},
		{"unparsable content type", 404, "application/json; charset", good, transport.AbsenceCandidate},
		{"problem json", 404, "application/problem+json", good, transport.AbsenceCandidate},
		{"other code", 404, "application/json", `{"code":"internal_error","error":"x"}`, transport.AbsenceCandidate},
		{"case variant of code value", 404, "application/json", `{"code":"Global_Load_Balancer_Not_Found","error":"x"}`, transport.AbsenceCandidate},
		{"extra member", 404, "application/json", `{"code":"global_load_balancer_not_found","error":"x","id":"g1"}`, transport.AbsenceCandidate},
		{"missing error", 404, "application/json", `{"code":"global_load_balancer_not_found"}`, transport.AbsenceCandidate},
		{"null error", 404, "application/json", `{"code":"global_load_balancer_not_found","error":null}`, transport.AbsenceCandidate},
		{"number error", 404, "application/json", `{"code":"global_load_balancer_not_found","error":1}`, transport.AbsenceCandidate},
		{"duplicate code", 404, "application/json", `{"code":"global_load_balancer_not_found","code":"x","error":"x"}`, transport.AbsenceCandidate},
		{"capital key", 404, "application/json", `{"Code":"global_load_balancer_not_found","error":"x"}`, transport.AbsenceCandidate},
		{"array", 404, "application/json", `[` + good + `]`, transport.AbsenceCandidate},
		{"trailing data", 404, "application/json", good + `{}`, transport.AbsenceCandidate},
		{"over the cap", 404, "application/json", `{"code":"global_load_balancer_not_found","error":"` + strings.Repeat("x", glbAbsenceBodyLimit) + `"}`, transport.AbsenceCandidate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := glbParentAbsence(tc.status, tc.contentType, []byte(tc.body), transport.DecisionTarget{}); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGLBDeleteRowsAreGuardedOnceAndOpaque(t *testing.T) {
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).GLB + "v1/global-load-balancers/g1"
	rows := decisionRoutes("hcm-3")
	for _, tc := range []struct {
		id      transport.DecisionRouteID
		parents []string
		res     string
		path    string
	}{
		{DecisionGLBDelete, nil, "g1", ""},
		{DecisionGLBPoolDelete, []string{"g1"}, "p1", "/global-pools/p1"},
		{DecisionGLBListenerDelete, []string{"g1"}, "l1", "/global-listeners/l1"},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			row, ok := rows[tc.id]
			if !ok || !row.NeedsGuard || !row.Once || row.Policy != transport.VerifyPrincipal || row.Absence != nil || len(row.EmptySuccess) != 0 || len(row.OpaqueSuccess) != 2 || row.OpaqueSuccess[0] != 200 || row.OpaqueSuccess[1] != 202 {
				t.Fatalf("row=%+v ok=%v", row, ok)
			}
			target := transport.DecisionTarget{Product: routes.ProductGLB, Region: "hcm-3", ParentIDs: tc.parents, ResourceID: tc.res}
			newRequest := func(method, url string) *http.Request {
				req, err := http.NewRequestWithContext(context.Background(), method, url, nil)
				if err != nil {
					t.Fatal(err)
				}
				return req
			}
			if !row.Match(target, newRequest(http.MethodDelete, base+tc.path)) {
				t.Fatal("rejected the exact route")
			}
			for name, req := range map[string]*http.Request{
				"get":    newRequest(http.MethodGet, base+tc.path),
				"post":   newRequest(http.MethodPost, base+tc.path),
				"query":  newRequest(http.MethodDelete, base+tc.path+"?force=true"),
				"parent": newRequest(http.MethodDelete, endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).GLB+"v1/global-load-balancers/g2"+tc.path),
			} {
				if row.Match(target, req) {
					t.Fatalf("accepted a %s", name)
				}
			}
		})
	}
}
