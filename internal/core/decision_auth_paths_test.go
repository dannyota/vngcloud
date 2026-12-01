package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type decisionReentrantProvider struct {
	client *Client
	calls  int
}

func (p *decisionReentrantProvider) Token(context.Context) (Token, error) {
	p.calls++
	if p.client.ProjectID() != "project-one" {
		return Token{}, ErrInvalidConfig
	}
	return Token{AccessToken: "synthetic-bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (*decisionReentrantProvider) Invalidate(string) {}

func TestDecisionPreflightAuthPaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":"safe-value"}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	api := &http.Client{Transport: identityTestTransport{serverURL}}
	for _, name := range []string{"iam-user", "service-account", "static", "custom-provider"} {
		t.Run(name, func(t *testing.T) {
			var loginCalls int
			loginRT := serviceAccountRoundTripper(func(req *http.Request) (*http.Response, error) {
				loginCalls++
				status, body := 200, `{"accessToken":"synthetic-bearer","expiresIn":3600}`
				header := make(http.Header)
				if req.URL.Host == "signin.greennode.ai" {
					if req.Method == http.MethodGet {
						body = `<input name="_csrf" value="csrf">`
					} else {
						status = http.StatusFound
						header.Set("Location", "https://dashboard.console.greennode.ai/?code=test-code")
						body = ""
					}
				}
				if name == "service-account" {
					body = `{"access_token":"synthetic-bearer","expires_in":3600,"token_type":"Bearer"}`
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			provider := &decisionReentrantProvider{}
			opts := []Option{WithRegion("han-1"), WithProjectID("project-one"), WithHTTPClient(api)}
			switch name {
			case "iam-user":
				opts = append(opts, WithIAMUser(&IAMUserAuth{RootEmail: "root", Username: "user", Password: "secret", HTTPClient: &http.Client{Transport: loginRT}}))
			case "service-account":
				opts = append(opts, WithServiceAccountCredentials("client", "secret", true), serviceAccountTestOption(loginRT, time.Now))
			case "static":
				opts = append(opts, WithStaticToken("synthetic-bearer"))
			case "custom-provider":
				opts = append(opts, WithCredentialsProvider(provider))
			}
			client, err := newClient(opts...)
			if err != nil {
				t.Fatal(err)
			}
			provider.client = client
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ctx, _ = transport.WithCredentialScope(ctx)
			resourceURL := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
			target := transport.DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
			descriptor := transport.DecisionRequest{Route: DecisionSyntheticGet, Method: http.MethodGet, URL: resourceURL, Target: target, AbsenceRule: AbsenceSyntheticQuota, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}}
			var out struct {
				Value string `json:"value"`
			}
			_, err = client.transport.DoDecisionJSON(ctx, transport.Request{Method: http.MethodGet, URL: resourceURL, Decision: &descriptor}, &out)
			if err != nil || out.Value != "safe-value" {
				t.Fatalf("output = %q, error = %v", out.Value, err)
			}
			if (name == "iam-user" || name == "service-account") && loginCalls == 0 {
				t.Fatal("login not exercised")
			}
			if name == "custom-provider" && provider.calls != 1 {
				t.Fatalf("provider calls = %d", provider.calls)
			}
		})
	}
}
