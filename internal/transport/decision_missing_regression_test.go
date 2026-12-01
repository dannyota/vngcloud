package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type cancelOnCloseBody struct{ cancel context.CancelFunc }

func (b cancelOnCloseBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b cancelOnCloseBody) Close() error             { b.cancel(); return nil }

func TestReportOnlyMissingPreservesCancellationOnClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, _ = WithCredentialScope(ctx)
	client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: cancelOnCloseBody{cancel: cancel}, Request: r}, nil
	})}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	url := "http://example.test/"
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: url, Missing: ReportNotFound}
	receipt, err := client.DoDecisionJSON(ctx, Request{URL: url, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	if receipt.state != nil || !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotFound) {
		t.Fatalf("receipt=%v err=%v", receipt.state != nil, err)
	}
}

func TestReportOnlyMissingRejectsChangedResponseRequest(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		changed := r.Clone(r.Context())
		changed.URL.Path = "/other"
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(strings.Repeat("x", 1024))), Request: changed}, nil
	})}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	url := "http://example.test/target"
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: url, Missing: ReportNotFound}
	_, err := client.DoDecisionJSON(ctx, Request{URL: url, SkipAuth: true, MaxBody: 32, Decision: &descriptor}, &struct{}{})
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode != 0 || errors.Is(err, ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestDecisionMissingOverBodyLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(strings.Repeat("x", 1024)))
	}))
	defer server.Close()
	for _, policy := range []MissingPolicy{FailClosed, ReportNotFound} {
		ctx, _ := WithCredentialScope(context.Background())
		client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
		descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Missing: policy}
		receipt, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, MaxBody: 32, Decision: &descriptor}, &struct{}{})
		var api *APIError
		if receipt.state != nil || !errors.As(err, &api) {
			t.Fatalf("policy=%v receipt=%v err=%v", policy, receipt.state != nil, err)
		}
		if policy == ReportNotFound && (!errors.Is(err, ErrNotFound) || api.StatusCode != http.StatusNotFound || api.Code != "NotFound") {
			t.Fatalf("report-only err=%v", err)
		}
		if policy == FailClosed && (errors.Is(err, ErrNotFound) || api.StatusCode != 0 || api.Code != "InvalidResponse") {
			t.Fatalf("fail-closed err=%v", err)
		}
	}
}

func TestReportOnlyPolicyRejectsWritesAndGuardedReads(t *testing.T) {
	calls := 0
	match := func(DecisionTarget, *http.Request) bool { return true }
	client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(*http.Request) (*http.Response, error) { calls++; return nil, nil })}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{
		"write":   {Policy: ExactAPIKey, SideEffectFree: true, Match: match},
		"guarded": {Policy: ExactAPIKey, NeedsGuard: true, Match: match},
	}})
	ctx, _ := WithCredentialScope(context.Background())
	url := "http://example.test/"
	for _, tc := range []struct {
		route, method  string
		sideEffectFree bool
	}{{"write", http.MethodPost, true}, {"guarded", http.MethodGet, false}} {
		notSent := false
		req := Request{Method: tc.method, URL: url, APIKey: "test-key", SideEffectFree: tc.sideEffectFree, NotSent: &notSent, Decision: &DecisionRequest{Route: DecisionRouteID(tc.route), Method: tc.method, URL: url, Missing: ReportNotFound}}
		_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
		if err == nil || !notSent || calls != 0 {
			t.Fatalf("route=%s err=%v notSent=%v calls=%d", tc.route, err, notSent, calls)
		}
	}
}

func TestReportOnlyReadDoesNotPublishAbsenceProof(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	rule := &AbsenceRule{Name: "absence", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch { return Absent }}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }, Absence: rule}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Missing: ReportNotFound, AbsenceRule: "absence"}
	receipt, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var proof *AbsenceProof
	if !errors.Is(err, ErrNotFound) || errors.As(err, &proof) || receipt.Absence() != nil {
		t.Fatalf("err=%v proof=%v", err, proof)
	}
}

func TestDecisionReportOnlyMissingDoesNotIssueEvidence(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusNotFound)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := int(status.Load())
		w.WriteHeader(current)
		if current == http.StatusOK {
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	match := func(DecisionTarget, *http.Request) bool { return true }
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: ExactAPIKey, Match: match}, "write": {Policy: ExactAPIKey, NeedsGuard: true, Match: match}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Missing: ReportNotFound}
	req := Request{URL: server.URL, APIKey: "test-key", Decision: &descriptor}
	receipt, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	var api *APIError
	if receipt.state != nil || !errors.As(err, &api) || api.StatusCode != 404 || api.Code != "NotFound" || !errors.Is(err, ErrNotFound) {
		t.Fatalf("receipt=%v err=%v", receipt.state != nil, err)
	}
	descriptor.Missing = FailClosed
	_, err = client.DoDecisionJSON(ctx, req, &struct{}{})
	if errors.Is(err, ErrNotFound) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode != 0 {
		t.Fatalf("fail closed error=%v", err)
	}
	status.Store(http.StatusOK)
	descriptor.Missing = ReportNotFound
	receipt, err = client.DoDecisionJSON(ctx, req, &struct{}{})
	if err != nil || receipt.state != nil {
		t.Fatalf("success receipt=%v err=%v", receipt.state != nil, err)
	}
	if _, err = BindTarget(ctx, []DecisionEvidence{receipt}, DecisionRequest{Route: "write", Method: http.MethodDelete, URL: server.URL}); err == nil {
		t.Fatal("report-only read authorized preflight")
	}
}
