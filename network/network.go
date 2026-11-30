// Package network lists and reads vNetwork VPCs, subnets, security groups,
// virtual IPs, route tables, peerings, ACLs, interconnects, and endpoints.
package network

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/compute"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/floatingip"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

// ErrOpenLogin means floating IP login exposure cannot be established as restricted.
var ErrOpenLogin = floatingip.ErrOpenLogin

// Client is the network service client.
type Client struct {
	c *core.Client

	mu           sync.Mutex
	vnetZoneID   string
	vnetEndpoint string

	// sleep and now back CreateSecurityGroup's post-create wait; see
	// waitSecurityGroupActive. Tests replace both with fakes so the real
	// 2-second and 60-second bounds never really elapse.
	sleep sleepFunc
	now   clockFunc
}

// New builds a Client from cfg. A Client built from the same Config as
// another service client shares its login and token cache.
func New(cfg vngcloud.Config) *Client {
	return &Client{c: core.ClientOf(cfg), sleep: contextSleep, now: time.Now}
}

// ListVPCs reads vp cs.
func (c *Client) ListVPCs(ctx context.Context, in *ListVPCsInput) (*ListVPCsOutput, error) {
	return core.Scoped(ctx, "network.ListVPCs", core.ReadScope, func(ctx context.Context) (*ListVPCsOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listVPCsResponse
		if err := c.list(ctx, "network.ListVPCs", []string{"networks"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListWANIPs reads wani ps.
func (c *Client) ListWANIPs(ctx context.Context, in *ListWANIPsInput) (*ListWANIPsOutput, error) {
	return core.Scoped(ctx, "network.ListWANIPs", core.ReadScope, func(ctx context.Context) (*ListWANIPsOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listWANIPsResponse
		if err := c.list(ctx, "network.ListWANIPs", []string{"wanIps"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListNetworkInterfaces reads network interfaces.
func (c *Client) ListNetworkInterfaces(ctx context.Context, in *ListNetworkInterfacesInput) (*ListNetworkInterfacesOutput, error) {
	return core.Scoped(ctx, "network.ListNetworkInterfaces", core.ReadScope, func(ctx context.Context) (*ListNetworkInterfacesOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listNetworkInterfacesResponse
		if err := c.list(ctx, "network.ListNetworkInterfaces", []string{"network-interfaces-elastic"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListSecurityGroups reads security groups.
func (c *Client) ListSecurityGroups(ctx context.Context, in *ListSecurityGroupsInput) (out *ListSecurityGroupsOutput, err error) {
	return core.Scoped(ctx, "network.ListSecurityGroups", core.ReadScope, func(ctx context.Context) (out *ListSecurityGroupsOutput, err error) {
		ctx, _, cancel := floatingip.ResponseContext(ctx)
		defer cancel()
		defer func() { values, _ := floatingip.Credentials(ctx); err = sanitizeServerError(err, values) }()
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listSecurityGroupsResponse
		if err := c.list(ctx, "network.ListSecurityGroups", []string{"secgroups"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// GetSecurityGroup reads security group.
func (c *Client) GetSecurityGroup(ctx context.Context, in *GetSecurityGroupInput) (out *GetSecurityGroupOutput, err error) {
	return core.Scoped(ctx, "network.GetSecurityGroup", core.ReadScope, func(ctx context.Context) (out *GetSecurityGroupOutput, err error) {
		ctx, unsafe, cancel := floatingip.ResponseContext(ctx)
		defer cancel()
		defer func() { values, _ := floatingip.Credentials(ctx); err = sanitizeServerError(err, values) }()
		if err := core.CheckRequired("network.GetSecurityGroup", in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID("network.GetSecurityGroup", "SecurityGroupID", in.SecurityGroupID); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data SecurityGroup `json:"data"`
		}
		if err := floatingip.ReadJSON(ctx, c.c, transport.Request{
			Operation: "network.GetSecurityGroup",
			Method:    "GET",
			URL:       c.networkURL([]string{projectID, "secgroups", in.SecurityGroupID}, nil),
			OK:        []int{200},
		}, &resp, unsafe); err != nil {
			return nil, err
		}
		return &GetSecurityGroupOutput{SecurityGroup: resp.Data}, nil

	})
}

// ListServersBySecurityGroup reads servers by security group.
func (c *Client) ListServersBySecurityGroup(ctx context.Context, in *ListServersBySecurityGroupInput) (out *ListServersBySecurityGroupOutput, err error) {
	return core.Scoped(ctx, "network.ListServersBySecurityGroup", core.ReadScope, func(ctx context.Context) (out *ListServersBySecurityGroupOutput, err error) {
		const op = "network.ListServersBySecurityGroup"
		invalid := func() error {
			return &core.APIError{Operation: op, Code: "InvalidResponse", Message: "invalid server response; body withheld"}
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		defer func() { values, _ := transport.Credentials(ctx); err = sanitizeServerError(err, values) }()
		if err := core.CheckRequired("network.ListServersBySecurityGroup", in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID("network.ListServersBySecurityGroup", "SecurityGroupID", in.SecurityGroupID); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data []compute.Server `json:"data"`
		}
		var raw json.RawMessage
		if err := c.c.DoJSON(ctx, transport.Request{
			MaxBody: 8 << 20, Sensitive: true, NoRedirect: true, WithholdMessage: "server response withheld",
			Operation: "network.ListServersBySecurityGroup",
			Method:    "GET",
			URL:       c.networkURL([]string{projectID, "secgroups", in.SecurityGroupID, "servers"}, nil),
			OK:        []int{200},
		}, &raw); err != nil {
			return nil, err
		}
		credentials, credentialErr := transport.Credentials(ctx)
		if credentialErr != nil {
			return nil, invalid()
		}
		if natReflectsSentCredentials(raw, credentials) || json.Unmarshal(raw, &resp) != nil {
			return nil, invalid()
		}
		encoded, err := json.Marshal(resp)
		if err != nil || natReflectsSentCredentials(encoded, credentials) || natValueReflectsCredentials(reflect.ValueOf(resp), credentials) {
			return nil, invalid()
		}
		return &ListServersBySecurityGroupOutput{Items: resp.Data}, nil

	})
}

// ListVirtualIPAddresses reads virtual ip addresses.
func (c *Client) ListVirtualIPAddresses(ctx context.Context, in *ListVirtualIPAddressesInput) (*ListVirtualIPAddressesOutput, error) {
	return core.Scoped(ctx, "network.ListVirtualIPAddresses", core.ReadScope, func(ctx context.Context) (*ListVirtualIPAddressesOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listVirtualIPAddressesResponse
		if err := c.list(ctx, "network.ListVirtualIPAddresses", []string{"virtualIpAddress"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListRouteTables reads route tables.
func (c *Client) ListRouteTables(ctx context.Context, in *ListRouteTablesInput) (*ListRouteTablesOutput, error) {
	return core.Scoped(ctx, "network.ListRouteTables", core.ReadScope, func(ctx context.Context) (*ListRouteTablesOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listRouteTablesResponse
		if err := c.list(ctx, "network.ListRouteTables", []string{"route-table"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListPeerings reads peerings.
func (c *Client) ListPeerings(ctx context.Context, in *ListPeeringsInput) (*ListPeeringsOutput, error) {
	return core.Scoped(ctx, "network.ListPeerings", core.ReadScope, func(ctx context.Context) (*ListPeeringsOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listPeeringsResponse
		if err := c.list(ctx, "network.ListPeerings", []string{"peering"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListNetworkACLs reads network ac ls.
func (c *Client) ListNetworkACLs(ctx context.Context, in *ListNetworkACLsInput) (*ListNetworkACLsOutput, error) {
	return core.Scoped(ctx, "network.ListNetworkACLs", core.ReadScope, func(ctx context.Context) (*ListNetworkACLsOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listNetworkACLsResponse
		if err := c.list(ctx, "network.ListNetworkACLs", []string{"network-acl", "list"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListSecurityGroupRules reads security group rules.
func (c *Client) ListSecurityGroupRules(ctx context.Context, in *ListSecurityGroupRulesInput) (out *ListSecurityGroupRulesOutput, err error) {
	return core.Scoped(ctx, "network.ListSecurityGroupRules", core.ReadScope, func(ctx context.Context) (out *ListSecurityGroupRulesOutput, err error) {
		ctx, unsafe, cancel := floatingip.ResponseContext(ctx)
		defer cancel()
		defer func() { values, _ := floatingip.Credentials(ctx); err = sanitizeServerError(err, values) }()
		if err := core.CheckRequired("network.ListSecurityGroupRules", in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID("network.ListSecurityGroupRules", "SecurityGroupID", in.SecurityGroupID); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data []SecurityGroupRule `json:"data"`
		}
		if err := floatingip.ReadJSON(ctx, c.c, transport.Request{
			Operation: "network.ListSecurityGroupRules",
			Method:    "GET",
			URL:       c.networkURL([]string{projectID, "secgroups", in.SecurityGroupID, "secGroupRules"}, nil),
			OK:        []int{200},
		}, &resp, unsafe); err != nil {
			return nil, err
		}
		for i := range resp.Data {
			resp.Data[i].SecurityGroupID = in.SecurityGroupID
		}
		return &ListSecurityGroupRulesOutput{Items: resp.Data}, nil

	})
}

//nolint:revive // Documentation lives in docs/wiki/Network.md.
func (c *Client) ListAllSecurityGroupRules(ctx context.Context, _ *ListAllSecurityGroupRulesInput) (*ListAllSecurityGroupRulesOutput, error) {
	return core.Scoped(ctx, "network.ListAllSecurityGroupRules", core.ReadScope, func(ctx context.Context) (*ListAllSecurityGroupRulesOutput, error) {
		ctx, unsafe, cancel := floatingip.ResponseContext(ctx)
		defer cancel()
		secgroups, err := walkNetworkPages(ctx, "network.ListAllSecurityGroupRules", func(page int) (*ListSecurityGroupsOutput, error) {
			return c.ListSecurityGroups(ctx, &ListSecurityGroupsInput{Page: page})
		}, func(group SecurityGroup) string { return group.ID })
		if err != nil {
			return nil, err
		}
		items := make([]SecurityGroupRule, 0)
		for _, secgroup := range secgroups {
			rules, err := c.ListSecurityGroupRules(ctx, &ListSecurityGroupRulesInput{SecurityGroupID: secgroup.ID})
			if err != nil {
				return nil, err
			}
			if !validNetworkIdentities("network.ListAllSecurityGroupRules", rules.Items, func(rule SecurityGroupRule) string { return rule.ID }) {
				return nil, invalidInventory("network.ListAllSecurityGroupRules")
			}
			items = append(items, rules.Items...)
		}
		out := &ListAllSecurityGroupRulesOutput{Items: items}
		raw, err := json.Marshal(out)
		if err != nil || unsafe(raw) {
			return nil, floatingip.InvalidResponse("network.ListAllSecurityGroupRules", err)
		}
		return out, nil

	})
}

// ListRouteTableRoutes reads route table routes.
func (c *Client) ListRouteTableRoutes(ctx context.Context, _ *ListRouteTableRoutesInput) (*ListRouteTableRoutesOutput, error) {
	return core.Scoped(ctx, "network.ListRouteTableRoutes", core.ReadScope, func(ctx context.Context) (*ListRouteTableRoutesOutput, error) {
		tables, err := c.ListRouteTables(ctx, nil)
		if err != nil {
			return nil, err
		}
		items := make([]RouteTableRoute, 0)
		for _, table := range tables.Items {
			for _, route := range table.Routes {
				items = append(items, RouteTableRoute{
					RouteTableID:         table.UUID,
					UUID:                 route.UUID,
					RoutingType:          route.RoutingType,
					DestinationCIDRBlock: route.DestinationCIDRBlock,
					Target:               route.Target,
					Status:               route.Status,
				})
			}
		}
		return &ListRouteTableRoutesOutput{Items: items}, nil
	})
}

// GetVirtualIPAddress reads virtual ip address.
func (c *Client) GetVirtualIPAddress(ctx context.Context, in *GetVirtualIPAddressInput) (*GetVirtualIPAddressOutput, error) {
	if err := core.CheckRequired("network.GetVirtualIPAddress", in); err != nil {
		return nil, err
	}
	if err := core.CheckPathID("network.GetVirtualIPAddress", "VirtualIPAddressID", in.VirtualIPAddressID); err != nil {
		return nil, err
	}
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data VirtualIPAddress `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "network.GetVirtualIPAddress",
		Method:    "GET",
		URL:       c.networkURL([]string{projectID, "virtualIpAddress", in.VirtualIPAddressID}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return &GetVirtualIPAddressOutput{VirtualIPAddress: resp.Data}, nil
}

// ListAddressPairsByVirtualIPAddress reads address pairs by virtual ip address.
func (c *Client) ListAddressPairsByVirtualIPAddress(ctx context.Context, in *ListAddressPairsByVirtualIPAddressInput) (*ListAddressPairsByVirtualIPAddressOutput, error) {
	if err := core.CheckRequired("network.ListAddressPairsByVirtualIPAddress", in); err != nil {
		return nil, err
	}
	if err := core.CheckPathID("network.ListAddressPairsByVirtualIPAddress", "VirtualIPAddressID", in.VirtualIPAddressID); err != nil {
		return nil, err
	}
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []AddressPair `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "network.ListAddressPairsByVirtualIPAddress",
		Method:    "GET",
		URL:       c.networkURL([]string{projectID, "virtualIpAddress", in.VirtualIPAddressID, "addressPairs"}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Data {
		resp.Data[i].VirtualIPAddressID = in.VirtualIPAddressID
	}
	return &ListAddressPairsByVirtualIPAddressOutput{Items: resp.Data}, nil
}

// ListAddressPairsByVirtualSubnet reads address pairs by virtual subnet.
func (c *Client) ListAddressPairsByVirtualSubnet(ctx context.Context, in *ListAddressPairsByVirtualSubnetInput) (*ListAddressPairsByVirtualSubnetOutput, error) {
	if err := core.CheckRequired("network.ListAddressPairsByVirtualSubnet", in); err != nil {
		return nil, err
	}
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []AddressPair `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "network.ListAddressPairsByVirtualSubnet",
		Method:    "GET",
		URL:       c.networkURL([]string{projectID, "virtual-subnets", in.VirtualSubnetID, "addressPairs"}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Data {
		resp.Data[i].VirtualSubnetID = in.VirtualSubnetID
	}
	return &ListAddressPairsByVirtualSubnetOutput{Items: resp.Data}, nil
}

// ListAllVirtualIPAddressAddressPairs reads address pairs for all virtual IPs.
func (c *Client) ListAllVirtualIPAddressAddressPairs(ctx context.Context, _ *ListAllVirtualIPAddressAddressPairsInput) (*ListAllVirtualIPAddressAddressPairsOutput, error) {
	return core.Scoped(ctx, "network.ListAllVirtualIPAddressAddressPairs", core.ReadScope, func(ctx context.Context) (*ListAllVirtualIPAddressAddressPairsOutput, error) {
		virtualIPs, err := c.ListVirtualIPAddresses(ctx, nil)
		if err != nil {
			return nil, err
		}
		items := make([]AddressPair, 0)
		for _, virtualIP := range virtualIPs.Items {
			pairs, err := c.ListAddressPairsByVirtualIPAddress(ctx, &ListAddressPairsByVirtualIPAddressInput{VirtualIPAddressID: virtualIP.UUID})
			if err != nil {
				return nil, err
			}
			items = append(items, pairs.Items...)
		}
		return &ListAllVirtualIPAddressAddressPairsOutput{Items: items}, nil
	})
}

// ListInterconnects reads interconnects.
func (c *Client) ListInterconnects(ctx context.Context, in *ListInterconnectsInput) (*ListInterconnectsOutput, error) {
	return core.Scoped(ctx, "network.ListInterconnects", core.ReadScope, func(ctx context.Context) (*ListInterconnectsOutput, error) {
		name, page, size := "", 0, 0
		if in != nil {
			name, page, size = in.Name, in.Page, in.Size
		}
		var resp listInterconnectsResponse
		if err := c.list(ctx, "network.ListInterconnects", []string{"interconnects"}, name, page, size, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil

	})
}

// ListEndpoints reads endpoints.
func (c *Client) ListEndpoints(ctx context.Context, in *ListEndpointsInput) (*ListEndpointsOutput, error) {
	return core.Scoped(ctx, "network.ListEndpoints", core.ReadScope, func(ctx context.Context) (*ListEndpointsOutput, error) {
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		zoneID := ""
		page, size := core.DefaultPage, core.DefaultPageSize
		q := url.Values{}
		if in != nil {
			if in.ZoneID != "" {
				zoneID = in.ZoneID
			}
			if in.Page > 0 {
				page = in.Page
			}
			if in.Size > 0 {
				size = in.Size
			}
		}
		if zoneID == "" {
			zoneID = c.requireVNetworkZoneID(ctx)
		}
		params := map[string]any{"page": page, "size": size}
		search := make([]map[string]string, 0, 2)
		if in != nil && in.VPCID != "" {
			search = append(search, map[string]string{"field": "vpcId", "value": in.VPCID})
		}
		if in != nil && in.UUID != "" {
			search = append(search, map[string]string{"field": "uuid", "value": in.UUID})
		}
		if len(search) > 0 {
			params["search"] = search
		}
		rawParams, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		q.Set("params", string(rawParams))
		var resp listEndpointsResponse
		if err := c.c.DoJSON(ctx, transport.Request{
			Operation: "network.ListEndpoints",
			Method:    "GET",
			URL:       c.routeURL(routes.Route{Product: routes.ProductVNet, Version: "vnetwork/v1", Parts: []string{zoneID, projectID, "endpoints"}, Query: q}),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.Data, resp.Page, resp.Size, resp.TotalPage, resp.Total), nil
	})
}

// GetEndpoint reads endpoint.
func (c *Client) GetEndpoint(ctx context.Context, in *GetEndpointInput) (*GetEndpointOutput, error) {
	return core.Scoped(ctx, "network.GetEndpoint", core.ReadScope, func(ctx context.Context) (*GetEndpointOutput, error) {
		if err := core.CheckRequired("network.GetEndpoint", in); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		zoneID := c.requireVNetworkZoneID(ctx)
		var resp struct {
			Data EndpointDetail `json:"data"`
		}
		if err := c.c.DoJSON(ctx, transport.Request{
			Operation: "network.GetEndpoint",
			Method:    "GET",
			URL:       c.routeURL(routes.Route{Product: routes.ProductVNet, Version: "vnetwork/v1", Parts: []string{zoneID, projectID, "endpoints", in.EndpointID}}),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		return &GetEndpointOutput{Endpoint: resp.Data}, nil
	})
}

// ListEndpointTags reads endpoint tags.
func (c *Client) ListEndpointTags(ctx context.Context, in *ListEndpointTagsInput) (*ListEndpointTagsOutput, error) {
	if err := core.CheckRequired("network.ListEndpointTags", in); err != nil {
		return nil, err
	}
	project, err := c.c.RequireProject(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("resourceUuid", in.EndpointID)
	headers := map[string]string{}
	if project.UserID > 0 {
		headers["portal-user-id"] = strconv.Itoa(project.UserID)
	}
	var resp struct {
		Data []Tag `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "network.ListEndpointTags",
		Method:    "GET",
		URL:       c.routeURL(routes.Route{Product: routes.ProductVNet, Version: "vnetwork/v1", Parts: []string{project.ID, "tags"}, Query: q}),
		Headers:   headers,
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return &ListEndpointTagsOutput{Items: resp.Data}, nil
}

func (c *Client) list(ctx context.Context, operation string, parts []string, name string, page, size int, out any) error {
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return err
	}
	routeParts := append([]string{projectID}, parts...)
	req := transport.Request{
		Operation: operation,
		Method:    "GET",
		URL:       c.networkURL(routeParts, networkListQuery(name, page, size)),
		OK:        []int{200},
	}
	if operation == "network.ListSecurityGroups" || operation == "network.ListNetworkACLs" {
		return c.readInventoryPage(ctx, req, out)
	}
	return c.c.DoJSON(ctx, req, out)
}

func (c *Client) networkURL(parts []string, q url.Values) string {
	return c.routeURL(routes.Route{
		Product: routes.ProductVServer,
		Version: "v2",
		Parts:   parts,
		Query:   q,
	})
}

func (c *Client) routeURL(route routes.Route) string {
	return routes.URL(vnetEndpoints{c: c}, route)
}

func (c *Client) requireVNetworkZoneID(ctx context.Context) string {
	c.mu.Lock()
	if c.vnetZoneID != "" {
		id := c.vnetZoneID
		c.mu.Unlock()
		return id
	}
	c.mu.Unlock()

	out, err := c.ListVNetworkRegions(ctx, nil)
	if err != nil {
		return c.c.Region()
	}
	for _, region := range out.Items {
		if region.matches(c.c.Region()) && core.CheckPathID("network.ListVNetworkRegions", "ZoneID", region.UUID) == nil {
			if c.cacheVNetworkZone(ctx, region.UUID) {
				return region.UUID
			}
			return c.c.Region()
		}
	}
	return c.c.Region()
}

func (c *Client) cacheVNetworkZone(ctx context.Context, id string) bool {
	store := func() {
		c.mu.Lock()
		c.vnetZoneID = id
		c.mu.Unlock()
	}
	scope := transport.CredentialScopeOf(ctx)
	if scope == nil {
		store()
		return true
	}
	stored := false
	scope.WithFinalSnapshot(func(values, _ []string, _ bool, err error) {
		if err != nil {
			return
		}
		for _, value := range values {
			if value != "" && strings.Contains(id, value) {
				return
			}
		}
		store()
		stored = true
	})
	return stored
}

func networkListQuery(name string, page, size int) url.Values {
	if page <= 0 {
		page = core.DefaultPage
	}
	if size <= 0 {
		size = core.DefaultPageSize
	}
	q := url.Values{}
	q.Set("name", name)
	q.Set("page", strconv.Itoa(page))
	q.Set("size", strconv.Itoa(size))
	return q
}
