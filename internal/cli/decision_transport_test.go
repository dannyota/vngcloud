package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
)

func TestDecisionFailuresMapToCLIInvalidResponse(t *testing.T) {
	for _, kind := range []string{"redirect", "decode"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if kind == "redirect" {
					http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
					return
				}
				_, _ = w.Write([]byte(`{"ID":"value"}`))
			}))
			defer server.Close()
			tc := transport.New(transport.Config{HTTPClient: server.Client(), DecisionRoutes: map[transport.DecisionRouteID]transport.DecisionRoute{"read": {Policy: transport.PublicDecision, Match: func(transport.DecisionTarget, *http.Request) bool { return true }}}})
			client := core.ClientOf(core.NewTestConfig("hcm-3", "project", endpoints.Set{}, tc))
			var out struct {
				ID string `json:"id"`
			}
			req := transport.Request{Operation: "test.Read", URL: server.URL, SkipAuth: true, Decision: &transport.DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Required: []string{"id"}}}}
			ctx, _ := transport.WithCredentialScope(context.Background())
			_, err := client.DoDecisionJSON(ctx, req, &out)
			if err == nil || classify(err).Code != "InvalidResponse" || exitCode(err) != 1 || calls != 1 {
				t.Fatalf("error=%v code=%s exit=%d calls=%d", err, classify(err).Code, exitCode(err), calls)
			}
		})
	}
}
