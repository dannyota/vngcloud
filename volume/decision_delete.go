package volume

import (
	"context"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type volumeDecision struct {
	Data struct {
		UUID           string    `json:"uuid"`
		Status         string    `json:"status"`
		ServerID       *string   `json:"serverId"`
		ServerIDList   *[]string `json:"serverIdList"`
		ServerNameList []string  `json:"serverNameList"`
	} `json:"data"`
}

func (c *Client) readVolumeDecision(ctx context.Context, op, volumeID, projectID string, lock *transport.TargetLock) (volumeDecision, transport.DecisionEvidence, transport.DecisionRequest, error) {
	region := c.c.Region()
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: region, ResourceID: volumeID, Project: transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: projectID}}
	url := c.volumeURL("v2", []string{projectID, "volumes", volumeID}, nil)
	descriptor := transport.DecisionRequest{Route: core.DecisionVolumeGet, Method: http.MethodGet, URL: url, Target: target, Guard: lock, AbsenceRule: core.VServerMessageAbsence, Schema: jsonresponse.ExactSchema{Required: []string{"data"}, Open: true, Fields: map[string]jsonresponse.ExactSchema{"data": {Required: []string{"uuid", "status"}, Open: true, Fields: map[string]jsonresponse.ExactSchema{"serverId": {}}}}}, ReplyFields: []transport.ReplyField{{Pointer: "/data/serverId"}}}
	var out volumeDecision
	evidence, err := c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: url, OK: []int{http.StatusOK}, Decision: &descriptor}, &out)
	if err == nil && (out.Data.UUID != volumeID || out.Data.Status == "") {
		err = invalidVolumeResponse(op)
	}
	return out, evidence, descriptor, err
}
