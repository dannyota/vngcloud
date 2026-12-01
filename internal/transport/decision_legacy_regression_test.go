package transport

import (
	"context"
	"net/http"
	"testing"
)

func TestEmptyDecisionRouteRefused(t *testing.T) {
	if err := New(Config{}).checkDecisionRoute(Request{Decision: &DecisionRequest{}}, nil); err == nil {
		t.Fatal("accepted empty route")
	}
}

func TestLegacyEntryPointsRefuseDecisionLocally(t *testing.T) {
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}, HTTPClient: &http.Client{Transport: observedRoundTripper(func(*http.Request) (*http.Response, error) { t.Error("unexpected dispatch"); return nil, nil })}})
	for _, method := range []string{"json", "raw", "discovery", "project-discovery"} {
		t.Run(method, func(t *testing.T) {
			notSent := false
			req := Request{URL: "http://example.test/", SkipAuth: true, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: "http://example.test/"}, decisionPublication: &decisionPublication{}, NotSent: &notSent}
			if method == "json" {
				req.decisionPublication = nil
			}
			var err error
			switch method {
			case "json":
				err = client.DoJSON(context.Background(), req, nil)
			case "raw":
				_, _, _, err = client.DoRaw(context.Background(), req)
			case "discovery":
				_, err = client.DoDiscoveryJSONStatus(context.Background(), req, nil, nil)
			case "project-discovery":
				_, err = client.DoProjectDiscoveryJSONStatus(context.Background(), req, nil, nil)
			}
			if err == nil || !notSent {
				t.Fatalf("err=%v notSent=%v", err, notSent)
			}
		})
	}
}
