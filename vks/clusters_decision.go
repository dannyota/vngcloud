package vks

import (
	"context"
	"errors"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

var clusterDecisionSchema = jsonresponse.ExactSchema{Required: []string{"id", "status"}, Open: true}

var clusterDeleteSchema = jsonresponse.ExactSchema{Open: true}

func (c *Client) clusterTarget(op, id string) transport.DecisionTarget {
	return transport.DecisionTarget{Product: routes.ProductVKS, Action: op, ResourceID: id, Region: c.c.Region()}
}

func (c *Client) clusterDecisionRequest(op, id string, lock *transport.TargetLock) transport.DecisionRequest {
	return transport.DecisionRequest{
		Route:       core.DecisionClusterGet,
		Method:      http.MethodGet,
		URL:         c.clusterURL(id, nil),
		Target:      c.clusterTarget(op, id),
		Schema:      clusterDecisionSchema,
		Guard:       lock,
		AbsenceRule: core.AbsenceCluster,
	}
}

func (c *Client) clusterDecisionRead(ctx context.Context, op, id string, lock *transport.TargetLock) (transport.DecisionEvidence, error) {
	var out CreateClusterOutput
	descriptor := c.clusterDecisionRequest(op, id, lock)
	req := transport.Request{Operation: "vks.GetCluster", Method: http.MethodGet, URL: descriptor.URL, OK: []int{200}, Sensitive: true, NoRedirect: true, NoCookies: true, WithholdMessage: "VKS response withheld", Decision: &descriptor}
	evidence, err := c.c.DoDecisionJSON(ctx, req, &out)
	var proof *transport.AbsenceProof
	if errors.As(err, &proof) {
		return transport.DecisionEvidence{}, core.DecisionNotFound(ctx, op, descriptor, proof)
	}
	if err != nil {
		return transport.DecisionEvidence{}, decisionError(op, err)
	}
	if out.ID != id || !clusterStatusPattern.MatchString(out.Status) {
		return transport.DecisionEvidence{}, malformed(op)
	}
	return evidence, nil
}

func (c *Client) clusterDecisionDelete(ctx context.Context, op, id string, lock *transport.TargetLock) (bool, error) {
	descriptor := transport.DecisionRequest{
		Route:  core.DecisionClusterDelete,
		Method: http.MethodDelete,
		URL:    c.clusterURL(id, nil),
		Target: c.clusterTarget(op, id),
		Schema: clusterDeleteSchema,
		Guard:  lock,
	}
	notSent := false
	req := transport.Request{Operation: op, Method: http.MethodDelete, URL: descriptor.URL, OK: []int{200, 202}, Once: true, NoRedirect: true, NoCookies: true, Sensitive: true, AllowEmptyBody: true, NotSent: &notSent, WithholdMessage: "VKS response withheld", Decision: &descriptor}
	_, err := c.c.DoDecisionJSON(ctx, req, &struct{}{})
	return notSent, err
}

func (c *Client) bindClusterDelete(ctx context.Context, op, id string, preflight transport.DecisionEvidence) (*transport.TargetLock, error) {
	descriptor := transport.DecisionRequest{Route: core.DecisionClusterDelete, Method: http.MethodDelete, URL: c.clusterURL(id, nil), Target: c.clusterTarget(op, id), Schema: clusterDeleteSchema}
	lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{preflight}, descriptor)
	if err != nil {
		return nil, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "invalid decision target; request withheld", Err: err}
	}
	return lock, nil
}

func decisionError(op string, err error) error {
	var api *core.APIError
	if errors.As(err, &api) && api.Code == "InvalidResponse" && api.StatusCode == 0 {
		return err
	}
	return safeError(op, err)
}
