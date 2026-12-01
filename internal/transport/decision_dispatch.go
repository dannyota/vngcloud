package transport

import (
	"context"
	"slices"
)

func validDecisionProbes(probes []ProbeKind) bool {
	return slices.Contains(probes, CallerProbe) && (len(probes) == 1 || len(probes) == 2 && slices.Contains(probes, ProjectProbe))
}

func (c *Client) prepareDecisionDispatch(ctx context.Context, req *Request) error {
	if req.Decision == nil {
		return nil
	}
	row := c.decisionRoutes[req.Decision.Route]
	if row.Policy != VerifyPrincipal && row.Policy != SameCredential {
		return nil
	}
	if !validDecisionProbes(row.Probes) {
		return decisionFailure(*req, 0)
	}
	identity, evidence, err := c.ResolveDecisionIdentity(ctx, *req)
	if err != nil {
		return err
	}
	if evidence.state == nil || evidence.state.credential == "" {
		return decisionFailure(*req, 0)
	}
	scope := CredentialScopeOf(ctx)
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.decisionRevoked {
		return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	if pin := req.Decision.Pin; pin != nil {
		if pin.state == nil || pin.state.scope != scope || pin.state.credential == "" {
			return decisionFailure(*req, 0)
		}
		if pin.state.credential != evidence.state.credential {
			scope.decisionRevoked = true
			return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
		}
	}
	if guard := req.Decision.Guard; guard != nil {
		if guard.state == nil || guard.state.scope != scope || guard.state.identity != identity {
			return decisionFailure(*req, 0)
		}
		if guard.state.credential != evidence.state.credential {
			scope.decisionRevoked = true
			return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
		}
	}
	req.decisionBearer = evidence.state.credential
	req.decisionVerified = identity
	req.decisionPublication.identity = identity
	return nil
}
