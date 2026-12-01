package transport

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

type credentialScreenKey struct{}
type privateResponsesKey struct{}
type scopedOperationKey struct{}
type scopedOperation struct {
	name     string
	readOnly bool
}

// WithScopedOperation marks the owner of a credential scope.
func WithScopedOperation(ctx context.Context, op string, readOnly bool) context.Context {
	return context.WithValue(ctx, scopedOperationKey{}, scopedOperation{name: op, readOnly: readOnly})
}

//nolint:revive // Marks sensitive operation responses internally.
func WithPrivateResponses(ctx context.Context) context.Context {
	return context.WithValue(ctx, privateResponsesKey{}, true)
}

// WithCredentialScreen validates the credential snapshot at dispatch.
func WithCredentialScreen(ctx context.Context, screen func([]string) error) context.Context {
	ctx, _ = WithCredentialScope(ctx)
	previous, _ := ctx.Value(credentialScreenKey{}).(func([]string) error)
	if previous != nil {
		current := screen
		screen = func(values []string) error {
			if err := previous(slices.Clone(values)); err != nil {
				return err
			}
			if current != nil {
				return current(slices.Clone(values))
			}
			return nil
		}
	}
	return context.WithValue(ctx, credentialScreenKey{}, screen)
}

func (r *Request) observeSelectedBearer(ctx context.Context, credential string) error {
	if credential == "" || r.APIKey != "" || r.SkipAuth {
		return nil
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.decisionBearerBound && credential != scope.decisionBearer {
		scope.decisionRevoked = true
	}
	if scope.decisionRevoked {
		return &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "decision identity revoked; response withheld", Err: ErrDecisionRevoked}
	}
	return nil
}

func (r *Request) observeCredential(ctx context.Context, credential string) error {
	var values []string
	var privateValues []string
	scope, scoped := ctx.Value(credentialScopeKey{}).(*CredentialScope)
	if scoped {
		var err error
		values, err = scope.Observe(credential)
		if err != nil {
			return &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: err}
		}
		redactions, redactionErr := scope.redactionSnapshot()
		if redactionErr != nil {
			return &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "redaction safety limit exceeded; response withheld", Err: redactionErr}
		}
		privateValues = redactions
		values = append(values, redactions...)
	}
	if !scoped {
		return nil
	}
	_, screened := ctx.Value(credentialScreenKey{}).(func([]string) error)
	private, _ := ctx.Value(privateResponsesKey{}).(bool)
	outerOp, hasOwner := ctx.Value(scopedOperationKey{}).(scopedOperation)
	if screened || private || len(privateValues) > 0 || (!hasOwner || !outerOp.readOnly || outerOp.name != r.Operation || (r.Method != http.MethodGet && r.Method != http.MethodHead)) {
		r.Sensitive = true
	}
	r.Redact = append([]string(nil), r.Redact...)
	for _, value := range values {
		if value != "" && !slices.Contains(r.Redact, value) {
			r.Redact = append(r.Redact, value)
		}
	}
	return nil
}

func (r *Request) authorizeCredential(ctx context.Context, credential string, actual *http.Request, body []byte) (func(), error) {
	scope, ok := ctx.Value(credentialScopeKey{}).(*CredentialScope)
	if !ok || scope == nil {
		if r.Decision != nil && r.Decision.Guard != nil {
			return nil, decisionFailure(*r, 0)
		}
		return func() {}, nil
	}
	scope.mu.Lock()
	if scope.decisionBearerBound && credential != "" && r.APIKey == "" && !r.SkipAuth && credential != scope.decisionBearer {
		scope.decisionRevoked = true
	}
	if scope.decisionRevoked {
		scope.mu.Unlock()
		return nil, &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "decision identity revoked; response withheld", Err: ErrDecisionRevoked}
	}
	if scope.exhausted {
		scope.mu.Unlock()
		return nil, &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: ErrCredentialLimit}
	}
	if scope.redactionFailed {
		scope.mu.Unlock()
		return nil, &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "redaction safety limit exceeded; response withheld", Err: ErrRedactionLimit}
	}
	if screen, ok := ctx.Value(credentialScreenKey{}).(func([]string) error); ok && screen != nil {
		if err := screen(append([]string(nil), scope.values...)); err != nil {
			scope.mu.Unlock()
			return nil, &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: err}
		}
	}
	if r.Decision != nil && !decisionSourceHandoff(scope, r.Decision, actual, body, credential, r.decisionVerified) {
		scope.mu.Unlock()
		return nil, decisionFailure(*r, 0)
	}
	if r.Decision != nil && r.Decision.Guard != nil {
		if err := checkTargetLock(ctx, r.Decision, credential); err != nil {
			scope.mu.Unlock()
			if errors.Is(err, ErrDecisionRevoked) {
				return nil, &APIError{Operation: r.Operation, Code: "InvalidResponse", Message: "decision identity revoked; response withheld", Err: err}
			}
			return nil, decisionFailure(*r, 0)
		}
		lock := r.Decision.Guard.state
		if r.Decision.Route == lock.request.Route {
			if r.decisionPublication == nil || lock.publication != nil && lock.publication != r.decisionPublication {
				scope.mu.Unlock()
				return nil, decisionFailure(*r, 0)
			}
			lock.publication = r.decisionPublication
		}
	}
	for _, value := range scope.values {
		if !slices.Contains(r.Redact, value) {
			r.Redact = append(r.Redact, value)
		}
	}
	for _, value := range scope.redactions {
		if !slices.Contains(r.Redact, value) {
			r.Redact = append(r.Redact, value)
		}
	}
	if r.decisionPublication != nil {
		if scope.decisionReceiptSequence == ^uint64(0) {
			scope.mu.Unlock()
			return nil, decisionFailure(*r, 0)
		}
		scope.decisionReceiptSequence++
		r.decisionPublication.dispatchSequence = scope.decisionReceiptSequence
	}
	if !r.SideEffectFree && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		if u := r.mutationUndo; u != nil {
			if u.sends == 0 {
				u.priorSends, u.priorSent = scope.mutationSends, scope.mutationSent
			}
			u.sends++
		}
		scope.mutationSent = true
		scope.mutationSends++
	}
	return scope.mu.Unlock, nil
}

func (r *Request) resetSentCredentials() {
	if r.SentCredential != nil {
		*r.SentCredential = ""
	}
	if r.SentCredentials == nil {
		r.SentCredentials = new([]string)
	} else {
		*r.SentCredentials = nil
	}
}

func (r Request) recordSentCredential(credential string) {
	if r.SentCredential != nil {
		*r.SentCredential = credential
	}
	if credential != "" && !slices.Contains(*r.SentCredentials, credential) {
		*r.SentCredentials = append(*r.SentCredentials, credential)
	}
}

// DoRaw sends req and returns the response's status, its Content-Type
// header, and the raw body, without decoding JSON and without treating any
// status as an error. It never rides a cookie: it sends req through a copy
// of the underlying *http.Client with Jar cleared, so a caller-configured
// cookie jar never reaches the request. The shared send path enforces
// the SDK's same-scheme, same-host redirect rule even when the client is one
// the caller supplied. It otherwise applies the same retry policy and, when
// req.SkipAuth is not set, the same token handling as DoJSONStatus.
func (c *Client) DoRaw(ctx context.Context, req Request) (int, string, []byte, error) {
	if req.Decision != nil {
		if req.NotSent != nil {
			*req.NotSent = true
		}
		return 0, "", nil, decisionFailure(req, 0)
	}
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	req.resetSentCredentials()
	if err := req.observeCredential(ctx, ""); err != nil {
		if req.NotSent != nil {
			*req.NotSent = true
		}
		return 0, "", nil, err
	}
	status, contentType, body, err := c.doAuthenticated(ctx, req, c.rawClient())
	if observeErr := req.observeCredential(ctx, ""); observeErr != nil {
		return status, "", nil, observeErr
	}
	return status, contentType, body, err
}

type mutationUndo struct {
	sends      int
	priorSends int
	priorSent  bool
}

func (u *mutationUndo) restore(scope *CredentialScope) bool {
	if u == nil || scope == nil {
		return false
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if u.sends != 1 || u.priorSends != 0 || u.priorSent || scope.mutationSends != 1 {
		return false
	}
	scope.mutationSent = false
	scope.mutationSends = 0
	return true
}
