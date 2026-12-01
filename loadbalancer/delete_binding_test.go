package loadbalancer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixtureResponse(r *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func newHookedClient(t *testing.T, configuredProject string, handler http.Handler, hook func(*http.Request) (string, bool)) *Client {
	t.Helper()
	base := testutil.DecisionHTTPClient(t, "project-1", http.StripPrefix(decisionGatewayPrefix, handler)).Transport
	api := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if body, ok := hook(r); ok {
			return fixtureResponse(r, body), nil
		}
		return base.RoundTrip(r)
	})
	opts := []vngcloud.LoadOption{vngcloud.WithRegion("hcm-3"), vngcloud.WithStaticToken("test-token"), vngcloud.WithTransport(api), vngcloud.WithRetry(0, time.Millisecond)}
	if configuredProject != "" {
		opts = append(opts, vngcloud.WithProjectID(configuredProject))
	}
	cfg, err := vngcloud.NewConfig(opts...)
	if err != nil {
		t.Fatal(err)
	}
	c := New(cfg)
	withInstantSleep(c)
	return c
}

type bindingRecorder struct {
	mu      sync.Mutex
	paths   []string
	deleted atomic.Bool
}

func (b *bindingRecorder) add(r *http.Request) {
	b.mu.Lock()
	b.paths = append(b.paths, r.Method+" "+r.URL.Path)
	b.mu.Unlock()
}

func (b *bindingRecorder) saw(fragment string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.paths {
		if strings.Contains(p, fragment) {
			return true
		}
	}
	return false
}

func (b *bindingRecorder) sawExact(entry string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.paths {
		if p == entry {
			return true
		}
	}
	return false
}

func projectListAfterDelete(b *bindingRecorder) func(*http.Request) (string, bool) {
	return func(r *http.Request) (string, bool) {
		if b.deleted.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/vserver/iam-vserver-gateway/v1/projects") {
			return `{"projects":[{"projectId":"project-2","userId":7}]}`, true
		}
		return "", false
	}
}

func principalAfterDelete(b *bindingRecorder) func(*http.Request) (string, bool) {
	return func(r *http.Request) (string, bool) {
		if b.deleted.Load() && r.Method == http.MethodGet && r.URL.Path == "/accounts-api/v1/auth/userinfo" {
			return `{"userId":"bob","accountId":2,"userType":"iam-user"}`, true
		}
		return "", false
	}
}

type childBindingTarget struct {
	kind, lbPath, childPath, childID string
	call                             func(c *Client) error
}

func childBindingTargets() []childBindingTarget {
	return []childBindingTarget{
		{kind: "listener", lbPath: listenerLBPath, childPath: listenerPath, childID: listenerTestID, call: func(c *Client) error {
			_, err := c.DeleteListener(context.Background(), &DeleteListenerInput{LoadBalancerID: listenerTestLBID, ListenerID: listenerTestID})
			return err
		}},
		{kind: "pool", lbPath: poolLBPath, childPath: poolPath, childID: poolTestPoolID, call: func(c *Client) error {
			_, err := c.DeletePool(context.Background(), &DeletePoolInput{LoadBalancerID: poolTestLBID, PoolID: poolTestPoolID})
			return err
		}},
	}
}

func bindingHandler(t *testing.T, b *bindingRecorder, target childBindingTarget, lb func(w http.ResponseWriter)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.add(r)
		switch {
		case r.Method == http.MethodDelete:
			b.deleted.Store(true)
			w.WriteHeader(http.StatusAccepted)
		case r.URL.Path == target.lbPath+"/listeners":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.URL.Path == target.lbPath+"/"+target.kind+"s":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.URL.Path == target.lbPath:
			lb(w)
		case r.URL.Path == target.childPath:
			_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, target.childID)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
}

func readyLoadBalancer(w http.ResponseWriter) {
	_, _ = fmt.Fprintf(w, `{"data":{"uuid":"lb-1","progressStatus":%q}}`, lbStatusCreated)
}

func TestChildDeleteNeverRediscoversTheProject(t *testing.T) {
	for _, target := range childBindingTargets() {
		t.Run(target.kind, func(t *testing.T) {
			b := &bindingRecorder{}
			c := newHookedClient(t, "", bindingHandler(t, b, target, readyLoadBalancer), projectListAfterDelete(b))
			err := target.call(c)
			if !errors.Is(err, ErrNotSettled) || vngcloud.IsNotFound(err) {
				t.Fatalf("err = %v, want ErrNotSettled", err)
			}
			if !b.saw("DELETE /v2/project-1/") || b.saw("project-2") {
				t.Fatalf("paths = %v, want the delete and every read on the bound project only", b.paths)
			}
		})
	}
}

func TestLoadBalancerDeleteStaysOnTheBoundProject(t *testing.T) {
	b := &bindingRecorder{}
	var reads atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.add(r)
		path := "/v2/project-1/loadBalancers/" + deleteLoadBalancerID
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == path:
			b.deleted.Store(true)
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && r.URL.Path == path:
			if reads.Add(1) == 1 {
				_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, deleteLoadBalancerID)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(missingLoadBalancerBody(deleteLoadBalancerID)))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	c := newHookedClient(t, "", handler, projectListAfterDelete(b))
	if _, err := c.DeleteLoadBalancer(context.Background(), &DeleteLoadBalancerInput{LoadBalancerID: deleteLoadBalancerID}); err != nil {
		t.Fatalf("err = %v", err)
	}
	if b.saw("project-2") {
		t.Fatalf("paths = %v, want no read on a rediscovered project", b.paths)
	}
}

func TestChildDeleteEndsNotSettledWhenThePrincipalChanges(t *testing.T) {
	for _, target := range childBindingTargets() {
		t.Run(target.kind, func(t *testing.T) {
			b := &bindingRecorder{}
			c := newHookedClient(t, "project-1", bindingHandler(t, b, target, readyLoadBalancer), principalAfterDelete(b))
			err := target.call(c)
			if !errors.Is(err, ErrNotSettled) || vngcloud.IsNotFound(err) {
				t.Fatalf("err = %v, want ErrNotSettled", err)
			}
			if b.sawExact("GET " + target.lbPath + "/" + target.kind + "s") {
				t.Fatalf("paths = %v, want no list read after the principal changed", b.paths)
			}
		})
	}
}

func TestDeleteSendsNoWriteWhenTheTargetIsMissingAtPreflight(t *testing.T) {
	json := map[string]string{"Content-Type": "application/json"}
	for _, tc := range []struct {
		name     string
		reply    replyStep
		notFound bool
	}{
		{"proven absence", replyStep{status: 404, header: json, body: missingLoadBalancerBody("lb-1")}, true},
		{"unproven 404", replyStep{status: 404, header: json, body: `{"message":"gone"}`}, false},
		{"redirect", replyStep{status: 302, header: map[string]string{"Location": "/elsewhere"}}, false},
	} {
		for _, target := range childBindingTargets() {
			t.Run(tc.name+" "+target.kind, func(t *testing.T) {
				b := &bindingRecorder{}
				c := newHookedClient(t, "project-1", bindingHandler(t, b, target, func(w http.ResponseWriter) { tc.reply.write(w) }), func(*http.Request) (string, bool) { return "", false })
				err := target.call(c)
				if b.deleted.Load() || err == nil || vngcloud.IsNotFound(err) != tc.notFound || errors.Is(err, ErrNotSettled) {
					t.Fatalf("err = %v deleted = %v, want NotFound = %v and no write", err, b.deleted.Load(), tc.notFound)
				}
			})
		}
	}
	t.Run("load balancer", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			reply    replyStep
			notFound bool
		}{
			{"proven absence", replyStep{status: 404, header: json, body: missingLoadBalancerBody(deleteLoadBalancerID)}, true},
			{"unproven 404", replyStep{status: 404, header: json, body: `{"message":"gone"}`}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var deletes atomic.Int32
				c := newDecisionTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodDelete {
						deletes.Add(1)
						return
					}
					tc.reply.write(w)
				}))
				_, err := c.DeleteLoadBalancer(context.Background(), &DeleteLoadBalancerInput{LoadBalancerID: deleteLoadBalancerID})
				if deletes.Load() != 0 || err == nil || vngcloud.IsNotFound(err) != tc.notFound {
					t.Fatalf("err = %v deletes = %d, want NotFound = %v and no write", err, deletes.Load(), tc.notFound)
				}
			})
		}
	})
}

func flipAfter(trigger func(*http.Request) bool, flipped *atomic.Bool) func(*http.Request) (string, bool) {
	return func(r *http.Request) (string, bool) {
		if flipped.Load() && r.Method == http.MethodGet && r.URL.Path == "/accounts-api/v1/auth/userinfo" {
			return `{"userId":"bob","accountId":2,"userType":"iam-user"}`, true
		}
		if trigger(r) {
			flipped.Store(true)
		}
		return "", false
	}
}

func TestDeleteSendsNothingWhenThePrincipalChangesBeforeTheSend(t *testing.T) {
	for _, noWait := range []bool{false, true} {
		for _, target := range childBindingTargets() {
			t.Run(fmt.Sprintf("%s noWait=%v", target.kind, noWait), func(t *testing.T) {
				b := &bindingRecorder{}
				var flipped atomic.Bool
				c := newHookedClient(t, "project-1", bindingHandler(t, b, target, readyLoadBalancer), flipAfter(func(r *http.Request) bool {
					return strings.HasSuffix(r.URL.Path, target.childPath)
				}, &flipped))
				var err error
				if target.kind == "listener" {
					_, err = c.DeleteListener(context.Background(), &DeleteListenerInput{LoadBalancerID: listenerTestLBID, ListenerID: listenerTestID, NoWait: noWait})
				} else {
					_, err = c.DeletePool(context.Background(), &DeletePoolInput{LoadBalancerID: poolTestLBID, PoolID: poolTestPoolID, NoWait: noWait})
				}
				if err == nil || b.deleted.Load() || errors.Is(err, ErrNotSettled) || !errors.Is(err, transport.ErrDecisionRevoked) {
					t.Fatalf("err = %v deleted = %v, want a revoked refusal with nothing sent", err, b.deleted.Load())
				}
			})
		}
		t.Run(fmt.Sprintf("load balancer noWait=%v", noWait), func(t *testing.T) {
			b := &bindingRecorder{}
			var flipped atomic.Bool
			path := "/v2/project-1/loadBalancers/" + deleteLoadBalancerID
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b.add(r)
				if r.Method == http.MethodDelete {
					b.deleted.Store(true)
					w.WriteHeader(http.StatusAccepted)
					return
				}
				_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, deleteLoadBalancerID)
			})
			c := newHookedClient(t, "project-1", handler, flipAfter(func(r *http.Request) bool { return r.URL.Path == "/vserver/iam-vlb-gateway"+path }, &flipped))
			out, err := c.DeleteLoadBalancer(context.Background(), &DeleteLoadBalancerInput{LoadBalancerID: deleteLoadBalancerID, NoWait: noWait})
			if err == nil || out != nil || b.deleted.Load() || !errors.Is(err, transport.ErrDecisionRevoked) {
				t.Fatalf("out = %v err = %v deleted = %v, want a revoked refusal with nothing sent", out, err, b.deleted.Load())
			}
		})
	}
}

func TestPoolListenerGuardRunsAfterThePrincipalIsVerified(t *testing.T) {
	target := childBindingTargets()[1]
	b := &bindingRecorder{}
	c := newHookedClient(t, "project-1", bindingHandler(t, b, target, readyLoadBalancer), func(r *http.Request) (string, bool) {
		if r.URL.Path == "/accounts-api/v1/auth/userinfo" {
			return "{}", true
		}
		return "", false
	})
	if err := target.call(c); err == nil {
		t.Fatal("expected a refusal")
	}
	if b.saw("/listeners") || b.deleted.Load() {
		t.Fatalf("paths = %v, want no listener read and no write before the caller is verified", b.paths)
	}
}

func TestChildPreflightTreatsAnyChild404AsInvalidResponse(t *testing.T) {
	json := map[string]string{"Content-Type": "application/json"}
	for _, reply := range []replyStep{
		{status: 404, header: json, body: missingLoadBalancerBody("listener-1")},
		{status: 404, header: json, body: `{"message":"gone"}`},
		{status: 404},
	} {
		for _, target := range childBindingTargets() {
			t.Run(fmt.Sprintf("%s %d %d", target.kind, reply.status, len(reply.body)), func(t *testing.T) {
				b := &bindingRecorder{}
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					b.add(r)
					switch {
					case r.Method == http.MethodDelete:
						b.deleted.Store(true)
					case r.URL.Path == target.lbPath:
						readyLoadBalancer(w)
					default:
						reply.write(w)
					}
				})
				c := newHookedClient(t, "project-1", handler, func(*http.Request) (string, bool) { return "", false })
				err := target.call(c)
				var api *vngcloud.APIError
				if b.deleted.Load() || vngcloud.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
					t.Fatalf("err = %v deleted = %v, want InvalidResponse and no write", err, b.deleted.Load())
				}
			})
		}
	}
}

func TestDeleteBusyTextOnAServerErrorIsNotResent(t *testing.T) {
	for _, target := range childBindingTargets() {
		t.Run(target.kind, func(t *testing.T) {
			var deletes atomic.Int32
			c := newDecisionTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					deletes.Add(1)
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"message":"is updating"}`))
				case r.URL.Path == target.lbPath:
					readyLoadBalancer(w)
				case r.URL.Path == target.lbPath+"/listeners":
					_, _ = w.Write([]byte(`{"data":[]}`))
				default:
					_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, target.childID)
				}
			}))
			withInstantSleep(c)
			if err := target.call(c); err == nil || deletes.Load() != 1 {
				t.Fatalf("err = %v deletes = %d, want one DELETE and an error", err, deletes.Load())
			}
		})
	}
}

type generationProvider struct{ generation atomic.Int32 }

func (g *generationProvider) Token(context.Context) (vngcloud.Token, error) {
	return vngcloud.Token{AccessToken: fmt.Sprintf("token-%d", g.generation.Load())}, nil
}

func (*generationProvider) Invalidate(string) {}

func newProviderClient(t *testing.T, provider vngcloud.CredentialsProvider, handler http.Handler) *Client {
	t.Helper()
	base := testutil.DecisionHTTPClient(t, "project-1", http.StripPrefix(decisionGatewayPrefix, handler)).Transport
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithCredentialsProvider(provider), vngcloud.WithTransport(base), vngcloud.WithRetry(0, time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	c := New(cfg)
	withInstantSleep(c)
	return c
}

func busyOnFirstDelete(t *testing.T, target childBindingTarget, deletes *atomic.Int32, onWait func(), listeners func(w http.ResponseWriter)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			if deletes.Add(1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				phrase := "is updating"
				if target.kind == "listener" {
					phrase = "is not ready"
				}
				_, _ = fmt.Fprintf(w, `{"message":"%s id %s %s"}`, target.kind, target.childID, phrase)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		case r.URL.Path == target.lbPath+"/listeners":
			listeners(w)
		case r.URL.Path == target.lbPath:
			if deletes.Load() > 0 {
				onWait()
			}
			readyLoadBalancer(w)
		case r.URL.Path == target.childPath:
			_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, target.childID)
		case r.URL.Path == target.lbPath+"/"+target.kind+"s":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
}

func TestBusyResendReRunsTheListenerGuard(t *testing.T) {
	target := childBindingTargets()[1]
	var deletes atomic.Int32
	attached := func(w http.ResponseWriter) {
		if deletes.Load() > 0 {
			_, _ = w.Write([]byte(`{"data":[{"uuid":"listener-1","defaultPoolId":"pool-1"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}
	c := newDecisionTestClient(t, busyOnFirstDelete(t, target, &deletes, func() {}, attached))
	withInstantSleep(c)
	_, err := c.DeletePool(context.Background(), &DeletePoolInput{LoadBalancerID: poolTestLBID, PoolID: poolTestPoolID})
	if !errors.Is(err, ErrInUse) || deletes.Load() != 1 {
		t.Fatalf("err = %v deletes = %d, want ErrInUse and no second DELETE", err, deletes.Load())
	}
}

func TestBusyResendRefusesAfterATokenRefresh(t *testing.T) {
	for _, noWait := range []bool{false, true} {
		for _, target := range childBindingTargets() {
			for _, when := range []string{"before the wait", "during the wait"} {
				t.Run(fmt.Sprintf("%s %s noWait=%v", target.kind, when, noWait), func(t *testing.T) {
					provider := &generationProvider{}
					var deletes atomic.Int32
					handler := busyOnFirstDelete(t, target, &deletes, func() {
						if when == "during the wait" {
							provider.generation.Store(1)
						}
					}, func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"data":[]}`)) })
					if when == "before the wait" {
						inner := handler
						handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							if r.Method == http.MethodDelete {
								provider.generation.Store(1)
							}
							inner.ServeHTTP(w, r)
						})
					}
					c := newProviderClient(t, provider, handler)
					var err error
					if target.kind == "listener" {
						_, err = c.DeleteListener(context.Background(), &DeleteListenerInput{LoadBalancerID: listenerTestLBID, ListenerID: listenerTestID, NoWait: noWait})
					} else {
						_, err = c.DeletePool(context.Background(), &DeletePoolInput{LoadBalancerID: poolTestLBID, PoolID: poolTestPoolID, NoWait: noWait})
					}
					if err == nil || deletes.Load() != 1 || !errors.Is(err, transport.ErrDecisionRevoked) {
						t.Fatalf("err = %v deletes = %d, want a revoked refusal and no second DELETE", err, deletes.Load())
					}
				})
			}
		}
	}
}

func TestChildDeleteReturnsTheOutputAfterAnAcceptedDelete(t *testing.T) {
	for _, target := range childBindingTargets() {
		t.Run(target.kind, func(t *testing.T) {
			var deletes atomic.Int32
			c := newDecisionTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					deletes.Add(1)
					w.WriteHeader(http.StatusAccepted)
				case r.URL.Path == target.lbPath+"/"+target.kind+"s" && deletes.Load() > 0:
					_, _ = fmt.Fprintf(w, `{"data":[{"uuid":%q,"progressStatus":"DELETING"}]}`, target.childID)
				case r.URL.Path == target.lbPath:
					readyLoadBalancer(w)
				case r.URL.Path == target.lbPath+"/listeners":
					_, _ = w.Write([]byte(`{"data":[]}`))
				default:
					status := "CREATED"
					if deletes.Load() > 0 {
						status = "DELETING"
					}
					_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":%q}}`, target.childID, status)
				}
			}))
			withInstantSleep(c)
			var hasOutput bool
			var err error
			if target.kind == "listener" {
				var out *DeleteListenerOutput
				out, err = c.DeleteListener(context.Background(), &DeleteListenerInput{LoadBalancerID: listenerTestLBID, ListenerID: listenerTestID})
				hasOutput = out != nil
			} else {
				var out *DeletePoolOutput
				out, err = c.DeletePool(context.Background(), &DeletePoolInput{LoadBalancerID: poolTestLBID, PoolID: poolTestPoolID})
				hasOutput = out != nil
			}
			if !errors.Is(err, ErrNotSettled) || !hasOutput || deletes.Load() != 1 {
				t.Fatalf("hasOutput = %v err = %v deletes = %d, want a non-nil output with ErrNotSettled", hasOutput, err, deletes.Load())
			}
		})
	}
}

func TestDeleteBusyTextNamingTheWrongIDIsNotResent(t *testing.T) {
	for _, tc := range []struct {
		target  childBindingTarget
		message string
	}{
		{childBindingTargets()[1], "pool id lb-1 is updating"},
		{childBindingTargets()[1], "listener id pool-1 is not ready"},
		{childBindingTargets()[0], "listener id lb-1 is not ready"},
		{childBindingTargets()[0], "pool id listener-1 is updating"},
	} {
		t.Run(tc.target.kind+" "+tc.message, func(t *testing.T) {
			var deletes atomic.Int32
			target := tc.target
			c := newDecisionTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					deletes.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"message":%q}`, tc.message)
				case r.URL.Path == target.lbPath:
					readyLoadBalancer(w)
				case r.URL.Path == target.lbPath+"/listeners":
					_, _ = w.Write([]byte(`{"data":[]}`))
				default:
					_, _ = fmt.Fprintf(w, `{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, target.childID)
				}
			}))
			withInstantSleep(c)
			if err := target.call(c); err == nil || deletes.Load() != 1 {
				t.Fatalf("err = %v deletes = %d, want one DELETE and an error", err, deletes.Load())
			}
		})
	}
}
