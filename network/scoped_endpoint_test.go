package network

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

func TestNetworkMutationsExhaustAtPreflight(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"AddNetworkACLRule", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.AddNetworkACLRule(ctx, &AddNetworkACLRuleInput{NetworkACLID: "acl-1", Direction: "inbound", Priority: 100, Protocol: "ANY", CIDR: "203.0.113.0/24", Action: "pass", PortRangeMax: 65535})
			return out == nil, err
		}},
		{"RemoveNetworkACLRule", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RemoveNetworkACLRule(ctx, &RemoveNetworkACLRuleInput{NetworkACLID: "acl-1", Direction: "inbound", Priority: 100})
			return out == nil, err
		}},
		{"AssociateNetworkACLSubnet", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.AssociateNetworkACLSubnet(ctx, &AssociateNetworkACLSubnetInput{NetworkACLID: "acl-1", SubnetID: "subnet-1"})
			return out == nil, err
		}},
		{"DisassociateNetworkACLSubnet", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DisassociateNetworkACLSubnet(ctx, &DisassociateNetworkACLSubnetInput{NetworkACLID: "acl-1", SubnetID: "subnet-1"})
			return out == nil, err
		}},
		{"UpdateSecurityGroup", func(c *Client, ctx context.Context) (bool, error) {
			name := "new-name"
			out, err := c.UpdateSecurityGroup(ctx, &UpdateSecurityGroupInput{SecurityGroupID: "sg-1", Name: &name})
			return out == nil, err
		}},
		{"DeleteSecurityGroup", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteSecurityGroup(ctx, &DeleteSecurityGroupInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"DeleteSecurityGroupRule", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteSecurityGroupRule(ctx, &DeleteSecurityGroupRuleInput{SecurityGroupID: "sg-1", SecurityGroupRuleID: "rule-1"})
			return out == nil, err
		}},
		{"DeleteSubnet", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteSubnet(ctx, &DeleteSubnetInput{VPCID: "vpc-1", SubnetID: "subnet-1"})
			return out == nil, err
		}},
		{"DeleteRouteTable", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteRouteTable(ctx, &DeleteRouteTableInput{RouteTableID: "rt-1"})
			return out == nil, err
		}},
		{"DeleteNetworkACL", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteNetworkACL(ctx, &DeleteNetworkACLInput{NetworkACLID: "acl-1"})
			return out == nil, err
		}},
		{"AddRoute", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.AddRoute(ctx, &AddRouteInput{RouteTableID: "rt-1", DestinationCIDR: "203.0.113.0/24", Target: "192.0.2.1"})
			return out == nil, err
		}},
		{"RemoveRoute", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RemoveRoute(ctx, &RemoveRouteInput{RouteTableID: "rt-1", DestinationCIDR: "203.0.113.0/24"})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var reads atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				reads.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				_, _ = w.Write([]byte(`{"data":{},"listData":[],"page":1,"pageSize":10000,"totalPage":0,"totalItem":0}`))
			})
			c := newTestClient(t, handler)
			if tt.name == "DeleteRouteTable" {
				c = newDecisionTestClient(t, "project-1", handler)
			}
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if reads.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("reads=%d cleared=%v err=%v", reads.Load(), cleared, err)
			}
		})
	}
}

func TestNetworkTransitiveScopeOwners(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("exhausted scope sent a request") }))
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"AddNetworkACLRule", func(ctx context.Context) (bool, error) {
			out, err := c.AddNetworkACLRule(ctx, nil)
			return out == nil, err
		}},
		{"RemoveNetworkACLRule", func(ctx context.Context) (bool, error) {
			out, err := c.RemoveNetworkACLRule(ctx, nil)
			return out == nil, err
		}},
		{"AssociateNetworkACLSubnet", func(ctx context.Context) (bool, error) {
			out, err := c.AssociateNetworkACLSubnet(ctx, nil)
			return out == nil, err
		}},
		{"DisassociateNetworkACLSubnet", func(ctx context.Context) (bool, error) {
			out, err := c.DisassociateNetworkACLSubnet(ctx, nil)
			return out == nil, err
		}},
		{"CreateSecurityGroup", func(ctx context.Context) (bool, error) {
			out, err := c.CreateSecurityGroup(ctx, nil)
			return out == nil, err
		}},
		{"UpdateSecurityGroup", func(ctx context.Context) (bool, error) {
			out, err := c.UpdateSecurityGroup(ctx, nil)
			return out == nil, err
		}},
		{"DeleteSecurityGroup", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteSecurityGroup(ctx, nil)
			return out == nil, err
		}},
		{"DeleteSecurityGroupRule", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteSecurityGroupRule(ctx, nil)
			return out == nil, err
		}},
		{"DeleteSubnet", func(ctx context.Context) (bool, error) { out, err := c.DeleteSubnet(ctx, nil); return out == nil, err }},
		{"CreateRouteTable", func(ctx context.Context) (bool, error) {
			out, err := c.CreateRouteTable(ctx, nil)
			return out == nil, err
		}},
		{"DeleteRouteTable", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteRouteTable(ctx, nil)
			return out == nil, err
		}},
		{"DeleteNetworkACL", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteNetworkACL(ctx, nil)
			return out == nil, err
		}},
		{"ListRouteTableRoutes", func(ctx context.Context) (bool, error) {
			out, err := c.ListRouteTableRoutes(ctx, nil)
			return out == nil, err
		}},
		{"ListAllVirtualIPAddressAddressPairs", func(ctx context.Context) (bool, error) {
			out, err := c.ListAllVirtualIPAddressAddressPairs(ctx, nil)
			return out == nil, err
		}},
		{"ListEndpoints", func(ctx context.Context) (bool, error) { out, err := c.ListEndpoints(ctx, nil); return out == nil, err }},
		{"GetEndpoint", func(ctx context.Context) (bool, error) { out, err := c.GetEndpoint(ctx, nil); return out == nil, err }},
		{"ListSubnets", func(ctx context.Context) (bool, error) { out, err := c.ListSubnets(ctx, nil); return out == nil, err }},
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

func TestRouteTableCreateExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	var writes, reads atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"uuid":"rt-1"}`))
			return
		}
		reads.Add(1)
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		_, _ = w.Write([]byte(`{"data":{"uuid":"rt-1","status":"ACTIVE"}}`))
	}))
	out, err := c.CreateRouteTable(ctx, &CreateRouteTableInput{VPCID: "vpc-1", Name: "test"})
	var api *core.APIError
	if out != nil || writes.Load() != 1 || reads.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v writes=%d reads=%d err=%v", out, writes.Load(), reads.Load(), err)
	}
}

func TestSecurityGroupCreateExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	var writes, reads atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"data":{"uuid":"secg-1","secgroupName":"test"}}`))
			return
		}
		reads.Add(1)
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		_, _ = w.Write([]byte(groupBody("test", "", "ACTIVE", false)))
	}))
	out, err := c.CreateSecurityGroup(ctx, &CreateSecurityGroupInput{Name: "test"})
	var api *core.APIError
	if out != nil || writes.Load() != 1 || reads.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v writes=%d reads=%d err=%v", out, writes.Load(), reads.Load(), err)
	}
}

func TestEndpointOperationsExhaustAtFinalRead(t *testing.T) {
	tests := []struct {
		name  string
		quote bool
		fake  func() *epFake
		call  func(*Client, context.Context) (bool, error)
	}{
		{"QuoteCreateEndpoint", true, newEPFake, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateEndpoint(ctx, epCreateInput())
			return out == nil, err
		}},
		{"CreateEndpoint", false, epCreateFake, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateEndpoint(ctx, epCreateInput())
			return out == nil, err
		}},
		{"DeleteEndpoint", false, func() *epFake { return epDeleteFake(epRow(epID, "demo", "ACTIVE", epSubnet)) }, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteEndpoint(ctx, epDeleteInput())
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			f := tt.fake()
			var finalReads atomic.Int32
			f.rewrap = func(r *http.Request, _ *http.Response) {
				quote := tt.quote && strings.HasSuffix(r.URL.Path, "/price")
				confirmation := !tt.quote && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, epBase) && (f.count(http.MethodPost, epBase)+f.count(http.MethodDelete, "/"+epID) > 0)
				if quote || confirmation {
					finalReads.Add(1)
					_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				}
			}
			cleared, err := tt.call(newEPHarness(t, f).c, ctx)
			var api *core.APIError
			if finalReads.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) == tt.quote || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("reads=%d cleared=%v err=%v", finalReads.Load(), cleared, err)
			}
		})
	}
}

func TestNetworkReadsExhaustAtResponse(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"ListVPCs", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListVPCs(ctx, nil)
			return out == nil, err
		}},
		{"ListWANIPs", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListWANIPs(ctx, nil)
			return out == nil, err
		}},
		{"ListNetworkInterfaces", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListNetworkInterfaces(ctx, nil)
			return out == nil, err
		}},
		{"GetSecurityGroup", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetSecurityGroup(ctx, &GetSecurityGroupInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"GetRouteTable", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetRouteTable(ctx, &GetRouteTableInput{RouteTableID: "rt-1"})
			return out == nil, err
		}},
		{"ListVNetworkRegions", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListVNetworkRegions(ctx, nil)
			return out == nil, err
		}},
		{"ListSecurityGroups", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListSecurityGroups(ctx, nil)
			return out == nil, err
		}},
		{"ListServersBySecurityGroup", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListServersBySecurityGroup(ctx, &ListServersBySecurityGroupInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"ListVirtualIPAddresses", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListVirtualIPAddresses(ctx, nil)
			return out == nil, err
		}},
		{"ListRouteTables", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListRouteTables(ctx, nil)
			return out == nil, err
		}},
		{"ListPeerings", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListPeerings(ctx, nil)
			return out == nil, err
		}},
		{"ListNetworkACLs", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListNetworkACLs(ctx, nil)
			return out == nil, err
		}},
		{"ListSecurityGroupRules", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListSecurityGroupRules(ctx, &ListSecurityGroupRulesInput{SecurityGroupID: "sg-1"})
			return out == nil, err
		}},
		{"ListAllSecurityGroupRules", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListAllSecurityGroupRules(ctx, nil)
			return out == nil, err
		}},
		{"ListInterconnects", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListInterconnects(ctx, nil)
			return out == nil, err
		}},
		{"ListDHCPOptions", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListDHCPOptions(ctx, nil)
			return out == nil, err
		}},
		{"ListSubnets", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListSubnets(ctx, nil)
			return out == nil, err
		}},
		{"ListRouteTableRoutes", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListRouteTableRoutes(ctx, nil)
			return out == nil, err
		}},
		{"ListAllVirtualIPAddressAddressPairs", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListAllVirtualIPAddressAddressPairs(ctx, nil)
			return out == nil, err
		}},
		{"ListEndpoints", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListEndpoints(ctx, nil)
			return out == nil, err
		}},
		{"GetEndpoint", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetEndpoint(ctx, &GetEndpointInput{EndpointID: "endpoint-1"})
			return out == nil, err
		}},
		{"GetNetworkACL", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetNetworkACL(ctx, &GetNetworkACLInput{NetworkACLID: "acl-1"})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var sends atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				_, _ = w.Write([]byte(`{"data":{},"listData":[],"page":1,"pageSize":10000,"totalPage":0,"totalItem":0}`))
			}))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if sends.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("sends=%d cleared=%v err=%v", sends.Load(), cleared, err)
			}
		})
	}
}

func TestEndpointOperationsClearOutputOnCredentialExhaustion(t *testing.T) {
	c := &Client{}
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"QuoteCreateEndpoint", func(ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateEndpoint(ctx, nil)
			return out == nil, err
		}},
		{"CreateEndpoint", func(ctx context.Context) (bool, error) {
			out, err := c.CreateEndpoint(ctx, nil)
			return out == nil, err
		}},
		{"AddRoute", func(ctx context.Context) (bool, error) {
			out, err := c.AddRoute(ctx, nil)
			return out == nil, err
		}},
		{"RemoveRoute", func(ctx context.Context) (bool, error) {
			out, err := c.RemoveRoute(ctx, nil)
			return out == nil, err
		}},
		{"DeleteEndpoint", func(ctx context.Context) (bool, error) {
			out, err := c.DeleteEndpoint(ctx, nil)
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
