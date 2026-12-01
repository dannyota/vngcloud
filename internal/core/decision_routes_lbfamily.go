package core

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// DecisionLoadBalancerGet identifies the load balancer detail read.
	DecisionLoadBalancerGet transport.DecisionRouteID = "vlb.lb.get"
	// DecisionListenerGet identifies the listener detail read.
	DecisionListenerGet transport.DecisionRouteID = "vlb.listener.get"
	// DecisionPoolGet identifies the pool detail read.
	DecisionPoolGet transport.DecisionRouteID = "vlb.pool.get"
	// DecisionListenerList identifies the load balancer's listener list read.
	DecisionListenerList transport.DecisionRouteID = "vlb.listener.list"
	// DecisionPoolList identifies the load balancer's pool list read.
	DecisionPoolList transport.DecisionRouteID = "vlb.pool.list"
	// DecisionLoadBalancerDelete identifies the load balancer deletion.
	DecisionLoadBalancerDelete transport.DecisionRouteID = "vlb.lb.delete"
	// DecisionListenerDelete identifies the listener deletion.
	DecisionListenerDelete transport.DecisionRouteID = "vlb.listener.delete"
	// DecisionPoolDelete identifies the pool deletion.
	DecisionPoolDelete transport.DecisionRouteID = "vlb.pool.delete"
	// DecisionDatabaseInstanceDelete identifies the database instance deletion.
	DecisionDatabaseInstanceDelete transport.DecisionRouteID = "vdb.instance.delete"
	// DecisionDatabaseInstanceGet identifies the database instance detail read.
	DecisionDatabaseInstanceGet transport.DecisionRouteID = "vdb.instance.get"
)

// MaxChildRows bounds the rows read from a load balancer child list.
const MaxChildRows = 1000

const (
	// AbsenceLoadBalancer names the load balancer absence rule.
	AbsenceLoadBalancer = "vlb.lb.absent"
	// AbsenceCluster names the VKS cluster absence rule.
	AbsenceCluster = "vks.cluster.absent"
	// RefusalListener names the listener deletion refusal rule.
	RefusalListener = "vlb.listener.refusal"
	// RefusalPool names the pool deletion refusal rule.
	RefusalPool = "vlb.pool.refusal"
	// AbsenceDatabaseInstance names the database instance absence rule.
	AbsenceDatabaseInstance = "vdb.instance.absent"
)

func lbFamilyDecisionRoutes(region string, defaults endpoints.Set, projectProbes, callerProbe []transport.ProbeKind) map[transport.DecisionRouteID]transport.DecisionRoute {
	loadBalancerOf := func(target transport.DecisionTarget, parents int) (string, bool) {
		project := target.Project
		if target.Product != routes.ProductVLB || target.Region != region || target.ResourceID == "" || len(target.ParentIDs) != parents || project.Product != routes.ProductVServer || project.Region != region || project.ID == "" {
			return "", false
		}
		if parents == 1 {
			return target.ParentIDs[0], true
		}
		return target.ResourceID, true
	}
	loadBalancer := func(method, child string, parents int) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			lb, ok := loadBalancerOf(target, parents)
			if !ok {
				return false
			}
			raw := defaults.VLB + "v2/" + url.PathEscape(target.Project.ID) + "/loadBalancers/" + url.PathEscape(lb)
			if child != "" {
				raw += "/" + child
			}
			return matchDecisionURL(req, method, raw)
		}
	}
	readOf := func(child string) func(transport.DecisionTarget, *http.Request) bool {
		whole, scoped := loadBalancer(http.MethodGet, child, 0), loadBalancer(http.MethodGet, child, 1)
		return func(target transport.DecisionTarget, req *http.Request) bool {
			return whole(target, req) || scoped(target, req)
		}
	}
	member := func(method, child string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			lb, ok := loadBalancerOf(target, 1)
			if !ok {
				return false
			}
			return matchDecisionURL(req, method, defaults.VLB+"v2/"+url.PathEscape(target.Project.ID)+"/loadBalancers/"+url.PathEscape(lb)+"/"+child+"/"+url.PathEscape(target.ResourceID))
		}
	}
	instanceDelete := func(target transport.DecisionTarget, req *http.Request) bool {
		if defaults.Database == "" || target.Product != routes.ProductDatabase || target.Region != region || target.ResourceID == "" || len(target.ParentIDs) != 0 || req == nil || req.URL == nil || req.Method != http.MethodPost || req.Host == "" {
			return false
		}
		expected, err := url.Parse(defaults.Database + "vdb-relational/v1/database-instances/" + url.PathEscape(target.ResourceID) + "/delete")
		return err == nil && req.URL.Scheme == expected.Scheme && req.URL.Host == expected.Host && req.Host == expected.Host && req.URL.User == nil && req.URL.Fragment == "" && req.URL.EscapedPath() == expected.EscapedPath() && req.URL.RawQuery == "" && !req.URL.ForceQuery
	}
	listenerRefusal := &transport.RefusalRule{Name: RefusalListener, Match: loadBalancerChildRefusal("listener")}
	poolRefusal := &transport.RefusalRule{Name: RefusalPool, Match: loadBalancerChildRefusal("pool")}
	ok2xx := make([]int, 100)
	for i := range ok2xx {
		ok2xx[i] = 200 + i
	}
	instance := func(target transport.DecisionTarget, req *http.Request) bool {
		return defaults.Database != "" && target.Product == routes.ProductDatabase && target.Region == region && target.ResourceID != "" && len(target.ParentIDs) == 0 && matchDecisionURL(req, http.MethodGet, defaults.Database+"vdb-relational/v1/database-instances/id/"+url.PathEscape(target.ResourceID))
	}
	return map[transport.DecisionRouteID]transport.DecisionRoute{
		DecisionLoadBalancerGet:        {Match: readOf(""), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, Absence: &transport.AbsenceRule{Name: AbsenceLoadBalancer, Match: loadBalancerAbsence}},
		DecisionListenerGet:            {Match: member(http.MethodGet, "listeners"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes},
		DecisionPoolGet:                {Match: member(http.MethodGet, "pools"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes},
		DecisionListenerList:           {Match: readOf("listeners"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, MaxPages: 1, MaxRows: MaxChildRows},
		DecisionPoolList:               {Match: readOf("pools"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, MaxPages: 1, MaxRows: MaxChildRows},
		DecisionLoadBalancerDelete:     {Match: loadBalancer(http.MethodDelete, "", 0), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, NeedsGuard: true, Idempotent: true, OpaqueSuccess: []int{http.StatusOK, http.StatusAccepted}},
		DecisionListenerDelete:         {Refusal: listenerRefusal, Match: member(http.MethodDelete, "listeners"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, NeedsGuard: true, Idempotent: true, OpaqueSuccess: []int{http.StatusOK, http.StatusAccepted}},
		DecisionPoolDelete:             {Refusal: poolRefusal, Match: member(http.MethodDelete, "pools"), Policy: transport.VerifyPrincipal, ProjectNamespace: routes.ProductVServer, Probes: projectProbes, NeedsGuard: true, Idempotent: true, OpaqueSuccess: []int{http.StatusOK, http.StatusAccepted}},
		DecisionDatabaseInstanceDelete: {Match: instanceDelete, Policy: transport.VerifyPrincipal, Probes: callerProbe, NeedsGuard: true, Once: true, EmptySuccess: ok2xx},
		DecisionDatabaseInstanceGet:    {Match: instance, Policy: transport.VerifyPrincipal, Probes: callerProbe, Absence: &transport.AbsenceRule{Name: AbsenceDatabaseInstance, Match: databaseInstanceAbsence}},
	}
}

func clusterAbsence(status int, contentType string, body []byte, _ transport.DecisionTarget) transport.AbsenceMatch {
	if status != http.StatusNotFound {
		return transport.NoAbsence
	}
	if contentType != "" || len(body) != 0 {
		return transport.AbsenceCandidate
	}
	return transport.Absent
}

type databaseAbsenceBody struct {
	Code    int                  `json:"code"`
	Message string               `json:"message"`
	Errors  []map[string]*string `json:"errors"`
}

var databaseAbsenceSchema = jsonresponse.ExactSchema{
	Required: []string{"code", "message", "errors"},
	Fields:   map[string]jsonresponse.ExactSchema{"errors": {}},
}

var databaseAbsenceItemKeys = []string{"message", "fieldError", "typeError", "action", "request"}

func databaseInstanceAbsence(status int, contentType string, body []byte, _ transport.DecisionTarget) transport.AbsenceMatch {
	if status != http.StatusNotFound {
		return transport.NoAbsence
	}
	mediaType, _, _ := strings.Cut(contentType, ";")
	if len(body) == 0 || len(body) > 1024 || !strings.EqualFold(strings.TrimSpace(mediaType), "application/json") {
		return transport.AbsenceCandidate
	}
	var parsed databaseAbsenceBody
	if jsonresponse.DecodeExact(body, &parsed, databaseAbsenceSchema) != nil || parsed.Code != http.StatusNotFound || parsed.Message != "not_found" || len(parsed.Errors) != 1 {
		return transport.AbsenceCandidate
	}
	item := parsed.Errors[0]
	if len(item) != len(databaseAbsenceItemKeys) {
		return transport.AbsenceCandidate
	}
	for _, key := range databaseAbsenceItemKeys {
		if _, ok := item[key]; !ok {
			return transport.AbsenceCandidate
		}
	}
	if item["message"] == nil || *item["message"] != "Resource not found" || item["action"] != nil || item["request"] != nil || shortFalse(item["fieldError"]) || shortFalse(item["typeError"]) {
		return transport.AbsenceCandidate
	}
	return transport.Absent
}

func shortFalse(value *string) bool { return value != nil && len(*value) > 128 }

func loadBalancerChildRefusal(kind string) func(int, string, []byte, transport.DecisionTarget) transport.RefusalClass {
	return func(status int, _ string, body []byte, target transport.DecisionTarget) transport.RefusalClass {
		if status != http.StatusBadRequest && status != http.StatusConflict || len(body) == 0 || len(body) > 4096 || len(target.ParentIDs) != 1 || target.ResourceID == "" {
			return transport.NoRefusal
		}
		var reply struct {
			Message string `json:"message"`
		}
		if jsonresponse.DecodeExact(body, &reply, jsonresponse.ExactSchema{Required: []string{"message"}}) != nil {
			return transport.NoRefusal
		}
		message := strings.ToLower(strings.TrimSpace(reply.Message))
		if strings.Contains(message, "is used in listener") {
			return transport.InUse
		}
		parent := regexp.QuoteMeta(strings.ToLower(target.ParentIDs[0]))
		child := regexp.QuoteMeta(strings.ToLower(target.ResourceID))
		pattern := `^load balancer id ` + parent + ` is (not ready|updating|creating|deleting)$`
		switch kind {
		case "listener":
			pattern = `^(load balancer id ` + parent + ` is (not ready|updating|creating|deleting)|listener id ` + child + ` is not ready)$`
		case "pool":
			pattern = `^(load balancer id ` + parent + ` is (not ready|updating|creating|deleting)|pool id ` + child + ` is updating)$`
		}
		if regexp.MustCompile(pattern).MatchString(message) {
			return transport.Busy
		}
		return transport.NoRefusal
	}
}

func loadBalancerAbsence(status int, contentType string, body []byte, target transport.DecisionTarget) transport.AbsenceMatch {
	if len(target.ParentIDs) == 1 {
		target.ResourceID = target.ParentIDs[0]
	}
	return transport.MessageIDAbsence(status, contentType, body, target)
}
