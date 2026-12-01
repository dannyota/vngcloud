package loadbalancer

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

var progressDecisionSchema = jsonresponse.ExactSchema{
	Required: []string{"data"},
	Fields:   map[string]jsonresponse.ExactSchema{"data": {Required: []string{"uuid", "progressStatus"}, Open: true}},
	Open:     true,
}

var progressStatusPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_-]{0,63}$`)

var childListDecisionSchema = jsonresponse.ExactSchema{
	Required: []string{"data"},
	Fields:   map[string]jsonresponse.ExactSchema{"data": {Required: []string{"uuid"}, Open: true}},
	Open:     true,
}

const childListMaxBody = 1 << 20

type progressDecision struct {
	Data struct {
		UUID           string `json:"uuid"`
		ProgressStatus string `json:"progressStatus"`
	} `json:"data"`
}

type childRow struct {
	UUID           string `json:"uuid"`
	ProgressStatus string `json:"progressStatus"`
	DefaultPoolID  string `json:"defaultPoolId"`
}

type childListDecision struct {
	Data      []childRow `json:"data"`
	Page      *int       `json:"page"`
	TotalPage *int       `json:"totalPage"`
	TotalItem *int       `json:"totalItem"`
	HasMore   *bool      `json:"hasMore"`
}

func (l childListDecision) complete() bool {
	if l.Page != nil && *l.Page != 1 || l.TotalPage != nil && (*l.TotalPage < 0 || *l.TotalPage > 1 || *l.TotalPage == 0 && len(l.Data) > 0) || l.HasMore != nil && *l.HasMore {
		return false
	}
	return l.TotalItem == nil || *l.TotalItem == len(l.Data)
}

func invalidDecisionDetail(op string) error {
	return &core.APIError{Operation: op, Code: "InvalidResponse", Message: "invalid decision response; body withheld"}
}

func (c *Client) decisionProjectID(ctx context.Context) (string, error) {
	project, err := c.c.RequireDecisionProject(ctx, false, nil)
	if err != nil {
		return "", err
	}
	return project.Value.ID, nil
}

type decisionTarget struct {
	c         *Client
	op        string
	project   string
	lbID      string
	kind, id  string
	target    transport.DecisionTarget
	listRoute transport.DecisionRouteID
	getRoute  transport.DecisionRouteID
	lock      *transport.TargetLock
}

func (c *Client) newDecisionTarget(op, project, lbID, kind, id string) *decisionTarget {
	target := transport.DecisionTarget{
		Product: routes.ProductVLB, Action: op, ResourceID: lbID, Region: c.c.Region(),
		Project: transport.ProjectScope{Product: routes.ProductVServer, Region: c.c.Region(), ID: project},
	}
	d := &decisionTarget{c: c, op: op, project: project, lbID: lbID, kind: kind, id: id, target: target}
	if kind != "" {
		d.target.ResourceID, d.target.ParentIDs = id, []string{lbID}
		d.listRoute, d.getRoute = core.DecisionListenerList, core.DecisionListenerGet
		if kind == "pool" {
			d.listRoute, d.getRoute = core.DecisionPoolList, core.DecisionPoolGet
		}
	}
	return d
}

func (d *decisionTarget) read(ctx context.Context, descriptor transport.DecisionRequest, maxBody int64, out any) (transport.DecisionEvidence, error) {
	descriptor.Target = d.target
	descriptor.Method = http.MethodGet
	descriptor.Guard = d.lock
	req := transport.Request{Operation: d.op, Method: http.MethodGet, URL: descriptor.URL, OK: []int{200}, MaxBody: maxBody, Sensitive: true, NoRedirect: true, NoCookies: true, Decision: &descriptor}
	evidence, err := d.c.c.DoDecisionJSON(ctx, req, out)
	var proof *transport.AbsenceProof
	if errors.As(err, &proof) {
		return transport.DecisionEvidence{}, core.DecisionNotFound(ctx, d.op, descriptor, proof)
	}
	return evidence, err
}

func (d *decisionTarget) detail(ctx context.Context, descriptor transport.DecisionRequest, id string) (string, transport.DecisionEvidence, error) {
	var out progressDecision
	evidence, err := d.read(ctx, descriptor, 0, &out)
	if err != nil {
		return "", evidence, err
	}
	if out.Data.UUID != id || !progressStatusPattern.MatchString(out.Data.ProgressStatus) {
		return "", evidence, invalidDecisionDetail(d.op)
	}
	return out.Data.ProgressStatus, evidence, nil
}

func (d *decisionTarget) loadBalancer(ctx context.Context) (string, transport.DecisionEvidence, error) {
	return d.detail(ctx, transport.DecisionRequest{
		Route:       core.DecisionLoadBalancerGet,
		URL:         d.c.lbURL([]string{d.project, "loadBalancers", d.lbID}, nil),
		Schema:      progressDecisionSchema,
		AbsenceRule: core.AbsenceLoadBalancer,
	}, d.lbID)
}

func (d *decisionTarget) child(ctx context.Context) (string, transport.DecisionEvidence, error) {
	return d.detail(ctx, transport.DecisionRequest{
		Route:  d.getRoute,
		URL:    d.c.lbURL([]string{d.project, "loadBalancers", d.lbID, d.kind + "s", d.id}, nil),
		Schema: progressDecisionSchema,
	}, d.id)
}

func (d *decisionTarget) list(ctx context.Context, route transport.DecisionRouteID, segment string) ([]childRow, transport.DecisionEvidence, error) {
	var out childListDecision
	evidence, err := d.read(ctx, transport.DecisionRequest{
		Route:  route,
		URL:    d.c.lbURL([]string{d.project, "loadBalancers", d.lbID, segment}, nil),
		Schema: childListDecisionSchema,
	}, childListMaxBody, &out)
	if err != nil {
		return nil, evidence, err
	}
	if len(out.Data) > core.MaxChildRows || !out.complete() {
		return nil, evidence, invalidDecisionDetail(d.op)
	}
	return out.Data, evidence, nil
}

func (d *decisionTarget) bind(ctx context.Context, route transport.DecisionRouteID, url string, receipts []transport.DecisionEvidence) (transport.DecisionRequest, error) {
	write := transport.DecisionRequest{Route: route, Method: http.MethodDelete, URL: url, Target: d.target}
	switch d.kind {
	case "listener":
		write.RefusalRule = core.RefusalListener
	case "pool":
		write.RefusalRule = core.RefusalPool
	}
	lock, err := transport.BindTarget(ctx, receipts, write)
	if err != nil {
		return write, &core.APIError{Operation: d.op, Code: "InvalidResponse", Message: "invalid decision target; request withheld", Err: err}
	}
	d.lock = lock
	write.Guard = lock
	return write, nil
}

func (d *decisionTarget) send(ctx context.Context, write transport.DecisionRequest) error {
	req := transport.Request{Operation: d.op, Method: http.MethodDelete, URL: write.URL, OK: httpStatusOKWrite, Idempotent: true, Sensitive: true, NoRedirect: true, NoCookies: true, Decision: &write}
	_, err := d.c.c.DoDecisionJSON(ctx, req, nil)
	return err
}
