package volume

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

func TestVolumeMutationsExhaustAtConfirmation(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"CreateVolume", func(c *Client, ctx context.Context) (bool, error) {
			in := validCreateVolumeInput()
			in.MaxPrice = 32000
			out, err := c.CreateVolume(ctx, in)
			return out == nil, err
		}},
		{"ResizeVolume", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ResizeVolume(ctx, &ResizeVolumeInput{VolumeID: "volume-1", Size: 20, MaxPrice: 32000})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var writes, confirmations atomic.Int32
			c := withInstantSleep(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v1/price":
					_, _ = w.Write([]byte(quoteVolumeFixture))
				case r.Method != http.MethodGet:
					writes.Add(1)
					w.WriteHeader(http.StatusAccepted)
					if r.Method == http.MethodPost {
						_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1"}}`))
					}
				case strings.HasSuffix(r.URL.Path, "/volume-1"):
					if writes.Load() > 0 {
						confirmations.Add(1)
						_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
					}
					_, _ = w.Write([]byte(volumeBodyWithSize("AVAILABLE", 10)))
				default:
					_, _ = w.Write([]byte(emptyListVolumesPage))
				}
			})))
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
		{"QuoteCreateVolume", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateVolume(ctx, validCreateVolumeInput())
			return out == nil, err
		}},
		{"CreateVolume", func(c *Client, ctx context.Context) (bool, error) {
			in := validCreateVolumeInput()
			in.MaxPrice = 32000
			out, err := c.CreateVolume(ctx, in)
			return out == nil, err
		}},
		{"QuoteResizeVolume", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeVolume(ctx, &ResizeVolumeInput{VolumeID: "volume-1", Size: 20})
			return out == nil, err
		}},
		{"ResizeVolume", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ResizeVolume(ctx, &ResizeVolumeInput{VolumeID: "volume-1", Size: 20, MaxPrice: 32000})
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
					_, _ = w.Write([]byte(quoteVolumeFixture))
				case r.Method != http.MethodGet:
					writes.Add(1)
				case strings.HasSuffix(r.URL.Path, "/volume-1"):
					_, _ = w.Write([]byte(volumeBodyWithSize("AVAILABLE", 10)))
				default:
					_, _ = w.Write([]byte(emptyListVolumesPage))
				}
			}))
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
		{"QuoteCreateVolume", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateVolume(ctx, nil)
			return out == nil, err
		}},
		{"CreateVolume", func(ctx context.Context) (bool, error) { out, err := c.CreateVolume(ctx, nil); return out == nil, err }},
		{"QuoteResizeVolume", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeVolume(ctx, nil)
			return out == nil, err
		}},
		{"ResizeVolume", func(ctx context.Context) (bool, error) { out, err := c.ResizeVolume(ctx, nil); return out == nil, err }},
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
