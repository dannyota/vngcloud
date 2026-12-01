package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

type unauthorizedFixture struct {
	ctx    context.Context
	scope  *CredentialScope
	client *Client
	rows   map[DecisionRouteID]DecisionRoute
	source *testTokenSource
	calls  *atomic.Int32
}

func newUnauthorizedFixture(t *testing.T, handler func(call int32, w http.ResponseWriter)) unauthorizedFixture {
	t.Helper()
	return newRoutedUnauthorizedFixture(t, 1, func(call int32, w http.ResponseWriter, _ *http.Request) { handler(call, w) })
}

func newRoutedUnauthorizedFixture(t *testing.T, retries int, handler func(call int32, w http.ResponseWriter, r *http.Request)) unauthorizedFixture {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(calls.Add(1), w, r) }))
	t.Cleanup(server.Close)
	ctx, scope := WithCredentialScope(context.Background())
	rows := map[DecisionRouteID]DecisionRoute{"vks.cluster.delete": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}}
	source := &testTokenSource{}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: rows, TokenSource: source, VerifyIdentity: fixtureDecisionIdentity, RetryCount: retries, RetryInterval: time.Millisecond})
	return unauthorizedFixture{ctx: ctx, scope: scope, client: client, rows: rows, source: source, calls: &calls}
}

func (f unauthorizedFixture) delete(t *testing.T, cluster string) error {
	t.Helper()
	target := DecisionTarget{Product: routes.ProductVKS, Region: "han-1", ResourceID: cluster}
	url := endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VKS + "v1/clusters/" + cluster
	write := DecisionRequest{Route: "vks.cluster.delete", Method: http.MethodDelete, URL: url, Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: f.scope, target: target, policy: VerifyPrincipal, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: f.rows}}
	lock, err := BindTarget(f.ctx, []DecisionEvidence{evidence}, write)
	if err != nil {
		t.Fatal(err)
	}
	write.Guard = lock
	_, err = f.client.DoDecisionJSON(f.ctx, Request{Method: http.MethodDelete, URL: url, OK: []int{http.StatusOK}, Decision: &write}, &struct{}{})
	return err
}

func (f unauthorizedFixture) possiblyMutated() bool {
	var sent bool
	f.scope.WithFinalSnapshot(func(_, _ []string, mutated bool, _ error) { sent = mutated })
	return sent
}

func TestSingleUnauthorizedWriteIsNotAPossibleMutation(t *testing.T) {
	f := newUnauthorizedFixture(t, func(_ int32, w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
	err := f.delete(t, "cluster-one")
	var api *APIError
	if !errors.Is(err, ErrDecisionRevoked) || !errors.As(err, &api) || api.StatusCode != http.StatusUnauthorized || api.Code != "Unauthorized" || f.calls.Load() != 1 || f.possiblyMutated() {
		t.Fatalf("calls=%d mutated=%v error=%v", f.calls.Load(), f.possiblyMutated(), err)
	}
}

func TestUnauthorizedAfterAnEarlierServerErrorStaysAPossibleMutation(t *testing.T) {
	f := newUnauthorizedFixture(t, func(call int32, w http.ResponseWriter) {
		if call == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	err := f.delete(t, "cluster-one")
	if err == nil || f.calls.Load() != 2 || !f.possiblyMutated() {
		t.Fatalf("calls=%d mutated=%v error=%v", f.calls.Load(), f.possiblyMutated(), err)
	}
}

func TestUnauthorizedSecondWriteInAScopeStaysAPossibleMutation(t *testing.T) {
	f := newUnauthorizedFixture(t, func(call int32, w http.ResponseWriter) {
		if call == 1 {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	if err := f.delete(t, "cluster-one"); err != nil {
		t.Fatal(err)
	}
	err := f.delete(t, "cluster-two")
	if err == nil || f.calls.Load() != 2 || !f.possiblyMutated() {
		t.Fatalf("calls=%d mutated=%v error=%v", f.calls.Load(), f.possiblyMutated(), err)
	}
}

func TestUnauthorizedWriteBesideAnAmbiguousWriteStaysAPossibleMutation(t *testing.T) {
	for _, refused := range []string{"cluster-one", "cluster-two"} {
		t.Run(refused, func(t *testing.T) {
			var arrived sync.WaitGroup
			arrived.Add(2)
			f := newRoutedUnauthorizedFixture(t, 0, func(_ int32, w http.ResponseWriter, r *http.Request) {
				arrived.Done()
				arrived.Wait()
				if strings.HasSuffix(r.URL.Path, refused) {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.WriteHeader(http.StatusBadGateway)
			})
			errs := make(chan error, 2)
			for _, cluster := range []string{"cluster-one", "cluster-two"} {
				go func() { errs <- f.delete(t, cluster) }()
			}
			for range 2 {
				if err := <-errs; err == nil {
					t.Fatal("a write succeeded")
				}
			}
			if f.calls.Load() != 2 || !f.possiblyMutated() {
				t.Fatalf("calls=%d mutated=%v", f.calls.Load(), f.possiblyMutated())
			}
		})
	}
}

func TestRestoredMutationEvidenceCountsAsASend(t *testing.T) {
	for name, restore := range map[string]func(*CredentialScope){
		"mutation evidence": (*CredentialScope).RestoreMutationEvidence,
		"blocked mutation":  (*CredentialScope).RestoreBlockedMutation,
	} {
		t.Run(name, func(t *testing.T) {
			f := newUnauthorizedFixture(t, func(_ int32, w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
			restore(f.scope)
			if f.scope.mutationSends != 1 || !f.scope.mutationSent {
				t.Fatalf("sends=%d sent=%v", f.scope.mutationSends, f.scope.mutationSent)
			}
			if name == "blocked mutation" {
				return
			}
			if err := f.delete(t, "cluster-one"); err == nil || !f.possiblyMutated() {
				t.Fatalf("mutated=%v error=%v", f.possiblyMutated(), err)
			}
		})
	}
}
