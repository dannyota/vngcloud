package transport

import (
	"net/http"
	"testing"
)

func TestOpaqueRouteRegistrationRequiresGuardAndDisjointStatuses(t *testing.T) {
	match := func(DecisionTarget, *http.Request) bool { return true }
	for _, tc := range []struct {
		name string
		row  DecisionRoute
	}{
		{"unprotected", DecisionRoute{Match: match, OpaqueSuccess: []int{202}}},
		{"overlap", DecisionRoute{Match: match, NeedsGuard: true, EmptySuccess: []int{202}, OpaqueSuccess: []int{202}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("invalid route did not fail construction")
				}
			}()
			_ = New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"bad": tc.row}})
		})
	}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"valid": {Match: match, NeedsGuard: true, OpaqueSuccess: []int{202}}}})
	if _, ok := client.decisionRoutes["valid"]; !ok {
		t.Fatal("refused valid opaque route")
	}
}

func TestPreflightReceiptRejectsEmptySuccess(t *testing.T) {
	if preflightReceipt(&decisionEvidenceState{empty: true}, DecisionRoute{}) {
		t.Fatal("empty receipt accepted as preflight")
	}
}
