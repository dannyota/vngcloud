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

func TestClusterAbsenceNeedsAnEmpty404WithoutContentType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		want        transport.AbsenceMatch
	}{
		{"empty 404", 404, "", "", transport.Absent},
		{"content type", 404, "application/json", "", transport.AbsenceCandidate},
		{"text body", 404, "", "404 page not found", transport.AbsenceCandidate},
		{"json body", 404, "application/json", `{"message":"x"}`, transport.AbsenceCandidate},
		{"success", 200, "", "", transport.NoAbsence},
		{"server error", 500, "", "", transport.NoAbsence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clusterAbsence(tc.status, tc.contentType, []byte(tc.body), transport.DecisionTarget{}); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDatabaseInstanceAbsenceNeedsTheObservedShape(t *testing.T) {
	const observed = `{"code":404,"message":"not_found","errors":[{"message":"Resource not found","fieldError":null,"typeError":null,"action":null,"request":null}]}`
	with := func(old, replacement string) string { return strings.Replace(observed, old, replacement, 1) }
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		want        transport.AbsenceMatch
	}{
		{"observed", 404, "application/json", observed, transport.Absent},
		{"charset", 404, "application/json; charset=utf-8", observed, transport.Absent},
		{"string field errors", 404, "application/json", with(`"fieldError":null`, `"fieldError":"id"`), transport.Absent},
		{"success", 200, "application/json", observed, transport.NoAbsence},
		{"text type", 404, "text/plain", observed, transport.AbsenceCandidate},
		{"no type", 404, "", observed, transport.AbsenceCandidate},
		{"empty", 404, "application/json", "", transport.AbsenceCandidate},
		{"older lookalike", 404, "application/json", `{"code":404,"message":"not found"}`, transport.AbsenceCandidate},
		{"wrong message", 404, "application/json", with(`"not_found"`, `"gone"`), transport.AbsenceCandidate},
		{"wrong code", 404, "application/json", with(`"code":404`, `"code":500`), transport.AbsenceCandidate},
		{"wrong item message", 404, "application/json", with("Resource not found", "Other"), transport.AbsenceCandidate},
		{"action set", 404, "application/json", with(`"action":null`, `"action":"x"`), transport.AbsenceCandidate},
		{"request set", 404, "application/json", with(`"request":null`, `"request":"x"`), transport.AbsenceCandidate},
		{"object field error", 404, "application/json", with(`"fieldError":null`, `"fieldError":{}`), transport.AbsenceCandidate},
		{"long field error", 404, "application/json", with(`"fieldError":null`, `"fieldError":"`+strings.Repeat("x", 129)+`"`), transport.AbsenceCandidate},
		{"missing item key", 404, "application/json", with(`"typeError":null,`, ""), transport.AbsenceCandidate},
		{"extra item key", 404, "application/json", with(`"request":null`, `"request":null,"extra":null`), transport.AbsenceCandidate},
		{"two items", 404, "application/json", with(`}]}`, `},{"message":"Resource not found","fieldError":null,"typeError":null,"action":null,"request":null}]}`), transport.AbsenceCandidate},
		{"extra top key", 404, "application/json", with(`"code":404,`, `"code":404,"extra":1,`), transport.AbsenceCandidate},
		{"duplicate key", 404, "application/json", with(`"code":404,`, `"code":404,"code":404,`), transport.AbsenceCandidate},
		{"trailing data", 404, "application/json", observed + "{}", transport.AbsenceCandidate},
		{"over cap", 404, "application/json", with("Resource not found", strings.Repeat("x", 1100)), transport.AbsenceCandidate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := databaseInstanceAbsence(tc.status, tc.contentType, []byte(tc.body), transport.DecisionTarget{}); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadBalancerFamilyRoutesPinTargetAndURL(t *testing.T) {
	const region = "hcm-3"
	rows := decisionRoutes(region)
	base := endpoints.ResolveIAMUser(region, endpoints.Overrides{})
	project := transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: "project-1"}
	get := func(raw string) *http.Request {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	for _, tc := range []struct {
		name   string
		route  transport.DecisionRouteID
		target transport.DecisionTarget
		url    string
		match  bool
	}{
		{"load balancer", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1", true},
		{"load balancer other id", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-2", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1", false},
		{"load balancer read for a child target", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "l-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1", true},
		{"load balancer read for a child of another load balancer", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "l-1", ParentIDs: []string{"lb-2"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1", false},
		{"load balancer without project", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1"}, base.VLB + "v2/project-1/loadBalancers/lb-1", false},
		{"load balancer wrong host", DecisionLoadBalancerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, "https://example.test/v2/project-1/loadBalancers/lb-1", false},
		{"listener", DecisionListenerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "l-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/l-1", true},
		{"listener without parent", DecisionListenerGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "l-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/l-1", false},
		{"pool", DecisionPoolGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools/p-1", true},
		{"pool at the listener path", DecisionPoolGet, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners/p-1", false},
		{"listener list", DecisionListenerList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners", true},
		{"listener list for another load balancer", DecisionListenerList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-2", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners", false},
		{"listener list with a query", DecisionListenerList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners?page=2", false},
		{"pool list", DecisionPoolList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools", true},
		{"pool list at the listener path", DecisionPoolList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "lb-1", Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/listeners", false},
		{"pool list for a child target", DecisionPoolList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "p-1", ParentIDs: []string{"lb-1"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools", true},
		{"pool list for a child of another load balancer", DecisionPoolList, transport.DecisionTarget{Product: routes.ProductVLB, Region: region, ResourceID: "p-1", ParentIDs: []string{"lb-2"}, Project: project}, base.VLB + "v2/project-1/loadBalancers/lb-1/pools", false},
		{"database instance", DecisionDatabaseInstanceGet, transport.DecisionTarget{Product: routes.ProductDatabase, Region: region, ResourceID: "db-1"}, base.Database + "vdb-relational/v1/database-instances/id/db-1", true},
		{"database instance other id", DecisionDatabaseInstanceGet, transport.DecisionTarget{Product: routes.ProductDatabase, Region: region, ResourceID: "db-2"}, base.Database + "vdb-relational/v1/database-instances/id/db-1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, ok := rows[tc.route]
			if !ok || row.NeedsGuard || row.Policy != transport.VerifyPrincipal || (row.Absence == nil) != (tc.route == DecisionListenerList || tc.route == DecisionPoolList || tc.route == DecisionListenerGet || tc.route == DecisionPoolGet) {
				t.Fatalf("row %+v ok=%v", row, ok)
			}
			if got := row.Match(tc.target, get(tc.url)); got != tc.match {
				t.Fatalf("match = %v, want %v", got, tc.match)
			}
		})
	}
	for _, id := range []transport.DecisionRouteID{DecisionLoadBalancerDelete, DecisionListenerDelete, DecisionPoolDelete, DecisionDatabaseInstanceDelete} {
		row := rows[id]
		if !row.NeedsGuard || row.Policy != transport.VerifyPrincipal {
			t.Fatalf("%s must be a guarded write", id)
		}
	}
	for _, id := range []transport.DecisionRouteID{DecisionListenerGet, DecisionPoolGet} {
		if rows[id].Absence != nil {
			t.Fatalf("%s has an absence rule without evidence", id)
		}
	}
	for _, id := range []transport.DecisionRouteID{DecisionListenerList, DecisionPoolList} {
		if rows[id].Absence != nil || rows[id].MaxPages != 1 || rows[id].MaxRows != MaxChildRows {
			t.Fatalf("%s must be a bounded list row without an absence rule", id)
		}
	}
}

func TestLoadBalancerChildRefusalClassifiesOnlyEvidencedClientRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   string
		status int
		body   string
		want   transport.RefusalClass
	}{
		{"pool busy", "pool", 400, `{"message":"pool id p-1 is updating"}`, transport.Busy},
		{"load balancer busy", "pool", 409, `{"message":"Load balancer id lb-1 is not ready"}`, transport.Busy},
		{"in use", "pool", 409, `{"message":"pool is used in listener x"}`, transport.InUse},
		{"in use wins over busy", "pool", 400, `{"message":"pool is used in listener x and p-1 is updating"}`, transport.InUse},
		{"listener not ready", "listener", 400, `{"message":"listener id p-1 is not ready"}`, transport.Busy},
		{"load balancer creating", "pool", 400, `{"message":"load balancer id lb-1 is creating"}`, transport.Busy},
		{"upper case", "pool", 400, `{"message":"POOL ID P-1 IS UPDATING"}`, transport.Busy},
		{"id then a credential message", "pool", 400, `{"message":"p-1: credential is updating"}`, transport.NoRefusal},
		{"credential message naming the id after", "pool", 400, `{"message":"credential is updating, pool id p-1"}`, transport.NoRefusal},
		{"pool phrase with a suffix", "pool", 400, `{"message":"pool id p-1 is updating now"}`, transport.NoRefusal},
		{"pool phrase with a prefix", "pool", 400, `{"message":"the pool id p-1 is updating"}`, transport.NoRefusal},
		{"pool phrase with a trailing period", "pool", 400, `{"message":"pool id p-1 is updating."}`, transport.NoRefusal},
		{"two sentences", "pool", 400, `{"message":"pool id p-1 is updating; credential is updating"}`, transport.NoRefusal},
		{"listener phrase that is not evidenced", "pool", 400, `{"message":"listener id p-1 is updating"}`, transport.NoRefusal},
		{"pool phrase that is not evidenced", "pool", 400, `{"message":"pool id p-1 is not ready"}`, transport.NoRefusal},
		{"load balancer phrase for another load balancer", "pool", 400, `{"message":"load balancer id lb-2 is not ready"}`, transport.NoRefusal},
		{"listener busy for the locked listener", "listener", 400, `{"message":"listener id p-1 is not ready"}`, transport.Busy},
		{"load balancer busy on the listener route", "listener", 400, `{"message":"load balancer id lb-1 is updating"}`, transport.Busy},
		{"pool pattern with the load balancer ID", "pool", 400, `{"message":"pool id lb-1 is updating"}`, transport.NoRefusal},
		{"listener pattern with the load balancer ID", "listener", 400, `{"message":"listener id lb-1 is not ready"}`, transport.NoRefusal},
		{"load balancer pattern with the child ID", "pool", 400, `{"message":"load balancer id p-1 is not ready"}`, transport.NoRefusal},
		{"load balancer pattern with the child ID on the listener route", "listener", 400, `{"message":"load balancer id p-1 is updating"}`, transport.NoRefusal},
		{"listener pattern on the pool route", "pool", 400, `{"message":"listener id p-1 is not ready"}`, transport.NoRefusal},
		{"pool pattern on the listener route", "listener", 400, `{"message":"pool id p-1 is updating"}`, transport.NoRefusal},
		{"listener phrase that is not evidenced on the listener route", "listener", 400, `{"message":"listener id p-1 is updating"}`, transport.NoRefusal},
		{"credential is updating", "pool", 403, `{"message":"credential is updating"}`, transport.NoRefusal},
		{"other status", "pool", 422, `{"message":"pool id p-1 is updating"}`, transport.NoRefusal},
		{"another id", "pool", 400, `{"message":"pool id p-2 is updating"}`, transport.NoRefusal},
		{"id inside a longer token", "pool", 400, `{"message":"pool id p-12 is updating"}`, transport.NoRefusal},
		{"no id", "pool", 400, `{"message":"is updating"}`, transport.NoRefusal},
		{"extra key", "pool", 400, `{"message":"pool id p-1 is updating","code":1}`, transport.NoRefusal},
		{"server error", "pool", 500, `{"message":"pool id p-1 is updating"}`, transport.NoRefusal},
		{"not found", "pool", 404, `{"message":"pool id p-1 is updating"}`, transport.NoRefusal},
		{"other message", "pool", 400, `{"message":"boom"}`, transport.NoRefusal},
		{"not json", "pool", 400, `pool id p-1 is updating`, transport.NoRefusal},
		{"empty", "pool", 400, ``, transport.NoRefusal},
		{"duplicate key", "pool", 400, `{"message":"x","message":"p-1 is updating"}`, transport.NoRefusal},
		{"array", "pool", 400, `["p-1 is updating"]`, transport.NoRefusal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadBalancerChildRefusal(tc.kind)(tc.status, "application/json", []byte(tc.body), transport.DecisionTarget{ResourceID: "p-1", ParentIDs: []string{"lb-1"}}); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
