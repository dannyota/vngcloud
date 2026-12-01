package network

import (
	"context"
	"errors"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const vserverProjectSegment = "3"

type boundProject struct {
	project   core.DecisionProject
	selectors []transport.SlotValue
	slots     []transport.SourceSlot
	sources   []transport.SourceBinding
}

type deleteBinding struct {
	bound boundProject
	lock  *transport.TargetLock
}

func (c *Client) bindProject(ctx context.Context, op string) (boundProject, error) {
	project, err := c.c.RequireDecisionProject(ctx, false, nil)
	if err != nil {
		return boundProject{}, err
	}
	bound := boundProject{project: project}
	slot := transport.RequestSlot{Kind: transport.PathSegment, Name: vserverProjectSegment}
	if project.IDSource == (transport.Source{}) {
		bound.selectors = []transport.SlotValue{{Slot: slot, Value: project.Value.ID}}
		return bound, nil
	}
	sourceSlot := transport.SourceSlot{Slot: slot, Inputs: []transport.SourceInput{project.IDInput}}
	binding, err := transport.BindSource(ctx, sourceSlot, []transport.Source{project.IDSource}, func(values []string) (string, error) {
		if len(values) != 1 {
			return "", errors.New("project source count")
		}
		return values[0], nil
	})
	if err != nil {
		return boundProject{}, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "project evidence unavailable", Err: err}
	}
	bound.slots = []transport.SourceSlot{sourceSlot}
	bound.sources = []transport.SourceBinding{binding}
	return bound, nil
}

func (c *Client) decisionDescriptor(route transport.DecisionRouteID, method, collection, id string, bound boundProject) transport.DecisionRequest {
	region := c.c.Region()
	projectID := bound.project.Value.ID
	return transport.DecisionRequest{
		Route:       route,
		Method:      method,
		URL:         c.networkURL([]string{projectID, collection, id}, nil),
		Target:      transport.DecisionTarget{Product: routes.ProductVServer, Region: region, ResourceID: id, Project: transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: projectID}},
		Selectors:   bound.selectors,
		SourceSlots: bound.slots,
		Sources:     bound.sources,
	}
}

func (c *Client) decisionRead(ctx context.Context, op string, route transport.DecisionRouteID, collection, id string, bound boundProject, lock *transport.TargetLock, schema jsonresponse.ExactSchema, out any) (transport.DecisionEvidence, error) {
	descriptor := c.decisionDescriptor(route, http.MethodGet, collection, id, bound)
	descriptor.Schema = schema
	descriptor.AbsenceRule = core.VServerMessageAbsence
	descriptor.Guard = lock
	evidence, err := c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: descriptor.URL, OK: []int{http.StatusOK}, Decision: &descriptor}, out)
	var proof *transport.AbsenceProof
	if errors.As(err, &proof) {
		return evidence, core.DecisionNotFound(ctx, op, descriptor, proof)
	}
	return evidence, err
}

func (c *Client) sendDelete(ctx context.Context, op string, route transport.DecisionRouteID, collection, id string, status int, evidence transport.DecisionEvidence, bound boundProject) (deleteBinding, error) {
	write := c.decisionDescriptor(route, http.MethodDelete, collection, id, bound)
	write.Schema = jsonresponse.ExactSchema{Open: true}
	if route == core.DecisionVPCDelete {
		write.RefusalRule = core.VPCDeleteRefusal
	}
	lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{evidence}, write)
	if err != nil {
		return deleteBinding{}, err
	}
	write.Guard = lock
	_, err = c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodDelete, URL: write.URL, OK: []int{status}, Decision: &write}, nil)
	if err != nil {
		return deleteBinding{}, err
	}
	return deleteBinding{bound: bound, lock: lock}, nil
}

func (c *Client) requireBoundProject(ctx context.Context, op string, project core.DecisionProject) error {
	id, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return err
	}
	if id != project.Value.ID {
		return &core.APIError{Operation: op, Code: "InvalidResponse", Message: "project changed after the preflight read; nothing was sent"}
	}
	return nil
}

var vpcDecisionSchema = jsonresponse.ExactSchema{Required: []string{"id"}, Open: true}

type vpcPreflight struct {
	bound    boundProject
	vpc      VPC
	evidence transport.DecisionEvidence
}

func (c *Client) readVPCPreflight(ctx context.Context, vpcID string) (vpcPreflight, error) {
	const op = "network.GetVPC"
	bound, err := c.bindProject(ctx, op)
	if err != nil {
		return vpcPreflight{}, err
	}
	var resp VPC
	evidence, err := c.decisionRead(ctx, op, core.DecisionVPCGet, "networks", vpcID, bound, nil, vpcDecisionSchema, &resp)
	if err != nil {
		return vpcPreflight{}, err
	}
	if resp.UUID != vpcID {
		return vpcPreflight{}, invalidInventory(op)
	}
	return vpcPreflight{bound: bound, vpc: resp, evidence: evidence}, nil
}

func (c *Client) readVPCStatusForDecision(ctx context.Context, binding deleteBinding, vpcID string) (string, error) {
	const op = "network.GetVPC"
	var resp struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if _, err := c.decisionRead(ctx, op, core.DecisionVPCGet, "networks", vpcID, binding.bound, binding.lock, vpcDecisionSchema, &resp); err != nil {
		return "", err
	}
	if resp.ID != vpcID {
		return "", invalidInventory(op)
	}
	return resp.Status, nil
}

var routeTableDecisionSchema = jsonresponse.ExactSchema{
	Required: []string{"data"},
	Open:     true,
	Fields:   map[string]jsonresponse.ExactSchema{"data": {Required: []string{"uuid", "status"}, Open: true}},
}

type routeTablePreflight struct {
	bound    boundProject
	table    RouteTable
	evidence transport.DecisionEvidence
}

func (c *Client) readRouteTablePreflight(ctx context.Context, routeTableID string) (routeTablePreflight, error) {
	const op = "network.GetRouteTable"
	bound, err := c.bindProject(ctx, op)
	if err != nil {
		return routeTablePreflight{}, err
	}
	var resp struct {
		Data RouteTable `json:"data"`
	}
	evidence, err := c.decisionRead(ctx, op, core.DecisionRouteTableGet, "route-table", routeTableID, bound, nil, routeTableDecisionSchema, &resp)
	if err != nil {
		return routeTablePreflight{}, err
	}
	if resp.Data.UUID != routeTableID || resp.Data.Status == "" {
		return routeTablePreflight{}, invalidInventory(op)
	}
	return routeTablePreflight{bound: bound, table: resp.Data, evidence: evidence}, nil
}

func (c *Client) readRouteTableStatusForDecision(ctx context.Context, binding deleteBinding, routeTableID string) (string, error) {
	const op = "network.GetRouteTable"
	var resp struct {
		Data struct {
			UUID   string `json:"uuid"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if _, err := c.decisionRead(ctx, op, core.DecisionRouteTableGet, "route-table", routeTableID, binding.bound, binding.lock, routeTableDecisionSchema, &resp); err != nil {
		return "", err
	}
	if resp.Data.UUID != routeTableID || resp.Data.Status == "" {
		return "", invalidInventory(op)
	}
	return resp.Data.Status, nil
}
