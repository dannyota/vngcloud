package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/jsonresponse"
)

func pinFixture(t *testing.T, credential string, status int) (context.Context, *Client, *atomic.Int32, *testTokenSource, DecisionRequest, DecisionRequest) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	match := func(DecisionTarget, *http.Request) bool { return true }
	callerProbe := []ProbeKind{CallerProbe}
	rows := map[DecisionRouteID]DecisionRoute{
		"monitor.synthetic.delete": {Policy: VerifyPrincipal, Probes: callerProbe, NeedsGuard: true, Match: match},
		"monitor.synthetic.get":    {Policy: VerifyPrincipal, Probes: callerProbe, Match: match},
	}
	write := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: VerifyPrincipal, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: credential, routes: rows}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
	if err != nil {
		t.Fatal(err)
	}
	write.Guard = lock
	read := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: fixtureDecisionURL(), Target: target, Schema: jsonresponse.ExactSchema{Open: true}, Pin: lock}
	source := &testTokenSource{}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: rows, TokenSource: source, VerifyIdentity: fixtureDecisionIdentity})
	return ctx, client, &calls, source, read, write
}

func TestPinnedReadAcceptsTheBoundBearer(t *testing.T) {
	ctx, client, calls, _, read, _ := pinFixture(t, "token-1", http.StatusOK)
	if _, err := client.DoDecisionJSON(ctx, Request{URL: read.URL, Decision: &read}, &struct{}{}); err != nil || calls.Load() != 1 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestPinnedReadDoesNotResendUnderARefreshedBearerAfter401(t *testing.T) {
	ctx, client, calls, source, read, _ := pinFixture(t, "token-1", http.StatusUnauthorized)
	_, err := client.DoDecisionJSON(ctx, Request{URL: read.URL, Decision: &read}, &struct{}{})
	if !errors.Is(err, ErrDecisionRevoked) || calls.Load() != 1 || source.count.Load() != 2 {
		t.Fatalf("calls=%d tokens=%d error=%v", calls.Load(), source.count.Load(), err)
	}
	if _, err := client.DoDecisionJSON(ctx, Request{URL: read.URL, Decision: &read}, &struct{}{}); !errors.Is(err, ErrDecisionRevoked) || calls.Load() != 1 {
		t.Fatalf("the revocation is not sticky: calls=%d error=%v", calls.Load(), err)
	}
}

func TestPinnedReadRefusesAForeignBearerBeforeAnySend(t *testing.T) {
	ctx, client, calls, _, read, _ := pinFixture(t, "token-0", http.StatusOK)
	if _, err := client.DoDecisionJSON(ctx, Request{URL: read.URL, Decision: &read}, &struct{}{}); !errors.Is(err, ErrDecisionRevoked) || calls.Load() != 0 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestPinnedReadRefusesAForeignScopeLock(t *testing.T) {
	_, client, calls, _, read, _ := pinFixture(t, "token-1", http.StatusOK)
	other, _ := WithCredentialScope(context.Background())
	if _, err := client.DoDecisionJSON(other, Request{URL: read.URL, Decision: &read}, &struct{}{}); err == nil || calls.Load() != 0 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestGuardedWriteDoesNotResendUnderARefreshedBearerAfter401(t *testing.T) {
	ctx, client, calls, source, _, write := pinFixture(t, "token-1", http.StatusUnauthorized)
	_, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: write.URL, Decision: &write}, &struct{}{})
	if !errors.Is(err, ErrDecisionRevoked) || calls.Load() != 1 || source.count.Load() != 2 {
		t.Fatalf("calls=%d tokens=%d error=%v", calls.Load(), source.count.Load(), err)
	}
}

func TestPinIsRefusedOnRoutesWithoutBearerContinuity(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	match := func(DecisionTarget, *http.Request) bool { return true }
	rows := map[DecisionRouteID]DecisionRoute{
		"monitor.synthetic.delete": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: match},
		"monitor.synthetic.get":    {Policy: PublicDecision, Match: match},
	}
	write := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: VerifyPrincipal, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: rows}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	read := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: fixtureDecisionURL(), Target: target, Pin: lock}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: rows})
	if _, err := client.DoDecisionJSON(ctx, Request{URL: read.URL, SkipAuth: true, Decision: &read}, &struct{}{}); err == nil || calls.Load() != 0 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

type switchableToken struct{ name atomic.Value }

func (s *switchableToken) Token(context.Context) (Token, error) {
	return Token{AccessToken: s.name.Load().(string), ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*switchableToken) Invalidate(string) {}

func TestChangedBearerIsRevokedBeforeAnyProbeOrRequest(t *testing.T) {
	for _, kind := range []string{"pin", "guard"} {
		t.Run(kind, func(t *testing.T) {
			var probes, resources atomic.Int32
			rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "dashboard.console.greennode.ai" {
					probes.Add(1)
					return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
				}
				resources.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
			})
			ctx, scope := WithCredentialScope(context.Background())
			target := fixtureDecisionTarget()
			match := func(DecisionTarget, *http.Request) bool { return true }
			rows := map[DecisionRouteID]DecisionRoute{
				"monitor.synthetic.delete": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: match},
				"monitor.synthetic.get":    {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match},
			}
			write := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
			evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: VerifyPrincipal, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: rows}}
			lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
			if err != nil {
				t.Fatal(err)
			}
			request := Request{URL: write.URL, Method: http.MethodGet}
			read := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: write.URL, Target: target, Schema: jsonresponse.ExactSchema{Open: true}, Pin: lock}
			if kind == "guard" {
				write.Guard = lock
				request = Request{URL: write.URL, Method: http.MethodDelete, Decision: &write}
			} else {
				request.Decision = &read
			}
			source := &switchableToken{}
			source.name.Store("token-2")
			client := New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: rows, TokenSource: source, VerifyIdentity: fixtureDecisionIdentity})
			if _, err := client.DoDecisionJSON(ctx, request, &struct{}{}); !errors.Is(err, ErrDecisionRevoked) || probes.Load() != 0 || resources.Load() != 0 {
				t.Fatalf("probes=%d resources=%d error=%v", probes.Load(), resources.Load(), err)
			}
			source.name.Store("token-1")
			client.mu.Lock()
			client.token = nil
			client.mu.Unlock()
			if _, err := client.DoDecisionJSON(ctx, request, &struct{}{}); !errors.Is(err, ErrDecisionRevoked) || probes.Load() != 0 || resources.Load() != 0 {
				t.Fatalf("the original bearer was accepted after the revocation: probes=%d resources=%d error=%v", probes.Load(), resources.Load(), err)
			}
		})
	}
}
