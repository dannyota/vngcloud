package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type decisionLoopback struct {
	server    *url.URL
	project   string
	transport *http.Transport
}

func (d *decisionLoopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && req.URL.Host == "dashboard.console.greennode.ai" && req.URL.Path == "/accounts-api/v1/auth/userinfo" {
		return decisionFixtureResponse(req, `{"userId":"alice","accountId":1,"userType":"iam-user"}`), nil
	}
	if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Host, ".console.greennode.ai") && req.URL.Path == "/vserver/iam-vserver-gateway/v1/projects" {
		encoded, err := json.Marshal(struct {
			Projects []struct {
				ProjectID string `json:"projectId"`
				UserID    int    `json:"userId"`
			} `json:"projects"`
		}{Projects: []struct {
			ProjectID string `json:"projectId"`
			UserID    int    `json:"userId"`
		}{{ProjectID: d.project, UserID: 7}}})
		if err != nil {
			return nil, err
		}
		return decisionFixtureResponse(req, string(encoded)), nil
	}
	copy := req.Clone(req.Context())
	copy.URL.Scheme = d.server.Scheme
	copy.URL.Host = d.server.Host
	resp, err := d.transport.RoundTrip(copy)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

func decisionFixtureResponse(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

// DecisionHTTPClient routes requests to a loopback server and supplies identity probes.
func DecisionHTTPClient(t testing.TB, project string, handler http.Handler) *http.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := net.SplitHostPort(address.Host)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("test server address is not loopback")
	}
	base := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != address.Host || (network != "tcp" && network != "tcp4" && network != "tcp6") {
			return nil, errors.New("refusing non-loopback dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(base.CloseIdleConnections)
	return &http.Client{Transport: &decisionLoopback{server: address, project: project, transport: base}}
}
