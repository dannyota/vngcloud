package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMessageAbsenceUsesDecisionTarget(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		wantProof     bool
	}{
		{"content type only", strings.Repeat("x", 45) + " application/json missing", false},
		{"requested ID", strings.Repeat("x", 45) + " resource-1 missing", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"` + tc.message + `"}`))
			}))
			defer server.Close()
			ctx, _ := WithCredentialScope(context.Background())
			rule := &AbsenceRule{Name: "message", Match: MessageIDAbsence}
			client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Absence: rule, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
			d := DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, Target: DecisionTarget{ResourceID: "resource-1"}, AbsenceRule: "message"}
			evidence, err := client.DoDecisionJSON(ctx, Request{URL: server.URL, SkipAuth: true, Decision: &d}, &struct{}{})
			var proof *AbsenceProof
			if errors.As(err, &proof) != tc.wantProof || (evidence.Absence() != nil) != tc.wantProof {
				t.Fatalf("proof=%v err=%v", proof, err)
			}
		})
	}
}
