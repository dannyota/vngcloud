package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/jsonresponse"
)

func TestDecisionOpaqueSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		out        bool
		want       bool
	}{
		{"empty", "", 202, false, true},
		{"text at cap", strings.Repeat("a", 64), 202, false, true},
		{"text over cap", strings.Repeat("a", 65), 202, false, false},
		{"json string", `"accepted"`, 202, false, true},
		{"json array", `[{"result":true}]`, 202, false, true},
		{"text beginning with bracket", "<accepted", 202, false, true},
		{"reflected credential", `"synthetic-secret"`, 202, false, false},
		{"escaped credential", `"synthetic-` + string(rune(92)) + `u0073ecret"`, 202, false, false},
		{"output refused", "accepted", 202, true, false},
		{"other status decodes", `{"id":"one"}`, 200, true, true},
		{"other status refuses text", "accepted", 200, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(`{"id":"baseline"}`))
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			ctx, scope := WithCredentialScope(context.Background())
			if _, err := scope.Observe("synthetic-secret"); err != nil {
				t.Fatal(err)
			}
			match := func(DecisionTarget, *http.Request) bool { return true }
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{
				"read":  {Policy: ExactAPIKey, Match: match},
				"write": {Policy: ExactAPIKey, NeedsGuard: true, OpaqueSuccess: []int{202}, Match: match},
			}})
			schema := jsonresponse.ExactSchema{Required: []string{"id"}}
			read := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Schema: schema}
			var baseline struct {
				ID string `json:"id"`
			}
			evidence, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodGet, URL: server.URL, APIKey: "fixture-key", Decision: &read}, &baseline)
			if err != nil {
				t.Fatal(err)
			}
			write := DecisionRequest{Route: "write", Method: http.MethodDelete, URL: server.URL, Schema: schema}
			lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
			if err != nil {
				t.Fatal(err)
			}
			write.Guard = lock
			var result struct {
				ID string `json:"id"`
			}
			var out any
			if tc.out {
				out = &result
			}
			receipt, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: server.URL, APIKey: "fixture-key", OK: []int{200, 202}, MaxBody: 64, Decision: &write}, out)
			if (err == nil) != tc.want || (receipt.state != nil) != tc.want {
				t.Fatalf("receipt=%v err=%v", receipt.state != nil, err)
			}
			if tc.want && tc.status == 200 && result.ID != "one" {
				t.Fatalf("result=%+v", result)
			}
		})
	}
}
