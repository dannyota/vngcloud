package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/jsonresponse"
)

func TestDecisionRefusesRedirects(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		for _, foreign := range []bool{false, true} {
			t.Run(http.StatusText(code)+map[bool]string{false: " same", true: " foreign"}[foreign], func(t *testing.T) {
				var followed, hooked atomic.Int32
				destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed.Add(1) }))
				defer destination.Close()
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/next" {
						followed.Add(1)
						return
					}
					target := "/next"
					if foreign {
						target = destination.URL
					}
					http.Redirect(w, r, target, code)
				}))
				defer server.Close()
				client := New(Config{HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { hooked.Add(1); return nil }}})
				url := server.URL + "/start"
				var out struct {
					ID string `json:"id"`
				}
				_, err := doDecisionTestStatus(t, client, context.Background(), Request{URL: url, Decision: &DecisionRequest{Method: http.MethodGet, URL: url, Schema: jsonresponse.ExactSchema{Required: []string{"id"}}}}, &out)
				var api *APIError
				if !errors.As(err, &api) || api.Code != "InvalidResponse" || followed.Load() != 0 || hooked.Load() != 0 {
					t.Fatalf("error=%v followed=%d hook=%d", err, followed.Load(), hooked.Load())
				}
			})
		}
	}
}

func TestDecisionDecodeFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ID":"value"}`)) }))
	defer server.Close()
	client := New(Config{})
	var out struct {
		ID string `json:"id"`
	}
	_, err := doDecisionTestStatus(t, client, context.Background(), Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Required: []string{"id"}}}}, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("error=%v", err)
	}
}

func TestDecisionRejectsWrongRouteBeforeDispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	client := New(Config{})
	var out struct {
		ID string `json:"id"`
	}
	_, err := doDecisionTestStatus(t, client, context.Background(), Request{URL: server.URL + "/a?x=1", Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL + "/b?x=1"}}, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || calls.Load() != 0 {
		t.Fatalf("error=%v calls=%d", err, calls.Load())
	}
}

func TestDecisionAcceptsSanitizedFixture(t *testing.T) {
	body, err := os.ReadFile("../../testdata/glb/list_regions.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	defer server.Close()
	var out []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	req := Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Required: []string{"id", "name"}, Open: true}}}
	err = doDecisionTest(t, New(Config{}), context.Background(), req, &out)
	if err != nil || len(out) != 1 || out[0].ID != "region-1" {
		t.Fatalf("got %+v, %v", out, err)
	}
}

func TestDecisionRejectsResponseRequestMismatch(t *testing.T) {
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		altered := r.Clone(r.Context())
		altered.URL.Path = "/other"
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"ok"}`)), Request: altered}, nil
	})
	client := New(Config{HTTPClient: &http.Client{Transport: rt}})
	var out struct {
		ID string `json:"id"`
	}
	_, err := doDecisionTestStatus(t, client, context.Background(), Request{URL: "http://example.test/expected", Decision: &DecisionRequest{Method: http.MethodGet, URL: "http://example.test/expected"}}, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("error=%v", err)
	}
}

func TestDecisionRejectsResponseCredentialMismatch(t *testing.T) {
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		altered := r.Clone(r.Context())
		altered.Header.Set("Authorization", "Bearer another-credential")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"ok"}`)), Request: altered}, nil
	})
	client := New(Config{HTTPClient: &http.Client{Transport: rt}})
	var out struct {
		ID string `json:"id"`
	}
	req := Request{URL: "http://example.test/expected", APIKey: "sent-credential", Decision: &DecisionRequest{Method: http.MethodGet, URL: "http://example.test/expected"}}
	err := doDecisionTest(t, client, context.Background(), req, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || out.ID != "" {
		t.Fatalf("out=%+v error=%v", out, err)
	}
}

func TestDecisionRejectsCredentialInIgnoredExtension(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"ok","ignored":"secret-value"}`))
	}))
	defer server.Close()
	var out struct {
		ID string `json:"id"`
	}
	req := Request{URL: server.URL, APIKey: "secret-value", Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Open: true}}}
	err := doDecisionTest(t, New(Config{}), context.Background(), req, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("error=%v", err)
	}
}

type decisionCloseFailure struct{ io.Reader }

func (decisionCloseFailure) Close() error { return errors.New("close failed") }

func TestDecisionRejectsCloseFailure(t *testing.T) {
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: decisionCloseFailure{strings.NewReader(`{"id":"ok"}`)}, Request: r}, nil
	})
	var out struct {
		ID string `json:"id"`
	}
	req := Request{URL: "http://example.test/", Decision: &DecisionRequest{Method: http.MethodGet, URL: "http://example.test/"}}
	err := doDecisionTest(t, New(Config{HTTPClient: &http.Client{Transport: rt}}), context.Background(), req, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || out.ID != "" {
		t.Fatalf("out=%+v error=%v", out, err)
	}
}

func TestDecisionCloseFailureCannotClaimNotFoundStatus(t *testing.T) {
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: decisionCloseFailure{strings.NewReader(`{}`)}, Request: r}, nil
	})
	var out struct {
		ID string `json:"id"`
	}
	req := Request{URL: "http://example.test/", Decision: &DecisionRequest{Method: http.MethodGet, URL: "http://example.test/"}}
	status, err := doDecisionTestStatus(t, New(Config{HTTPClient: &http.Client{Transport: rt}}), context.Background(), req, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || api.StatusCode == 404 || status != 0 {
		t.Fatalf("error=%+v", api)
	}
}

func TestOrdinaryReadAcceptsCaseVariant(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ID":"value"}`)) }))
	defer server.Close()
	var out struct {
		ID string `json:"id"`
	}
	err := New(Config{}).DoJSON(context.Background(), Request{URL: server.URL}, &out)
	if err != nil || out.ID != "value" {
		t.Fatalf("out=%+v error=%v", out, err)
	}
}

func TestDecisionReadRetriesWithinBound(t *testing.T) {
	for _, succeed := range []bool{true, false} {
		t.Run(map[bool]string{true: "eventual success", false: "exhausted"}[succeed], func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := calls.Add(1)
				if !succeed || n < 3 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(`{"id":"value"}`))
			}))
			defer server.Close()
			client := New(Config{HTTPClient: server.Client(), RetryCount: 2, RetryInterval: time.Nanosecond})
			var out struct {
				ID string `json:"id"`
			}
			req := Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL, Schema: jsonresponse.ExactSchema{Required: []string{"id"}}}}
			err := doDecisionTest(t, client, context.Background(), req, &out)
			if calls.Load() != 3 || (err == nil) != succeed || (succeed && out.ID != "value") {
				t.Fatalf("calls=%d out=%+v err=%v", calls.Load(), out, err)
			}
		})
	}
}

func TestDecisionReadRefusesUnverifiedRefresh(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		want := "Bearer token-1"
		if n > 1 {
			want = "Bearer token-2"
		}
		if r.Header.Get("Authorization") != want {
			t.Errorf("attempt %d authorization mismatch", n)
		}
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":"value"}`))
	}))
	defer server.Close()
	source := &testTokenSource{}
	client := New(Config{HTTPClient: &http.Client{Transport: fixtureLoopbackTransport(server.URL)}, TokenSource: source, VerifyIdentity: fixtureDecisionIdentity, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"monitor.synthetic.get": {Policy: SameCredential, Probes: []ProbeKind{CallerProbe}, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	var out struct {
		ID string `json:"id"`
	}
	resourceURL := fixtureDecisionURL()
	req := Request{URL: resourceURL, Decision: &DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: fixtureDecisionTarget(), Schema: jsonresponse.ExactSchema{Required: []string{"id"}}}}
	ctx, _ := WithCredentialScope(context.Background())
	_, err := client.DoDecisionJSON(ctx, req, &out)
	if err == nil || calls.Load() != 1 || source.count.Load() != 2 || out.ID != "" {
		t.Fatalf("calls=%d tokens=%d out=%+v err=%v", calls.Load(), source.count.Load(), out, err)
	}
}

func TestDecisionMalformedRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", ":bad")
		w.WriteHeader(302)
	}))
	defer server.Close()
	req := Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL}}
	var out struct{}
	_, err := doDecisionTestStatus(t, New(Config{RetryCount: 2, RetryInterval: time.Nanosecond}), context.Background(), req, &out)
	var api *APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || calls.Load() != 1 {
		t.Fatalf("error=%v calls=%d", err, calls.Load())
	}
}

func TestDecisionErrorBodyWithheld(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"message":"private response"}`))
	}))
	defer server.Close()
	req := Request{URL: server.URL, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL}}
	var out struct{}
	_, err := doDecisionTestStatus(t, New(Config{}), context.Background(), req, &out)
	if err == nil || strings.Contains(err.Error(), "private response") {
		t.Fatalf("error=%v", err)
	}
}

func TestDecisionRejectsCallerCredentials(t *testing.T) {
	for _, header := range []string{"Cookie", "Cookie2", "Authorization"} {
		t.Run(header, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); _, _ = w.Write([]byte(`{}`)) }))
			defer server.Close()
			req := Request{URL: server.URL, SkipAuth: true, Headers: map[string]string{header: "secret"}, Decision: &DecisionRequest{Method: http.MethodGet, URL: server.URL}}
			var out struct{}
			err := doDecisionTest(t, New(Config{}), context.Background(), req, &out)
			if err == nil || calls.Load() != 0 {
				t.Fatalf("error=%v calls=%d", err, calls.Load())
			}
		})
	}
}

func TestDecisionScreenRejectsExcessiveDepth(t *testing.T) {
	body := []byte(strings.Repeat("[", 65) + strings.Repeat("]", 65))
	req := Request{Decision: &DecisionRequest{}}
	if err := decisionScreen(context.Background(), req, body); err == nil {
		t.Fatal("accepted excessive depth")
	}
}
