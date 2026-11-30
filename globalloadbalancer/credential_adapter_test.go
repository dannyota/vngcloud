package globalloadbalancer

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

func TestChildAdapterPreservesCredentialLimit(t *testing.T) {
	cause := errors.Join(&core.APIError{StatusCode: 403, Code: "Forbidden"}, transport.ErrCredentialLimit)
	err := sanitizeChildError("globalloadbalancer.test", cause)
	var api *core.APIError
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
		t.Fatalf("err=%v api=%+v", err, api)
	}
}

func TestChildOutputFinalizationAfterCredentialExhaustion(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	client := transport.New(transport.Config{HTTPClient: server.Client()})
	if err := client.DoJSON(ctx, transport.Request{URL: server.URL, Method: http.MethodPost}, nil); err != nil {
		t.Fatal(err)
	}
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	out, err := core.Scoped(ctx, "globalloadbalancer.CreatePool", core.WriteScope, func(context.Context) (*CreatePoolOutput, error) {
		return &CreatePoolOutput{}, nil
	})
	var api *core.APIError
	if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}
