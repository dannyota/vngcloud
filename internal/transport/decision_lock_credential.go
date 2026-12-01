package transport

import "context"

// CheckLockCredential returns nil only when the bearer the client would send now is the one the lock was bound with.
func (c *Client) CheckLockCredential(ctx context.Context, operation string, lock *TargetLock) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if lock == nil || lock.state == nil || lock.state.scope == nil || lock.state.scope != CredentialScopeOf(ctx) || c.tokenSource == nil || lock.state.credential == "" {
		return decisionFailure(Request{Operation: operation}, 0)
	}
	if err := c.EnsureToken(ctx); err != nil {
		return err
	}
	scope := lock.state.scope
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.decisionRevoked || scope.decisionBearerBound && scope.decisionBearer != lock.state.credential && lock.state.policy == SameCredential {
		scope.decisionRevoked = true
		return &APIError{Operation: operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	if c.currentToken().AccessToken != lock.state.credential {
		scope.decisionRevoked = true
		return &APIError{Operation: operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	return nil
}
