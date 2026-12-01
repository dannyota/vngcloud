package transport

import (
	"context"
	"errors"
	"reflect"
	"slices"
)

var errDecisionLock = errors.New("invalid decision target lock")

type decisionEvidenceState struct {
	absence     *AbsenceProof
	scope       *CredentialScope
	target      DecisionTarget
	request     DecisionRequest
	policy      IdentityPolicy
	identity    VerifiedIdentity
	credential  string
	routes      map[DecisionRouteID]DecisionRoute
	route       DecisionRouteID
	lock        *targetLockState
	publication *decisionPublication
	sequence    uint64
	probe       *IdentityProbe
	probeKind   ProbeKind
	status      int
	empty       bool
	scan        *inventoryScanState
	fields      map[ReplyField]retainedSource
}

type targetLockState struct {
	scope         *CredentialScope
	request       DecisionRequest
	policy        IdentityPolicy
	identity      VerifiedIdentity
	credential    string
	route         DecisionRoute
	baseline      map[*decisionEvidenceState]bool
	baselineIDs   map[string]bool
	baselineScans map[DecisionRouteID]*inventoryScanState
	createdID     string
	publication   *decisionPublication
	waits         map[waitKey]DecisionRequest
	routes        map[DecisionRouteID]DecisionRoute
}

type sourceState struct {
	receipt *decisionEvidenceState
	value   string
	field   ReplyField
	raw     string
}

type sourceBindingState struct {
	slot    SourceSlot
	sources []Source
	value   string
}

// BindTarget locks a mutation to matching live decision evidence.
func BindTarget(ctx context.Context, receipts []DecisionEvidence, request DecisionRequest) (*TargetLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(receipts) == 0 || receipts[0].state == nil || request.Guard != nil {
		return nil, errDecisionLock
	}
	first := receipts[0].state
	if first.scope == nil || first.scope != CredentialScopeOf(ctx) {
		return nil, errDecisionLock
	}
	first.scope.mu.Lock()
	defer first.scope.mu.Unlock()
	if first.scope.decisionRevoked {
		return nil, ErrDecisionRevoked
	}
	if first.scope.exhausted {
		return nil, ErrCredentialLimit
	}
	if first.scope.redactionFailed {
		return nil, ErrRedactionLimit
	}
	route, ok := first.routes[request.Route]
	if !ok || !route.NeedsGuard || route.Policy != first.policy || !reflect.DeepEqual(first.target, request.Target) {
		return nil, errDecisionLock
	}
	baseline := make(map[*decisionEvidenceState]bool, len(receipts))
	for _, receipt := range receipts {
		s := receipt.state
		if s == nil || s.scope != first.scope || s.policy != first.policy || s.identity != first.identity || s.credential != first.credential || !reflect.DeepEqual(s.target, first.target) || s.request.Route != "" && !reflect.DeepEqual(s.request.Target, s.target) || !preflightReceipt(s, route) {
			return nil, errDecisionLock
		}
		baseline[s] = true
	}
	baselineIDs := make(map[string]bool)
	baselineScans := make(map[DecisionRouteID]*inventoryScanState)
	if route.Create != nil {
		if request.Target.ResourceID != "" || !bindCreateBaseline(route.Create, receipts, baselineIDs, baselineScans) {
			return nil, errDecisionLock
		}
	}
	if first.policy == SameCredential && first.credential != "" {
		if first.scope.decisionBearerBound && first.scope.decisionBearer != first.credential {
			first.scope.decisionRevoked = true
			return nil, ErrDecisionRevoked
		}
		first.scope.decisionBearer = first.credential
		first.scope.decisionBearerBound = true
	}
	route = copyDecisionRoutes(map[DecisionRouteID]DecisionRoute{request.Route: route})[request.Route]
	request.Target.ParentIDs = slices.Clone(request.Target.ParentIDs)
	request.Selectors = slices.Clone(request.Selectors)
	request.SourceSlots = cloneSourceSlots(request.SourceSlots)
	request.Sources = slices.Clone(request.Sources)
	return &TargetLock{state: &targetLockState{scope: first.scope, request: request, policy: first.policy, identity: first.identity, credential: first.credential, route: route, baseline: baseline, baselineIDs: baselineIDs, baselineScans: baselineScans, routes: copyDecisionRoutes(first.routes)}}, nil
}

// BindCreatedID binds the one identifier new in the after scan to the accepted mutation.
func (l *TargetLock) BindCreatedID(ctx context.Context, acceptance DecisionEvidence, baseline, after InventoryScan, source Source) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if l == nil || l.state == nil || l.state.scope != CredentialScopeOf(ctx) || acceptance.state == nil || source.state == nil || source.state.receipt == nil {
		return "", errDecisionLock
	}
	lock := l.state
	lock.scope.mu.Lock()
	defer lock.scope.mu.Unlock()
	if lock.scope.decisionRevoked {
		return "", ErrDecisionRevoked
	}
	if lock.scope.exhausted {
		return "", ErrCredentialLimit
	}
	if lock.scope.redactionFailed {
		return "", ErrRedactionLimit
	}
	if lock.route.Create == nil || lock.createdID != "" || source.state.value == "" || lock.baselineIDs[source.state.value] {
		return "", errDecisionLock
	}
	accept := acceptance.state
	if accept.scope != lock.scope || accept.lock != lock || accept.publication == nil || accept.publication != lock.publication || !accept.publication.verified || !accept.publication.accepted || accept.route != lock.request.Route || accept.policy != lock.policy || accept.identity != lock.identity || accept.credential != lock.credential || !reflect.DeepEqual(accept.target, lock.request.Target) {
		return "", errDecisionLock
	}
	selected := source.state.receipt
	if selected.empty {
		return "", errDecisionLock
	}
	retained, retainedOK := selected.fields[source.state.field]
	if !retainedOK || retained.invalidNumber || retained.text != source.state.value || !screenSource(lock.scope, source.state.value, source.state.raw, retained.raw, retained.canonical, retained.text) {
		return "", errDecisionLock
	}
	if selected.scope != lock.scope || selected.policy != lock.policy || selected.identity != lock.identity || selected.credential != lock.credential || !reflect.DeepEqual(selected.target, lock.request.Target) {
		return "", errDecisionLock
	}
	allowed := false
	for _, route := range lock.route.Create.IDRoutes {
		allowed = allowed || route == selected.route
	}
	if !allowed {
		return "", errDecisionLock
	}
	if lock.route.Create.IDFromInventory {
		if !lock.uniqueNewID(baseline, after, selected, accept, source.state.value) {
			return "", errDecisionLock
		}
	} else if selected != accept {
		return "", errDecisionLock
	}
	lock.createdID = source.state.value
	return lock.createdID, nil
}

func checkTargetLock(ctx context.Context, request *DecisionRequest, credential string) error {
	if request == nil || request.Guard == nil || request.Guard.state == nil {
		return errDecisionLock
	}
	lock := request.Guard.state
	frozen := lock.request
	if lock.scope == nil || lock.scope != CredentialScopeOf(ctx) {
		return errDecisionLock
	}
	if lock.policy == SameCredential && credential != "" && credential != lock.credential {
		lock.scope.decisionRevoked = true
		return ErrDecisionRevoked
	}
	if lock.scope.decisionRevoked {
		return ErrDecisionRevoked
	}
	if credential == "" || credential != lock.credential {
		return errDecisionLock
	}
	if request.Route != frozen.Route {
		wait, ok := lock.waitDescriptor(request)
		if !ok {
			return errDecisionLock
		}
		frozen = wait
	}
	if request.Route != frozen.Route || request.Method != frozen.Method || request.URL != frozen.URL || !reflect.DeepEqual(request.Target, frozen.Target) || !reflect.DeepEqual(request.Selectors, frozen.Selectors) || !reflect.DeepEqual(request.SourceSlots, frozen.SourceSlots) || !reflect.DeepEqual(request.Sources, frozen.Sources) || request.AbsenceRule != frozen.AbsenceRule || request.RefusalRule != frozen.RefusalRule {
		return errDecisionLock
	}
	return nil
}

func cloneSourceSlots(slots []SourceSlot) []SourceSlot {
	if slots == nil {
		return nil
	}
	result := make([]SourceSlot, len(slots))
	for i, slot := range slots {
		result[i] = slot
		result[i].Inputs = slices.Clone(slot.Inputs)
		for j := range result[i].Inputs {
			read := &result[i].Inputs[j].Read
			read.Target.ParentIDs = slices.Clone(read.Target.ParentIDs)
			read.Selectors = slices.Clone(read.Selectors)
		}
	}
	return result
}
