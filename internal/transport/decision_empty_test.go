package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"danny.vn/vngcloud/internal/jsonresponse"
)

func TestDecisionEmptySuccessOnlyOnDeclaredStatus(t *testing.T) {
	for _, tc := range []struct {
		status  int
		allowed bool
	}{{204, true}, {200, false}} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
			defer server.Close()
			ctx, _ := WithCredentialScope(context.Background())
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, EmptySuccess: []int{204}, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			req := Request{URL: server.URL, SkipAuth: true, AllowEmptyBody: true, OK: []int{200, 204}, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL}}
			receipt, err := client.DoDecisionJSON(ctx, req, &struct{}{})
			if (err == nil) != tc.allowed || (receipt.state != nil) != tc.allowed {
				t.Fatalf("receipt=%v error=%v", receipt.state != nil, err)
			}
		})
	}
}

func TestDecisionEmptyAndBodiedSuccessWithReplyFields(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				if status == http.StatusOK {
					_, _ = w.Write([]byte(`{"id":"value"}`))
				}
			}))
			defer server.Close()
			ctx, _ := WithCredentialScope(context.Background())
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, EmptySuccess: []int{204}, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Required: []string{"id"}}, ReplyFields: []ReplyField{{Pointer: "/id"}}}
			var out struct {
				ID string `json:"id"`
			}
			evidence, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, AllowEmptyBody: true, OK: []int{200, 204}, Decision: &descriptor}, &out)
			if err != nil {
				t.Fatal(err)
			}
			_, err = SelectSource(ctx, evidence, ReplyField{Pointer: "/id"})
			if (err == nil) != (status == http.StatusOK) {
				t.Fatalf("source err=%v", err)
			}
		})
	}
}
