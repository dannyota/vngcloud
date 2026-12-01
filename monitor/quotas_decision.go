package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const quotaDeleteBound = 60 * time.Second

type quotaWire struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Type            string  `json:"type"`
	Status          string  `json:"status"`
	PackageID       string  `json:"packageId"`
	StartTime       string  `json:"startTime"`
	EndTime         string  `json:"endTime"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       *string `json:"updatedAt"`
	System          bool    `json:"system"`
	AutoRenew       int64   `json:"autoRenew"`
	AutoRenewPeriod int64   `json:"autoRenewPeriod"`
	POC             int64   `json:"poc"`
}

var quotaWireSchema = jsonresponse.ExactSchema{
	Open:     true,
	Required: []string{"id", "name", "type", "status", "packageId", "startTime", "endTime", "createdAt", "system", "autoRenew", "autoRenewPeriod", "poc"},
}

type quotaProvenAbsent struct {
	proof      *transport.AbsenceProof
	descriptor transport.DecisionRequest
}

func (*quotaProvenAbsent) Error() string { return "quota absence proven" }

type quotaPreflight struct {
	terms      quotaLifecycleTerms
	evidence   transport.DecisionEvidence
	descriptor transport.DecisionRequest
}

func (c *Client) quotaDecisionDescriptor(kind, method string, lock *transport.TargetLock) transport.DecisionRequest {
	d := transport.DecisionRequest{
		Method: method, URL: c.billingRoute("v1", []string{kind, "quota"}), Guard: lock,
		Target: transport.DecisionTarget{Product: routes.ProductMonitor, Region: c.c.Region()},
	}
	get := method == http.MethodGet
	switch kind {
	case "synthetic":
		d.Route, d.AbsenceRule = pick(get, core.DecisionSyntheticGet, core.DecisionSyntheticDelete), pick(get, core.AbsenceSyntheticQuota, "")
	case "email":
		d.Route, d.AbsenceRule = pick(get, core.DecisionEmailQuotaGet, core.DecisionEmailQuotaDelete), pick(get, core.AbsenceEmailQuota, "")
	default:
		d.Route, d.AbsenceRule = pick(get, core.DecisionSMSQuotaGet, core.DecisionSMSQuotaDelete), pick(get, core.AbsenceSMSQuota, "")
	}
	if get {
		d.Schema = quotaWireSchema
	} else {
		d.Schema = jsonresponse.ExactSchema{Open: true}
	}
	return d
}

func pick[T any](first bool, a, b T) T {
	if first {
		return a
	}
	return b
}

func (c *Client) quotaDecisionCall(ctx context.Context, req transport.Request, credentials *monitorReadCredentials, out any) (transport.DecisionEvidence, int, error, bool) {
	op := req.Operation
	ctx, scope, scopeErr := monitorCredentialContext(ctx, credentials)
	if scopeErr != nil {
		return transport.DecisionEvidence{}, 0, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: scopeErr}, true
	}
	var sent []string
	notSent := true
	req.NotSent = &notSent
	req.MaxBody = quotaMaxBody
	req.WithholdMessage = "quota response withheld"
	req.SentCredentials = &sent
	req.Redact = append(req.Redact, (*credentials)...)
	evidence, err := c.c.DoDecisionJSON(ctx, req, out)
	status := 0
	if err == nil {
		status = req.OK[0]
	} else if api := new(core.APIError); errors.As(err, &api) {
		status = api.StatusCode
	}
	values, scopeErr := scope.Observe("")
	*credentials = append((*credentials)[:0], values...)
	if scopeErr != nil {
		return transport.DecisionEvidence{}, status, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: scopeErr}, notSent
	}
	if err != nil {
		return evidence, status, quotaTransportError(op, status, err), notSent
	}
	return evidence, status, nil, false
}

func (c *Client) readQuotaDecision(ctx context.Context, op, kind string, credentials *monitorReadCredentials, lock *transport.TargetLock) (json.RawMessage, transport.DecisionEvidence, transport.DecisionRequest, error) {
	descriptor := c.quotaDecisionDescriptor(kind, http.MethodGet, lock)
	var wire quotaWire
	evidence, _, err, _ := c.quotaDecisionCall(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: descriptor.URL, OK: []int{http.StatusOK}, Decision: &descriptor}, credentials, &wire)
	if proof := evidence.Absence(); proof != nil {
		return nil, evidence, descriptor, &quotaProvenAbsent{proof: proof, descriptor: descriptor}
	}
	if err != nil {
		return nil, evidence, descriptor, err
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return nil, evidence, descriptor, quotaResponseError(op)
	}
	return raw, evidence, descriptor, nil
}

func (c *Client) readDeletePreflight(ctx context.Context, in quotaLifecycleInput, credentials *monitorReadCredentials) (quotaPreflight, error) {
	raw, evidence, descriptor, err := c.readQuotaDecision(ctx, in.op, in.kind, credentials, nil)
	var absent *quotaProvenAbsent
	if errors.As(err, &absent) {
		return quotaPreflight{}, core.DecisionNotFound(ctx, in.op, absent.descriptor, absent.proof)
	}
	if err != nil {
		return quotaPreflight{}, err
	}
	pre := quotaPreflight{evidence: evidence, descriptor: descriptor}
	if in.kind == "synthetic" {
		out, err := c.finishSyntheticQuota(ctx, in.op, raw, credentials, true)
		if core.IsNotFound(err) {
			return quotaPreflight{}, monitorReadError(in.op, 0, "InvalidResponse", "quota detail response withheld", nil)
		}
		if err != nil {
			return quotaPreflight{}, err
		}
		pre.terms = quotaLifecycleTerms{quota: out.Quota, quantity: out.Detail.API, price: out.Detail.Price}
		return pre, nil
	}
	q, err := decodeQuota(in.op, raw)
	if err != nil {
		return quotaPreflight{}, err
	}
	pre.terms = quotaLifecycleTerms{quota: q}
	return pre, nil
}

func (c *Client) sendQuotaDelete(ctx context.Context, in quotaLifecycleInput, credentials *monitorReadCredentials, pre ...quotaPreflight) (*transport.TargetLock, int, error, bool) {
	receipts := make([]transport.DecisionEvidence, len(pre))
	for i := range pre {
		receipts[i] = pre[i].evidence
	}
	write := c.quotaDecisionDescriptor(in.kind, http.MethodDelete, nil)
	write.Target = pre[0].descriptor.Target
	lock, err := transport.BindTarget(ctx, receipts, write)
	if err != nil {
		return nil, 0, quotaTransportError(in.op, 0, err), true
	}
	write.Guard = lock
	_, status, err, notSent := c.quotaDecisionCall(ctx, transport.Request{Operation: in.op, Method: http.MethodDelete, URL: write.URL, OK: []int{http.StatusNoContent}, AllowEmptyBody: true, Once: true, Decision: &write}, credentials, nil)
	return lock, status, err, notSent
}

func quotaDeleteDefinite(status int, notSent bool) bool {
	return notSent || status >= 400 && status < 500
}

func (c *Client) deleteReconciler(in quotaLifecycleInput, quota Quota, credentials *monitorReadCredentials, lock *transport.TargetLock) func(context.Context) (quotaAttemptResolution, error) {
	return func(ctx context.Context) (quotaAttemptResolution, error) {
		_, _, _, err := c.readQuotaDecision(ctx, in.op, in.kind, credentials, lock)
		var absent *quotaProvenAbsent
		if errors.As(err, &absent) {
			return quotaAttemptResolution{confirmed: absent.proof.Matches(ctx, absent.descriptor, transport.Absent), quota: copyLifecycleQuota(&quota)}, nil
		}
		if err != nil {
			return quotaAttemptResolution{}, err
		}
		return quotaAttemptResolution{quota: copyLifecycleQuota(&quota)}, nil
	}
}

func (c *Client) runNotificationDeleteSend(ctx context.Context, in quotaLifecycleInput, terms quotaLifecycleTerms, credentials *monitorReadCredentials, scope *transport.CredentialScope, pre ...quotaPreflight) (*quotaWriteResult, error) {
	attempt := &quotaAttempt{key: lifecycleAttemptKey(in, terms), credentials: credentials, scope: scope, bound: quotaDeleteBound, result: quotaWriteResult{quota: copyLifecycleQuota(&terms.quota), stage: "prepared"}}
	lock, status, sendErr, notSent := c.sendQuotaDelete(ctx, in, credentials, pre...)
	if quotaDeleteDefinite(status, notSent) {
		return nil, sendErr
	}
	attempt.reconcile = c.deleteReconciler(in, terms.quota, credentials, lock)
	attempt.result.stage = "sent"
	c.recordQuotaAttempt(attempt)
	if sendErr != nil {
		return &attempt.result, quotaPending(in.op, sendErr)
	}
	if _, err := c.waitQuotaAttempt(ctx, in.op, attempt.reconcile, quotaDeleteBound); err != nil {
		return &attempt.result, err
	}
	c.completeQuotaAttempt(in.kind)
	attempt.result.stage = "settled"
	return &attempt.result, nil
}
