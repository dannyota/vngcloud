package transport

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func fixtureDecisionTarget() DecisionTarget {
	return DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
}
func fixtureDecisionURL() string { return endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota" }
func fixtureVKSDecisionTarget() DecisionTarget {
	return DecisionTarget{Product: routes.ProductVKS, Region: "han-1", ResourceID: "cluster-one"}
}
func fixtureVKSDecisionURL() string {
	return endpoints.ResolveIAMUser("han-1", endpoints.Overrides{}).VKS + "v1/clusters/cluster-one"
}
func fixtureDecisionPrincipal() Principal {
	return Principal{Authority: "dashboard.console.greennode.ai", UserID: "alice", UserType: "iam-user", AccountID: 1}
}
func fixtureDecisionIdentity(ctx context.Context, p *IdentityProbe, _ Principal, _ ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
	var caller struct {
		UserID    string `json:"userId"`
		AccountID int64  `json:"accountId"`
		UserType  string `json:"userType"`
	}
	evidence, err := p.Read(ctx, CallerProbe, &caller)
	return VerifiedIdentity{Principal: Principal{Authority: "dashboard.console.greennode.ai", UserID: caller.UserID, UserType: caller.UserType, AccountID: caller.AccountID}}, evidence, err
}
func fixtureLoopbackTransport(serverURL string) http.RoundTripper {
	parsed, _ := url.Parse(serverURL)
	return fixtureDecisionTransport(probeServerTransport{server: parsed, base: http.DefaultTransport})
}
func fixtureDecisionTransport(base http.RoundTripper) http.RoundTripper {
	return observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "dashboard.console.greennode.ai" && strings.HasSuffix(r.URL.Path, "/userinfo") {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"userId":"alice","accountId":1,"userType":"iam-user"}`)), Request: r}, nil
		}
		return base.RoundTrip(r)
	})
}
