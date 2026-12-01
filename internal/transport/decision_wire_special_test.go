package transport

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestOrdinaryRequestDoesNotInstallDecisionAttempt(t *testing.T) {
	ctx := context.Background()
	client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Context().Value(decisionAttemptKey{}) != nil {
			t.Error("ordinary request has decision attempt")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})}})
	if err := client.DoJSON(ctx, Request{URL: "http://example.test/", SkipAuth: true}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionRejectsSpecialHeaderSelectors(t *testing.T) {
	for _, name := range []string{"Host", "Content-Length"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(*http.Request) (*http.Response, error) { calls++; return nil, nil })}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			ctx, _ := WithCredentialScope(context.Background())
			url := "http://example.test/"
			req := Request{URL: url, SkipAuth: true, Headers: map[string]string{name: "value"}, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: name}, Value: "value"}}}}
			_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
			if err == nil || calls != 0 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}
