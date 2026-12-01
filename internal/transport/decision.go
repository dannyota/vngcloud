package transport

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
)

// MissingPolicy determines how a report-only read handles an unproven 404.
type MissingPolicy uint8

const (
	// FailClosed withholds unproven absence.
	FailClosed MissingPolicy = iota
	// ReportNotFound reports an unproven 404 without issuing evidence.
	ReportNotFound
)

// DecisionRequest declares the expected route and success projection.
type DecisionRequest struct {
	Route DecisionRouteID
	// Missing selects the handling of an unproven 404.
	Missing     MissingPolicy
	Method, URL string
	Target      DecisionTarget
	Schema      jsonresponse.ExactSchema
	Selectors   []SlotValue
	SourceSlots []SourceSlot
	Sources     []SourceBinding
	ReplyFields []ReplyField
	Guard       *TargetLock
	// Pin refuses any send under a bearer other than its lock's.
	Pin         *TargetLock
	AbsenceRule string
	RefusalRule string
	BeforeProbe func(context.Context) error
}

// Read returns the route and target associated with a published receipt.
func (e DecisionEvidence) Read() DecisionRead {
	if e.state == nil {
		return DecisionRead{}
	}
	request := e.state.request
	target := request.Target
	target.ParentIDs = slices.Clone(target.ParentIDs)
	return DecisionRead{Route: e.state.route, Target: target, URL: request.URL, Selectors: slices.Clone(request.Selectors)}
}

// ID returns the unique identifier for a published receipt.
func (e DecisionEvidence) ID() ReceiptID { return ReceiptID(e) }

type decisionPublication struct {
	absence          AbsenceMatch
	verified         bool
	accepted         bool
	opaque           bool
	credential       string
	identity         VerifiedIdentity
	dispatchSequence uint64
	body             []byte
}

func (p *decisionPublication) capture(credential string, body []byte) {
	p.verified = true
	p.credential = credential
	p.body = body
}

// DoDecisionJSON decodes a checked decision response and returns its evidence.
func (c *Client) DoDecisionJSON(ctx context.Context, req Request, out any) (DecisionEvidence, error) {
	if req.NotSent != nil {
		*req.NotSent = true
	}
	if err := ctx.Err(); err != nil {
		return DecisionEvidence{}, err
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil || req.Decision == nil || req.Decision.Route == "" {
		return DecisionEvidence{}, decisionFailure(req, 0)
	}
	for _, status := range req.OK {
		if status < 200 || status >= 300 {
			return DecisionEvidence{}, decisionFailure(req, 0)
		}
	}
	descriptor := *req.Decision
	descriptor.Target.ParentIDs = slices.Clone(descriptor.Target.ParentIDs)
	descriptor.Selectors = slices.Clone(descriptor.Selectors)
	descriptor.SourceSlots = cloneSourceSlots(descriptor.SourceSlots)
	descriptor.Sources = slices.Clone(descriptor.Sources)
	descriptor.ReplyFields = slices.Clone(descriptor.ReplyFields)
	schema, ok := cloneDecisionSchema(descriptor.Schema, 0)
	if !ok {
		return DecisionEvidence{}, decisionFailure(req, 0)
	}
	descriptor.Schema = schema
	req.Decision = &descriptor
	publication := &decisionPublication{}
	req.decisionPublication = publication
	status, err := c.DoJSONStatus(ctx, req, out)
	if err != nil {
		return DecisionEvidence{}, err
	}
	empty := len(publication.body) == 0
	var fields map[ReplyField]retainedSource
	var size int
	fieldsValid := true
	if len(descriptor.ReplyFields) != 0 && publication.absence == NoAbsence && !empty && !publication.opaque {
		fields, size, fieldsValid = retainSchemaDecisionFields(publication.body, descriptor.ReplyFields, descriptor.Schema)
	}
	var scanErr error
	for {
		if err := ctx.Err(); err != nil {
			scanErr = err
		} else {
			var snapshot []string
			snapshot, scanErr = Credentials(ctx)
			if scanErr == nil {
				scanErr = rescreenDecisionPublication(req, snapshot, publication, out)
			}
			scope.mu.Lock()
			if !slices.Equal(snapshot, scope.values) {
				scope.mu.Unlock()
				continue
			}
			break
		}
		scope.mu.Lock()
		break
	}
	defer scope.mu.Unlock()
	if !publication.verified || scope.exhausted || scope.redactionFailed || scope.decisionRevoked || scope.decisionReceiptSequence == ^uint64(0) || ctx.Err() != nil || scanErr != nil || !fieldsValid || size > (1<<20)-scope.decisionSourceBytes {
		clearDecisionOutput(out)
		if err := ctx.Err(); err != nil {
			return DecisionEvidence{}, err
		}
		if scope.decisionRevoked {
			return DecisionEvidence{}, &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision identity revoked; response withheld", Err: ErrDecisionRevoked}
		}
		if scope.exhausted {
			return DecisionEvidence{}, &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: ErrCredentialLimit}
		}
		return DecisionEvidence{}, decisionFailure(req, 0)
	}
	if descriptor.Missing == ReportNotFound {
		return DecisionEvidence{}, nil
	}
	scope.decisionSourceBytes += size
	publication.body = nil
	scope.decisionReceiptSequence++
	publication.accepted = publication.absence == NoAbsence
	route := c.decisionRoutes[descriptor.Route]
	state := &decisionEvidenceState{scope: scope, target: descriptor.Target, request: descriptor, policy: route.Policy, identity: publication.identity, routes: c.decisionRoutes, route: descriptor.Route, credential: publication.credential, publication: publication, sequence: scope.decisionReceiptSequence, fields: fields}
	if empty || publication.opaque {
		state.status = status
		state.empty = true
	}
	if descriptor.Guard != nil {
		state.lock = descriptor.Guard.state
		state.identity = descriptor.Guard.state.identity
	}
	if publication.absence == Absent || publication.absence == CorroboratesAbsence {
		proof := &AbsenceProof{state: state, kind: publication.absence}
		state.absence = proof
		return DecisionEvidence{state: state}, proof
	}
	return DecisionEvidence{state: state}, nil
}

func rescreenDecisionPublication(req Request, credentials []string, publication *decisionPublication, out any) error {
	if publication.absence != NoAbsence || publication.opaque {
		values := make(map[string]bool, len(credentials))
		for _, value := range credentials {
			if value != "" {
				values[value] = true
			}
		}
		if publication.opaque && unsafeResponseBounded(publication.body, values, false, 64) || !publication.opaque && unsafeAbsenceBody(publication.body, values) {
			return decisionFailure(req, 0)
		}
		return nil
	}
	if req.AllowEmptyBody && len(publication.body) == 0 {
		return nil
	}
	if jsonresponse.DecodeExactScreened(publication.body, out, req.Decision.Schema, credentials) != nil {
		return decisionFailure(req, 0)
	}
	return nil
}

func cloneDecisionSchema(schema jsonresponse.ExactSchema, depth int) (jsonresponse.ExactSchema, bool) {
	if depth > 64 {
		return jsonresponse.ExactSchema{}, false
	}
	copy := schema
	copy.Required = append([]string(nil), schema.Required...)
	copy.RequiredNull = append([]string(nil), schema.RequiredNull...)
	copy.Ignored = append([]string(nil), schema.Ignored...)
	if schema.Aliases != nil {
		copy.Aliases = make(map[string]string, len(schema.Aliases))
		for key, value := range schema.Aliases {
			copy.Aliases[key] = value
		}
	}
	if schema.Fields != nil {
		copy.Fields = make(map[string]jsonresponse.ExactSchema, len(schema.Fields))
		for key, value := range schema.Fields {
			child, ok := cloneDecisionSchema(value, depth+1)
			if !ok {
				return jsonresponse.ExactSchema{}, false
			}
			copy.Fields[key] = child
		}
	}
	return copy, true
}

func copyDecisionRoutes(routes map[DecisionRouteID]DecisionRoute) map[DecisionRouteID]DecisionRoute {
	copied := make(map[DecisionRouteID]DecisionRoute, len(routes))
	for id, route := range routes {
		if len(route.OpaqueSuccess) != 0 {
			if !route.NeedsGuard {
				panic("opaque success requires a guarded decision route: " + string(id))
			}
			overlaps := false
			for _, status := range route.OpaqueSuccess {
				if slices.Contains(route.EmptySuccess, status) {
					overlaps = true
					break
				}
			}
			if overlaps {
				panic("opaque and empty success statuses overlap: " + string(id))
			}
		}
		route.Probes = append([]ProbeKind(nil), route.Probes...)
		route.EmptySuccess = append([]int(nil), route.EmptySuccess...)
		route.OpaqueSuccess = append([]int(nil), route.OpaqueSuccess...)
		if route.Create != nil {
			create := *route.Create
			create.Baseline = append([]DecisionRouteID(nil), create.Baseline...)
			create.IDRoutes = append([]DecisionRouteID(nil), create.IDRoutes...)
			route.Create = &create
		}
		if route.Absence != nil {
			absence := *route.Absence
			route.Absence = &absence
		}
		if route.Refusal != nil {
			refusal := *route.Refusal
			route.Refusal = &refusal
		}
		copied[id] = route
	}
	return copied
}

func (c *Client) checkDecisionRoute(req Request, actual *http.Request) error {
	if p := req.decisionProbe; p != nil {
		probeURL, ok := decisionProbeURL(p.route, p.target, req.decisionProbeKind)
		if !ok || p.client != c || p.bearer == "" || req.APIKey != p.bearer || req.Method != http.MethodGet || req.URL != probeURL || !req.Once || !req.NoRedirect || !req.NoCookies || req.Decision == nil || req.decisionPublication == nil || req.Body != nil || len(req.Headers) != 0 {
			return decisionFailure(req, 0)
		}
		if actual != nil && !decisionIdentity(req.Decision, actual, nil) {
			return decisionFailure(req, 0)
		}
		return nil
	}
	if req.Decision == nil {
		return nil
	}
	if req.Decision.Route == "" {
		return decisionFailure(req, 0)
	}
	route, ok := c.decisionRoutes[req.Decision.Route]
	if !ok || route.Match == nil || req.AllowEmptyBody != (len(route.EmptySuccess) > 0) || req.Once != route.Once || req.Idempotent != route.Idempotent || req.SideEffectFree != route.SideEffectFree || route.NeedsGuard && req.Decision.Guard == nil {
		return decisionFailure(req, 0)
	}
	if req.Decision.Missing != FailClosed && (req.Decision.Missing != ReportNotFound || req.Method != http.MethodGet && req.Method != http.MethodHead || route.NeedsGuard || req.Decision.Guard != nil) {
		return decisionFailure(req, 0)
	}
	if (route.Policy == VerifyPrincipal || route.Policy == SameCredential) && !validDecisionProbes(route.Probes) {
		return decisionFailure(req, 0)
	}
	if req.Decision.Pin != nil && (route.Policy != VerifyPrincipal && route.Policy != SameCredential || req.SkipAuth || req.APIKey != "") {
		return decisionFailure(req, 0)
	}
	if req.decisionPublication == nil || (route.Absence == nil && req.Decision.AbsenceRule != "") || (route.Absence != nil && (route.Absence.Name == "" || route.Absence.Match == nil || req.Decision.AbsenceRule != route.Absence.Name)) || (route.Refusal == nil && req.Decision.RefusalRule != "") || (route.Refusal != nil && (route.Refusal.Name == "" || route.Refusal.Match == nil || req.Decision.RefusalRule != route.Refusal.Name)) {
		return decisionFailure(req, 0)
	}
	switch {
	case route.NeedsGuard || req.Decision.Guard != nil:
		guard := req.Decision.Guard
		if guard == nil || guard.state == nil || (route.Policy != VerifyPrincipal && route.Policy != SameCredential && route.Policy != ExactAPIKey) || guard.state.policy != route.Policy || req.SkipAuth {
			return decisionFailure(req, 0)
		}
		if route.NeedsGuard && (guard.state.route.Once != route.Once || guard.state.route.Idempotent != route.Idempotent || guard.state.route.SideEffectFree != route.SideEffectFree) {
			return decisionFailure(req, 0)
		}
		if ((route.Policy == SameCredential || route.Policy == VerifyPrincipal) && (req.APIKey != "" || c.tokenSource == nil)) || (route.Policy == ExactAPIKey && req.APIKey == "") {
			return decisionFailure(req, 0)
		}
	case route.Policy == PublicDecision:
		if !req.SkipAuth || req.APIKey != "" {
			return decisionFailure(req, 0)
		}
	case route.Policy == ExactAPIKey:
		if req.SkipAuth || req.APIKey == "" {
			return decisionFailure(req, 0)
		}
	case (route.Policy != VerifyPrincipal && route.Policy != SameCredential) || req.SkipAuth || req.APIKey != "" || c.tokenSource == nil || c.verifyIdentity == nil:
		return decisionFailure(req, 0)
	}
	if actual != nil && ((!route.NeedsGuard && actual.Method != http.MethodGet && actual.Method != http.MethodHead && !route.SideEffectFree) || !route.Match(req.Decision.Target, actual)) {
		return decisionFailure(req, 0)
	}
	return nil
}

func (c *Client) precheckDecision(ctx context.Context, req Request) error {
	if req.Decision == nil {
		return nil
	}
	if err := checkRequestHeaders(req, true); err != nil {
		return err
	}
	body, err := jsonBody(req.Body)
	if err != nil {
		return decisionFailure(req, 0)
	}
	actual, err := http.NewRequestWithContext(ctx, req.Method, req.URL, nil)
	if err != nil {
		return decisionFailure(req, 0)
	}
	actual.ContentLength = int64(len(body))
	actual.Header.Set("Accept", "application/json")
	if req.Body != nil {
		actual.Header.Set("Content-Type", "application/json")
	}
	if c.userAgent != "" {
		actual.Header.Set("User-Agent", c.userAgent)
	}
	for key, value := range req.Headers {
		if key != "" && value != "" {
			actual.Header.Set(key, value)
		}
	}
	actual.Header.Del("Idempotency-Key")
	actual.Header.Del("X-Idempotency-Key")
	if !decisionIdentity(req.Decision, actual, body) {
		return decisionFailure(req, 0)
	}
	if req.Decision.Guard != nil {
		lock := req.Decision.Guard.state
		scope := CredentialScopeOf(ctx)
		if lock == nil || scope == nil || lock.scope != scope {
			return decisionFailure(req, 0)
		}
		scope.mu.Lock()
		err := checkTargetLock(ctx, req.Decision, lock.credential)
		scope.mu.Unlock()
		if err != nil {
			return decisionFailure(req, 0)
		}
	}
	return c.checkDecisionRoute(req, actual)
}

func (c *Client) decodeDecisionSuccess(ctx context.Context, req Request, status int, body []byte, out any) (int, error) {
	if req.Decision != nil && containsStatus(c.decisionRoutes[req.Decision.Route].OpaqueSuccess, status) {
		if out != nil || len(req.Decision.ReplyFields) != 0 {
			return status, decisionFailure(req, 0)
		}
		if err := decisionScreen(ctx, req, body); err != nil {
			return status, err
		}
		req.decisionPublication.opaque = true
		return status, nil
	}
	if req.Decision != nil && len(body) == 0 && !containsStatus(c.decisionRoutes[req.Decision.Route].EmptySuccess, status) {
		return status, decisionFailure(req, 0)
	}
	return decodeSuccessBody(ctx, req, status, body, out)
}

func decisionFailure(req Request, status int) *APIError {
	if status >= http.StatusBadRequest {
		status = 0
	}
	return &APIError{Operation: req.Operation, StatusCode: status, Code: "InvalidResponse", Message: "invalid decision response; body withheld"}
}

func decisionIdentity(d *DecisionRequest, req *http.Request, body []byte) bool {
	if d == nil {
		return true
	}
	if req == nil || req.URL == nil || d.Method == "" {
		return false
	}
	expected, err := url.Parse(d.URL)
	if err != nil || expected.Scheme == "" || expected.Host == "" || expected.Opaque != "" || expected.User != nil || expected.Fragment != "" {
		return false
	}
	return req.Method == d.Method && req.URL.Scheme == expected.Scheme && req.URL.Host == expected.Host && req.URL.EscapedPath() == expected.EscapedPath() && req.URL.RawQuery == expected.RawQuery && req.URL.ForceQuery == expected.ForceQuery && req.Host == expected.Host && req.URL.Opaque == "" && req.URL.User == nil && req.URL.Fragment == "" && decisionSelectors(d.Selectors, req, body)
}

func decisionSelectors(selectors []SlotValue, req *http.Request, body []byte) bool {
	seen := make(map[RequestSlot]bool, len(selectors))
	for _, selector := range selectors {
		slot := selector.Slot
		if slot.Kind == HeaderValue {
			slot.Name = strings.ToLower(slot.Name)
		}
		if seen[slot] || selector.Absent && selector.Value != "" {
			return false
		}
		seen[slot] = true
		var values []string
		switch selector.Slot.Kind {
		case QueryValue:
			query, err := url.ParseQuery(req.URL.RawQuery)
			if err != nil {
				return false
			}
			values = query[selector.Slot.Name]
		case HeaderValue:
			if !safeWireHeaderValue(selector.Value) {
				return false
			}
			if strings.EqualFold(selector.Slot.Name, "Authorization") || strings.EqualFold(selector.Slot.Name, "Cookie") || strings.EqualFold(selector.Slot.Name, "Cookie2") {
				return false
			}
			values = req.Header.Values(selector.Slot.Name)
		case PathSegment:
			index, err := strconv.Atoi(selector.Slot.Name)
			segments := strings.Split(strings.TrimPrefix(req.URL.EscapedPath(), "/"), "/")
			if err != nil || index < 0 || strconv.Itoa(index) != selector.Slot.Name || index >= len(segments) {
				return false
			}
			value, err := url.PathUnescape(segments[index])
			if err != nil {
				return false
			}
			values = []string{value}
		case JSONValue, JSONKey:
			if !matchJSONSelector(selector, body) {
				return false
			}
			continue
		default:
			return false
		}
		if selector.Absent {
			if len(values) != 0 {
				return false
			}
		} else if len(values) != 1 || values[0] != selector.Value {
			return false
		}
	}
	return true
}

func decisionCredential(req *http.Request, credential string) bool {
	values := req.Header.Values("Authorization")
	if credential == "" {
		return len(values) == 0
	}
	return len(values) == 1 && values[0] == "Bearer "+credential
}

func decisionScreen(ctx context.Context, req Request, body []byte) error {
	if req.Decision == nil {
		return nil
	}
	credentials, err := Credentials(ctx)
	if err != nil {
		return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: err}
	}
	values := make(map[string]bool, len(credentials))
	for _, value := range credentials {
		if value != "" {
			values[value] = true
		}
	}
	if unsafeResponseBounded(body, values, false, 64) {
		return decisionFailure(req, 0)
	}
	return nil
}

type decisionRoundTripper struct{ base http.RoundTripper }

func (d decisionRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := d.base.RoundTrip(req)
	if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Header = resp.Header.Clone()
		resp.Header.Del("Location")
	}
	return resp, err
}

func decisionRedirectClient(base *http.Client) *http.Client {
	cp := *base
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	cp.Transport = decisionRoundTripper{base: transport}
	return &cp
}

func decisionStatusError(req Request, status int) error {
	if status == http.StatusNotFound {
		if req.Decision != nil && req.Decision.Missing == ReportNotFound {
			return &APIError{Operation: req.Operation, StatusCode: status, Code: "NotFound", Message: "resource not found", Err: ErrNotFound}
		}
		return decisionFailure(req, 0)
	}
	return &APIError{Operation: req.Operation, StatusCode: status, Message: "decision request failed", Retryable: req.retryable(status)}
}

func decisionClient(req Request, client *http.Client) *http.Client {
	if req.Decision == nil {
		return client
	}
	return decisionRedirectClient(client)
}

func checkRequestHeaders(req Request, screened bool) error {
	if screened || req.Decision != nil {
		for key, value := range req.Headers {
			if req.Decision != nil && (strings.EqualFold(key, "Host") || strings.EqualFold(key, "Content-Length")) {
				return decisionFailure(req, 0)
			}
			if value != "" && (strings.EqualFold(key, "Cookie") || strings.EqualFold(key, "Cookie2") || req.Decision != nil && strings.EqualFold(key, "Authorization")) {
				message := "screened request cannot use cookies"
				if req.Decision != nil {
					message += " or authorization"
				}
				return &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: message}
			}
		}
	}
	return nil
}

func clearDecisionOutput(out any) {
	value := reflect.ValueOf(out)
	if value.IsValid() && value.Kind() == reflect.Pointer && !value.IsNil() && value.Elem().CanSet() {
		value.Elem().SetZero()
	}
}
