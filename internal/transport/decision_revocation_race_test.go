package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
)

func TestDecisionMismatchRevokesInflightAndPriorReceipts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, scope := WithCredentialScope(ctx)
	entered, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			user := "alice"
			if r.Header.Get("Authorization") == "Bearer foreign-bearer" {
				user = "bob"
			}
			_, _ = w.Write([]byte(`{"userId":"` + user + `","accountId":1,"userType":"iam-user"}`))
			return
		}
		if reads.Add(1) == 2 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		_, _ = w.Write([]byte(`{"value":"safe-value"}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	verifier := func(ctx context.Context, p *IdentityProbe, _ Principal, _ ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		evidence, err := p.Read(ctx, CallerProbe, &caller)
		return VerifiedIdentity{Principal: Principal{Authority: "dashboard.console.greennode.ai", UserID: caller.UserID, UserType: caller.UserType, AccountID: caller.AccountID}}, evidence, err
	}
	target := DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
	resourceURL := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
	route := DecisionRoute{Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: func(DecisionTarget, *http.Request) bool { return true }}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"monitor.synthetic.get": route}})
	descriptor := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: target, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}, ReplyFields: []ReplyField{{Pointer: "/value"}}}
	req := Request{Method: http.MethodGet, URL: resourceURL, Decision: &descriptor}
	var earlier struct {
		Value string `json:"value"`
	}
	receipt, err := client.DoDecisionJSON(ctx, req, &earlier)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		var out struct {
			Value string `json:"value"`
		}
		_, err := client.DoDecisionJSON(ctx, req, &out)
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	client.mu.Lock()
	client.token = &Token{AccessToken: "foreign-bearer", ExpiresAt: time.Now().Add(time.Hour)}
	client.mu.Unlock()
	var out struct {
		Value string `json:"value"`
	}
	_, mismatch := client.DoDecisionJSON(ctx, req, &out)
	close(release)
	if !errors.Is(mismatch, ErrDecisionRevoked) || !errors.Is(<-result, ErrDecisionRevoked) {
		t.Fatalf("mismatch = %v", mismatch)
	}
	if _, err := SelectSource(ctx, receipt, ReplyField{Pointer: "/value"}); err == nil {
		t.Fatal("revoked receipt remained usable")
	}
	scope.WithFinalSnapshot(func(_ []string, _ []string, _ bool, err error) {
		if !errors.Is(err, ErrDecisionRevoked) {
			t.Errorf("snapshot = %v", err)
		}
	})
}

func TestVKSRotationRevokesInflightConfirmation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, scope := WithCredentialScope(ctx)
	entered, release := make(chan struct{}), make(chan struct{})
	var callers atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			callers.Add(1)
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return
		}
		_, _ = w.Write([]byte(`{"value":"safe-value"}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	verifier := func(ctx context.Context, p *IdentityProbe, _ Principal, _ ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		evidence, err := p.Read(ctx, CallerProbe, &caller)
		return VerifiedIdentity{Principal: Principal{Authority: "dashboard.console.greennode.ai", UserID: caller.UserID, UserType: caller.UserType, AccountID: caller.AccountID}}, evidence, err
	}
	target := DecisionTarget{Product: routes.ProductVKS, Region: "han-1", ResourceID: "cluster-one"}
	resourceURL := endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VKS + "v1/clusters/cluster-one"
	route := DecisionRoute{Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Match: func(DecisionTarget, *http.Request) bool { return true }}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"vks.cluster.get": route}})
	descriptor := DecisionRequest{Route: "vks.cluster.get", Method: http.MethodGet, URL: resourceURL, Target: target, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}}
	req := Request{Method: http.MethodGet, URL: resourceURL, Decision: &descriptor}
	scope.RestoreMutationEvidence()
	result := make(chan error, 1)
	go func() {
		var out struct {
			Value string `json:"value"`
		}
		_, err := client.DoDecisionJSON(ctx, req, &out)
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	client.mu.Lock()
	client.token = &Token{AccessToken: "different-bearer", ExpiresAt: time.Now().Add(time.Hour)}
	client.mu.Unlock()
	_, _, mismatch := client.ResolveDecisionIdentity(ctx, req)
	close(release)
	if !errors.Is(mismatch, ErrDecisionRevoked) || !errors.Is(<-result, ErrDecisionRevoked) || callers.Load() != 1 {
		t.Fatalf("rotation = %v, probes = %d", mismatch, callers.Load())
	}
	scope.WithFinalSnapshot(func(_ []string, _ []string, sent bool, err error) {
		if !sent || !errors.Is(err, ErrDecisionRevoked) {
			t.Errorf("sent = %v, error = %v", sent, err)
		}
	})
}
