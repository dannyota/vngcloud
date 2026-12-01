package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func TestExactAPIKeyPreflightReceipt(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer pinned-key" {
			t.Error("wrong key")
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	match := func(DecisionTarget, *http.Request) bool { return true }
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: ExactAPIKey, Match: match}, "write": {Policy: ExactAPIKey, NeedsGuard: true, Match: match}}})
	req := Request{URL: server.URL, APIKey: "pinned-key", Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL}}
	receipt, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	if err != nil || receipt.state == nil {
		t.Fatalf("receipt=%v err=%v", receipt.state != nil, err)
	}
	write := DecisionRequest{Route: "write", Method: http.MethodDelete, URL: server.URL}
	lock, err := BindTarget(ctx, []DecisionEvidence{receipt}, write)
	if err != nil {
		t.Fatal(err)
	}
	write.Guard = lock
	_, err = client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: server.URL, APIKey: "different-key", Decision: &write}, &struct{}{})
	if err == nil || calls != 1 {
		t.Fatalf("changed key accepted: calls=%d err=%v", calls, err)
	}
	_, err = client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: server.URL, APIKey: "pinned-key", Decision: &write}, &struct{}{})
	if err != nil || calls != 2 {
		t.Fatalf("pinned key refused: calls=%d err=%v", calls, err)
	}
}

func TestResolveDecisionIdentityWithResourceSelectors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	verifier := func(ctx context.Context, p *IdentityProbe, _ Principal, _ ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		evidence, err := p.Read(ctx, CallerProbe, &caller)
		return VerifiedIdentity{Principal: Principal{Authority: "dashboard.console.greennode.ai", UserID: caller.UserID, AccountID: caller.AccountID, UserType: caller.UserType}}, evidence, err
	}
	resource := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
	target := DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"monitor.synthetic.get": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: func(_ DecisionTarget, r *http.Request) bool { return r.ContentLength > 0 }}}})
	ctx, _ := WithCredentialScope(context.Background())
	req := Request{URL: resource, Method: http.MethodGet, Headers: map[string]string{"X-Project": "one"}, Body: map[string]string{"id": "one"}, Decision: &DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resource, Target: target, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "X-Project"}, Value: "one"}, {Slot: RequestSlot{Kind: JSONValue, Name: "/id"}, Value: `"one"`}}}}
	if _, _, err := client.ResolveDecisionIdentity(ctx, req); err != nil {
		t.Fatal(err)
	}
}
