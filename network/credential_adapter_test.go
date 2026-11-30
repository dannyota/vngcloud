package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"danny.vn/vngcloud"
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
			out, err := core.Scoped(ctx, "network.test", core.WriteScope, func(context.Context) (*CreateEndpointOutput, error) {
				return &CreateEndpointOutput{EndpointID: "response-id"}, nil
			})
			var api *core.APIError
			if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) == readOnly || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("out=%v err=%v", out, err)
			}
		})
	}
}

func TestExhaustedScopeDoesNotReportNotFound(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vnetwork/v1/regions" {
			_, _ = w.Write([]byte(`{"data":[{"uuid":"zone-a","name":"hcm-3"}]}`))
			return
		}
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"missing"}`))
	}))
	_, err := c.GetEndpoint(ctx, &GetEndpointInput{EndpointID: "endpoint-1"})
	if vngcloud.IsNotFound(err) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("err=%v notFound=%t", err, vngcloud.IsNotFound(err))
	}
}

func TestExhaustedScopeDropsEarlierNotFound(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	_, err := core.Scoped(ctx, "network.test", core.WriteScope, func(context.Context) (*GetEndpointOutput, error) {
		return nil, &core.APIError{StatusCode: http.StatusNotFound, Err: core.ErrNotFound}
	})
	if vngcloud.IsNotFound(err) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("err=%v notFound=%t", err, vngcloud.IsNotFound(err))
	}
}
