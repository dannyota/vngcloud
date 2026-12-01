package transport

import (
	"net/http"
	"net/url"
	"strings"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
)

func decisionProbeURL(route DecisionRouteID, target DecisionTarget, kind ProbeKind) (string, bool) {
	if !endpoints.ValidRegion(target.Region) {
		return "", false
	}
	var product routes.Product
	project := false
	switch route {
	case "vserver.projects.get", "vserver.server.get", "vserver.server.delete", "vserver.volume.get", "vserver.volume.delete", "vserver.vpc.get", "vserver.routetable.get", "vserver.vpc.delete", "vserver.routetable.delete":
		product, project = routes.ProductVServer, true
	case "vlb.lb.get", "vlb.listener.get", "vlb.pool.get", "vlb.listener.list", "vlb.pool.list", "vlb.lb.delete", "vlb.listener.delete", "vlb.pool.delete":
		product, project = routes.ProductVLB, true
	case "vdb.instance.get", "vdb.instance.delete":
		product = routes.ProductDatabase
	case "monitor.synthetic.get", "monitor.synthetic.delete", "monitor.email.get", "monitor.email.delete", "monitor.sms.get", "monitor.sms.delete":
		product = routes.ProductMonitor
	case "vks.cluster.get", "vks.cluster.delete":
		product = routes.ProductVKS
	case "glb.lb.get", "glb.pool.list", "glb.pool.get", "glb.group.list", "glb.listener.list", "glb.listener.get", "glb.lb.delete", "glb.pool.delete", "glb.listener.delete":
		product = routes.ProductGLB
	default:
		return "", false
	}
	if target.Product != product {
		return "", false
	}
	switch kind {
	case CallerProbe:
		return endpoints.DefaultDashboard + "accounts-api/v1/auth/userinfo", true
	case ProjectProbe:
		if project {
			return endpoints.ResolveIAMUser(target.Region, endpoints.Overrides{}).VServer + "v1/projects", true
		}
	}
	return "", false
}

func decisionProbeResource(route DecisionRouteID, target DecisionTarget, actual *http.Request) bool {
	if actual == nil || actual.URL == nil {
		return false
	}
	if _, ok := decisionProbeURL(route, target, CallerProbe); !ok {
		return false
	}
	defaults := endpoints.ResolveIAMUser(target.Region, endpoints.Overrides{})
	method := http.MethodGet
	var expected string
	switch route {
	case "vserver.projects.get":
		expected = defaults.VServer + "v1/projects"
	case "vserver.server.get", "vserver.server.delete":
		if target.Project.Product != routes.ProductVServer || target.Project.Region != target.Region || target.Project.ID == "" || target.ResourceID == "" {
			return false
		}
		expected = defaults.VServer + "v2/" + url.PathEscape(target.Project.ID) + "/servers/" + url.PathEscape(target.ResourceID)
		if route == "vserver.server.delete" {
			method = http.MethodDelete
		}
	case "vserver.volume.get", "vserver.volume.delete":
		if target.Project.Product != routes.ProductVServer || target.Project.Region != target.Region || target.Project.ID == "" || target.ResourceID == "" {
			return false
		}
		expected = defaults.VServer + "v2/" + url.PathEscape(target.Project.ID) + "/volumes/" + url.PathEscape(target.ResourceID)
		if route == "vserver.volume.delete" {
			method = http.MethodDelete
		}
	case "vserver.vpc.get", "vserver.routetable.get", "vserver.vpc.delete", "vserver.routetable.delete":
		if target.Project.Product != routes.ProductVServer || target.Project.Region != target.Region || target.Project.ID == "" || target.ResourceID == "" {
			return false
		}
		collection := "networks"
		if route == "vserver.routetable.get" || route == "vserver.routetable.delete" {
			collection = "route-table"
		}
		if route == "vserver.vpc.delete" || route == "vserver.routetable.delete" {
			method = http.MethodDelete
		}
		expected = defaults.VServer + "v2/" + url.PathEscape(target.Project.ID) + "/" + collection + "/" + url.PathEscape(target.ResourceID)
	case "vlb.lb.get", "vlb.listener.list", "vlb.pool.list", "vlb.lb.delete", "vlb.listener.get", "vlb.pool.get", "vlb.listener.delete", "vlb.pool.delete":
		if target.Project.Product != routes.ProductVServer || target.Project.Region != target.Region || target.Project.ID == "" || target.ResourceID == "" || len(target.ParentIDs) > 1 {
			return false
		}
		lb, tail := target.ResourceID, ""
		if len(target.ParentIDs) == 1 {
			lb = target.ParentIDs[0]
		}
		switch route {
		case "vlb.listener.list":
			tail = "/listeners"
		case "vlb.pool.list":
			tail = "/pools"
		case "vlb.listener.get", "vlb.listener.delete":
			if len(target.ParentIDs) != 1 {
				return false
			}
			tail = "/listeners/" + url.PathEscape(target.ResourceID)
		case "vlb.pool.get", "vlb.pool.delete":
			if len(target.ParentIDs) != 1 {
				return false
			}
			tail = "/pools/" + url.PathEscape(target.ResourceID)
		case "vlb.lb.delete":
			if len(target.ParentIDs) != 0 {
				return false
			}
		}
		expected = defaults.VLB + "v2/" + url.PathEscape(target.Project.ID) + "/loadBalancers/" + url.PathEscape(lb) + tail
		if strings.HasSuffix(string(route), ".delete") {
			method = http.MethodDelete
		}
	case "vdb.instance.get", "vdb.instance.delete":
		if target.ResourceID == "" || len(target.ParentIDs) != 0 || defaults.Database == "" {
			return false
		}
		expected = defaults.Database + "vdb-relational/v1/database-instances/id/" + url.PathEscape(target.ResourceID)
		if route == "vdb.instance.delete" {
			expected = defaults.Database + "vdb-relational/v1/database-instances/" + url.PathEscape(target.ResourceID) + "/delete"
			method = http.MethodPost
		}
	case "monitor.synthetic.get", "monitor.synthetic.delete", "monitor.email.get", "monitor.email.delete", "monitor.sms.get", "monitor.sms.delete":
		if target.ResourceID != "" {
			return false
		}
		kind := strings.SplitN(string(route), ".", 3)[1]
		expected = defaults.Monitor + "billing-api/v1/" + kind + "/quota"
		if strings.HasSuffix(string(route), ".delete") {
			method = http.MethodDelete
		}
	case "vks.cluster.get", "vks.cluster.delete":
		if target.ResourceID == "" || defaults.VKS == "" {
			return false
		}
		expected = defaults.VKS + "v1/clusters/" + url.PathEscape(target.ResourceID)
		if route == "vks.cluster.delete" {
			method = http.MethodDelete
		}
	case "glb.lb.get", "glb.pool.list", "glb.pool.get", "glb.group.list", "glb.listener.list", "glb.listener.get", "glb.lb.delete", "glb.pool.delete", "glb.listener.delete":
		path, ok := routes.GLBDecisionPath(string(route), target.ParentIDs, target.ResourceID)
		if !ok {
			return false
		}
		expected = defaults.GLB + path
		if strings.HasSuffix(string(route), ".delete") {
			method = http.MethodDelete
		}
	}
	want, err := url.Parse(expected)
	return err == nil && actual.Method == method && actual.URL.Scheme == want.Scheme && actual.URL.Host == want.Host && actual.Host == want.Host && actual.URL.User == nil && actual.URL.Fragment == "" && actual.URL.EscapedPath() == want.EscapedPath() && actual.URL.RawQuery == "" && !actual.URL.ForceQuery
}
