package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func TestEndpointAdapterPreservesCredentialLimit(t *testing.T) {
	cause := errors.Join(&core.APIError{StatusCode: 403, Code: "Forbidden"}, transport.ErrCredentialLimit)
	err := endpointSafeError("network.test", cause)
	var api *core.APIError
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
		t.Fatalf("err=%v api=%+v", err, api)
	}
}

func TestEndpointFinalizationUsesMutationEvidence(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "mutation", true: "quote"}[readOnly], func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer server.Close()
			if err := transport.New(transport.Config{HTTPClient: server.Client()}).DoJSON(ctx, transport.Request{URL: server.URL, Method: http.MethodPost, SideEffectFree: readOnly}, nil); err != nil {
				t.Fatal(err)
			}
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			out, err := core.Scoped(ctx, "network.test", func(context.Context) (*CreateEndpointOutput, error) {
				return &CreateEndpointOutput{EndpointID: "response-id"}, nil
			})
			var api *core.APIError
			if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) == readOnly || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("out=%v err=%v", out, err)
			}
		})
	}
}
