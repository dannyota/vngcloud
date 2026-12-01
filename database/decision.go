package database

import (
	"context"
	"errors"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

var instanceDecisionSchema = jsonresponse.ExactSchema{
	Required: []string{"code", "data"},
	Ignored:  []string{"message"},
	Fields: map[string]jsonresponse.ExactSchema{
		"data": {Required: []string{"id", "name", "status"}, Open: true},
	},
}

type instanceDecisionEnvelope struct {
	Code int      `json:"code"`
	Data Instance `json:"data"`
}

func (c *Client) instanceDecisionRead(ctx context.Context, op, id string, missing transport.MissingPolicy, lock *transport.TargetLock) (*GetDatabaseInstanceOutput, transport.DecisionEvidence, error) {
	if c.c.Region() != "hcm-3" {
		return nil, transport.DecisionEvidence{}, malformed(op)
	}
	descriptor := transport.DecisionRequest{
		Route:       core.DecisionDatabaseInstanceGet,
		Missing:     missing,
		Method:      http.MethodGet,
		URL:         c.c.RouteURL(routes.Route{Product: routes.ProductDatabase, Version: "vdb-relational/v1", Parts: []string{"database-instances", "id", id}}),
		Target:      transport.DecisionTarget{Product: routes.ProductDatabase, Action: op, ResourceID: id, Region: c.c.Region()},
		Schema:      instanceDecisionSchema,
		Guard:       lock,
		AbsenceRule: core.AbsenceDatabaseInstance,
	}
	var env instanceDecisionEnvelope
	req := transport.Request{Operation: op, Method: http.MethodGet, URL: descriptor.URL, OK: []int{200}, Sensitive: true, NoRedirect: true, NoCookies: true, WithholdMessage: "database response withheld", Decision: &descriptor}
	evidence, err := c.c.DoDecisionJSON(ctx, req, &env)
	var proof *transport.AbsenceProof
	if errors.As(err, &proof) {
		return nil, transport.DecisionEvidence{}, core.DecisionNotFound(ctx, op, descriptor, proof)
	}
	if err != nil {
		return nil, transport.DecisionEvidence{}, decisionError(op, err)
	}
	if env.Code != http.StatusOK || env.Data.ID != id || env.Data.Name == "" || env.Data.Status == "" {
		return nil, transport.DecisionEvidence{}, malformed(op)
	}
	return &GetDatabaseInstanceOutput{Instance: env.Data}, evidence, nil
}

func decisionError(op string, err error) error {
	var api *core.APIError
	if errors.As(err, &api) && api.Code == "InvalidResponse" && api.StatusCode == 0 {
		return err
	}
	return safeError(op, err)
}
