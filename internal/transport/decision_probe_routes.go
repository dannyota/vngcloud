package transport

import (
	"net/http"
	"net/url"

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
	case "vserver.projects.get", "vserver.volume.get", "vserver.volume.delete":
		product, project = routes.ProductVServer, true
	case "monitor.synthetic.get", "monitor.synthetic.delete":
		product = routes.ProductMonitor
	case "vks.cluster.get", "vks.cluster.delete":
		product = routes.ProductVKS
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
	case "vserver.volume.get", "vserver.volume.delete":
		if target.Project.Product != routes.ProductVServer || target.Project.Region != target.Region || target.Project.ID == "" || target.ResourceID == "" {
			return false
		}
		expected = defaults.VServer + "v2/" + url.PathEscape(target.Project.ID) + "/volumes/" + url.PathEscape(target.ResourceID)
		if route == "vserver.volume.delete" {
			method = http.MethodDelete
		}
	case "monitor.synthetic.get", "monitor.synthetic.delete":
		if target.ResourceID != "" {
			return false
		}
		expected = defaults.Monitor + "billing-api/v1/synthetic/quota"
		if route == "monitor.synthetic.delete" {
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
	}
	want, err := url.Parse(expected)
	return err == nil && actual.Method == method && actual.URL.Scheme == want.Scheme && actual.URL.Host == want.Host && actual.Host == want.Host && actual.URL.User == nil && actual.URL.Fragment == "" && actual.URL.EscapedPath() == want.EscapedPath() && actual.URL.RawQuery == "" && !actual.URL.ForceQuery
}
