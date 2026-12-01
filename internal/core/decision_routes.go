package core

import (
	"net/http"
	"net/url"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// DecisionProjects identifies the project inventory read.
	DecisionProjects transport.DecisionRouteID = "vserver.projects.get"
	// DecisionServerGet identifies the server detail read.
	DecisionServerGet transport.DecisionRouteID = "vserver.server.get"
	// DecisionServerDelete identifies the server deletion.
	DecisionServerDelete transport.DecisionRouteID = "vserver.server.delete"
	// DecisionVolumeGet identifies the volume detail read.
	DecisionVolumeGet transport.DecisionRouteID = "vserver.volume.get"
	// DecisionVolumeDelete identifies the volume deletion.
	DecisionVolumeDelete transport.DecisionRouteID = "vserver.volume.delete"
	// DecisionClusterGet identifies the VKS cluster detail read.
	DecisionClusterGet transport.DecisionRouteID = "vks.cluster.get"
	// DecisionClusterDelete identifies the VKS cluster deletion.
	DecisionClusterDelete transport.DecisionRouteID = "vks.cluster.delete"
)

func decisionRoutes(region string) map[transport.DecisionRouteID]transport.DecisionRoute {
	defaults := endpoints.ResolveIAMUser(region, endpoints.Overrides{})
	projectProbes := []transport.ProbeKind{transport.CallerProbe, transport.ProjectProbe}
	callerProbe := []transport.ProbeKind{transport.CallerProbe}
	volume := func(method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			if target.Product != routes.ProductVServer || target.Region != region || target.ResourceID == "" || target.Project.Product != routes.ProductVServer || target.Project.Region != region || target.Project.ID == "" {
				return false
			}
			return matchDecisionURL(req, method, defaults.VServer+"v2/"+url.PathEscape(target.Project.ID)+"/volumes/"+url.PathEscape(target.ResourceID))
		}
	}
	server := func(method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			if target.Product != routes.ProductVServer || target.Region != region || target.ResourceID == "" || target.Project.Product != routes.ProductVServer || target.Project.Region != region || target.Project.ID == "" || req == nil {
				return false
			}
			copy := *req
			if method == http.MethodDelete {
				copy.ContentLength = 0
			}
			return matchDecisionURL(&copy, method, defaults.VServer+"v2/"+url.PathEscape(target.Project.ID)+"/servers/"+url.PathEscape(target.ResourceID))
		}
	}
	absence := &transport.AbsenceRule{Name: VServerMessageAbsence, Match: transport.MessageIDAbsence}
	projects := func(target transport.DecisionTarget, req *http.Request) bool {
		return target.Product == routes.ProductVServer && target.Region == region && matchDecisionURL(req, http.MethodGet, defaults.VServer+"v1/projects")
	}
	cluster := func(method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			return defaults.VKS != "" && target.Product == routes.ProductVKS && target.Region == region && target.ResourceID != "" && matchDecisionURL(req, method, defaults.VKS+"v1/clusters/"+url.PathEscape(target.ResourceID))
		}
	}
	table := map[transport.DecisionRouteID]transport.DecisionRoute{
		DecisionProjects:      {Match: projects, Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes},
		DecisionServerGet:     {Match: server(http.MethodGet), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, Absence: absence},
		DecisionServerDelete:  {Match: server(http.MethodDelete), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, NeedsGuard: true, OpaqueSuccess: []int{http.StatusAccepted}},
		DecisionVolumeGet:     {Match: volume(http.MethodGet), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, Absence: absence},
		DecisionVolumeDelete:  {Match: volume(http.MethodDelete), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, NeedsGuard: true, OpaqueSuccess: []int{http.StatusAccepted}},
		DecisionClusterGet:    {Match: cluster(http.MethodGet), Policy: transport.SameCredential, Probes: callerProbe, Absence: &transport.AbsenceRule{Name: AbsenceCluster, Match: clusterAbsence}},
		DecisionClusterDelete: {Match: cluster(http.MethodDelete), Policy: transport.SameCredential, Probes: callerProbe, NeedsGuard: true, Once: true, EmptySuccess: []int{http.StatusOK, http.StatusAccepted}},
	}
	addNetworkDecisionRoutes(table, region, defaults.VServer)
	addGLBDecisionRoutes(table, region)
	addMonitorDecisionRoutes(table, region, defaults.Monitor)
	for id, row := range lbFamilyDecisionRoutes(region, defaults, projectProbes, callerProbe) {
		table[id] = row
	}
	return table
}

func matchDecisionURL(req *http.Request, method, raw string) bool {
	if req == nil || req.URL == nil || raw == "" || req.Method != method || req.ContentLength != 0 {
		return false
	}
	expected, err := url.Parse(raw)
	return err == nil && expected.Scheme != "" && expected.Host != "" && req.URL.Scheme == expected.Scheme && req.URL.Host == expected.Host && req.Host == expected.Host && req.URL.User == nil && req.URL.Fragment == "" && req.URL.EscapedPath() == expected.EscapedPath() && req.URL.RawQuery == "" && !req.URL.ForceQuery
}
