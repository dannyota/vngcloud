package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type wireToken string

func (s wireToken) Token(context.Context) (Token, error) {
	return Token{AccessToken: string(s), ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (wireToken) Invalidate(string) {}

func TestOrdinaryRequestRetainsCredentialWhitespace(t *testing.T) {
	const credential = "  +1.25e+03  "
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Authorization"); got != "Bearer   +1.25e+03" {
			t.Errorf("authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := New(Config{HTTPClient: server.Client(), TokenSource: wireToken(credential)})
	var sent []string
	err := client.DoJSON(context.Background(), Request{URL: server.URL, SentCredentials: &sent}, &struct{}{})
	if err != nil || calls != 1 || len(sent) != 1 || sent[0] != credential {
		t.Fatalf("calls=%d credentials=%q error=%v", calls, sent, err)
	}
}

func TestDecisionCredentialWireValuesRefused(t *testing.T) {
	for _, value := range []string{" secret", "secret ", "secret\t", "secret\x01"} {
		for _, bearer := range []bool{false, true} {
			calls := 0
			match := func(DecisionTarget, *http.Request) bool { return true }
			client := New(Config{TokenSource: wireToken(value), VerifyIdentity: fixtureDecisionIdentity, DecisionRoutes: map[DecisionRouteID]DecisionRoute{
				"api":                   {Policy: ExactAPIKey, Match: match},
				"monitor.synthetic.get": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match},
			}, HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
			})}})
			url := "http://example.test/"
			req := Request{URL: url, APIKey: value, Decision: &DecisionRequest{Route: "api", Method: http.MethodGet, URL: url}}
			if bearer {
				url = fixtureDecisionURL()
				req = Request{URL: url, Decision: &DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: url, Target: fixtureDecisionTarget()}}
			}
			ctx, _ := WithCredentialScope(context.Background())
			_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
			if err == nil || calls != 0 {
				t.Fatalf("value %q bearer=%v calls=%d err=%v", value, bearer, calls, err)
			}
		}
	}
}

func TestDecisionHeaderWireValueRefused(t *testing.T) {
	for _, value := range []string{" project", "project ", "project\t", "project\x01"} {
		calls := 0
		client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
		})}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
		ctx, _ := WithCredentialScope(context.Background())
		url := "http://example.test/"
		req := Request{URL: url, SkipAuth: true, Headers: map[string]string{"X-Project": value}, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url, Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "X-Project"}, Value: value}}}}
		_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
		if err == nil || calls != 0 {
			t.Fatalf("value %q calls=%d err=%v", value, calls, err)
		}
	}
}
