package network

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
)

type bindingTransport struct {
	base      http.RoundTripper
	principal func(bearer string) string
	project   func() string
}

func (b bindingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	switch {
	case req.Method == http.MethodGet && req.URL.Host == "dashboard.console.greennode.ai" && req.URL.Path == "/accounts-api/v1/auth/userinfo":
		return bindingResponse(req, `{"userId":"`+b.principal(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))+`","accountId":1,"userType":"iam-user"}`), nil
	case req.Method == http.MethodGet && req.URL.Path == "/vserver/iam-vserver-gateway/v1/projects":
		encoded, err := json.Marshal(map[string]any{"projects": []map[string]any{{"projectId": b.project(), "userId": 7}}})
		if err != nil {
			return nil, err
		}
		return bindingResponse(req, string(encoded)), nil
	}
	return b.base.RoundTrip(req)
}

func bindingResponse(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

type rotatingProvider struct{ rotated atomic.Bool }

func (p *rotatingProvider) Token(context.Context) (vngcloud.Token, error) {
	if p.rotated.Load() {
		return vngcloud.Token{AccessToken: "token-b", ExpiresAt: time.Now()}, nil
	}
	return vngcloud.Token{AccessToken: "token-a", ExpiresAt: time.Now()}, nil
}

func (*rotatingProvider) Invalidate(string) {}

func newBindingClient(t *testing.T, handler http.Handler, principal func(string) string, project func() string, opts ...vngcloud.LoadOption) *Client {
	t.Helper()
	inner := testutil.DecisionHTTPClient(t, "project-1", http.StripPrefix(decisionGatewayPrefix, handler))
	options := append([]vngcloud.LoadOption{
		vngcloud.WithRegion("hcm-3"),
		vngcloud.WithHTTPClient(&http.Client{Transport: bindingTransport{base: inner.Transport, principal: principal, project: project}}),
	}, opts...)
	cfg, err := vngcloud.NewConfig(options...)
	if err != nil {
		t.Fatal(err)
	}
	return withInstantSleep(New(cfg))
}

func TestDeleteWaitsRefusePrincipalChangeAfterPreflight(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			provider := &rotatingProvider{}
			var waits, others atomic.Int64
			inner := waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(absenceBody(tc.id)))
			}, &waits, &others)
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				inner.ServeHTTP(w, r)
				if r.Method == http.MethodDelete {
					provider.rotated.Store(true)
				}
			})
			c := newBindingClient(t, handler, func(bearer string) string {
				if bearer == "token-b" {
					return "mallory"
				}
				return "alice"
			}, func() string { return "project-1" }, vngcloud.WithCredentialsProvider(provider), vngcloud.WithProjectID("project-1"))
			err := tc.delete(c)
			if !errors.Is(err, ErrNotSettled) || core.IsNotFound(err) || waits.Load() != 1 {
				t.Fatalf("err=%v waits=%d, want unsettled with no confirmation read sent", err, waits.Load())
			}
		})
	}
}

func TestDeleteWaitsStayOnBoundProject(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			provider := &rotatingProvider{}
			var moved atomic.Bool
			var waits, others, other atomic.Int64
			inner := waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(absenceBody(tc.id)))
			}, &waits, &others)
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "project-2") {
					other.Add(1)
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(absenceBody(tc.id)))
					return
				}
				inner.ServeHTTP(w, r)
				if r.Method == http.MethodDelete {
					moved.Store(true)
					provider.rotated.Store(true)
				}
			})
			c := newBindingClient(t, handler, func(string) string { return "alice" }, func() string {
				if moved.Load() {
					return "project-2"
				}
				return "project-1"
			}, vngcloud.WithCredentialsProvider(provider))
			err := tc.delete(c)
			if other.Load() != 0 {
				t.Fatalf("a request reached the other project %d times, err=%v", other.Load(), err)
			}
			if !errors.Is(err, ErrNotSettled) || core.IsNotFound(err) || !moved.Load() {
				t.Fatalf("err=%v moved=%v, want unsettled after the project list moved", err, moved.Load())
			}
		})
	}
}

func TestDeletePreflightMissingTarget(t *testing.T) {
	for _, tc := range waitCases() {
		for _, b := range []struct {
			name, body string
			notFound   bool
		}{
			{"proven", absenceBody(tc.id), true},
			{"unproven", `{"message":"not found"}`, false},
		} {
			t.Run(tc.name+"/"+b.name, func(t *testing.T) {
				var deletes atomic.Int64
				c := newDecisionTestClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet {
						deletes.Add(1)
					}
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(b.body))
				}))
				err := tc.delete(c)
				var api *core.APIError
				switch {
				case b.notFound && !vngcloud.IsNotFound(err):
					t.Fatalf("err=%v, want NotFound", err)
				case !b.notFound && (core.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse"):
					t.Fatalf("err=%v, want InvalidResponse", err)
				}
				if deletes.Load() != 0 {
					t.Fatalf("sent %d writes", deletes.Load())
				}
			})
		}
	}
}

func TestDeleteRefusesSendAfterCredentialChange(t *testing.T) {
	for _, tc := range waitCases() {
		for _, mode := range []struct {
			name   string
			delete func(*Client) error
		}{{"wait", tc.delete}, {"nowait", tc.deleteNoWait}} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				provider := &rotatingProvider{}
				var waits, others, deletes atomic.Int64
				inner := waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(absenceBody(tc.id)))
				}, &waits, &others)
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodDelete {
						deletes.Add(1)
					}
					inner.ServeHTTP(w, r)
					if strings.HasSuffix(r.URL.Path, "/subnets") {
						provider.rotated.Store(true)
					}
				})
				c := newBindingClient(t, handler, func(string) string { return "alice" }, func() string { return "project-1" },
					vngcloud.WithCredentialsProvider(provider), vngcloud.WithProjectID("project-1"))
				err := mode.delete(c)
				if err == nil || deletes.Load() != 0 || waits.Load() != 1 {
					t.Fatalf("err=%v deletes=%d waits=%d, want a refusal with nothing sent", err, deletes.Load(), waits.Load())
				}
			})
		}
	}
}

func TestDeleteRefusesRedirectAfterOneGuardedSend(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			var deletes, waits, others atomic.Int64
			inner := waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {}, &waits, &others)
			c := newDecisionTestClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deletes.Add(1)
					if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") == "" {
						t.Errorf("DELETE headers cookie=%q auth=%q", r.Header.Get("Cookie"), r.Header.Get("Authorization"))
					}
					http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
					return
				}
				inner.ServeHTTP(w, r)
			}))
			if err := tc.deleteNoWait(c); err == nil || deletes.Load() != 1 {
				t.Fatalf("err=%v deletes=%d, want a refused redirect after one send", err, deletes.Load())
			}
		})
	}
}
