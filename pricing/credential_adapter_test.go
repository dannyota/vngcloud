package pricing

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func TestQuoteAdapterPreservesCredentialLimit(t *testing.T) {
	cause := errors.Join(&core.APIError{StatusCode: 403, Code: "Forbidden"}, transport.ErrCredentialLimit)
	err := invalidObservedQuote(403, cause)
	var api *core.APIError
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
		t.Fatalf("err=%v api=%+v", err, api)
	}
}

func TestQuoteScopeExhaustionIsNotMutation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	c := New(testutil.NewConfig(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		_, _ = w.Write([]byte(`{"optimumPrice":1}`))
	})))
	out, err := c.GetQuote(ctx, &GetQuoteInput{ResourceType: ResourceServer})
	var api *core.APIError
	if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}
