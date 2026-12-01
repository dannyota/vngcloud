package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDecisionSourceHeaderSlotRequiresMatchingResponseRequest(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	url := "http://example.test/"
	source, input := sourceFixture(t, ctx, DecisionRoute{Policy: PublicDecision}, url, "/id", `{"id":"one"}`)
	slot := SourceSlot{Slot: RequestSlot{Kind: HeaderValue, Name: "X-Project"}, Inputs: []SourceInput{input}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		changed := r.Clone(r.Context())
		changed.Header.Set("X-Project", "other")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: changed}, nil
	})
	client := New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	req := Request{URL: url, Headers: map[string]string{"X-Project": "one"}, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: url, SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}}
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil {
		t.Fatal("accepted changed source header")
	}
}

func TestDecisionSourceJSONSlotRequiresSameAttempt(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	url := "http://example.test/"
	source, input := sourceFixture(t, ctx, DecisionRoute{Policy: PublicDecision}, url, "/id", `{"id":"one"}`)
	slot := SourceSlot{Slot: RequestSlot{Kind: JSONValue, Name: "/id"}, Inputs: []SourceInput{input}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r.Clone(context.Background())}, nil
	})
	client := New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, SideEffectFree: true, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	req := Request{URL: url, Method: http.MethodPost, SideEffectFree: true, SkipAuth: true, Body: map[string]string{"id": "one"}, Decision: &DecisionRequest{Route: "read", Method: http.MethodPost, URL: url, SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}}
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil {
		t.Fatal("accepted response from another attempt")
	}
}

func TestDecisionJSONSelectorWithClientTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	httpClient := server.Client()
	httpClient.Timeout = time.Second
	client := New(Config{HTTPClient: httpClient, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, SideEffectFree: true, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	ctx, _ := WithCredentialScope(context.Background())
	req := Request{URL: server.URL, Method: http.MethodPost, SideEffectFree: true, SkipAuth: true, Body: map[string]string{"id": "one"}, Decision: &DecisionRequest{Route: "public", Method: http.MethodPost, URL: server.URL, Selectors: []SlotValue{{Slot: RequestSlot{Kind: JSONValue, Name: "/id"}, Value: `"one"`}}}}
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err != nil {
		t.Fatal(err)
	}
}
