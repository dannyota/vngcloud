package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
)

type probeServerTransport struct {
	server *url.URL
	base   http.RoundTripper
}

func (t probeServerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme = t.server.Scheme
	copy.URL.Host = t.server.Host
	response, err := t.base.RoundTrip(copy)
	if response != nil {
		response.Request = req
	}
	return response, err
}

func TestIdentityProbeCaller(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/accounts-api/v1/auth/userinfo" || r.Header.Get("Authorization") != "Bearer probe-secret" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect probe request")
		}
		_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}})
	ctx, _ := WithCredentialScope(context.Background())
	probe := &IdentityProbe{client: client, route: "vks.cluster.get", target: DecisionTarget{Product: routes.ProductVKS, Region: "han-1"}, bearer: "probe-secret"}
	var caller struct {
		UserID    string `json:"userId"`
		AccountID int64  `json:"accountId"`
		UserType  string `json:"userType"`
	}
	receipt, err := probe.Read(ctx, CallerProbe, &caller)
	if err != nil || caller.UserID != "alice" || receipt.state == nil || calls != 1 {
		t.Fatalf("caller = %q, receipt = %t, calls = %d, error = %v", caller.UserID, receipt.state != nil, calls, err)
	}
	if strings.Contains(caller.UserID, "secret") {
		t.Fatal("credential leaked")
	}
}

func TestResolveDecisionIdentityMemoizesProject(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":12}]}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	principal := Principal{Authority: "dashboard.console.greennode.ai", UserType: "iam-user", UserID: "alice", AccountID: 1}
	verifier := func(ctx context.Context, probe *IdentityProbe, prior Principal, project ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
		if prior == (Principal{}) {
			var caller struct {
				UserID    string `json:"userId"`
				AccountID int64  `json:"accountId"`
				UserType  string `json:"userType"`
			}
			evidence, err := probe.Read(ctx, CallerProbe, &caller)
			return VerifiedIdentity{Principal: principal}, evidence, err
		}
		var inventory struct {
			Projects []struct {
				ProjectID string `json:"projectId"`
				UserID    int    `json:"userId"`
			} `json:"projects"`
		}
		evidence, err := probe.Read(ctx, ProjectProbe, &inventory)
		if err != nil {
			return VerifiedIdentity{}, DecisionEvidence{}, err
		}
		if len(inventory.Projects) != 1 || inventory.Projects[0].ProjectID != project.ID {
			t.Fatal("wrong project")
		}
		return VerifiedIdentity{Principal: prior, Project: project, ProjectUserID: inventory.Projects[0].UserID}, evidence, nil
	}
	target := DecisionTarget{Product: routes.ProductVServer, Region: "han-1", Project: ProjectScope{Product: routes.ProductVServer, Region: "han-1", ID: "project-one"}}
	resourceURL := endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VServer + "v1/projects"
	route := DecisionRoute{Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe, ProjectProbe}, Match: func(_ DecisionTarget, r *http.Request) bool {
		return r.Method == http.MethodGet && r.URL.String() == resourceURL
	}}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"vserver.projects.get": route}})
	ctx, _ := WithCredentialScope(context.Background())
	req := Request{Method: http.MethodGet, URL: resourceURL, Decision: &DecisionRequest{Route: "vserver.projects.get", Method: http.MethodGet, URL: resourceURL, Target: target}}
	for range 2 {
		identity, receipt, err := client.ResolveDecisionIdentity(ctx, req)
		if err != nil || identity.Principal != principal || identity.ProjectUserID != 12 || receipt.state == nil {
			t.Fatalf("identity = %+v, receipt = %t, error = %v", identity, receipt.state != nil, err)
		}
		for _, tc := range []struct{ pointer, value string }{{"/projects/0/projectId", "project-one"}, {"/projects/0/userId", "12"}} {
			source, err := SelectSource(ctx, receipt, ReplyField{Pointer: tc.pointer})
			if err != nil || source.state.value != tc.value {
				t.Fatalf("source %s: %v", tc.pointer, err)
			}
		}
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want two", calls)
	}
}

type rotatingProbeToken struct{ next bool }

func (s *rotatingProbeToken) Token(context.Context) (Token, error) {
	value := "first-bearer"
	if s.next {
		value = "second-bearer"
	}
	return Token{AccessToken: value, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (s *rotatingProbeToken) Invalidate(string) { s.next = true }

func TestResolveDecisionIdentityProbeFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		foreign   bool
		wantCalls int
		wantError bool
	}{
		{"recover unauthorized", http.StatusUnauthorized, false, 2, false},
		{"missing probe", http.StatusNotFound, false, 1, true},
		{"foreign resource", http.StatusOK, true, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 && tc.status != http.StatusOK {
					w.WriteHeader(tc.status)
					return
				}
				_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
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
			resourceURL := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
			if tc.foreign {
				resourceURL = "https://foreign.example/billing-api/v1/synthetic/quota"
			}
			target := DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
			route := DecisionRoute{Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: func(DecisionTarget, *http.Request) bool { return true }}
			var dialAttempts int
			var roundTripper http.RoundTripper = probeServerTransport{server: serverURL, base: http.DefaultTransport}
			if tc.foreign {
				roundTripper = observedRoundTripper(func(*http.Request) (*http.Response, error) {
					dialAttempts++
					t.Error("unexpected connection attempt")
					return nil, errors.New("connection refused by test")
				})
			}
			client := New(Config{HTTPClient: &http.Client{Transport: roundTripper}, TokenSource: &rotatingProbeToken{}, VerifyIdentity: verifier, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"monitor.synthetic.get": route}})
			ctx, _ := WithCredentialScope(context.Background())
			req := Request{Method: http.MethodGet, URL: resourceURL, Decision: &DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: target}}
			_, _, err := client.ResolveDecisionIdentity(ctx, req)
			if (err != nil) != tc.wantError || calls != tc.wantCalls || dialAttempts != 0 {
				t.Fatalf("error = %v, calls = %d, unexpected dials = %d", err, calls, dialAttempts)
			}
			if tc.status == http.StatusNotFound {
				var api *APIError
				if !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode != 0 {
					t.Fatalf("unexpected error %v", err)
				}
			}
		})
	}
}

func TestSameCredentialRevokesBeforeReplacementProbe(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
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
	ctx, _ := WithCredentialScope(context.Background())
	req := Request{Method: http.MethodGet, URL: resourceURL, Decision: &DecisionRequest{Route: "vks.cluster.get", Method: http.MethodGet, URL: resourceURL, Target: target}}
	if _, _, err := client.ResolveDecisionIdentity(ctx, req); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	client.token = &Token{AccessToken: "different-bearer", ExpiresAt: time.Now().Add(time.Hour)}
	client.mu.Unlock()
	if _, _, err := client.ResolveDecisionIdentity(ctx, req); !errors.Is(err, ErrDecisionRevoked) || calls != 1 {
		t.Fatalf("error = %v, calls = %d", err, calls)
	}
}

func TestDecisionPreflightUsesVerifiedIdentity(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":"result"}`))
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
	ctx, _ := WithCredentialScope(context.Background())
	descriptor := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: target, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}}
	var out struct {
		Value string `json:"value"`
	}
	receipt, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodGet, URL: resourceURL, Decision: &descriptor}, &out)
	if err != nil || receipt.state == nil || receipt.state.identity.Principal.UserID != "alice" || out.Value != "result" || calls != 2 {
		t.Fatalf("error = %v, receipt = %t, output = %q, calls = %d", err, receipt.state != nil, out.Value, calls)
	}
}

func TestDecisionGuardedDeleteUsesVerifiedPreflight(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":"result"}`))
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
	match := func(DecisionTarget, *http.Request) bool { return true }
	table := map[DecisionRouteID]DecisionRoute{
		"monitor.synthetic.get":    {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match},
		"monitor.synthetic.delete": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match, NeedsGuard: true, Once: true},
	}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: table})
	ctx, _ := WithCredentialScope(context.Background())
	read := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: target, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}}
	var out struct {
		Value string `json:"value"`
	}
	evidence, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodGet, URL: resourceURL, Decision: &read}, &out)
	if err != nil {
		t.Fatal(err)
	}
	write := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: resourceURL, Target: target, Schema: read.Schema}
	guard, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
	if err != nil {
		t.Fatal(err)
	}
	write.Guard = guard
	_, err = client.DoDecisionJSON(ctx, Request{Method: http.MethodDelete, URL: resourceURL, Once: true, Decision: &write}, &out)
	if err != nil {
		t.Fatal(err)
	}
}
