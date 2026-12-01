package transport

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func doDecisionTestStatus(t *testing.T, client *Client, ctx context.Context, req Request, out any) (int, error) {
	t.Helper()
	ctx, scope := WithCredentialScope(ctx)
	descriptor := *req.Decision
	descriptor.Route = "test.decision"
	route := DecisionRoute{Policy: PublicDecision, Once: req.Once, Idempotent: req.Idempotent, SideEffectFree: req.SideEffectFree, Match: func(DecisionTarget, *http.Request) bool { return true }}
	credential := req.APIKey
	switch {
	case credential != "":
		route.Policy = ExactAPIKey
		route.NeedsGuard = true
	case client.tokenSource != nil && !req.SkipAuth:
		if err := client.EnsureToken(ctx); err != nil {
			return 0, err
		}
		credential = client.currentToken().AccessToken
		route.Policy = SameCredential
		route.NeedsGuard = true
	default:
		req.SkipAuth = true
	}
	client.decisionRoutes = copyDecisionRoutes(map[DecisionRouteID]DecisionRoute{descriptor.Route: route})
	if route.NeedsGuard {
		evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: descriptor.Target, policy: route.Policy, credential: credential, routes: client.decisionRoutes}}
		guard, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
		if err != nil {
			return 0, err
		}
		descriptor.Guard = guard
	}
	req.Decision = &descriptor
	_, err := client.DoDecisionJSON(ctx, req, out)
	if err == nil {
		return http.StatusOK, nil
	}
	var api *APIError
	if errors.As(err, &api) {
		return api.StatusCode, err
	}
	return 0, err
}

func doDecisionTest(t *testing.T, client *Client, ctx context.Context, req Request, out any) error {
	t.Helper()
	_, err := doDecisionTestStatus(t, client, ctx, req, out)
	return err
}
