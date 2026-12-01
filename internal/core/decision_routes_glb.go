package core

import (
	"maps"
	"mime"
	"net/http"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// DecisionGLBGet identifies the global load balancer detail read.
	DecisionGLBGet transport.DecisionRouteID = "glb.lb.get"
	// DecisionGLBPoolList identifies the pool list read.
	DecisionGLBPoolList transport.DecisionRouteID = "glb.pool.list"
	// DecisionGLBPoolGet identifies the pool detail read.
	DecisionGLBPoolGet transport.DecisionRouteID = "glb.pool.get"
	// DecisionGLBGroupList identifies the pool member group list read.
	DecisionGLBGroupList transport.DecisionRouteID = "glb.group.list"
	// DecisionGLBListenerList identifies the listener list read.
	DecisionGLBListenerList transport.DecisionRouteID = "glb.listener.list"
	// DecisionGLBListenerGet identifies the listener detail read.
	DecisionGLBListenerGet transport.DecisionRouteID = "glb.listener.get"

	// DecisionGLBDelete identifies the global load balancer deletion.
	DecisionGLBDelete transport.DecisionRouteID = "glb.lb.delete"
	// DecisionGLBPoolDelete identifies the pool deletion.
	DecisionGLBPoolDelete transport.DecisionRouteID = "glb.pool.delete"
	// DecisionGLBListenerDelete identifies the listener deletion.
	DecisionGLBListenerDelete transport.DecisionRouteID = "glb.listener.delete"

	// GLBParentAbsenceRule names the absence rule of the global load balancer detail read.
	GLBParentAbsenceRule = "glb.lb.absent"

	glbParentAbsentCode = "global_load_balancer_not_found"
	glbAbsenceBodyLimit = 4 << 10
)

func glbDecisionRoutes(region string) map[transport.DecisionRouteID]transport.DecisionRoute {
	defaults := endpoints.ResolveIAMUser(region, endpoints.Overrides{})
	callerProbe := []transport.ProbeKind{transport.CallerProbe}
	match := func(id transport.DecisionRouteID, method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			path, ok := routes.GLBDecisionPath(string(id), target.ParentIDs, target.ResourceID)
			return ok && defaults.GLB != "" && target.Product == routes.ProductGLB && target.Region == region && matchDecisionURL(req, method, defaults.GLB+path)
		}
	}
	row := func(id transport.DecisionRouteID) transport.DecisionRoute {
		return transport.DecisionRoute{Match: match(id, http.MethodGet), Policy: transport.VerifyPrincipal, Probes: callerProbe}
	}
	remove := func(id transport.DecisionRouteID) transport.DecisionRoute {
		return transport.DecisionRoute{Match: match(id, http.MethodDelete), Policy: transport.VerifyPrincipal, Probes: callerProbe, NeedsGuard: true, Once: true, OpaqueSuccess: []int{http.StatusOK, http.StatusAccepted}}
	}
	parent := row(DecisionGLBGet)
	parent.Absence = &transport.AbsenceRule{Name: GLBParentAbsenceRule, Match: glbParentAbsence}
	rows := map[transport.DecisionRouteID]transport.DecisionRoute{DecisionGLBGet: parent}
	for _, id := range []transport.DecisionRouteID{DecisionGLBDelete, DecisionGLBPoolDelete, DecisionGLBListenerDelete} {
		rows[id] = remove(id)
	}
	for _, id := range []transport.DecisionRouteID{DecisionGLBPoolList, DecisionGLBPoolGet, DecisionGLBGroupList, DecisionGLBListenerList, DecisionGLBListenerGet} {
		rows[id] = row(id)
	}
	return rows
}

func addGLBDecisionRoutes(table map[transport.DecisionRouteID]transport.DecisionRoute, region string) {
	maps.Copy(table, glbDecisionRoutes(region))
}

func glbParentAbsence(status int, contentType string, body []byte, _ transport.DecisionTarget) transport.AbsenceMatch {
	if status != http.StatusNotFound {
		return transport.NoAbsence
	}
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil || media != "application/json" || len(body) == 0 || len(body) > glbAbsenceBodyLimit {
		return transport.AbsenceCandidate
	}
	var envelope struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	schema := jsonresponse.ExactSchema{Required: []string{"code", "error"}}
	if jsonresponse.DecodeExact(body, &envelope, schema) != nil || envelope.Code != glbParentAbsentCode {
		return transport.AbsenceCandidate
	}
	return transport.Absent
}
