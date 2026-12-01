//go:build live

package livetest_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/compute"
	"danny.vn/vngcloud/database"
	"danny.vn/vngcloud/globalloadbalancer"
	"danny.vn/vngcloud/iam"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/loadbalancer"
	"danny.vn/vngcloud/network"
	"danny.vn/vngcloud/vks"
	"danny.vn/vngcloud/volume"
)

const (
	evidenceRegion     = "hcm-3"
	evidenceVNetOrigin = "https://hcm-3-vnetwork.console.greennode.ai/vnetwork-gateway/"
)

var (
	evidenceAllowMessage = evidenceAllow{Keys: []string{"message"}}
	evidenceAllowSSHKey  = evidenceAllow{Keys: []string{"data"}}
	evidenceAllowNAT     = evidenceAllow{Literals: map[string][]string{"message": {"Internal error"}, "success": {"false"}}}
	evidenceAllowVDB     = evidenceAllow{
		Keys:     []string{"errors", "fieldError", "typeError", "action", "request"},
		Literals: map[string][]string{"code": {"404"}, "message": {"not_found", "Resource not found"}},
	}
	evidenceAllowGLB = evidenceAllow{
		Keys:     []string{"error"},
		Literals: map[string][]string{"code": {"global_load_balancer_not_found", "internal_error"}},
	}
	evidenceAllowQuota  = evidenceAllow{Literals: map[string][]string{"message": {"Not found synthetic quota"}}}
	evidenceAllowDetail = evidenceAllow{Literals: map[string][]string{"message": {"Could not find resource quota"}}}
	evidenceAllowSA     = evidenceAllow{Keys: []string{"errors", "message"}, Literals: map[string][]string{"code": {"NOT_FOUND_SA"}}}
)

type evidenceFixedEndpoint struct{ base string }

func (f evidenceFixedEndpoint) Endpoint(routes.Product) string { return f.base }

type evidenceParents struct {
	vpc, subnet, routeTable, server, volume, sshKey      string
	lb, lbListener, lbPool                               string
	glb, glbPool, glbListener, glbGroup                  string
	cluster, databaseInstance, serviceAccount, nat, zone string
}

type evidenceRandom struct {
	exemplar string
	fallback string
}

type evidenceSpec struct {
	label       string
	product     routes.Product
	version     string
	parts       []string
	real        map[string]string
	random      map[string]evidenceRandom
	primary     string
	speculative bool
	allow       evidenceAllow
}

func evidenceFirstID[T any](items []T, err error, id func(T) string) string {
	if err != nil || len(items) == 0 {
		return ""
	}
	return evidenceSafeID(id(items[0]))
}

func evidenceDiscover(ctx context.Context, cfg vngcloud.Config) evidenceParents {
	var p evidenceParents
	netClient := network.New(cfg)
	vpcs, err := netClient.ListVPCs(ctx, &network.ListVPCsInput{Size: 5})
	if vpcs != nil {
		p.vpc = evidenceFirstID(vpcs.Items, err, func(v network.VPC) string { return v.UUID })
	}
	if p.vpc != "" {
		subnets, err := netClient.ListSubnetsByVPC(ctx, &network.ListSubnetsByVPCInput{VPCID: p.vpc})
		if subnets != nil {
			p.subnet = evidenceFirstID(subnets.Items, err, func(s network.Subnet) string { return s.UUID })
		}
	}
	tables, err := netClient.ListRouteTables(ctx, &network.ListRouteTablesInput{Size: 5})
	if tables != nil {
		p.routeTable = evidenceFirstID(tables.Items, err, func(r network.RouteTable) string { return r.UUID })
	}
	zones, err := netClient.ListVNetworkRegions(ctx, nil)
	if err == nil && zones != nil {
		matches := 0
		for _, zone := range zones.Items {
			if strings.TrimRight(zone.DashboardURL, "/") == "https://"+evidenceRegion+"-vnetwork.console.greennode.ai" ||
				strings.TrimRight(zone.GatewayURL, "/") == strings.TrimRight(evidenceVNetOrigin, "/") {
				p.zone = evidenceSafeID(zone.UUID)
				matches++
			}
		}
		if matches != 1 {
			p.zone = ""
		}
	}
	if p.zone != "" {
		nats, err := netClient.ListNATInstances(ctx, &network.ListNATInstancesInput{ZoneID: p.zone, Size: 5})
		if nats != nil {
			p.nat = evidenceFirstID(nats.Items, err, func(n network.NATInstance) string { return n.UUID })
		}
	}
	servers, err := compute.New(cfg).ListServers(ctx, &compute.ListServersInput{Size: 5})
	if servers != nil {
		p.server = evidenceFirstID(servers.Items, err, func(s compute.Server) string { return s.UUID })
	}
	keys, err := compute.New(cfg).ListSSHKeys(ctx, &compute.ListSSHKeysInput{Size: 5})
	if keys != nil {
		p.sshKey = evidenceFirstID(keys.Items, err, func(k compute.SSHKey) string { return k.ID })
	}
	volumes, err := volume.New(cfg).ListVolumes(ctx, &volume.ListVolumesInput{Size: 5})
	if volumes != nil {
		p.volume = evidenceFirstID(volumes.Items, err, func(v volume.Volume) string { return v.UUID })
	}
	lbClient := loadbalancer.New(cfg)
	lbs, err := lbClient.ListLoadBalancers(ctx, &loadbalancer.ListLoadBalancersInput{Size: 5})
	if lbs != nil {
		p.lb = evidenceFirstID(lbs.Items, err, func(l loadbalancer.LoadBalancer) string { return l.UUID })
	}
	if p.lb != "" {
		listeners, err := lbClient.ListListeners(ctx, &loadbalancer.ListListenersInput{LoadBalancerID: p.lb})
		if listeners != nil {
			p.lbListener = evidenceFirstID(listeners.Items, err, func(l loadbalancer.Listener) string { return l.UUID })
		}
		pools, err := lbClient.ListPools(ctx, &loadbalancer.ListPoolsInput{LoadBalancerID: p.lb})
		if pools != nil {
			p.lbPool = evidenceFirstID(pools.Items, err, func(l loadbalancer.Pool) string { return l.UUID })
		}
	}
	glbClient := globalloadbalancer.New(cfg)
	glbs, err := glbClient.ListLoadBalancers(ctx, &globalloadbalancer.ListLoadBalancersInput{Limit: 5})
	if glbs != nil {
		p.glb = evidenceFirstID(glbs.Items, err, func(l globalloadbalancer.LoadBalancer) string { return l.ID })
	}
	if p.glb != "" {
		pools, err := glbClient.ListPools(ctx, &globalloadbalancer.ListPoolsInput{LoadBalancerID: p.glb})
		if pools != nil {
			p.glbPool = evidenceFirstID(pools.Items, err, func(l globalloadbalancer.Pool) string { return l.ID })
		}
		listeners, err := glbClient.ListListeners(ctx, &globalloadbalancer.ListListenersInput{LoadBalancerID: p.glb})
		if listeners != nil {
			p.glbListener = evidenceFirstID(listeners.Items, err, func(l globalloadbalancer.Listener) string { return l.ID })
		}
	}
	if p.glb != "" && p.glbPool != "" {
		members, err := glbClient.ListPoolMembers(ctx, &globalloadbalancer.ListPoolMembersInput{LoadBalancerID: p.glb, PoolID: p.glbPool})
		if members != nil {
			p.glbGroup = evidenceFirstID(members.Items, err, func(l globalloadbalancer.PoolMember) string { return l.ID })
		}
	}
	clusters, err := vks.New(cfg).ListClusters(ctx, &vks.ListClustersInput{Size: 5})
	if clusters != nil {
		p.cluster = evidenceFirstID(clusters.Items, err, func(c vks.Cluster) string { return c.ID })
	}
	instances, err := database.New(cfg).ListDatabaseInstances(ctx, &database.ListDatabaseInstancesInput{PageSize: 5})
	if instances != nil {
		p.databaseInstance = evidenceFirstID(instances.Items, err, func(i database.Instance) string { return i.ID })
	}
	accounts, err := iam.New(cfg).ListServiceAccounts(ctx, &iam.ListServiceAccountsInput{Size: 5})
	if accounts != nil {
		p.serviceAccount = evidenceFirstID(accounts.Items, err, func(a iam.ServiceAccount) string { return a.ID })
	}
	return p
}

func (p evidenceParents) known() []string {
	return evidenceCores([]string{p.vpc, p.subnet, p.routeTable, p.server, p.volume, p.sshKey, p.lb, p.lbListener, p.lbPool,
		p.glb, p.glbPool, p.glbListener, p.glbGroup, p.cluster, p.databaseInstance, p.serviceAccount, p.nat, p.zone})
}

func (p evidenceParents) summary() string {
	pairs := []struct {
		name  string
		value string
	}{{"vpc", p.vpc}, {"subnet", p.subnet}, {"route-table", p.routeTable}, {"server", p.server}, {"volume", p.volume}, {"ssh-key", p.sshKey},
		{"lb", p.lb}, {"lb-listener", p.lbListener}, {"lb-pool", p.lbPool}, {"glb", p.glb}, {"glb-pool", p.glbPool}, {"glb-listener", p.glbListener},
		{"glb-group", p.glbGroup}, {"cluster", p.cluster}, {"database", p.databaseInstance}, {"service-account", p.serviceAccount}, {"nat", p.nat}, {"nat-zone", p.zone}}
	var out []string
	for _, pair := range pairs {
		state := "none"
		if pair.value != "" {
			state = "found"
		}
		out = append(out, pair.name+"="+state)
	}
	return strings.Join(out, " ")
}

func (p evidenceParents) specs() []evidenceSpec {
	lbRandom := evidenceRandom{p.lb, "lb-"}
	glbRandom := evidenceRandom{p.glb, "glb-"}
	poolRandom := evidenceRandom{p.glbPool, "pool-"}
	vpcRandom := evidenceRandom{p.vpc, "net-"}
	return []evidenceSpec{
		{label: "compute.server.get", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "servers", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.server, "ins-"}}},
		{label: "compute.sshkey.get", allow: evidenceAllowSSHKey, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "sshKeys", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.sshKey, ""}}},
		{label: "volume.get", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "volumes", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.volume, "vol-"}}},
		{label: "network.vpc.get", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "networks", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": vpcRandom}},
		{label: "network.subnet.get/vpc-missing", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "networks", "{vpc}", "subnets", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"vpc": vpcRandom, "id": {p.subnet, "sub-"}}},
		{label: "network.subnet.get/vpc-present", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "networks", "{vpc}", "subnets", "{id}"}, primary: "id",
			real: map[string]string{"vpc": p.vpc}, random: map[string]evidenceRandom{"id": {p.subnet, "sub-"}}},
		{label: "network.routetable.get", allow: evidenceAllowMessage, product: routes.ProductVServer, version: "v2", parts: []string{"{project}", "route-table", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.routeTable, "rt-"}}},
		{label: "network.nat.get", allow: evidenceAllowNAT, product: routes.ProductVNet, version: "vnetwork/v1", parts: []string{"{zone}", "{project}", "nats", "{id}"}, primary: "id",
			real: map[string]string{"zone": p.zone}, random: map[string]evidenceRandom{"id": {p.nat, "nat-"}}},
		{label: "network.endpoint.get", allow: evidenceAllowNAT, product: routes.ProductVNet, version: "vnetwork/v1", parts: []string{"{zone}", "{project}", "endpoints", "{id}"}, primary: "id",
			real: map[string]string{"zone": p.zone}, random: map[string]evidenceRandom{"id": {"", "enp-"}}, speculative: true},
		{label: "vks.cluster.get", allow: evidenceAllow{}, product: routes.ProductVKS, version: "v1", parts: []string{"clusters", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.cluster, "k8s-"}}},
		{label: "vdb.instance.get", allow: evidenceAllowVDB, product: routes.ProductDatabase, version: "vdb-relational/v1", parts: []string{"database-instances", "id", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.databaseInstance, ""}}},
		{label: "glb.lb.get", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": glbRandom}},
		{label: "glb.pool.get/lb-missing", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-pools", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"glb": glbRandom, "id": poolRandom}},
		{label: "glb.pool.get/lb-present", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-pools", "{id}"}, primary: "id",
			real: map[string]string{"glb": p.glb}, random: map[string]evidenceRandom{"id": poolRandom}},
		{label: "glb.listener.get/lb-missing", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-listeners", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"glb": glbRandom, "id": {p.glbListener, "lis-"}}},
		{label: "glb.listener.get/lb-present", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-listeners", "{id}"}, primary: "id",
			real: map[string]string{"glb": p.glb}, random: map[string]evidenceRandom{"id": {p.glbListener, "lis-"}}},
		{label: "glb.group.get/lb-missing", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-pools", "{pool}", "pool-members", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"glb": glbRandom, "pool": poolRandom, "id": {p.glbGroup, ""}}},
		{label: "glb.group.get/pool-missing", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-pools", "{pool}", "pool-members", "{id}"}, primary: "id",
			real: map[string]string{"glb": p.glb}, random: map[string]evidenceRandom{"pool": poolRandom, "id": {p.glbGroup, ""}}},
		{label: "glb.group.get/pool-present", allow: evidenceAllowGLB, product: routes.ProductGLB, version: "v1", parts: []string{"global-load-balancers", "{glb}", "global-pools", "{pool}", "pool-members", "{id}"}, primary: "id",
			real: map[string]string{"glb": p.glb, "pool": p.glbPool}, random: map[string]evidenceRandom{"id": {p.glbGroup, ""}}},
		{label: "vlb.lb.get", allow: evidenceAllowMessage, product: routes.ProductVLB, version: "v2", parts: []string{"{project}", "loadBalancers", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": lbRandom}},
		{label: "vlb.listener.get/lb-missing", allow: evidenceAllowMessage, product: routes.ProductVLB, version: "v2", parts: []string{"{project}", "loadBalancers", "{lb}", "listeners", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"lb": lbRandom, "id": {p.lbListener, "lis-"}}},
		{label: "vlb.listener.get/lb-present", allow: evidenceAllowMessage, product: routes.ProductVLB, version: "v2", parts: []string{"{project}", "loadBalancers", "{lb}", "listeners", "{id}"}, primary: "id",
			real: map[string]string{"lb": p.lb}, random: map[string]evidenceRandom{"id": {p.lbListener, "lis-"}}},
		{label: "vlb.pool.get/lb-missing", allow: evidenceAllowMessage, product: routes.ProductVLB, version: "v2", parts: []string{"{project}", "loadBalancers", "{lb}", "pools", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"lb": lbRandom, "id": {p.lbPool, "pool-"}}},
		{label: "vlb.pool.get/lb-present", allow: evidenceAllowMessage, product: routes.ProductVLB, version: "v2", parts: []string{"{project}", "loadBalancers", "{lb}", "pools", "{id}"}, primary: "id",
			real: map[string]string{"lb": p.lb}, random: map[string]evidenceRandom{"id": {p.lbPool, "pool-"}}},
		{label: "monitor.synthetic.quota.get", allow: evidenceAllowQuota, product: routes.ProductMonitor, parts: []string{"billing-api", "v1", "synthetic", "quota"}},
		{label: "monitor.synthetic.detail.get", allow: evidenceAllowDetail, product: routes.ProductMonitor, parts: []string{"billing-api", "v2", "synthetic", "{id}", "quota-detail"}, primary: "id",
			random: map[string]evidenceRandom{"id": {"", ""}}},
		{label: "iam.serviceaccount.get", allow: evidenceAllowSA, product: routes.ProductDashboard, version: "accounts-api/v1", parts: []string{"service-accounts", "{id}"}, primary: "id",
			random: map[string]evidenceRandom{"id": {p.serviceAccount, ""}}},
	}
}

func (s evidenceSpec) build(endpoints routes.Endpoints, project string) (evidenceRoute, bool) {
	values := map[string]string{"project": project}
	var probes []string
	var target, prefix string
	for token, value := range s.real {
		if value == "" {
			return evidenceRoute{Label: s.label, Template: strings.Join(s.parts, "/")}, false
		}
		values[token] = value
	}
	for token, random := range s.random {
		id, source := evidenceRandomID(random.exemplar, random.fallback)
		values[token] = id
		probes = append(probes, id)
		if token == s.primary {
			target, prefix = id, source
		}
	}
	parts := make([]string, len(s.parts))
	for i, part := range s.parts {
		parts[i] = part
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			value, ok := values[strings.Trim(part, "{}")]
			if !ok || value == "" {
				return evidenceRoute{Label: s.label, Template: strings.Join(s.parts, "/")}, false
			}
			parts[i] = value
		}
	}
	route := routes.Route{Product: s.product, Version: s.version, Parts: parts}
	template := strings.Trim(s.version+"/"+strings.Join(s.parts, "/"), "/")
	return evidenceRoute{
		Label:       s.label,
		Template:    template,
		URL:         routes.URL(endpoints, route),
		Prefix:      prefix,
		TargetID:    target,
		Probes:      probes,
		Speculative: s.speculative,
		Allow:       s.allow,
	}, true
}

func evidenceOptions(next http.RoundTripper, cacheDir string) (*evidenceGuard, []vngcloud.LoadOption) {
	guard := &evidenceGuard{next: next}
	opts := []vngcloud.LoadOption{vngcloud.WithRegion(evidenceRegion), vngcloud.WithRetry(0, 0), vngcloud.WithTransport(guard)}
	if cacheDir != "" {
		opts = append(opts, vngcloud.WithTokenCache(cacheDir))
	}
	return guard, opts
}

type evidenceEndpoints struct {
	client *core.Client
	vnet   string
}

func (e evidenceEndpoints) Endpoint(product routes.Product) string {
	if product == routes.ProductVNet {
		return e.vnet
	}
	return e.client.Endpoint(product)
}

func TestLiveEvidence404(t *testing.T) {
	if os.Getenv("VNGCLOUD_LIVE_EVIDENCE") != "1" {
		t.Skip("set VNGCLOUD_LIVE_EVIDENCE=1 and VNGCLOUD_EVIDENCE_OUT=<file in a 0700 directory> to run the read-only 404 evidence probe")
	}
	out, err := evidenceOpenOutput(os.Getenv("VNGCLOUD_EVIDENCE_OUT"))
	if err != nil {
		t.Fatal(err)
	}
	written := false
	defer func() { out.Close(written) }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	scopeCtx, scope := transport.WithCredentialScope(ctx)
	credentials := func() ([]string, error) {
		var values []string
		var failure error
		scope.WithFinalSnapshot(func(observed, redactions []string, _ bool, err error) {
			values = append(append(values, observed...), redactions...)
			failure = err
		})
		return values, failure
	}

	cacheDir := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cacheDir = filepath.Join(home, ".vngcloud", "cache")
	}
	realTransport := http.DefaultTransport
	http.DefaultTransport = evidenceRefuse{}
	t.Cleanup(func() { http.DefaultTransport = realTransport })
	_, options := evidenceOptions(evidenceTransport(realTransport), cacheDir)
	cfg, err := vngcloud.LoadConfig(ctx, options...)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	client := core.ClientOf(cfg)
	if client.Region() != evidenceRegion {
		t.Fatal("the evidence probe runs in hcm-3 only")
	}
	if err := cfg.Authenticate(scopeCtx); err != nil {
		t.Fatal("the token cache is empty or stale and this probe never logs in; run any CLI read once, then retry")
	}
	project, err := client.RequireProjectID(scopeCtx)
	if err != nil || core.CheckPathID("evidence", "project", project) != nil {
		t.Fatal("project could not be resolved from the profile")
	}

	parents := evidenceDiscover(ctx, cfg)
	known := append(parents.known(), evidenceCores([]string{project})...)
	endpoints := evidenceEndpoints{client: client, vnet: evidenceVNetOrigin}

	var report strings.Builder
	report.WriteString("# 404 evidence, region " + evidenceRegion + ", GET only\n")
	report.WriteString("parents: " + parents.summary() + "\n\n")
	for _, spec := range parents.specs() {
		route, ok := spec.build(endpoints, project)
		var result evidenceResult
		if !ok {
			result = evidenceResult{Route: route, Note: "skipped: no existing parent or scope for this variant"}
		} else {
			known = append(known, evidenceCores(route.Probes)...)
			probeCtx, probeCancel := context.WithTimeout(scopeCtx, 30*time.Second)
			result = probeEvidence(probeCtx, client, route, credentials)
			probeCancel()
		}
		if result.Note != "" {
			t.Logf("%s %s", result.Route.Label, result.Note)
		} else {
			t.Logf("%s %d", result.Route.Label, result.Status)
		}
		report.WriteString(result.String() + "\n")
	}

	final, err := credentials()
	if err != nil || evidenceLeaks(final, report.String()) || evidenceContains(report.String(), known) {
		t.Fatal("evidence withheld: credential or ID screen failed")
	}
	if _, err := out.file.WriteString(report.String()); err != nil {
		t.Fatal("cannot write the evidence file")
	}
	written = true
}

var evidenceUUIDAny = regexp.MustCompile(`(?i)` + evidenceUUIDPart)

func evidenceCores(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id == "" {
			continue
		}
		out = append(out, id)
		if match := evidenceUUIDAny.FindString(id); match != "" && match != id {
			out = append(out, match)
		}
	}
	return out
}

type evidenceFakeServer struct {
	t       *testing.T
	mu      sync.Mutex
	seen    []string
	methods []string
}

func (f *evidenceFakeServer) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.methods = append(f.methods, req.Method)
	f.seen = append(f.seen, req.URL.Host+req.URL.Path+"?"+req.URL.RawQuery)
	f.mu.Unlock()
	if req.Header.Get("Cookie") != "" {
		f.t.Errorf("cookie sent to %s", req.URL.Host)
	}
	header := http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"session=abc"}}
	return &http.Response{StatusCode: http.StatusInternalServerError, Header: header, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
}

func TestEvidenceDiscoveryIsGetOnlyCookieFreeAndWithoutRetries(t *testing.T) {
	fake := &evidenceFakeServer{t: t}
	guard, options := evidenceOptions(fake, "")
	options = append(options, vngcloud.WithStaticToken("static-token-1"), vngcloud.WithProjectID("project-1"))
	cfg, err := vngcloud.NewConfig(options...)
	if err != nil {
		t.Fatal(err)
	}
	parents := evidenceDiscover(context.Background(), cfg)
	if parents != (evidenceParents{}) {
		t.Fatalf("failed reads produced parents: %s", parents.summary())
	}
	if len(fake.seen) < 10 {
		t.Fatalf("discovery sent only %d requests", len(fake.seen))
	}
	for _, method := range fake.methods {
		if method != http.MethodGet {
			t.Fatalf("discovery sent %s", method)
		}
	}
	unique := map[string]bool{}
	for _, url := range fake.seen {
		if unique[url] {
			t.Fatalf("request repeated, so retries are on: %s", url)
		}
		unique[url] = true
	}
	if len(guard.methods) != len(fake.seen) || guard.cookies != 0 {
		t.Fatalf("guard saw %d of %d requests, %d cookies", len(guard.methods), len(fake.seen), guard.cookies)
	}
}

func TestEvidenceUnsafeParentIDsAreDropped(t *testing.T) {
	items := []string{".."}
	for _, bad := range []string{"..", "a/b", "a?b", "", "%2e%2e"} {
		items[0] = bad
		if got := evidenceFirstID(items, nil, func(s string) string { return s }); got != "" {
			t.Fatalf("%q kept as %q", bad, got)
		}
	}
	if got := evidenceFirstID([]string{"net-1"}, nil, func(s string) string { return s }); got != "net-1" {
		t.Fatalf("valid ID dropped: %q", got)
	}
}

func TestEvidence404SpecsBuildReadOnlyRoutes(t *testing.T) {
	const real = "11111111-2222-4333-8444-555555555555"
	full := evidenceParents{vpc: "net-" + real, subnet: "sub-" + real, routeTable: "rt-" + real, server: "ins-" + real, volume: "vol-" + real, sshKey: real,
		lb: "lb-" + real, lbListener: "lis-" + real, lbPool: "pool-" + real, glb: "glb-" + real, glbPool: "pool-" + real, glbListener: "lis-" + real, glbGroup: real,
		cluster: "k8s-" + real, databaseInstance: real, serviceAccount: real, nat: "nat-" + real, zone: "zone-" + real}
	endpoints := evidenceFixedEndpoint{base: "https://example.test/"}
	seen := map[string]bool{}
	for _, spec := range full.specs() {
		if seen[spec.label] {
			t.Fatalf("duplicate label %s", spec.label)
		}
		seen[spec.label] = true
		route, ok := spec.build(endpoints, "project-1")
		if !ok || !strings.HasPrefix(route.URL, "https://example.test/") || strings.ContainsAny(route.URL, "{}") {
			t.Fatalf("%s did not build: %s", spec.label, route.URL)
		}
		if strings.Contains(route.Template, real) || !strings.Contains(route.Template, "{") && spec.primary != "" {
			t.Fatalf("%s template carries an ID: %s", spec.label, route.Template)
		}
		for _, probe := range route.Probes {
			if !strings.Contains(route.URL, probe) || strings.Contains(probe, real) {
				t.Fatalf("%s probe is not fresh: %s", spec.label, probe)
			}
		}
	}
	if len(seen) < 25 {
		t.Fatalf("only %d routes", len(seen))
	}
	for _, spec := range (evidenceParents{}).specs() {
		_, ok := spec.build(endpoints, "project-1")
		wantSkipped := strings.Contains(spec.label, "present") || strings.HasSuffix(spec.label, "pool-missing") || spec.label == "network.nat.get" || spec.label == "network.endpoint.get"
		if ok == wantSkipped {
			t.Fatalf("%s skipped = %t without parents", spec.label, !ok)
		}
	}
}
