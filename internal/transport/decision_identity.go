package transport

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

type decisionIdentityKey struct {
	bearer       string
	route        DecisionRouteID
	project      ProjectScope
	projectProbe bool
}

type decisionIdentityResult struct {
	identity VerifiedIdentity
	evidence DecisionEvidence
}

// ResolveDecisionIdentity verifies the caller and the requested project.
func (c *Client) ResolveDecisionIdentity(ctx context.Context, req Request) (VerifiedIdentity, DecisionEvidence, error) {
	if req.NotSent != nil {
		*req.NotSent = true
	}
	if err := ctx.Err(); err != nil {
		return VerifiedIdentity{}, DecisionEvidence{}, err
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil || req.Decision == nil || c.verifyIdentity == nil || c.tokenSource == nil || req.SkipAuth || req.APIKey != "" {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	d := req.Decision
	row, ok := c.decisionRoutes[d.Route]
	body, bodyErr := jsonBody(req.Body)
	actual, err := http.NewRequestWithContext(ctx, req.Method, req.URL, nil)
	if err != nil || bodyErr != nil || checkRequestHeaders(req, true) != nil {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	actual.ContentLength = int64(len(body))
	if req.Body != nil {
		actual.Header.Set("Content-Type", "application/json")
	}
	actual.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		actual.Header.Set("User-Agent", c.userAgent)
	}
	for key, value := range req.Headers {
		if key != "" && value != "" {
			actual.Header.Set(key, value)
		}
	}
	actual.Header.Del("Idempotency-Key")
	actual.Header.Del("X-Idempotency-Key")
	if !ok || row.Match == nil || (row.Policy != VerifyPrincipal && row.Policy != SameCredential) || req.Once != row.Once || req.Idempotent != row.Idempotent || req.SideEffectFree != row.SideEffectFree || !decisionProbeResource(d.Route, d.Target, actual) || !row.Match(d.Target, actual) || !decisionIdentity(d, actual, body) || !slices.Contains(row.Probes, CallerProbe) {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	projectProbe := slices.Contains(row.Probes, ProjectProbe)
	if len(row.Probes) != 1 && (!projectProbe || len(row.Probes) != 2) {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	if projectProbe {
		if _, ok := decisionProbeURL(d.Route, d.Target, ProjectProbe); !ok {
			return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
		}
	}
	if err := c.EnsureToken(ctx); err != nil {
		return VerifiedIdentity{}, DecisionEvidence{}, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		bearer := c.currentToken().AccessToken
		if bearer == "" {
			return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
		}
		if err := c.checkPinnedBearer(scope, req, bearer); err != nil {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
		if err := req.observeSelectedBearer(ctx, bearer); err != nil {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
		key := decisionIdentityKey{bearer: bearer, route: d.Route, project: d.Target.Project, projectProbe: projectProbe}
		scope.mu.Lock()
		if row.Policy == SameCredential {
			if scope.decisionBearerBound && scope.decisionBearer != bearer {
				scope.decisionRevoked = true
			} else {
				scope.decisionBearer = bearer
				scope.decisionBearerBound = true
			}
		}
		if scope.decisionRevoked {
			scope.mu.Unlock()
			return VerifiedIdentity{}, DecisionEvidence{}, &APIError{Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
		}
		cached, found := scope.decisionIdentities[key]
		scope.mu.Unlock()
		if found {
			return cached.identity, cached.evidence, nil
		}
		identity, evidence, err := c.verifyDecisionIdentity(ctx, req, row, bearer, projectProbe)
		if err == nil {
			return identity, evidence, nil
		}
		var api *APIError
		if attempt != 0 || req.decisionRecovery != nil && *req.decisionRecovery || !errors.As(err, &api) || api.StatusCode != http.StatusUnauthorized {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
		if req.decisionRecovery != nil {
			*req.decisionRecovery = true
		}
		if err := c.invalidateAndRefresh(ctx, bearer); err != nil {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
	}
	return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
}

func (c *Client) verifyDecisionIdentity(ctx context.Context, req Request, row DecisionRoute, bearer string, projectProbe bool) (VerifiedIdentity, DecisionEvidence, error) {
	scope := CredentialScopeOf(ctx)
	probe := &IdentityProbe{client: c, route: req.Decision.Route, target: req.Decision.Target, bearer: bearer, beforeProbe: req.Decision.BeforeProbe}
	caller, evidence, err := c.verifyIdentity(ctx, probe, Principal{}, ProjectScope{})
	if err != nil {
		return VerifiedIdentity{}, DecisionEvidence{}, err
	}
	principal := caller.Principal
	if principal.Authority != "dashboard.console.greennode.ai" || strings.TrimSpace(principal.UserID) == "" || principal.AccountID <= 0 || (principal.UserType != "iam-user" && principal.UserType != "root-user" && principal.UserType != "user-sa") || evidence.state == nil || evidence.state.probe != probe || evidence.state.probeKind != CallerProbe {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	scope.mu.Lock()
	if scope.decisionPrincipalBound && scope.decisionPrincipal != principal {
		scope.decisionRevoked = true
	}
	if scope.decisionRevoked {
		scope.mu.Unlock()
		return VerifiedIdentity{}, DecisionEvidence{}, &APIError{Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	scope.decisionPrincipal = principal
	scope.decisionPrincipalBound = true
	scope.mu.Unlock()
	identity := caller
	if projectProbe {
		identity, evidence, err = c.verifyIdentity(ctx, probe, principal, req.Decision.Target.Project)
		if err != nil {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
		project := req.Decision.Target.Project
		if identity.Principal != principal {
			scope.mu.Lock()
			scope.decisionRevoked = true
			scope.mu.Unlock()
			return VerifiedIdentity{}, DecisionEvidence{}, &APIError{Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
		}
		if identity.Project.Product != project.Product || identity.Project.Region != project.Region || identity.Project.ID == "" || project.ID != "" && identity.Project.ID != project.ID || evidence.state == nil || evidence.state.probe != probe || evidence.state.probeKind != ProjectProbe {
			return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
		}
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return VerifiedIdentity{}, DecisionEvidence{}, err
	}
	if scope.decisionRevoked {
		return VerifiedIdentity{}, DecisionEvidence{}, &APIError{Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	if scope.exhausted || scope.redactionFailed {
		return VerifiedIdentity{}, DecisionEvidence{}, decisionFailure(req, 0)
	}
	evidence.state.identity = identity
	evidence.state.policy = row.Policy
	evidence.state.routes = c.decisionRoutes
	key := decisionIdentityKey{bearer: bearer, route: req.Decision.Route, project: req.Decision.Target.Project, projectProbe: projectProbe}
	if scope.decisionIdentities == nil {
		scope.decisionIdentities = make(map[decisionIdentityKey]decisionIdentityResult)
	}
	scope.decisionIdentities[key] = decisionIdentityResult{identity: identity, evidence: evidence}
	return identity, evidence, nil
}

func (c *Client) checkPinnedBearer(scope *CredentialScope, req Request, bearer string) error {
	for _, lock := range []*TargetLock{req.Decision.Pin, req.Decision.Guard} {
		if lock == nil {
			continue
		}
		if lock.state == nil || lock.state.scope != scope || lock.state.credential == "" {
			return decisionFailure(req, 0)
		}
		if lock.state.credential != bearer {
			scope.mu.Lock()
			scope.decisionRevoked = true
			scope.mu.Unlock()
			return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
		}
	}
	return nil
}
