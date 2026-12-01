package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/transport"
)

func TestReportOnlyDecisionNotFoundMapsToCore(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer server.Close()
	ctx, _ := transport.WithCredentialScope(context.Background())
	tc := transport.New(transport.Config{DecisionRoutes: map[transport.DecisionRouteID]transport.DecisionRoute{"read": {Policy: transport.PublicDecision, Match: func(transport.DecisionTarget, *http.Request) bool { return true }}}})
	client := NewTestClient("han-1", "", endpoints.Set{}, tc)
	descriptor := transport.DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Missing: transport.ReportNotFound}
	_, err := client.DoDecisionJSON(ctx, transport.Request{Operation: "test.Read", URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var api *APIError
	if !errors.Is(err, ErrNotFound) || !errors.As(err, &api) || api.StatusCode != 404 || api.Code != "NotFound" {
		t.Fatalf("error = %v", err)
	}
}

func TestDecisionNotFoundRejectsMissingProof(t *testing.T) {
	err := DecisionNotFound(context.Background(), "read", transport.DecisionRequest{}, nil)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode != 0 || errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestDecisionNotFoundRequiresMatchedAbsentProof(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer server.Close()
	ctx, _ := transport.WithCredentialScope(context.Background())
	rule := &transport.AbsenceRule{Name: "detail", Match: func(int, string, []byte, transport.DecisionTarget) transport.AbsenceMatch { return transport.Absent }}
	client := transport.New(transport.Config{DecisionRoutes: map[transport.DecisionRouteID]transport.DecisionRoute{"read": {Policy: transport.PublicDecision, Absence: rule, Match: func(transport.DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := transport.DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
	_, err := client.DoDecisionJSON(ctx, transport.Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var proof *transport.AbsenceProof
	if !errors.As(err, &proof) {
		t.Fatalf("missing proof: %v", err)
	}
	if err := DecisionNotFound(ctx, "read", descriptor, proof); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found: %v", err)
	}
	descriptor.URL += "/other"
	if err := DecisionNotFound(ctx, "read", descriptor, proof); errors.Is(err, ErrNotFound) {
		t.Fatalf("accepted wrong target: %v", err)
	}
}
