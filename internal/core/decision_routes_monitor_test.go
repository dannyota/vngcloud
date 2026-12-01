package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

func TestMonitorQuotaAbsenceRule(t *testing.T) {
	for _, kind := range []string{"synthetic", "email", "sms"} {
		rule := monitorQuotaAbsence(kind)
		target := transport.DecisionTarget{Product: routes.ProductMonitor, Region: "hcm-3"}
		for name, tc := range map[string]struct {
			status int
			body   string
			want   transport.AbsenceMatch
		}{
			"exact":         {404, `{"message":"Not found ` + kind + ` quota"}`, transport.Absent},
			"other kind":    {404, `{"message":"Not found other quota"}`, transport.AbsenceCandidate},
			"extra key":     {404, `{"message":"Not found ` + kind + ` quota","code":"x"}`, transport.AbsenceCandidate},
			"empty":         {404, ``, transport.AbsenceCandidate},
			"not json":      {404, `Not found ` + kind + ` quota`, transport.AbsenceCandidate},
			"null message":  {404, `{"message":null}`, transport.AbsenceCandidate},
			"success":       {200, `{"message":"Not found ` + kind + ` quota"}`, transport.NoAbsence},
			"server error":  {500, `{"message":"Not found ` + kind + ` quota"}`, transport.NoAbsence},
			"detail 404":    {404, `{"message":"Could not find resource quota"}`, transport.AbsenceCandidate},
			"nested object": {404, `{"message":{"x":"Not found ` + kind + ` quota"}}`, transport.AbsenceCandidate},
		} {
			if got := rule(tc.status, "application/json", []byte(tc.body), target); got != tc.want {
				t.Errorf("%s %s: got %v want %v", kind, name, got, tc.want)
			}
		}
	}
}

func TestMonitorDecisionRowsMatchOnlyTheirQuotaRoute(t *testing.T) {
	table := decisionRoutes("hcm-3")
	base := endpoints.ResolveIAMUser("hcm-3", endpoints.Overrides{}).Monitor
	target := transport.DecisionTarget{Product: routes.ProductMonitor, Region: "hcm-3"}
	for _, row := range []struct {
		id     transport.DecisionRouteID
		kind   string
		method string
		guard  bool
	}{
		{DecisionSyntheticGet, "synthetic", http.MethodGet, false}, {DecisionSyntheticDelete, "synthetic", http.MethodDelete, true},
		{DecisionEmailQuotaGet, "email", http.MethodGet, false}, {DecisionEmailQuotaDelete, "email", http.MethodDelete, true},
		{DecisionSMSQuotaGet, "sms", http.MethodGet, false}, {DecisionSMSQuotaDelete, "sms", http.MethodDelete, true},
	} {
		route, ok := table[row.id]
		if !ok || route.NeedsGuard != row.guard || route.Policy != transport.VerifyPrincipal {
			t.Fatalf("%s: row=%+v ok=%v", row.id, route, ok)
		}
		if row.guard && (!route.Once || len(route.EmptySuccess) != 1 || route.EmptySuccess[0] != http.StatusNoContent) {
			t.Errorf("%s: delete row must be once and accept an empty 204", row.id)
		}
		if !row.guard && (route.Absence == nil || route.Absence.Match == nil) {
			t.Errorf("%s: read row needs an absence rule", row.id)
		}
		request := httptest.NewRequestWithContext(context.Background(), row.method, base+"billing-api/v1/"+row.kind+"/quota", nil)
		if !route.Match(target, request) {
			t.Errorf("%s: own route not matched", row.id)
		}
		for _, other := range []string{"synthetic", "email", "sms"} {
			if other == row.kind {
				continue
			}
			if route.Match(target, httptest.NewRequestWithContext(context.Background(), row.method, base+"billing-api/v1/"+other+"/quota", nil)) {
				t.Errorf("%s: matched %s route", row.id, other)
			}
		}
		withID := target
		withID.ResourceID = "x"
		if route.Match(withID, request) {
			t.Errorf("%s: matched a target with a resource ID", row.id)
		}
	}
}
