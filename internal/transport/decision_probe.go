package transport

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
)

// Read performs a fixed identity probe with the selected bearer.
func (p *IdentityProbe) Read(ctx context.Context, kind ProbeKind, out any) (DecisionEvidence, error) {
	if err := ctx.Err(); err != nil {
		return DecisionEvidence{}, err
	}
	if p == nil || p.client == nil || p.bearer == "" || out == nil {
		return DecisionEvidence{}, errDecisionUnavailable
	}
	probeURL, ok := decisionProbeURL(p.route, p.target, kind)
	if !ok {
		return DecisionEvidence{}, errDecisionUnavailable
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil {
		return DecisionEvidence{}, errDecisionUnavailable
	}
	var schema jsonresponse.ExactSchema
	switch kind {
	case CallerProbe:
		schema = jsonresponse.ExactSchema{Required: []string{"userId", "accountId", "userType"}, Open: true}
	case ProjectProbe:
		schema = jsonresponse.ExactSchema{Required: []string{"projects"}, Fields: map[string]jsonresponse.ExactSchema{"projects": {Required: []string{"projectId"}, Fields: map[string]jsonresponse.ExactSchema{"userId": {}}, Open: true}}}
	default:
		return DecisionEvidence{}, errDecisionUnavailable
	}
	descriptor := DecisionRequest{Route: p.route, Method: http.MethodGet, URL: probeURL, Target: p.target, Schema: schema}
	if kind == ProjectProbe {
		descriptor.Route = "vserver.projects.get"
		descriptor.ReplyFields = []ReplyField{{Pointer: "/projects/*/projectId"}, {Pointer: "/projects/*/userId"}}
	}
	publication := &decisionPublication{}
	req := Request{Method: http.MethodGet, URL: probeURL, OK: []int{http.StatusOK}, APIKey: p.bearer, Once: true, NoRedirect: true, NoCookies: true, Sensitive: true, Decision: &descriptor, decisionProbe: p, decisionProbeKind: kind, decisionPublication: publication}
	if kind == CallerProbe {
		req.MaxBody = 256 << 10
	}
	req.resetSentCredentials()
	if err := req.observeCredential(ctx, p.bearer); err != nil {
		return DecisionEvidence{}, err
	}
	if p.beforeProbe != nil {
		if err := p.beforeProbe(ctx); err != nil {
			return DecisionEvidence{}, err
		}
	}
	status, _, body, _, err := p.client.send(ctx, req, p.client.rawClient())
	if err != nil {
		return DecisionEvidence{}, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return DecisionEvidence{}, &APIError{StatusCode: status, Message: "identity probe failed"}
	}
	if status != http.StatusOK {
		return DecisionEvidence{}, decisionFailure(req, 0)
	}
	if kind == CallerProbe {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		values, err := Credentials(ctx)
		if err != nil || jsonresponse.DecodeExactScreened(body, &caller, schema, values) != nil || strings.TrimSpace(caller.UserID) == "" || caller.AccountID <= 0 || (caller.UserType != "iam-user" && caller.UserType != "root-user" && caller.UserType != "user-sa") {
			return DecisionEvidence{}, decisionFailure(req, 0)
		}
	}
	var fields map[ReplyField]retainedSource
	var size int
	fieldsValid := true
	if len(descriptor.ReplyFields) > 0 {
		fields, size, fieldsValid = retainSchemaDecisionFields(body, descriptor.ReplyFields, schema)
	}
	var scanErr error
	for {
		if ctx.Err() != nil {
			scanErr = ctx.Err()
			scope.mu.Lock()
			break
		}
		snapshot, err := Credentials(ctx)
		scanErr = err
		if scanErr == nil {
			scanErr = jsonresponse.DecodeExactScreened(body, out, schema, snapshot)
		}
		scope.mu.Lock()
		if !slices.Equal(snapshot, scope.values) {
			scope.mu.Unlock()
			continue
		}
		break
	}
	defer scope.mu.Unlock()
	if ctx.Err() != nil {
		clearDecisionOutput(out)
		return DecisionEvidence{}, ctx.Err()
	}
	if scope.decisionRevoked {
		clearDecisionOutput(out)
		return DecisionEvidence{}, &APIError{Code: "InvalidResponse", Message: "decision identity revoked", Err: ErrDecisionRevoked}
	}
	if scope.exhausted || scope.redactionFailed || !publication.verified || scope.decisionReceiptSequence == ^uint64(0) || scanErr != nil || !fieldsValid || size > (1<<20)-scope.decisionSourceBytes {
		clearDecisionOutput(out)
		return DecisionEvidence{}, decisionFailure(req, 0)
	}
	scope.decisionSourceBytes += size
	scope.decisionReceiptSequence++
	publication.accepted = true
	publication.body = nil
	return DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: p.target, request: descriptor, route: descriptor.Route, credential: p.bearer, publication: publication, sequence: scope.decisionReceiptSequence, probe: p, probeKind: kind, fields: fields}}, nil
}
