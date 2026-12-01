package compute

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

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

type serverBindingCredentials struct{ calls int }

func (p *serverBindingCredentials) Token(context.Context) (vngcloud.Token, error) {
	p.calls++
	if p.calls == 1 {
		return vngcloud.Token{AccessToken: "first-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	return vngcloud.Token{AccessToken: "second-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*serverBindingCredentials) Invalidate(string) {}

func TestDeleteServerRefusesChangedConfirmationIdentity(t *testing.T) {
	for _, changed := range []string{"control", "principal", "project", "bearer"} {
		t.Run(changed, func(t *testing.T) {
			var writes atomic.Int32
			client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					writes.Add(1)
					w.WriteHeader(http.StatusAccepted)
					return
				}
				if strings.Contains(r.URL.Path, "/volumes/servers/") {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				if writes.Load() > 0 {
					if changed != "control" && r.Header.Get("Authorization") == "Bearer first-secret" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(decisionMissingBody("server-1")))
					return
				}
				_, _ = w.Write([]byte(serverBody("ACTIVE")))
			}))
			base := client.Transport
			client.Transport = serverPhaseTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") == "Bearer second-secret" {
					var body string
					switch {
					case changed == "principal" && strings.HasSuffix(r.URL.Path, "/userinfo"):
						body = `{"userId":"bob","accountId":2,"userType":"iam-user"}`
					case changed == "project" && strings.HasSuffix(r.URL.Path, "/v1/projects"):
						body = `{"projects":[{"projectId":"project-2","userId":7}]}`
					}
					if body != "" {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
					}
				}
				return base.RoundTrip(r)
			})
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithCredentialsProvider(&serverBindingCredentials{}), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(1, 0))
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(cfg).DeleteServer(context.Background(), &DeleteServerInput{ServerID: "server-1"})
			if writes.Load() != 1 || changed == "control" && err != nil || changed != "control" && !errors.Is(err, ErrNotSettled) || changed == "principal" && !errors.Is(err, transport.ErrDecisionRevoked) {
				t.Fatalf("writes=%d err=%v", writes.Load(), err)
			}
			if changed == "principal" && !strings.Contains(err.Error(), ErrNotSettled.Error()) {
				t.Fatalf("missing unsettled message: %v", err)
			}
		})
	}
}

func TestDeleteServerRejectsEndpointOverrideBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithEndpointOverrides(vngcloud.EndpointOverrides{VServer: server.URL}), vngcloud.WithRetry(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cfg).DeleteServer(context.Background(), &DeleteServerInput{ServerID: "server-1", NoWait: true})
	var api *core.APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || requests.Load() != 0 {
		t.Fatalf("requests=%d err=%v", requests.Load(), err)
	}
}

func TestDeleteServerScreens202Bodies(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"text", "accepted", true},
		{"null", "null", true},
		{"array", `[1,"accepted"]`, true},
		{"reflection", `"synthetic-bearer"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDecisionServerTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				if strings.Contains(r.URL.Path, "/volumes/servers/") {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(serverBody("ACTIVE")))
			}))
			_, err := c.DeleteServer(context.Background(), &DeleteServerInput{ServerID: "server-1", NoWait: true})
			if (err == nil) != tc.want {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestDeleteServerRefusesRedirectedDelete(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			c := newDecisionServerTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					paths = append(paths, r.URL.Path)
					if strings.HasSuffix(r.URL.Path, "/server-1") {
						w.Header().Set("Location", strings.Replace(r.URL.Path, "server-1", "server-2", 1))
						w.WriteHeader(status)
						return
					}
					w.WriteHeader(http.StatusAccepted)
					return
				}
				if strings.Contains(r.URL.Path, "/volumes/servers/") {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(serverBody("ACTIVE")))
			}))
			_, err := c.DeleteServer(context.Background(), &DeleteServerInput{ServerID: "server-1", NoWait: true})
			var api *core.APIError
			if !errors.As(err, &api) || api.Code != "InvalidResponse" || len(paths) != 1 || paths[0] != "/v2/project-1/servers/server-1" {
				t.Fatalf("paths=%v err=%v", paths, err)
			}
		})
	}
}

func TestDeleteServerPreflightAbsence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		notFound   bool
	}{
		{"proven", decisionMissingBody("server-1"), true},
		{"unproven", `{"message":"not found"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			c := newDecisionServerTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes++
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(tc.body))
			}))
			_, err := c.DeleteServer(context.Background(), &DeleteServerInput{ServerID: "server-1", NoWait: true})
			if err == nil || errors.Is(err, core.ErrNotFound) != tc.notFound || writes != 0 {
				t.Fatalf("err=%v writes=%d", err, writes)
			}
		})
	}
}
