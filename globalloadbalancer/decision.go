package globalloadbalancer

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type readSpec struct {
	route    transport.DecisionRouteID
	parents  []string
	resource string
	schema   jsonresponse.ExactSchema
	absence  string
	report   bool
	lock     *transport.TargetLock
	pin      *transport.TargetLock
}

func parentSchema() jsonresponse.ExactSchema {
	return jsonresponse.ExactSchema{Required: []string{"id", "package", "status", "type"}, Open: true}
}

func poolSchema() jsonresponse.ExactSchema {
	return jsonresponse.ExactSchema{Required: []string{"id"}, Open: true, Fields: map[string]jsonresponse.ExactSchema{"health": {Open: true}}}
}

func groupSchema() jsonresponse.ExactSchema {
	return jsonresponse.ExactSchema{Required: []string{"id"}, Open: true, Fields: map[string]jsonresponse.ExactSchema{"members": {Open: true}}}
}

func listenerSchema() jsonresponse.ExactSchema {
	return jsonresponse.ExactSchema{Required: []string{"id"}, Open: true}
}

func (r *run) read(ctx context.Context, spec readSpec, url string, out any) error {
	if !r.decisions {
		return r.get(ctx, url, out)
	}
	spec.pin = r.lock
	evidence, err := r.c.decide(ctx, r.op, spec, url, out)
	if err == nil {
		if r.receipts == nil {
			r.receipts = make(map[string]transport.DecisionEvidence)
		}
		r.receipts[string(spec.route)+"|"+spec.resource] = evidence
	}
	return err
}

func (c *Client) glbTarget(op string, parents []string, resource string) transport.DecisionTarget {
	return transport.DecisionTarget{Product: routes.ProductGLB, Action: op, ResourceID: resource, Region: c.c.Region(), ParentIDs: slices.Clone(parents)}
}

func (c *Client) decide(ctx context.Context, op string, spec readSpec, url string, out any) (transport.DecisionEvidence, error) {
	ids := append(append([]string(nil), spec.parents...), spec.resource)
	if credentials, err := transport.Credentials(ctx); err != nil || reflectsCredential(ids, credentials) {
		return transport.DecisionEvidence{}, refuse("a request value contains a credential")
	}
	screened := append(slices.Clone(ids), url)
	ctx = transport.WithCredentialScreen(ctx, func(values []string) error {
		if reflectsCredential(screened, values) {
			return errTaintedRequest
		}
		return nil
	})
	missing := transport.FailClosed
	if spec.report {
		missing = transport.ReportNotFound
	}
	request := transport.DecisionRequest{
		Route:       spec.route,
		Missing:     missing,
		Method:      http.MethodGet,
		URL:         url,
		Target:      c.glbTarget(op, spec.parents, spec.resource),
		Schema:      spec.schema,
		AbsenceRule: spec.absence,
		Guard:       spec.lock,
		Pin:         spec.pin,
	}
	evidence, err := c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: url, OK: []int{http.StatusOK}, NoRedirect: true, Sensitive: true, WithholdMessage: wireProviderText, Decision: &request}, out)
	if errors.Is(err, errTaintedRequest) {
		return transport.DecisionEvidence{}, refuse(errTaintedRequest.Error())
	}
	var proof *transport.AbsenceProof
	if errors.As(err, &proof) {
		return transport.DecisionEvidence{}, core.DecisionNotFound(ctx, op, request, proof)
	}
	return evidence, err
}

func reflectsCredential(values, credentials []string) bool {
	for _, value := range values {
		for _, credential := range credentials {
			if credential != "" && strings.Contains(value, credential) {
				return true
			}
		}
	}
	return false
}

func noInformation(err error) bool {
	var api *vngcloud.APIError
	return errors.Is(err, core.ErrNotFound) || errors.As(err, &api) && api.StatusCode == http.StatusInternalServerError
}

func (r *run) reportPool(ctx context.Context, glb, id string) (wirePool, error) {
	var out wirePool
	_, err := r.c.decide(ctx, r.op, readSpec{route: core.DecisionGLBPoolGet, parents: []string{glb}, resource: id, schema: poolSchema(), report: true, pin: r.lock}, r.c.glbChildURL(glb, "global-pools", id), &out)
	return out, err
}

func (r *run) reportListener(ctx context.Context, glb, id string) (wireListener, error) {
	var out wireListener
	_, err := r.c.decide(ctx, r.op, readSpec{route: core.DecisionGLBListenerGet, parents: []string{glb}, resource: id, schema: listenerSchema(), report: true, pin: r.lock}, r.c.glbChildURL(glb, "global-listeners", id), &out)
	return out, err
}

func (r *run) receipt(route transport.DecisionRouteID, resource string) (transport.DecisionEvidence, bool) {
	evidence, ok := r.receipts[string(route)+"|"+resource]
	return evidence, ok
}

type deleteTarget struct {
	route    transport.DecisionRouteID
	parents  []string
	resource string
	url      string
}

func (c *Client) guardedDelete(ctx context.Context, op string, t deleteTarget, preflight transport.DecisionEvidence) (lock *transport.TargetLock, notSent bool, err error) {
	write := transport.DecisionRequest{Route: t.route, Method: http.MethodDelete, URL: t.url, Target: c.glbTarget(op, t.parents, t.resource), Schema: jsonresponse.ExactSchema{Open: true}}
	lock, err = transport.BindTarget(ctx, []transport.DecisionEvidence{preflight}, write)
	if err != nil {
		return nil, true, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "invalid decision target; request withheld", Err: err}
	}
	write.Guard = lock
	req := transport.Request{Operation: op, Method: http.MethodDelete, URL: t.url, OK: []int{http.StatusOK, http.StatusAccepted}, Once: true, NoRedirect: true, NoCookies: true, Sensitive: true, KeepObservedStatus: true, WithholdMessage: wireProviderText, NotSent: &notSent, Decision: &write}
	_, err = c.c.DoDecisionJSON(ctx, req, nil)
	return lock, notSent, err
}

func deleteFailure(op string, err error) error {
	if limit := core.CredentialLimitError(op, err); limit != nil {
		return limit
	}
	var api *vngcloud.APIError
	if errors.As(err, &api) && api.StatusCode >= http.StatusBadRequest {
		return sanitizeChildError(op, err)
	}
	return err
}
