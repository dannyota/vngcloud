package compute

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func TestComputeRemainingOperationsExhaustAtResponse(t *testing.T) {
	tests := []struct {
		name     string
		mutation bool
		call     func(*Client, context.Context) (bool, error)
	}{
		{"QuoteCreateServer", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateServer(ctx, pricedServerInput())
			return out == nil, err
		}},
		{"QuoteResizeServer", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeServer(ctx, validResizeServerInput())
			return out == nil, err
		}},
		{"CreateServer", false, func(c *Client, ctx context.Context) (bool, error) {
			in := validCreateServerInput()
			in.MaxPrice = 400000
			out, err := c.CreateServer(ctx, in)
			return out == nil, err
		}},
		{"ImportSSHKey", true, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ImportSSHKey(ctx, &ImportSSHKeyInput{Name: "app", PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFAKEKEYMATERIALFORTESTS"})
			return out == nil, err
		}},
		{"RenameServer", true, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RenameServer(ctx, &RenameServerInput{ServerID: "server-1", Name: "new-name"})
			return out == nil, err
		}},
		{"DeleteServerGroup", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteServerGroup(ctx, &DeleteServerGroupInput{ServerGroupID: "group-1"})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var targetReads atomic.Int32
			c, _, _ := newServerSecurityClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.name == "CreateServer" && r.Method == http.MethodGet {
					_, _ = w.Write([]byte(`{"listData":[],"page":1,"pageSize":10000,"totalPage":0,"totalItem":0}`))
					return
				}
				targetReads.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				if tt.name == "ImportSSHKey" {
					w.WriteHeader(http.StatusCreated)
				}
				if strings.HasSuffix(r.URL.Path, "/price") {
					_, _ = w.Write([]byte(quoteServerFixture))
				} else {
					_, _ = w.Write([]byte(`{}`))
				}
			}), 0)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || targetReads.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) != tt.mutation || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v targets=%d err=%v", cleared, targetReads.Load(), err)
			}
		})
	}
}

func TestDeleteServerExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	var writes, confirmations atomic.Int32
	c, _, _ := newServerSecurityClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			writes.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case strings.Contains(r.URL.Path, "/volumes/servers/"):
			_, _ = w.Write([]byte(`[]`))
		default:
			if writes.Load() > 0 {
				confirmations.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			}
			_, _ = w.Write([]byte(serverBody("ACTIVE")))
		}
	}), 0)
	out, err := c.DeleteServer(ctx, &DeleteServerInput{ServerID: "server-1"})
	var api *core.APIError
	if out != nil || writes.Load() != 1 || confirmations.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v writes=%d confirmations=%d err=%v", out, writes.Load(), confirmations.Load(), err)
	}
}

func TestServerActionsExhaustAtConfirmation(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"start", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.StartServer(ctx, &StartServerInput{ServerID: "server-1"})
			return out == nil, err
		}},
		{"stop", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.StopServer(ctx, &StopServerInput{ServerID: "server-1"})
			return out == nil, err
		}},
		{"reboot", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RebootServer(ctx, &RebootServerInput{ServerID: "server-1"})
			return out == nil, err
		}},
		{"resize", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ResizeServer(ctx, &ResizeServerInput{ServerID: "server-1", FlavorID: "flavor-2", MaxPrice: 400000})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var writes, confirmations atomic.Int32
			c, _, _ := newServerSecurityClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/price"):
					_, _ = w.Write([]byte(quoteServerFixture))
				case r.Method == http.MethodGet:
					if writes.Load() > 0 {
						confirmations.Add(1)
						_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
					}
					status := "ACTIVE"
					if tt.name == "start" {
						status = "STOPPED"
					}
					_, _ = fmt.Fprintf(w, `{"data":{"uuid":"server-1","status":%q,"flavor":{"flavorId":"flavor-1"}}}`, status)
				default:
					writes.Add(1)
					w.WriteHeader(http.StatusAccepted)
				}
			}), 0)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || writes.Load() != 1 || confirmations.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v writes=%d confirmations=%d err=%v", cleared, writes.Load(), confirmations.Load(), err)
			}
		})
	}
}

func TestComputeReadsExhaustAtResponse(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"ListServers", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListServers(ctx, nil)
			return out == nil, err
		}},
		{"GetServer", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetServer(ctx, &GetServerInput{ServerID: "server-1"})
			return out == nil, err
		}},
		{"ListSSHKeys", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListSSHKeys(ctx, nil)
			return out == nil, err
		}},
		{"GetSSHKey", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetSSHKey(ctx, &GetSSHKeyInput{SSHKeyID: "key-1"})
			return out == nil, err
		}},
		{"ListServerGroups", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListServerGroups(ctx, nil)
			return out == nil, err
		}},
		{"ListServerSecurityGroups", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListServerSecurityGroups(ctx, nil)
			return out == nil, err
		}},
		{"ListServerGroupMembers", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListServerGroupMembers(ctx, nil)
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var sends atomic.Int32
			c, _, _ := newServerSecurityClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				_, _ = w.Write([]byte(`{"data":{"uuid":"server-1","id":"key-1"},"listData":[],"page":1,"pageSize":10000,"totalPage":0,"totalItem":0}`))
			}), 0)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if sends.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("sends=%d cleared=%v err=%v", sends.Load(), cleared, err)
			}
		})
	}
}

func TestServerStatusAdapterDoesNotOverrideCredentialExhaustion(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 429} {
		err := errors.Join(&core.APIError{StatusCode: status, Code: "Forbidden"}, transport.ErrCredentialLimit)
		if is4xxAPIError(err) {
			t.Fatalf("status=%d classified exhausted operation as a definite refusal", status)
		}
	}
}

func TestComputeOperationsClearOutputOnCredentialExhaustion(t *testing.T) {
	c := &Client{}
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"DeleteServer", func(ctx context.Context) (bool, error) { out, err := c.DeleteServer(ctx, nil); return out == nil, err }},
		{"DeleteServerGroup", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteServerGroup(ctx, nil)
			return out == nil, err
		}},
		{"GetServer", func(ctx context.Context) (bool, error) { out, err := c.GetServer(ctx, nil); return out == nil, err }},
		{"StartServer", func(ctx context.Context) (bool, error) { out, err := c.StartServer(ctx, nil); return out == nil, err }},
		{"StopServer", func(ctx context.Context) (bool, error) { out, err := c.StopServer(ctx, nil); return out == nil, err }},
		{"RebootServer", func(ctx context.Context) (bool, error) { out, err := c.RebootServer(ctx, nil); return out == nil, err }},
		{"RenameServer", func(ctx context.Context) (bool, error) { out, err := c.RenameServer(ctx, nil); return out == nil, err }},
		{"QuoteResizeServer", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteResizeServer(ctx, nil)
			return out == nil, err
		}},
		{"ResizeServer", func(ctx context.Context) (bool, error) { out, err := c.ResizeServer(ctx, nil); return out == nil, err }},
		{"CreateServer", func(ctx context.Context) (bool, error) { out, err := c.CreateServer(ctx, nil); return out == nil, err }},
		{"QuoteCreateServer", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateServer(ctx, nil)
			return out == nil, err
		}},
		{"ImportSSHKey", func(ctx context.Context) (bool, error) { out, err := c.ImportSSHKey(ctx, nil); return out == nil, err }},
		{"CreateSSHKey", func(ctx context.Context) (bool, error) { out, err := c.CreateSSHKey(ctx, nil); return out == nil, err }},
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
