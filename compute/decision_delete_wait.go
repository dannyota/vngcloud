package compute

import (
	"context"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type serverDeleteDecision struct {
	Data struct {
		UUID         string `json:"uuid"`
		Status       string `json:"status"`
		BootVolumeID string `json:"bootVolumeId"`
	} `json:"data"`
}

func (c *Client) readServerDeleteDecision(ctx context.Context, op, projectID, serverID string, lock *transport.TargetLock) (serverDeleteDecision, transport.DecisionEvidence, transport.DecisionRequest, error) {
	region := c.c.Region()
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: region, ResourceID: serverID, Project: transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: projectID}}
	url := c.computeURL("v2", []string{projectID, "servers", serverID}, nil)
	descriptor := transport.DecisionRequest{Route: core.DecisionServerGet, Method: http.MethodGet, URL: url, Target: target, Guard: lock, AbsenceRule: core.VServerMessageAbsence, Schema: jsonresponse.ExactSchema{Required: []string{"data"}, Open: true, Fields: map[string]jsonresponse.ExactSchema{"data": {Required: []string{"uuid"}, Open: true}}}}
	var out serverDeleteDecision
	evidence, err := c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: url, OK: []int{http.StatusOK}, Decision: &descriptor}, &out)
	if err == nil && out.Data.UUID != serverID {
		err = invalidServerResponse(op, http.StatusOK, nil)
	}
	return out, evidence, descriptor, err
}

func (c *Client) volumeAbsentDecision(ctx context.Context, projectID, volumeID string) bool {
	region := c.c.Region()
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: region, ResourceID: volumeID, Project: transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: projectID}}
	url := c.computeURL("v2", []string{projectID, "volumes", volumeID}, nil)
	descriptor := transport.DecisionRequest{Route: core.DecisionVolumeGet, Method: http.MethodGet, URL: url, Target: target, AbsenceRule: core.VServerMessageAbsence, Schema: jsonresponse.ExactSchema{Open: true}}
	var out struct{}
	evidence, _ := c.c.DoDecisionJSON(ctx, transport.Request{Operation: "compute.DeleteServer", Method: http.MethodGet, URL: url, OK: []int{http.StatusOK}, Decision: &descriptor}, &out)
	proof := evidence.Absence()
	return proof != nil && proof.Matches(ctx, descriptor, transport.Absent)
}
