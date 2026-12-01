package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func refusalFixture(t *testing.T, status int, body string, class RefusalClass, requested string) (int, error) {
	t.Helper()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	if _, err := scope.Observe("secret-token"); err != nil {
		t.Fatal(err)
	}
	rule := &RefusalRule{Name: "in-use", Match: func(status int, _ string, body []byte, target DecisionTarget) RefusalClass {
		if strings.Contains(string(body), "contains the subnet") && target.ResourceID == "vpc-1" {
			return class
		}
		return NoRefusal
	}}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"write": {Policy: PublicDecision, Refusal: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "write", Method: http.MethodGet, URL: server.URL, Target: DecisionTarget{ResourceID: "vpc-1"}, RefusalRule: requested}
	_, err := client.DoDecisionJSON(ctx, Request{Operation: "test.Delete", Method: http.MethodGet, URL: server.URL, SkipAuth: true, Decision: &descriptor}, nil)
	return calls, err
}

func TestDecisionRefusalRule(t *testing.T) {
	const match = `{"message":"Cannot delete this VPC because it contains the subnet."}`
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		class     RefusalClass
		requested string
		want      RefusalClass
		sent      bool
	}{
		{"match in use", 400, match, InUse, "in-use", InUse, true},
		{"match busy", 409, match, Busy, "in-use", Busy, true},
		{"match conflict", 422, match, Conflict, "in-use", Conflict, true},
		{"no match", 400, `{"message":"other"}`, InUse, "in-use", NoRefusal, true},
		{"5xx ignored", 503, match, InUse, "in-use", NoRefusal, true},
		{"3xx ignored", 302, match, InUse, "in-use", NoRefusal, true},
		{"reflected credential", 400, `{"message":"contains the subnet secret-token"}`, InUse, "in-use", NoRefusal, true},
		{"wrong rule name", 400, match, InUse, "other", NoRefusal, false},
		{"missing rule name", 400, match, InUse, "", NoRefusal, false},
		{"unknown class", 400, match, RefusalClass(99), "in-use", NoRefusal, true},
		{"explicit no refusal", 400, match, NoRefusal, "in-use", NoRefusal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, err := refusalFixture(t, tc.status, tc.body, tc.class, tc.requested)
			var refusal *DecisionRefusal
			got := errors.As(err, &refusal)
			if got != (tc.want != NoRefusal) || (calls != 0) != tc.sent || err == nil {
				t.Fatalf("refusal=%v calls=%d err=%v", got, calls, err)
			}
			if got {
				if refusal.Class != tc.want || refusal.StatusCode != tc.status || refusal.Operation != "test.Delete" || strings.Contains(err.Error(), "subnet") {
					t.Fatalf("refusal=%+v text=%q", refusal, err.Error())
				}
				return
			}
			var api *APIError
			if errors.As(err, &api) && strings.Contains(api.Message, "subnet") {
				t.Fatalf("leaked body: %v", api)
			}
		})
	}
}

func TestDecisionRefusalRuleNameWithoutRuleIsRefused(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"write": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	descriptor := DecisionRequest{Route: "write", Method: http.MethodGet, URL: server.URL, RefusalRule: "in-use"}
	if _, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodGet, URL: server.URL, SkipAuth: true, Decision: &descriptor}, nil); err == nil || calls != 0 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
