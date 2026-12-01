package transport

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// ErrCredentialLimit reports exhausted credential observation capacity.
var ErrCredentialLimit = errors.New("credential safety limit exceeded")

// ErrDecisionRevoked reports revoked decision identity continuity.
var ErrDecisionRevoked = errors.New("decision identity revoked")

// ErrRedactionLimit reports exhausted redaction capacity.
var ErrRedactionLimit = errors.New("redaction safety limit exceeded")

type credentialScopeKey struct{}

// CredentialScope retains bounded credentials for an operation.
type CredentialScope struct {
	mu                      sync.Mutex
	values                  []string
	seen                    map[string]struct{}
	bytes                   int
	exhausted               bool
	decisionRevoked         bool
	decisionProject         VerifiedIdentity
	decisionProjectBound    bool
	decisionSignedPair      [32]byte
	decisionSignedPairBound bool
	decisionBearer          string
	decisionBearerBound     bool
	decisionPrincipal       Principal
	decisionPrincipalBound  bool
	decisionIdentities      map[decisionIdentityKey]decisionIdentityResult
	decisionReceiptSequence uint64
	decisionSourceBytes     int
	mutationSent            bool
	mutationSends           int
	captureForbidden        bool
	redactions              []string
	redactionSeen           map[string]struct{}
	redactionBytes          int
	redactionFailed         bool
}

// WithCredentialScope creates or inherits an operation scope.
func WithCredentialScope(ctx context.Context) (context.Context, *CredentialScope) {
	if scope, ok := ctx.Value(credentialScopeKey{}).(*CredentialScope); ok {
		return ctx, scope
	}
	scope := &CredentialScope{seen: make(map[string]struct{}), redactionSeen: make(map[string]struct{})}
	ctx = context.WithValue(ctx, credentialScopeKey{}, scope)
	return ctx, scope
}

// AddRedaction retains a value for transport error and log redaction.
func AddRedaction(ctx context.Context, value string) error {
	scope, ok := ctx.Value(credentialScopeKey{}).(*CredentialScope)
	if !ok || scope == nil {
		return ErrRedactionLimit
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.redactionFailed {
		return ErrRedactionLimit
	}
	if value == "" {
		return nil
	}
	if _, exists := scope.redactionSeen[value]; exists {
		return nil
	}
	if len(scope.redactions) >= 1024 || len(value) > (4<<20)-scope.redactionBytes {
		scope.redactionFailed = true
		return ErrRedactionLimit
	}
	value = strings.Clone(value)
	scope.redactionSeen[value] = struct{}{}
	scope.redactions = append(scope.redactions, value)
	scope.redactionBytes += len(value)
	return nil
}

func (s *CredentialScope) redactionSnapshot() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.redactionFailed {
		return nil, ErrRedactionLimit
	}
	return append([]string(nil), s.redactions...), nil
}

// CredentialScopeOf returns the scope attached to ctx, if present.
func CredentialScopeOf(ctx context.Context) *CredentialScope {
	scope, _ := ctx.Value(credentialScopeKey{}).(*CredentialScope)
	return scope
}

// Credentials returns the current credential history without changing it.
func Credentials(ctx context.Context) ([]string, error) {
	if scope, ok := ctx.Value(credentialScopeKey{}).(*CredentialScope); ok {
		return scope.Observe("")
	}
	return nil, nil
}

// ContextWithCredentialScope attaches a retained scope to an operation.
func ContextWithCredentialScope(ctx context.Context, scope *CredentialScope) context.Context {
	return context.WithValue(ctx, credentialScopeKey{}, scope)
}

// ForbidCapture records that a scope can perform a write.
func (s *CredentialScope) ForbidCapture() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.captureForbidden = true
}

func (s *CredentialScope) captureAllowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.captureForbidden && !s.mutationSent && !s.exhausted && !s.decisionRevoked && !s.redactionFailed
}

// RestoreMutationEvidence retains a previously observed possible mutation.
func (s *CredentialScope) RestoreMutationEvidence() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mutationSent = true
	s.mutationSends++
}

// RestoreBlockedMutation restores safe send and exhaustion evidence from a retained block.
func (s *CredentialScope) RestoreBlockedMutation() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mutationSent = true
	s.mutationSends++
	s.exhausted = true
}

// WithFinalSnapshot reads credentials, redactions and send evidence atomically.
func (s *CredentialScope) WithFinalSnapshot(fn func([]string, []string, bool, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.exhausted {
		err = ErrCredentialLimit
	}
	if s.decisionRevoked {
		err = errors.Join(err, ErrDecisionRevoked)
	}
	fn(append([]string(nil), s.values...), append([]string(nil), s.redactions...), s.mutationSent, err)
}

// Observe admits a credential and returns the retained snapshot.
func (s *CredentialScope) Observe(value string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.decisionRevoked {
		return append([]string(nil), s.values...), ErrDecisionRevoked
	}
	if s.exhausted {
		return append([]string(nil), s.values...), ErrCredentialLimit
	}
	if value != "" {
		if _, ok := s.seen[value]; !ok {
			if len(s.values) >= 256 || len(value) > (1<<20)-s.bytes {
				s.exhausted = true
				return append([]string(nil), s.values...), ErrCredentialLimit
			}
			value = strings.Clone(value)
			s.seen[value] = struct{}{}
			s.values = append(s.values, value)
			s.bytes += len(value)
		}
	}
	return append([]string(nil), s.values...), nil
}
