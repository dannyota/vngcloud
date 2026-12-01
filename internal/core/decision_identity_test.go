package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type identityTestTransport struct{ server *url.URL }

func (t identityTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme, copy.URL.Host = t.server.Scheme, t.server.Host
	response, err := http.DefaultTransport.RoundTrip(copy)
	if response != nil {
		response.Request = req
	}
	return response, err
}

func TestCoreDecisionIdentityProject(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		if strings.HasSuffix(req.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
		} else {
			_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":12}]}`))
		}
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithStaticToken("test-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{serverURL}}))
	if err != nil {
		t.Fatal(err)
	}
	resourceURL := endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VServer + "v1/projects"
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: "han-1", Project: transport.ProjectScope{Product: routes.ProductVServer, Region: "han-1", ID: "project-one"}}
	req := transport.Request{Method: http.MethodGet, URL: resourceURL, Decision: &transport.DecisionRequest{Route: DecisionProjects, Method: http.MethodGet, URL: resourceURL, Target: target}}
	ctx, _ := transport.WithCredentialScope(context.Background())
	identity, _, err := client.transport.ResolveDecisionIdentity(ctx, req)
	if err != nil || identity.Principal.UserID != "alice" || identity.Project.ID != "project-one" || identity.ProjectUserID != 12 || calls != 2 {
		t.Fatalf("identity = %+v, calls = %d, error = %v", identity, calls, err)
	}
}

func TestDecisionIdentityRejectsLoginOverrideBeforeIO(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(http.StatusInternalServerError) }))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithIAMUser(&IAMUserAuth{RootEmail: "root", Username: "user", Password: "secret", SigninBaseURL: server.URL}), WithHTTPClient(&http.Client{Transport: identityTestTransport{serverURL}}))
	if err != nil {
		t.Fatal(err)
	}
	resourceURL := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
	target := transport.DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
	req := transport.Request{Method: http.MethodGet, URL: resourceURL, Decision: &transport.DecisionRequest{Route: DecisionSyntheticGet, Method: http.MethodGet, URL: resourceURL, Target: target}}
	ctx, _ := transport.WithCredentialScope(context.Background())
	_, _, err = client.transport.ResolveDecisionIdentity(ctx, req)
	if err == nil || calls != 0 {
		t.Fatalf("error = %v, calls = %d", err, calls)
	}
}
