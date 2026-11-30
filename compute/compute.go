// Package compute lists and reads vServer instances, SSH keys, server
// groups, and images.
package compute

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/pricing"
	"danny.vn/vngcloud/volume"
)

// Client is the compute service client.
type Client struct {
	c *core.Client
	// pricing prices a paid create before it sends one, sharing cfg's login
	// and token cache with c.
	pricing *pricing.Client
	// volume lists a server's attached volumes for DeleteServer, sharing
	// cfg's login and token cache with c.
	volume *volume.Client

	// sleep waits for d or ctx's end, whichever comes first, between poll
	// reads. Tests replace it with a fake so a write's real wait never
	// really elapses.
	sleep sleepFunc

	// now reads the current time. poll uses it, alongside sleep, to bound a
	// write's wait by elapsed wall time; tests replace it with a fake clock.
	now clockFunc
}

// New builds a Client from cfg. A Client built from the same Config as
// another service client shares its login and token cache.
func New(cfg vngcloud.Config) *Client {
	return &Client{
		c:       core.ClientOf(cfg),
		pricing: pricing.New(cfg),
		volume:  volume.New(cfg),
		sleep:   contextSleep,
		now:     time.Now,
	}
}

// ListServersOutput holds Server items and pagination metadata.
type ListServersOutput = core.PagedList[Server]

// ListServers reads servers.
func (c *Client) ListServers(ctx context.Context, in *ListServersInput) (out *ListServersOutput, err error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.ListServers", core.ReadScope, func(ctx context.Context) (out *ListServersOutput, err error) {
		ctx, scope := serverOperationContext(ctx)
		responseScope = scope
		ctx, cancel := context.WithTimeout(ctx, serverReadBound)
		defer cancel()
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		page, size := 0, 0
		if in != nil {
			page, size = in.Page, in.Size
		}
		var resp listServersResponse
		if err := c.doServerJSON(ctx, transport.Request{
			Operation: "compute.ListServers",
			Method:    "GET",
			URL:       c.computeURL("v2", []string{projectID, "servers"}, core.PageQuery(page, size)),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil
	}, serverFinalizer[ListServersOutput](&responseScope, "compute.ListServers"))
}

// GetServerOutput holds the result of GetServer.
type GetServerOutput struct {
	Server Server
}

// GetServer reads server.
func (c *Client) GetServer(ctx context.Context, in *GetServerInput) (out *GetServerOutput, err error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.GetServer", core.ReadScope, func(ctx context.Context) (out *GetServerOutput, err error) {
		ctx, scope := serverOperationContext(ctx)
		responseScope = scope
		ctx, cancel := context.WithTimeout(ctx, serverReadBound)
		defer cancel()
		const op = "compute.GetServer"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID(op, "ServerID", in.ServerID); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data Server `json:"data"`
		}
		if err := c.doServerJSON(ctx, transport.Request{
			Operation: op,
			Method:    "GET",
			URL:       c.computeURL("v2", []string{projectID, "servers", in.ServerID}, nil),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		if resp.Data.UUID != in.ServerID {
			return nil, invalidServerResponse(op, 200, nil)
		}
		return &GetServerOutput{Server: resp.Data}, nil
	}, serverFinalizer[GetServerOutput](&responseScope, "compute.GetServer"))
}

// ListSSHKeysOutput holds SSHKey items and pagination metadata.
type ListSSHKeysOutput = core.PagedList[SSHKey]

// ListSSHKeys reads ssh keys.
func (c *Client) ListSSHKeys(ctx context.Context, in *ListSSHKeysInput) (out *ListSSHKeysOutput, err error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.ListSSHKeys", core.ReadScope, func(ctx context.Context) (out *ListSSHKeysOutput, err error) {
		ctx, scope := serverOperationContext(ctx)
		responseScope = scope
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		name := ""
		page, size := core.DefaultPage, core.DefaultPageSize
		if in != nil {
			name = in.Name
			if in.Page > 0 {
				page = in.Page
			}
			if in.Size > 0 {
				size = in.Size
			}
		}
		q.Set("name", name)
		q.Set("page", strconv.Itoa(page))
		q.Set("size", strconv.Itoa(size))

		var resp listSSHKeysResponse
		if err := c.doServerJSON(ctx, transport.Request{
			Operation: "compute.ListSSHKeys",
			Method:    "GET",
			URL:       c.computeURL("v2", []string{projectID, "sshKeys"}, q),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil
	}, serverFinalizer[ListSSHKeysOutput](&responseScope, "compute.ListSSHKeys"))
}

// GetSSHKeyOutput holds the result of GetSSHKey.
type GetSSHKeyOutput struct {
	SSHKey SSHKey
}

// GetSSHKey reads one key by id. An unknown id gets a 200 with an empty
// object, not a 404, so GetSSHKey treats an empty SSHKey.ID in the response
// as not-found itself, returning the SDK's ordinary not-found sentinel
// rather than an empty SSHKey with no error.
func (c *Client) GetSSHKey(ctx context.Context, in *GetSSHKeyInput) (out *GetSSHKeyOutput, err error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.GetSSHKey", core.ReadScope, func(ctx context.Context) (out *GetSSHKeyOutput, err error) {
		ctx, scope := serverOperationContext(ctx)
		responseScope = scope
		const op = "compute.GetSSHKey"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID(op, "SSHKeyID", in.SSHKeyID); err != nil {
			return nil, err
		}
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data SSHKey `json:"data"`
		}
		if err := c.doServerJSON(ctx, transport.Request{
			Operation: op,
			Method:    "GET",
			URL:       c.computeURL("v2", []string{projectID, "sshKeys", in.SSHKeyID}, nil),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		if resp.Data.ID == "" {
			return nil, fmt.Errorf("%w: %s: ssh key %s", core.ErrNotFound, op, in.SSHKeyID)
		}
		return &GetSSHKeyOutput{SSHKey: resp.Data}, nil
	}, serverFinalizer[GetSSHKeyOutput](&responseScope, "compute.GetSSHKey"))
}

// ListServerGroupsOutput holds ServerGroup items and pagination metadata.
type ListServerGroupsOutput = core.PagedList[ServerGroup]

// ListServerGroups reads server groups.
func (c *Client) ListServerGroups(ctx context.Context, in *ListServerGroupsInput) (out *ListServerGroupsOutput, err error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.ListServerGroups", core.ReadScope, func(ctx context.Context) (out *ListServerGroupsOutput, err error) {
		ctx, scope := serverOperationContext(ctx)
		responseScope = scope
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("name", "")
		q.Set("offset", "0")
		q.Set("limit", strconv.Itoa(core.DefaultPageSize))
		if in != nil {
			q.Set("name", in.Name)
			if in.Offset > 0 {
				q.Set("offset", strconv.Itoa(in.Offset))
			}
			if in.Limit > 0 {
				q.Set("limit", strconv.Itoa(in.Limit))
			}
		}

		var resp listServerGroupsResponse
		if err := c.doServerJSON(ctx, transport.Request{
			Operation: "compute.ListServerGroups",
			Method:    "GET",
			URL:       c.computeURL("v2", []string{projectID, "serverGroups"}, q),
			OK:        []int{200},
		}, &resp); err != nil {
			return nil, err
		}
		return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil
	}, serverFinalizer[ListServerGroupsOutput](&responseScope, "compute.ListServerGroups"))
}

// GetServerGroupOutput holds the result of GetServerGroup.
type GetServerGroupOutput struct {
	ServerGroup ServerGroup
}

// GetServerGroup reads one group by id. An unknown id gets a 200 with "data"
// null, not a 404, confirmed live for a group just deleted, so GetServerGroup
// treats an empty ServerGroup.UUID in the response as not-found itself,
// returning the SDK's ordinary not-found sentinel rather than an empty
// ServerGroup with no error. The response carries no servers field;
// ListServerGroups is the only source for a group's members.
func (c *Client) GetServerGroup(ctx context.Context, in *GetServerGroupInput) (*GetServerGroupOutput, error) {
	const op = "compute.GetServerGroup"
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	if err := core.CheckPathID(op, "ServerGroupID", in.ServerGroupID); err != nil {
		return nil, err
	}
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data ServerGroup `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: op,
		Method:    "GET",
		URL:       c.computeURL("v2", []string{projectID, "serverGroups", in.ServerGroupID}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	if resp.Data.UUID == "" {
		return nil, fmt.Errorf("%w: %s: server group %s", core.ErrNotFound, op, in.ServerGroupID)
	}
	return &GetServerGroupOutput{ServerGroup: resp.Data}, nil
}

// ListServerGroupPoliciesOutput holds ServerGroupPolicy items.
type ListServerGroupPoliciesOutput = core.List[ServerGroupPolicy]

// ListServerGroupPolicies reads server group policies.
func (c *Client) ListServerGroupPolicies(ctx context.Context, _ *ListServerGroupPoliciesInput) (*ListServerGroupPoliciesOutput, error) {
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []serverGroupPolicyResp `json:"data"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "compute.ListServerGroupPolicies",
		Method:    "GET",
		URL:       c.computeURL("v2", []string{projectID, "serverGroups", "policies"}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	policies := make([]ServerGroupPolicy, 0, len(resp.Data))
	for _, p := range resp.Data {
		policies = append(policies, p.toPolicy())
	}
	return &ListServerGroupPoliciesOutput{Items: policies}, nil
}

// ListOSImagesOutput holds OSImage items.
type ListOSImagesOutput = core.List[OSImage]

// ListOSImages reads os images.
func (c *Client) ListOSImages(ctx context.Context, in *ListOSImagesInput) (*ListOSImagesOutput, error) {
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if in != nil && in.ZoneID != "" {
		q.Set("zoneId", in.ZoneID)
	}
	var resp struct {
		Images []OSImage `json:"images"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "compute.ListOSImages",
		Method:    "GET",
		URL:       c.computeURL("v1", []string{projectID, "images", "os"}, q),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return &ListOSImagesOutput{Items: resp.Images}, nil
}

// ListGPUImagesOutput holds OSImage items.
type ListGPUImagesOutput = core.List[OSImage]

// ListGPUImages reads gpu images.
func (c *Client) ListGPUImages(ctx context.Context, _ *ListGPUImagesInput) (*ListGPUImagesOutput, error) {
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Images []OSImage `json:"images"`
	}
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "compute.ListGPUImages",
		Method:    "GET",
		URL:       c.computeURL("v1", []string{projectID, "images", "gpu"}, nil),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return &ListGPUImagesOutput{Items: resp.Images}, nil
}

// ListUserImagesOutput holds UserImage items and pagination metadata.
type ListUserImagesOutput = core.PagedList[UserImage]

// ListUserImages reads user images.
func (c *Client) ListUserImages(ctx context.Context, in *ListUserImagesInput) (*ListUserImagesOutput, error) {
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return nil, err
	}
	page, size := 0, 0
	if in != nil {
		page, size = in.Page, in.Size
	}
	var resp listUserImagesResponse
	if err := c.c.DoJSON(ctx, transport.Request{
		Operation: "compute.ListUserImages",
		Method:    "GET",
		URL:       c.computeURL("v2", []string{projectID, "user-images"}, core.PageQuery(page, size)),
		OK:        []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return core.NewPagedList(resp.ListData, resp.Page, resp.PageSize, resp.TotalPage, resp.TotalItem), nil
}

func (c *Client) computeURL(version string, parts []string, q url.Values) string {
	return c.c.RouteURL(routes.Route{
		Product: routes.ProductVServer,
		Version: version,
		Parts:   parts,
		Query:   q,
	})
}

type listServersResponse struct {
	ListData  []Server `json:"listData"`
	Page      int      `json:"page"`
	PageSize  int      `json:"pageSize"`
	TotalPage int      `json:"totalPage"`
	TotalItem int      `json:"totalItem"`
}

type listSSHKeysResponse struct {
	ListData  []SSHKey `json:"listData"`
	Page      int      `json:"page"`
	PageSize  int      `json:"pageSize"`
	TotalPage int      `json:"totalPage"`
	TotalItem int      `json:"totalItem"`
}

type listServerGroupsResponse struct {
	ListData  []ServerGroup `json:"listData"`
	Page      int           `json:"page"`
	PageSize  int           `json:"pageSize"`
	TotalPage int           `json:"totalPage"`
	TotalItem int           `json:"totalItem"`
}

type listUserImagesResponse struct {
	ListData  []UserImage `json:"listData"`
	Page      int         `json:"page"`
	PageSize  int         `json:"pageSize"`
	TotalPage int         `json:"totalPage"`
	TotalItem int         `json:"totalItem"`
}

type serverGroupPolicyResp struct {
	Name          string `json:"name"`
	UUID          string `json:"uuid"`
	Status        string `json:"status"`
	Description   string `json:"description"`
	DescriptionVI string `json:"descriptionVi"`
}

func (p serverGroupPolicyResp) toPolicy() ServerGroupPolicy {
	return ServerGroupPolicy{
		Name:   p.Name,
		UUID:   p.UUID,
		Status: p.Status,
		Descriptions: map[string]string{
			"en": p.Description,
			"vi": p.DescriptionVI,
		},
	}
}

// Zone is the vNetwork zone shape shared with other services' resource
// models. It is the same type as network.Zone, so a compute-only caller does
// not need to import network to name Server.Zone's type.
type Zone = core.NetworkZone

// Server is a vServer instance, including its original network interfaces.
// See docs/design/vserver-paid-writes-api.md and
// docs/design/vserver-floating-ips-api.md.
type Server struct {
	BootVolumeID          string             `json:"bootVolumeId"`
	CreatedAt             string             `json:"createdAt"`
	Description           string             `json:"description"`
	EncryptionVolume      bool               `json:"encryptionVolume"`
	EnableLog             bool               `json:"enableLog"`
	EnableMetric          bool               `json:"enableMetric"`
	Licence               bool               `json:"licence"`
	LicenseKey            string             `json:"licenseKey"`
	Location              string             `json:"location"`
	Metadata              string             `json:"metadata"`
	MigrateState          string             `json:"migrateState"`
	MigrationStatus       string             `json:"migrationStatus"`
	Name                  string             `json:"name"`
	Product               string             `json:"product"`
	ServerGroupID         any                `json:"serverGroupId"`
	ServerGroupName       string             `json:"serverGroupName"`
	SSHKeyName            string             `json:"sshKeyName"`
	Status                string             `json:"status"`
	StopBeforeMigrate     bool               `json:"stopBeforeMigrate"`
	User                  string             `json:"user"`
	UUID                  string             `json:"uuid"`
	Image                 Image              `json:"image"`
	Flavor                Flavor             `json:"flavor"`
	SecurityGroups        []ServerSecgroup   `json:"secGroups"`
	ExternalInterfaces    []NetworkInterface `json:"externalInterfaces"`
	InternalInterfaces    []NetworkInterface `json:"internalInterfaces"`
	ZoneID                string             `json:"zoneId"`
	Zone                  Zone               `json:"zone"`
	AppLicense            any                `json:"appLicense"`
	AppLicenseName        string             `json:"appLicenseName"`
	AppPackageVersionName string             `json:"appPackageVersionName"`
	DefaultTagIDs         []string           `json:"defaultTagIds"`
	FlavorZoneID          string             `json:"flavorZoneId"`
	FlavorZones           any                `json:"flavorZones"`
	GPUMemory             any                `json:"gpuMemory"`
	HostGroupID           string             `json:"hostGroupId"`
	// PublicIP is the canonical, unambiguous floating address from internal
	// interfaces. Empty does not prove that no address is allocated.
	PublicIP string `json:"-"`
}

// NetworkInterface holds network interface data from the API.
// See docs/design/wire-model-evidence.md#compute.
type NetworkInterface struct {
	CreatedAt     string `json:"createdAt"`
	FixedIP       string `json:"fixedIp"`
	FloatingIP    string `json:"floatingIp"`
	FloatingIPID  string `json:"floatingIpId"`
	InterfaceType string `json:"interfaceType"`
	MAC           string `json:"mac"`
	NetworkUUID   string `json:"networkUuid"`
	PortUUID      string `json:"portUuid"`
	Product       string `json:"product"`
	ServerUUID    string `json:"serverUuid"`
	Status        string `json:"status"`
	SubnetUUID    string `json:"subnetUuid"`
	Type          string `json:"type"`
	UpdatedAt     string `json:"updatedAt"`
	UUID          string `json:"uuid"`
}

// Flavor decodes both a server's embedded flavor and a ListFlavors row.
// ZoneID comes from the embedded shape; FlavorZoneID comes from ListFlavors,
// which groups flavors by flavor zone rather than network zone. A value
// decoded from one source leaves the other's field at its zero value.
// See docs/design/pricing-discovery-api.md.
type Flavor struct {
	Bandwidth              int64  `json:"bandwidth"`
	BandwidthUnit          string `json:"bandwidthUnit"`
	CPU                    int64  `json:"cpu"`
	CPUPlatformDescription string `json:"cpuPlatformDescription"`
	FlavorID               string `json:"flavorId"`
	FlavorZoneID           string `json:"flavorZoneId"`
	GPU                    int64  `json:"gpu"`
	Group                  string `json:"group"`
	IsSoldOut              bool   `json:"isSoldOut"`
	Memory                 int64  `json:"memory"`
	Metadata               string `json:"metaData"`
	Name                   string `json:"name"`
	RemainingVMs           int64  `json:"remainingVms"`
	ZoneID                 string `json:"zoneId"`
}

// Image holds image data from the API.
// See docs/design/pricing-discovery-api.md.
type Image struct {
	FlavorZoneIDs []string     `json:"flavorZoneIds"`
	ID            string       `json:"id"`
	ImageType     string       `json:"imageType"`
	ImageVersion  string       `json:"imageVersion"`
	Licence       bool         `json:"licence"`
	PackageLimit  PackageLimit `json:"packageLimit"`
}

// PackageLimit holds package limit data from the API.
// See docs/design/pricing-discovery-api.md.
type PackageLimit struct {
	CPU      int64 `json:"cpu"`
	DiskSize int64 `json:"diskSize"`
	Memory   int64 `json:"memory"`
}

// ServerSecgroup holds server secgroup data from the API.
// See docs/design/wire-model-evidence.md#compute.
type ServerSecgroup struct {
	Name string `json:"name"`
	UUID string `json:"uuid"`
}

// SSHKey has no PrivateKey field: the API never returns one on a read, and
// even if it did, this model would drop it rather than hold it. CreateSSHKey
// is the only call that returns a private key, and it returns it separately
// as a vngcloud.Secret, never on this type.
// See docs/design/vserver-writes.md.
type SSHKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	PublicKey string `json:"pubKey"`
	Status    string `json:"status"`
}

// ServerGroup holds server group data from the API.
// See docs/design/vserver-network-writes-api.md.
type ServerGroup struct {
	UUID          string              `json:"uuid"`
	ServerGroupID any                 `json:"serverGroupId"`
	Name          string              `json:"name"`
	Description   string              `json:"description"`
	PolicyID      string              `json:"policyId"`
	PolicyName    string              `json:"policyName"`
	CreatedAt     string              `json:"createdAt"`
	Servers       []ServerGroupMember `json:"servers"`
}

// ServerGroupMember holds server group member data from the API.
// See docs/design/wire-model-evidence.md#compute.
type ServerGroupMember struct {
	Name string `json:"name"`
	UUID string `json:"uuid"`
}

// ServerSecurityGroup holds server security group data from the API.
// See docs/design/wire-model-evidence.md#compute.
type ServerSecurityGroup struct {
	ServerID string `json:"serverId"`
	Name     string `json:"name"`
	UUID     string `json:"uuid"`
}

// ServerGroupMembership holds server group membership data from the API.
// See docs/design/wire-model-evidence.md#compute.
type ServerGroupMembership struct {
	ServerGroupID string `json:"serverGroupId"`
	Name          string `json:"name"`
	UUID          string `json:"uuid"`
}

// ServerGroupPolicy holds server group policy data from the API.
// See docs/design/wire-model-evidence.md#compute.
type ServerGroupPolicy struct {
	Name          string            `json:"name"`
	UUID          string            `json:"uuid"`
	Status        string            `json:"status"`
	Description   string            `json:"description"`
	DescriptionVI string            `json:"descriptionVi"`
	Descriptions  map[string]string `json:"descriptions"`
}

// OSImage holds os image data from the API.
// See docs/design/pricing-discovery-api.md.
type OSImage struct {
	ID            string       `json:"id"`
	ImageType     string       `json:"imageType"`
	ImageVersion  string       `json:"imageVersion"`
	Licence       *bool        `json:"licence"`
	FlavorZoneIDs []string     `json:"flavorZoneIds"`
	PackageLimit  PackageLimit `json:"packageLimit"`
	LicenseKey    *string      `json:"licenseKey"`
	DefaultTagIDs []string     `json:"defaultTagIds"`
	ZoneID        string       `json:"zoneId"`
	Description   string       `json:"description"`
}

// UserImage holds user image data from the API.
// See docs/design/wire-model-evidence.md#compute.
type UserImage struct {
	UUID      string  `json:"uuid"`
	ProjectID string  `json:"projectId"`
	Name      string  `json:"name"`
	MinDisk   int     `json:"minDisk"`
	ImageSize float64 `json:"imageSize"`
	Status    string  `json:"status"`
	CreatedAt string  `json:"createdAt"`
	Metadata  string  `json:"metaData"`
}

// IsRunning reports whether the status is ACTIVE, ignoring case.
func (sv Server) IsRunning() bool {
	return strings.EqualFold(sv.Status, "ACTIVE")
}

// CanDelete reports whether the status is ACTIVE, ERROR, or STOPPED.
func (sv Server) CanDelete() bool {
	switch strings.ToUpper(sv.Status) {
	case "ACTIVE", "ERROR", "STOPPED":
		return true
	default:
		return false
	}
}
