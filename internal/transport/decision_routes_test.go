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
)

type fixedDecisionToken struct{}

func (fixedDecisionToken) Token(context.Context) (Token, error) {
	return Token{AccessToken: "fixed-token", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (fixedDecisionToken) Invalidate(string) {}

func TestDecisionPublicationRescreensCurrentCredentials(t *testing.T) {
	_, scope := WithCredentialScope(context.Background())
	if _, err := scope.Observe("secret"); err != nil {
		t.Fatal(err)
	}
	req := Request{Decision: &DecisionRequest{}}
	publication := &decisionPublication{verified: true, body: []byte(`{"id":"secret"}`)}
	var out struct {
		ID string `json:"id"`
	}
	if err := rescreenDecisionPublication(req, []string{"secret"}, publication, &out); err == nil {
		t.Fatal("published a body reflecting a newly admitted credential")
	}
}

func TestDecisionRouteRecheckedOnRetryAnd401(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx, scope := WithCredentialScope(context.Background())
			var allowed atomic.Bool
			allowed.Store(true)
			var calls atomic.Int32
			rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				allowed.Store(false)
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
			})
			target := fixtureDecisionTarget()
			route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return allowed.Load() }}
			routes := map[DecisionRouteID]DecisionRoute{"monitor.synthetic.delete": route}
			descriptor := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
			evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "fixed-token", routes: routes}}
			lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
			if err != nil {
				t.Fatal(err)
			}
			descriptor.Guard = lock
			client := New(Config{HTTPClient: &http.Client{Transport: fixtureDecisionTransport(rt)}, RetryCount: 1, RetryInterval: time.Nanosecond, DecisionRoutes: routes, TokenSource: fixedDecisionToken{}, VerifyIdentity: fixtureDecisionIdentity})
			req := Request{Method: http.MethodDelete, URL: descriptor.URL, Decision: &descriptor}
			if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || calls.Load() != 1 {
				t.Fatalf("calls=%d error=%v", calls.Load(), err)
			}
		})
	}
}

func TestSameCredentialRotationInvalidatesInflightReceipt(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureVKSDecisionTarget()
	match := func(DecisionTarget, *http.Request) bool { return true }
	routes := map[DecisionRouteID]DecisionRoute{
		"vks.cluster.delete": {Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: match},
		"vks.cluster.get":    {Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Match: match},
	}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, DecisionRequest{Route: "vks.cluster.delete", Method: http.MethodDelete, URL: fixtureVKSDecisionURL(), Target: target})
	if err != nil {
		t.Fatal(err)
	}
	lock.state.publication = &decisionPublication{verified: true, accepted: true}
	started, release := make(chan struct{}), make(chan struct{})
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureDecisionTransport(rt)}, TokenSource: &testTokenSource{}, VerifyIdentity: fixtureDecisionIdentity, DecisionRoutes: routes})
	descriptor := DecisionRequest{Route: "vks.cluster.get", Method: http.MethodGet, URL: fixtureVKSDecisionURL(), Target: target, Guard: lock}
	result := make(chan error, 1)
	go func() {
		_, err := client.DoDecisionJSON(ctx, Request{URL: descriptor.URL, Decision: &descriptor}, &struct{}{})
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("dispatch failed before request started: %v", err)
	}
	source := &testTokenSource{}
	source.count.Store(1)
	other := New(Config{TokenSource: source, HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})}})
	err = other.DoJSON(ctx, Request{URL: "http://example.test/"}, &struct{}{})
	close(release)
	if !errors.Is(err, ErrDecisionRevoked) || !errors.Is(<-result, ErrDecisionRevoked) {
		t.Fatalf("rotation error=%v", err)
	}
}

func TestSameCredentialScopeRevokesBeforeOrdinaryBearerHandoff(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := DecisionTarget{ResourceID: "one"}
	routes := map[DecisionRouteID]DecisionRoute{"write": {Policy: SameCredential, NeedsGuard: true}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, credential: "token-1", routes: routes}}
	if _, err := BindTarget(ctx, []DecisionEvidence{evidence}, DecisionRequest{Route: "write", Target: target}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})
	source := &testTokenSource{}
	source.count.Store(1)
	client := New(Config{HTTPClient: &http.Client{Transport: rt}, TokenSource: source})
	err := client.DoJSON(ctx, Request{URL: "http://example.test/"}, &struct{}{})
	if !errors.Is(err, ErrDecisionRevoked) || calls.Load() != 0 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestDecisionUnprovenNotFoundWithholdsStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	route := DecisionRoute{Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": route}})
	req := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL}}
	_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode != 0 {
		t.Fatalf("error=%v", err)
	}
}

func TestDecisionRejectsChangedTargetBeforeTokenSelection(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	source := &testTokenSource{}
	target := DecisionTarget{ResourceID: "one"}
	route := DecisionRoute{Policy: SameCredential, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"write": route}
	descriptor := DecisionRequest{Route: "write", Method: http.MethodDelete, URL: "http://example.test/one", Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	descriptor.Target.ResourceID = "two"
	req := Request{Method: http.MethodDelete, URL: descriptor.URL, Decision: &descriptor}
	client := New(Config{DecisionRoutes: routes, TokenSource: source})
	if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || source.count.Load() != 0 {
		t.Fatalf("tokens=%d error=%v", source.count.Load(), err)
	}
}

func TestDecisionRejectsWrongRouteBeforeTokenSelection(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	source := &testTokenSource{}
	target := DecisionTarget{ResourceID: "one"}
	route := DecisionRoute{Policy: SameCredential, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"write": route}
	descriptor := DecisionRequest{Route: "write", Method: http.MethodDelete, URL: "http://example.test/one", Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	req := Request{Method: http.MethodDelete, URL: "http://example.test/other", Decision: &descriptor}
	client := New(Config{DecisionRoutes: routes, TokenSource: source})
	if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || source.count.Load() != 0 {
		t.Fatalf("tokens=%d error=%v", source.count.Load(), err)
	}
}

func TestDecisionRejectsMissingGuardBeforeTokenSelection(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	source := &testTokenSource{}
	route := DecisionRoute{Policy: SameCredential, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"write": route}, TokenSource: source, HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})}})
	url := "http://example.test/one"
	req := Request{Method: http.MethodDelete, URL: url, Decision: &DecisionRequest{Route: "write", Method: http.MethodDelete, URL: url}}
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || source.count.Load() != 0 {
		t.Fatalf("tokens=%d error=%v", source.count.Load(), err)
	}
}

func TestDecisionSelectorDriftStops401Resend(t *testing.T) {
	var calls atomic.Int32
	headers := map[string]string{"Project": "one"}
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		headers["Project"] = "two"
		return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"monitor.synthetic.delete": route}
	descriptor := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "Project"}, Value: "one"}}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "fixed-token", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	req := Request{Method: http.MethodDelete, URL: descriptor.URL, Headers: headers, Decision: &descriptor}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureDecisionTransport(rt)}, DecisionRoutes: routes, TokenSource: fixedDecisionToken{}, VerifyIdentity: fixtureDecisionIdentity})
	if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || calls.Load() != 1 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestGuardedWaitPinsRouteAndSelectors(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureVKSDecisionTarget()
	match := func(DecisionTarget, *http.Request) bool { return true }
	routes := map[DecisionRouteID]DecisionRoute{
		"vks.cluster.delete": {Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Once: true, NeedsGuard: true, Match: match},
		"vks.cluster.get":    {Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Match: match},
	}
	descriptor := DecisionRequest{Route: "vks.cluster.delete", Method: http.MethodDelete, URL: fixtureVKSDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: routes, TokenSource: &testTokenSource{}, VerifyIdentity: fixtureDecisionIdentity})
	if _, err = client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: descriptor.URL, Once: true, Decision: &descriptor}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	wait := DecisionRequest{Route: "vks.cluster.get", Method: http.MethodGet, URL: fixtureVKSDecisionURL(), Target: target, Guard: lock, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "Project"}, Value: "one"}}}
	request := Request{URL: wait.URL, Headers: map[string]string{"Project": "one"}, Decision: &wait}
	if _, err = client.DoDecisionJSON(ctx, request, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	wait.Selectors[0].Value = "two"
	request.Headers["Project"] = "two"
	if _, err = client.DoDecisionJSON(ctx, request, &struct{}{}); err == nil || calls.Load() != 2 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestGuardedDecisionLockCannotAuthorizeAnotherCall(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Once: true, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"monitor.synthetic.delete": route}
	descriptor := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	req := Request{Method: http.MethodDelete, URL: descriptor.URL, Once: true, Decision: &descriptor}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: routes, TokenSource: &testTokenSource{}, VerifyIdentity: fixtureDecisionIdentity})
	if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err = client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || calls.Load() != 1 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestLegacyJSONRefusesDecisionDescriptor(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	req := Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL}}
	if err := New(Config{}).DoJSON(context.Background(), req, &struct{}{}); err == nil || calls.Load() != 0 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestGuardedDecisionRejectsRotatedBearerAfter401(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"monitor.synthetic.delete": route}
	descriptor := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	req := Request{Method: http.MethodDelete, URL: descriptor.URL, Decision: &descriptor}
	source := &testTokenSource{}
	_, err = New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: routes, TokenSource: source, VerifyIdentity: fixtureDecisionIdentity}).DoDecisionJSON(ctx, req, &struct{}{})
	if err == nil || calls.Load() != 1 || source.count.Load() != 2 {
		t.Fatalf("calls=%d tokens=%d error=%v", calls.Load(), source.count.Load(), err)
	}
	var scopeErr error
	scope.WithFinalSnapshot(func(_ []string, _ []string, _ bool, err error) { scopeErr = err })
	if !errors.Is(scopeErr, ErrDecisionRevoked) {
		t.Fatalf("scope error=%v", scopeErr)
	}
}

func TestGuardedDecisionRefusesSameOriginRedirect(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) { testGuardedDecisionRedirect(t, code) })
	}
}

func testGuardedDecisionRedirect(t *testing.T, code int) {
	t.Helper()
	var sent, followed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			followed.Add(1)
			return
		}
		sent.Add(1)
		http.Redirect(w, r, "/other", code)
	}))
	defer server.Close()
	ctx, scope := WithCredentialScope(context.Background())
	target := fixtureDecisionTarget()
	route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Once: true, NeedsGuard: true, Match: func(DecisionTarget, *http.Request) bool { return true }}
	routes := map[DecisionRouteID]DecisionRoute{"monitor.synthetic.delete": route}
	descriptor := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: fixtureDecisionURL(), Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, identity: VerifiedIdentity{Principal: fixtureDecisionPrincipal()}, credential: "token-1", routes: routes}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	req := Request{Method: http.MethodDelete, URL: descriptor.URL, Once: true, Decision: &descriptor}
	_, err = New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, DecisionRoutes: routes, TokenSource: &testTokenSource{}, VerifyIdentity: fixtureDecisionIdentity}).DoDecisionJSON(ctx, req, &struct{}{})
	if err == nil || sent.Load() != 1 || followed.Load() != 0 {
		t.Fatalf("sent=%d followed=%d error=%v", sent.Load(), followed.Load(), err)
	}
}

func TestDecisionSelectorDriftStopsRetry(t *testing.T) {
	var calls atomic.Int32
	headers := map[string]string{"X-Project": "one"}
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		headers["X-Project"] = "two"
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
	})
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{HTTPClient: &http.Client{Transport: rt}, RetryCount: 1, RetryInterval: time.Nanosecond, DecisionRoutes: map[DecisionRouteID]DecisionRoute{
		"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }},
	}})
	url := "http://example.test/resource"
	req := Request{URL: url, SkipAuth: true, Headers: headers, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "X-Project"}, Value: "one"}}}}
	_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}

func TestDecisionPublicReceiptRejectsResponseRouteMismatch(t *testing.T) {
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		altered := r.Clone(r.Context())
		altered.URL.Path = "/other"
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"ok"}`)), Request: altered}, nil
	})
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{
		"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }},
	}})
	url := "http://example.test/resource"
	req := Request{URL: url, SkipAuth: true, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url}}
	var out struct {
		ID string `json:"id"`
	}
	evidence, err := client.DoDecisionJSON(ctx, req, &out)
	if err == nil || evidence.state != nil {
		t.Fatalf("receipt=%v error=%v", evidence.state != nil, err)
	}
}

func TestDecisionPublicReceiptRequiresCheckedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"ok"}`))
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{
		"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }},
	}})
	req := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: server.URL}}
	var out struct {
		ID string `json:"id"`
	}
	evidence, err := client.DoDecisionJSON(ctx, req, &out)
	if err != nil || out.ID != "ok" || evidence.state == nil {
		t.Fatalf("out=%+v receipt=%v error=%v", out, evidence.state != nil, err)
	}
}

func TestDecisionSelectorMismatchStopsDispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	url := server.URL + "/resource?project=actual"
	req := Request{URL: url, Decision: &DecisionRequest{Method: http.MethodGet, URL: url, Selectors: []SlotValue{{Slot: RequestSlot{Kind: QueryValue, Name: "project"}, Value: "expected"}}}}
	if err := doDecisionTest(t, New(Config{}), context.Background(), req, &struct{}{}); err == nil || calls.Load() != 0 {
		t.Fatalf("error=%v calls=%d", err, calls.Load())
	}
}

func TestDecisionRouteRejectsChangedFlags(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{
		"test": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }, Once: true},
	}})
	req := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "test", Method: http.MethodGet, URL: server.URL}}
	ctx, _ := WithCredentialScope(context.Background())
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err == nil || calls.Load() != 0 {
		t.Fatalf("error=%v calls=%d", err, calls.Load())
	}
}
