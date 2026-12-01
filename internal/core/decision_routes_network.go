package core

import (
	"net/http"
	"net/url"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// DecisionVPCGet identifies the VPC detail read.
	DecisionVPCGet transport.DecisionRouteID = "vserver.vpc.get"
	// DecisionVPCDelete identifies the VPC deletion.
	DecisionVPCDelete transport.DecisionRouteID = "vserver.vpc.delete"
	// DecisionRouteTableGet identifies the route table detail read.
	DecisionRouteTableGet transport.DecisionRouteID = "vserver.routetable.get"
	// DecisionRouteTableDelete identifies the route table deletion.
	DecisionRouteTableDelete transport.DecisionRouteID = "vserver.routetable.delete"
)

// VPCDeleteRefusal names the rule for the VPC delete refusal because a subnet remains.
const VPCDeleteRefusal = "vserver.vpc.contains-subnet"

func vpcContainsSubnetRefusal(status int, _ string, body []byte, _ transport.DecisionTarget) transport.RefusalClass {
	if status != http.StatusBadRequest || len(body) > 4096 {
		return transport.NoRefusal
	}
	var response struct {
		Message string `json:"message"`
	}
	if jsonresponse.DecodeExact(body, &response, jsonresponse.ExactSchema{Required: []string{"message"}}) != nil {
		return transport.NoRefusal
	}
	if strings.Contains(strings.ToLower(response.Message), "contains the subnet") {
		return transport.InUse
	}
	return transport.NoRefusal
}

func addNetworkDecisionRoutes(table map[transport.DecisionRouteID]transport.DecisionRoute, region, vserver string) {
	item := func(collection, method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			if target.Product != routes.ProductVServer || target.Region != region || target.ResourceID == "" || len(target.ParentIDs) != 0 || target.Project.Product != routes.ProductVServer || target.Project.Region != region || target.Project.ID == "" {
				return false
			}
			return matchDecisionURL(req, method, vserver+"v2/"+url.PathEscape(target.Project.ID)+"/"+collection+"/"+url.PathEscape(target.ResourceID))
		}
	}
	probes := []transport.ProbeKind{transport.CallerProbe, transport.ProjectProbe}
	absence := &transport.AbsenceRule{Name: VServerMessageAbsence, Match: transport.MessageIDAbsence}
	refusal := &transport.RefusalRule{Name: VPCDeleteRefusal, Match: vpcContainsSubnetRefusal}
	table[DecisionVPCGet] = transport.DecisionRoute{Match: item("networks", http.MethodGet), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: probes, Absence: absence}
	table[DecisionVPCDelete] = transport.DecisionRoute{Match: item("networks", http.MethodDelete), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: probes, NeedsGuard: true, OpaqueSuccess: []int{http.StatusOK}, Refusal: refusal}
	table[DecisionRouteTableGet] = transport.DecisionRoute{Match: item("route-table", http.MethodGet), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: probes, Absence: absence}
	table[DecisionRouteTableDelete] = transport.DecisionRoute{Match: item("route-table", http.MethodDelete), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: probes, NeedsGuard: true, OpaqueSuccess: []int{http.StatusAccepted}}
}
