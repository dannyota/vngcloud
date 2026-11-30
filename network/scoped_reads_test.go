package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func TestVNetworkZoneCacheRejectsExhaustedScope(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	c := newTestClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected request") }))
	if c.cacheVNetworkZone(ctx, "zone-1") || c.vnetZoneID != "" {
		t.Fatal("exhausted scope updated zone cache")
	}
}

func TestListVPCsAllowsCredentialMatchingFieldNameAndCapturesResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"listData":[],"page":1,"pageSize":1000,"totalPage":0,"totalItem":0}`))
	}))
	defer server.Close()
	var captures atomic.Int32
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("Items"), vngcloud.WithHTTPClient(server.Client()), vngcloud.WithEndpointOverrides(vngcloud.EndpointOverrides{VServer: server.URL}), vngcloud.WithResponseCapture(func(vngcloud.ResponseCapture) { captures.Add(1) }))
	if err != nil {
		t.Fatal(err)
	}
	out, err := New(cfg).ListVPCs(context.Background(), &ListVPCsInput{Page: 1, Size: 1000})
	if err != nil || out == nil || captures.Load() != 1 {
		t.Fatalf("out=%v err=%v captures=%d", out, err, captures.Load())
	}
}

func TestScopedNetworkReadsWithholdExhaustedOutput(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("exhausted operation sent a request") }))
	for _, tc := range []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"ListVNetworkRegions", func(ctx context.Context) (bool, error) {
			out, err := c.ListVNetworkRegions(ctx, nil)
			return out == nil, err
		}},
		{"ListVPCs", func(ctx context.Context) (bool, error) { out, err := c.ListVPCs(ctx, nil); return out == nil, err }},
		{"ListWANIPs", func(ctx context.Context) (bool, error) { out, err := c.ListWANIPs(ctx, nil); return out == nil, err }},
		{"ListNetworkInterfaces", func(ctx context.Context) (bool, error) {
			out, err := c.ListNetworkInterfaces(ctx, nil)
			return out == nil, err
		}},
		{"ListSecurityGroups", func(ctx context.Context) (bool, error) {
			out, err := c.ListSecurityGroups(ctx, nil)
			return out == nil, err
		}},
		{"GetSecurityGroup", func(ctx context.Context) (bool, error) {
			out, err := c.GetSecurityGroup(ctx, &GetSecurityGroupInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"ListServersBySecurityGroup", func(ctx context.Context) (bool, error) {
			out, err := c.ListServersBySecurityGroup(ctx, &ListServersBySecurityGroupInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"ListVirtualIPAddresses", func(ctx context.Context) (bool, error) {
			out, err := c.ListVirtualIPAddresses(ctx, nil)
			return out == nil, err
		}},
		{"ListRouteTables", func(ctx context.Context) (bool, error) {
			out, err := c.ListRouteTables(ctx, nil)
			return out == nil, err
		}},
		{"ListPeerings", func(ctx context.Context) (bool, error) { out, err := c.ListPeerings(ctx, nil); return out == nil, err }},
		{"ListNetworkACLs", func(ctx context.Context) (bool, error) {
			out, err := c.ListNetworkACLs(ctx, nil)
			return out == nil, err
		}},
		{"ListSecurityGroupRules", func(ctx context.Context) (bool, error) {
			out, err := c.ListSecurityGroupRules(ctx, &ListSecurityGroupRulesInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"ListAllSecurityGroupRules", func(ctx context.Context) (bool, error) {
			out, err := c.ListAllSecurityGroupRules(ctx, nil)
			return out == nil, err
		}},
		{"ListInterconnects", func(ctx context.Context) (bool, error) {
			out, err := c.ListInterconnects(ctx, nil)
			return out == nil, err
		}},
		{"ListDHCPOptions", func(ctx context.Context) (bool, error) {
			out, err := c.ListDHCPOptions(ctx, nil)
			return out == nil, err
		}},
		{"GetRouteTable", func(ctx context.Context) (bool, error) {
			out, err := c.GetRouteTable(ctx, &GetRouteTableInput{RouteTableID: "rt-1"})
			return out == nil, err
		}},
		{"GetNetworkACL", func(ctx context.Context) (bool, error) {
			out, err := c.GetNetworkACL(ctx, &GetNetworkACLInput{NetworkACLID: "acl-1"})
			return out == nil, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			empty, err := tc.call(ctx)
			var api *core.APIError
			if !empty || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("empty=%t err=%v", empty, err)
			}
		})
	}
}
