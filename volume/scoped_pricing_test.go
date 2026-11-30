package volume

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/testutil"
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

func TestResizeVolumeDoesNotCaptureGuardRead(t *testing.T) {
	var captures []string
	c := New(testutil.NewConfigWithCapture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routeResizeVolumeRequest(t, w, r, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(volumeBodyWithSize("AVAILABLE", 10)))
		}, nil, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	}), func(c transport.Capture) { captures = append(captures, c.Operation) }))
	if _, err := c.GetVolume(context.Background(), &GetVolumeInput{VolumeID: "volume-1"}); err != nil {
		t.Fatal(err)
	}
	if len(captures) != 1 || captures[0] != "volume.GetVolume" {
		t.Fatalf("standalone captures=%v", captures)
	}
	captures = nil
	if _, err := c.ResizeVolume(context.Background(), &ResizeVolumeInput{VolumeID: "volume-1", Size: 20, MaxPrice: 32000, NoWait: true}); err != nil {
		t.Fatal(err)
	}
	for _, op := range captures {
		if op == "volume.GetVolume" {
			t.Fatalf("nested captures=%v", captures)
		}
	}
}

type resizeExhaustingTokens struct{ calls int }

func (s *resizeExhaustingTokens) Token(context.Context) (transport.Token, error) {
	s.calls++
	if s.calls >= 3 {
		return transport.Token{AccessToken: strings.Repeat("x", (1<<20)+1)}, nil
	}
	return transport.Token{AccessToken: "safe-token"}, nil
}
func (*resizeExhaustingTokens) Invalidate(string) {}

func TestResizeVolumeCredentialLimitBeforePutIsNotNotSettled(t *testing.T) {
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routeResizeVolumeRequest(t, w, r, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(volumeBodyWithSize("AVAILABLE", 10)))
		}, nil, func(w http.ResponseWriter, _ *http.Request) { writes.Add(1); w.WriteHeader(http.StatusAccepted) })
	}))
	defer server.Close()
	c := New(core.NewTestConfig("hcm-3", "project-1", endpoints.Set{VServer: server.URL + "/", Billing: server.URL + "/", Portal: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: &resizeExhaustingTokens{}})))
	out, err := c.ResizeVolume(context.Background(), &ResizeVolumeInput{VolumeID: "volume-1", Size: 20, MaxPrice: 32000, NoWait: true})
	var api *core.APIError
	if out != nil || writes.Load() != 0 || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v writes=%d err=%v", out, writes.Load(), err)
	}
}
