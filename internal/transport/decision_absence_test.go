package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecisionAbsenceProof(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`missing`))
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	rule := &AbsenceRule{Name: "detail", Match: func(status int, _ string, body []byte, _ DecisionTarget) AbsenceMatch {
		if status == 404 && string(body) == "missing" {
			return Absent
		}
		return NoAbsence
	}}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
	req := Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}
	var output struct{}
	evidence, err := client.DoDecisionJSON(ctx, req, &output)
	var proof *AbsenceProof
	if !errors.As(err, &proof) || evidence.Absence() != proof || proof.Kind() != Absent || !proof.Matches(ctx, descriptor, Absent) {
		t.Fatalf("proof=%v err=%v", proof, err)
	}
	reportOnly := descriptor
	reportOnly.Missing = ReportNotFound
	if proof.Matches(ctx, reportOnly, Absent) {
		t.Fatal("proof matched a report-only request")
	}
	scope.mu.Lock()
	scope.decisionRevoked = true
	scope.mu.Unlock()
	if proof.Matches(ctx, descriptor, Absent) {
		t.Fatal("revoked proof matched")
	}
}

func TestDecisionClassifierAndCandidate(t *testing.T) {
	for _, tc := range []struct {
		name, requested string
		status          int
		body            string
		match           AbsenceMatch
		wantProof, sent bool
	}{
		{"missing rule", "", 200, `{}`, NoAbsence, false, false},
		{"wrong rule", "wrong", 200, `{}`, NoAbsence, false, false},
		{"envelope absence", "detail", 200, `{}`, Absent, true, true},
		{"candidate", "detail", 200, `{}`, AbsenceCandidate, false, true},
		{"lookalike 404", "detail", 404, `{}`, NoAbsence, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			ctx, _ := WithCredentialScope(context.Background())
			rule := &AbsenceRule{Name: "detail", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch { return tc.match }}
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: tc.requested}
			evidence, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
			var proof *AbsenceProof
			if errors.As(err, &proof) != tc.wantProof || (evidence.Absence() != nil) != tc.wantProof || (calls != 0) != tc.sent {
				t.Fatalf("calls=%d proof=%v error=%v", calls, proof, err)
			}
			if !tc.wantProof && err == nil {
				t.Fatal("expected refusal")
			}
			var api *APIError
			if errors.As(err, &api) && api.StatusCode != 0 {
				t.Fatalf("exposed status %d", api.StatusCode)
			}
		})
	}
}

func TestDecisionAbsenceBodyLimitsAndReflection(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		max        int64
		secret     string
		want       bool
	}{
		{"at cap", "missing", 7, "", true},
		{"over cap", "missing!", 7, "", false},
		{"reflected credential", `{"value":"secret"}`, 100, "secret", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404); _, _ = w.Write([]byte(tc.body)) }))
			defer server.Close()
			ctx, scope := WithCredentialScope(context.Background())
			if tc.secret != "" {
				if _, err := scope.Observe(tc.secret); err != nil {
					t.Fatal(err)
				}
			}
			rule := &AbsenceRule{Name: "detail", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch { return Absent }}
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
			_, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, MaxBody: tc.max, SkipAuth: true, Decision: &descriptor}, &struct{}{})
			var proof *AbsenceProof
			if errors.As(err, &proof) != tc.want {
				t.Fatalf("proof %v error %v", proof, err)
			}
		})
	}
}

type absenceBrokenBody struct {
	io.Reader
	failRead, failClose bool
}

func (b *absenceBrokenBody) Read(p []byte) (int, error) {
	if b.failRead {
		return 0, errors.New("read failed")
	}
	return b.Reader.Read(p)
}
func (b *absenceBrokenBody) Close() error {
	if b.failClose {
		return errors.New("close failed")
	}
	return nil
}

func TestDecisionAbsenceRejectsReadAndCloseFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		read, close bool
	}{{"read", true, false}, {"close", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := WithCredentialScope(context.Background())
			rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 404, Header: make(http.Header), Body: &absenceBrokenBody{Reader: strings.NewReader("missing"), failRead: tc.read, failClose: tc.close}, Request: r}, nil
			})
			rule := &AbsenceRule{Name: "detail", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch { return Absent }}
			client := New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: "http://localhost/example", AbsenceRule: "detail"}
			_, err := client.DoDecisionJSON(ctx, Request{URL: descriptor.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
			var proof *AbsenceProof
			if err == nil || errors.As(err, &proof) {
				t.Fatalf("unexpected proof: %v", err)
			}
		})
	}
}

func TestDecisionAbsenceCannotBeUsedAsOrdinaryReceipt(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	route := DecisionRoute{NeedsGuard: true, Policy: PublicDecision}
	state := &decisionEvidenceState{scope: scope, routes: map[DecisionRouteID]DecisionRoute{"write": route}}
	state.absence = &AbsenceProof{state: state, kind: Absent}
	_, err := BindTarget(ctx, []DecisionEvidence{{state: state}}, DecisionRequest{Route: "write"})
	if err == nil {
		t.Fatal("absence receipt accepted as ordinary evidence")
	}
}

func TestDecisionAbsenceRejectsXMLReflection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`<Error><Code>se&#99;ret</Code></Error>`))
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	if _, err := scope.Observe("secret"); err != nil {
		t.Fatal(err)
	}
	rule := &AbsenceRule{Name: "detail", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch { return Absent }}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
	_, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var proof *AbsenceProof
	if err == nil || errors.As(err, &proof) {
		t.Fatalf("unexpected proof: %v", err)
	}
}

func TestDecisionAbsenceRevokedBeforePublication(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	rule := &AbsenceRule{Name: "detail", Match: func(int, string, []byte, DecisionTarget) AbsenceMatch {
		scope.mu.Lock()
		scope.decisionRevoked = true
		scope.mu.Unlock()
		return Absent
	}}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
	receipt, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var proof *AbsenceProof
	if !errors.Is(err, ErrDecisionRevoked) || errors.As(err, &proof) || receipt.Absence() != nil {
		t.Fatalf("receipt=%v err=%v", receipt.Absence(), err)
	}
}

func TestDecisionAbsenceXMLDeclaration(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code></Error>`))
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	rule := &AbsenceRule{Name: "detail", Match: func(status int, _ string, body []byte, _ DecisionTarget) AbsenceMatch {
		if status == 404 && strings.Contains(string(body), "NoSuchKey") {
			return Absent
		}
		return NoAbsence
	}}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, AbsenceRule: "detail"}
	_, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &descriptor}, &struct{}{})
	var proof *AbsenceProof
	if !errors.As(err, &proof) || !proof.Matches(ctx, descriptor, Absent) {
		t.Fatalf("proof=%v err=%v", proof, err)
	}
}

func TestAbsenceXMLWithParentTextBeforeChild(t *testing.T) {
	body := []byte(`<Error>prefix<Code>NoSuchKey</Code>suffix</Error>`)
	if unsafeAbsenceBody(body, map[string]bool{"unrelated-secret": true}) {
		t.Fatal("rejected safe XML")
	}
}
