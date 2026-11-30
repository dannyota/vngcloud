package globalloadbalancer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func TestChildOperationsExhaustAtConfirmation(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fixture)
		call  func(*Client, context.Context) (bool, error)
	}{
		{"CreateListener", func(f *fixture) { f.pool, f.group = true, true }, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateListener(ctx, listenerInput())
			return out == nil, err
		}},
		{"CreatePool", func(*fixture) {}, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreatePool(ctx, poolInput())
			return out == nil, err
		}},
		{"DeleteListener", func(f *fixture) { f.withChildren() }, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteListener(ctx, &DeleteListenerInput{LoadBalancerID: fxGLB, ListenerID: fxListener})
			return out == nil, err
		}},
		{"DeletePool", func(f *fixture) { f.pool, f.group = true, true }, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeletePool(ctx, &DeletePoolInput{LoadBalancerID: fxGLB, PoolID: fxPool})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			f := newFixture(t)
			tt.setup(f)
			var confirmations atomic.Int32
			c := newWriteTestClientOpts(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && f.writes() > 0 {
					confirmations.Add(1)
					_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				}
				f.ServeHTTP(w, r)
			}), vngcloud.WithProjectID(fxProject))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if f.writes() != 1 || confirmations.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("writes=%d confirmations=%d cleared=%v err=%v", f.writes(), confirmations.Load(), cleared, err)
			}
		})
	}
}

func TestChildOperationsExhaustAtReadResponse(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"CreateListener", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateListener(ctx, listenerInput())
			return out == nil, err
		}},
		{"CreatePool", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreatePool(ctx, poolInput())
			return out == nil, err
		}},
		{"DeleteListener", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteListener(ctx, &DeleteListenerInput{LoadBalancerID: fxGLB, ListenerID: fxListener})
			return out == nil, err
		}},
		{"DeletePool", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeletePool(ctx, &DeletePoolInput{LoadBalancerID: fxGLB, PoolID: fxPool})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var sends atomic.Int32
			f := newFixture(t).withChildren()
			c := newWriteTestClientOpts(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sends.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				f.ServeHTTP(w, r)
			}), vngcloud.WithProjectID(fxProject))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if sends.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("sends=%d cleared=%v err=%v", sends.Load(), cleared, err)
			}
		})
	}
}

func TestChildOperationsClearOutputOnCredentialExhaustion(t *testing.T) {
	c := &Client{}
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"CreateListener", func(ctx context.Context) (bool, error) {
			out, err := c.CreateListener(ctx, nil)
			return out == nil, err
		}},
		{"CreatePool", func(ctx context.Context) (bool, error) { out, err := c.CreatePool(ctx, nil); return out == nil, err }},
		{"DeleteListener", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteListener(ctx, nil)
			return out == nil, err
		}},
		{"DeletePool", func(ctx context.Context) (bool, error) { out, err := c.DeletePool(ctx, nil); return out == nil, err }},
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
