package transport

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type rotatingToken struct{ generation atomic.Int32 }

func (r *rotatingToken) Token(context.Context) (Token, error) {
	return Token{AccessToken: []string{"token-1", "token-2"}[r.generation.Load()], ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*rotatingToken) Invalidate(string) {}

func lockedClient(t *testing.T, source TokenSource) (context.Context, *Client, *TargetLock) {
	t.Helper()
	ctx, scope := WithCredentialScope(context.Background())
	client := New(Config{TokenSource: source})
	target := DecisionTarget{ResourceID: "one"}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: VerifyPrincipal, credential: "token-1", routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: VerifyPrincipal, NeedsGuard: true}}}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, DecisionRequest{Route: "delete", Target: target})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, client, lock
}

func TestCheckLockCredentialAcceptsTheBoundBearer(t *testing.T) {
	ctx, client, lock := lockedClient(t, &rotatingToken{})
	if err := client.CheckLockCredential(ctx, "op", lock); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckLockCredentialRevokesAfterARefresh(t *testing.T) {
	source := &rotatingToken{}
	ctx, client, lock := lockedClient(t, source)
	if err := client.CheckLockCredential(ctx, "op", lock); err != nil {
		t.Fatal(err)
	}
	source.generation.Store(1)
	client.mu.Lock()
	client.token = &Token{AccessToken: "token-1"}
	client.mu.Unlock()
	if err := client.CheckLockCredential(ctx, "op", lock); !errors.Is(err, ErrDecisionRevoked) {
		t.Fatalf("err = %v, want ErrDecisionRevoked", err)
	}
	if err := client.CheckLockCredential(ctx, "op", lock); !errors.Is(err, ErrDecisionRevoked) {
		t.Fatalf("err = %v, want a sticky ErrDecisionRevoked", err)
	}
}

func TestCheckLockCredentialRefusesForeignOrMissingState(t *testing.T) {
	ctx, client, lock := lockedClient(t, &rotatingToken{})
	otherCtx, _ := WithCredentialScope(context.Background())
	for name, call := range map[string]func() error{
		"nil lock":    func() error { return client.CheckLockCredential(ctx, "op", nil) },
		"other scope": func() error { return client.CheckLockCredential(otherCtx, "op", lock) },
		"no token":    func() error { return New(Config{}).CheckLockCredential(ctx, "op", lock) },
		"canceled ctx": func() error {
			c, cancel := context.WithCancel(ctx)
			cancel()
			return client.CheckLockCredential(c, "op", lock)
		},
	} {
		if call() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckLockCredentialErrorsCarryTheOperation(t *testing.T) {
	source := &rotatingToken{}
	ctx, client, lock := lockedClient(t, source)
	source.generation.Store(1)
	client.mu.Lock()
	client.token = &Token{AccessToken: "token-1"}
	client.mu.Unlock()
	var api *APIError
	if err := client.CheckLockCredential(ctx, "service.Op", lock); !errors.As(err, &api) || api.Operation != "service.Op" || !errors.Is(err, ErrDecisionRevoked) {
		t.Fatalf("revoked err = %#v", err)
	}
	if err := client.CheckLockCredential(ctx, "service.Op", nil); !errors.As(err, &api) || api.Operation != "service.Op" {
		t.Fatalf("nil lock err = %#v", err)
	}
}
