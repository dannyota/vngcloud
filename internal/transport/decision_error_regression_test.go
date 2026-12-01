package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestDecisionDialFailureNotSent(t *testing.T) {
	url := "http://example.test/"
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused")}
	}}
	client := New(Config{HTTPClient: &http.Client{Transport: transport}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, Once: true, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	ctx, _ := WithCredentialScope(context.Background())
	notSent := false
	req := Request{URL: url, SkipAuth: true, Once: true, NotSent: &notSent, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url}}
	_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	if err == nil || !notSent {
		t.Fatalf("notSent=%v err=%v", notSent, err)
	}
}

type canceledBody struct{}

func (canceledBody) Read([]byte) (int, error) { return 0, context.Canceled }
func (canceledBody) Close() error             { return nil }

func TestDecisionBodyReadKeepsCancellation(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{HTTPClient: &http.Client{Transport: observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: canceledBody{}, Request: r}, nil
	})}, DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	url := "http://example.test/"
	req := Request{URL: url, SkipAuth: true, Decision: &DecisionRequest{Route: "public", Method: http.MethodGet, URL: url}}
	_, err := client.DoDecisionJSON(ctx, req, &struct{}{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}
