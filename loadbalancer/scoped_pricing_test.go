package loadbalancer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func TestLoadBalancerMutationsExhaustAtConfirmation(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"CreateLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			in := validCreateLoadBalancerInput()
			in.MaxPrice = 800000
			out, err := c.CreateLoadBalancer(ctx, in)
			return out == nil, err
		}},
		{"ResizeLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ResizeLoadBalancer(ctx, validResizeInput())
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var writes, confirmations atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v1/price":
					_, _ = w.Write([]byte(`{"optimumPrice":400000}`))
				case r.Method == http.MethodPost:
					writes.Add(1)
					_, _ = w.Write([]byte(`{"uuid":"lb-new"}`))
				case r.Method == http.MethodPut:
					writes.Add(1)
					w.WriteHeader(http.StatusAccepted)
				default:
					if writes.Load() > 0 {
						confirmations.Add(1)
						_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
					}
					_, _ = w.Write([]byte(`{"data":{"uuid":"lb-1","packageId":"pkg-1","progressStatus":"CREATED"}}`))
				}
			}))
			withInstantSleep(c)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || writes.Load() != 1 || confirmations.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v writes=%d confirmations=%d err=%v", cleared, writes.Load(), confirmations.Load(), err)
			}
		})
	}
}

func TestPricingOperationsExhaustAtQuote(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"QuoteCreateLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateLoadBalancer(ctx, validCreateLoadBalancerInput())
			return out == nil, err
		}},
		{"CreateLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			in := validCreateLoadBalancerInput()
			in.MaxPrice = 800000
			out, err := c.CreateLoadBalancer(ctx, in)
			return out == nil, err
		}},
		{"QuoteResizeLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeLoadBalancer(ctx, validResizeInput())
			return out == nil, err
		}},
		{"ResizeLoadBalancer", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ResizeLoadBalancer(ctx, validResizeInput())
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var quotes, writes atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v1/price":
					quotes.Add(1)
					_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
					_, _ = w.Write([]byte(`{"optimumPrice":400000}`))
				case r.Method != http.MethodGet:
					writes.Add(1)
				default:
					_, _ = w.Write([]byte(`{"data":{"uuid":"lb-1","packageId":"pkg-1","progressStatus":"CREATED"}}`))
				}
			}))
			withInstantSleep(c)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || quotes.Load() != 1 || writes.Load() != 0 || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v quotes=%d writes=%d err=%v", cleared, quotes.Load(), writes.Load(), err)
			}
		})
	}
}

func TestPricingOperationsExhaustedScope(t *testing.T) {
	c := &Client{}
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"QuoteCreateLoadBalancer", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateLoadBalancer(ctx, nil)
			return out == nil, err
		}},
		{"CreateLoadBalancer", func(ctx context.Context) (bool, error) {
			out, err := c.CreateLoadBalancer(ctx, nil)
			return out == nil, err
		}},
		{"QuoteResizeLoadBalancer", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeLoadBalancer(ctx, nil)
			return out == nil, err
		}},
		{"ResizeLoadBalancer", func(ctx context.Context) (bool, error) {
			out, err := c.ResizeLoadBalancer(ctx, nil)
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			cleared, err := tt.call(ctx)
			var api *core.APIError
			if !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v err=%v", cleared, err)
			}
		})
	}
}
