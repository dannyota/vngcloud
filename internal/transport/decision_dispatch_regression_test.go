package transport

import (
	"context"
	"net/http"
	"testing"
)

func TestDecisionDispatchRejectsMissingBearerProbes(t *testing.T) {
	for _, policy := range []IdentityPolicy{VerifyPrincipal, SameCredential} {
		for _, probes := range [][]ProbeKind{nil, {ProjectProbe}, {CallerProbe, CallerProbe}} {
			source := &testTokenSource{}
			client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(*http.Request) (*http.Response, error) { t.Error("unexpected dispatch"); return nil, nil })}, TokenSource: source, VerifyIdentity: func(context.Context, *IdentityProbe, Principal, ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
				return VerifiedIdentity{}, DecisionEvidence{}, nil
			}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"route": {Policy: policy, Probes: probes, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			ctx, _ := WithCredentialScope(context.Background())
			url := "http://example.test/resource"
			req := Request{URL: url, Decision: &DecisionRequest{Route: "route", Method: http.MethodGet, URL: url}}
			if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || source.count.Load() != 0 {
				t.Fatalf("policy %v probes %v accepted or selected a token", policy, probes)
			}
		}
	}
}
