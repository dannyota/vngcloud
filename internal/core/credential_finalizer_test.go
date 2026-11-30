package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/transport"
)

type hiddenCredentialError struct{ cause error }

func (e hiddenCredentialError) Error() string { return "safe outer message" }
func (e hiddenCredentialError) Unwrap() error { return e.cause }

func TestFinalizeCredentialScopeWithholdsHiddenCredentialCause(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe("secret-token")
	target := errors.New("secret-token")
	var err error = hiddenCredentialError{cause: errors.Join(errors.New("safe"), target)}
	FinalizeCredentialScope(scope, "test.operation", &err, nil)
	if !errors.Is(err, target) {
		t.Fatal("underlying identity lost")
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if strings.Contains(cause.Error(), "secret-token") {
			t.Fatalf("unsafe error cause: %v", cause)
		}
	}
}

func TestFinalizeSnapshotExhaustion(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(map[bool]string{false: "read", true: "mutation"}[sent], func(t *testing.T) {
			out := "response"
			var err error = &APIError{StatusCode: http.StatusForbidden, Code: "Forbidden", Err: ErrPermission}
			exhausted := FinalizeSnapshot("test.operation", transport.ErrCredentialLimit, sent, &err, func() { out = "" })
			var api *APIError
			if !exhausted || out != "" || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, ErrPermission) || errors.Is(err, ErrNotSettled) != sent || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("out=%q err=%v", out, err)
			}
		})
	}
}

func TestFinalizeCredentialScopeUsesSendEvidence(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "mutation", true: "quote"}[readOnly], func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer server.Close()
			client := transport.New(transport.Config{HTTPClient: server.Client()})
			if err := client.DoJSON(ctx, transport.Request{URL: server.URL, Method: http.MethodPost, SideEffectFree: readOnly}, nil); err != nil {
				t.Fatal(err)
			}
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			out := "response-derived"
			var err error
			FinalizeCredentialScope(scope, "test.operation", &err, func(_ []string, _ bool, exhausted bool) {
				if exhausted {
					out = ""
				}
			})
			var api *APIError
			if out != "" || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, ErrNotSettled) == readOnly || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
				t.Fatalf("out=%q err=%v api=%+v", out, err, api)
			}
		})
	}
}

func TestFinalizeCredentialScopeSanitizesFinalMetadata(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	if err := transport.AddRedaction(ctx, "caller-secret"); err != nil {
		t.Fatal(err)
	}
	_, _ = scope.Observe("later-token")
	var err error = &APIError{Operation: "test.operation", Code: "later-token", Message: "caller-secret", Err: ErrPermission}
	FinalizeCredentialScope(scope, "test.operation", &err, nil)
	var api *APIError
	if !errors.Is(err, ErrPermission) || !errors.As(err, &api) || strings.Contains(api.Code, "later-token") || strings.Contains(api.Message, "caller-secret") || strings.Contains(err.Error(), "caller-secret") {
		t.Fatalf("err=%v api=%+v", err, api)
	}
}
