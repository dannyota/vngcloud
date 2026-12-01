package transport

import (
	"context"
	"testing"
)

func TestBindTargetRejectsIncompleteBaseline(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	route := DecisionRoute{Policy: SameCredential, NeedsGuard: true, Create: &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDFromInventory: true}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, policy: SameCredential, route: "inventory", routes: map[DecisionRouteID]DecisionRoute{"create": route}}}
	if _, err := BindTarget(ctx, []DecisionEvidence{evidence}, DecisionRequest{Route: "create"}); err == nil {
		t.Fatal("accepted incomplete baseline inventory")
	}
}

func TestBindTargetRejectsDifferentScope(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	_, other := WithCredentialScope(context.Background())
	target := DecisionTarget{ResourceID: "one"}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: other, target: target, policy: SameCredential, routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: SameCredential, NeedsGuard: true}}}}
	if _, err := BindTarget(ctx, []DecisionEvidence{evidence}, DecisionRequest{Route: "delete", Target: target}); err == nil {
		t.Fatal("accepted evidence from another scope")
	}
}

func TestTargetLockRejectsChangedSelector(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := DecisionTarget{ResourceID: "one"}
	descriptor := DecisionRequest{Route: "delete", Target: target, Method: "DELETE", URL: "https://example.test/one", Selectors: []SlotValue{{Slot: RequestSlot{Kind: HeaderValue, Name: "project"}, Value: "one"}}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, credential: "token", routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: SameCredential, NeedsGuard: true}}}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	descriptor.Guard = lock
	descriptor.Selectors[0].Value = "two"
	if checkTargetLock(ctx, &descriptor, "token") == nil {
		t.Fatal("accepted a changed selector")
	}
}

func TestBindTargetRejectsPolicyDowngrade(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := DecisionTarget{ResourceID: "one"}
	write := DecisionRequest{Route: "delete", Target: target}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: VerifyPrincipal, NeedsGuard: true}}}}
	if _, err := BindTarget(ctx, []DecisionEvidence{evidence}, write); err == nil {
		t.Fatal("accepted a policy downgrade")
	}
}

func TestBindTargetFreezesSourceSlots(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	target := DecisionTarget{ResourceID: "one"}
	write := DecisionRequest{Route: "delete", Target: target, SourceSlots: []SourceSlot{{Inputs: []SourceInput{{Read: DecisionRead{Selectors: []SlotValue{{Value: "initial"}}}}}}}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: target, policy: SameCredential, routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: SameCredential, NeedsGuard: true}}}}
	lock, err := BindTarget(ctx, []DecisionEvidence{evidence}, write)
	if err != nil {
		t.Fatal(err)
	}
	write.SourceSlots[0].Inputs[0].Read.Selectors[0].Value = "changed"
	if lock.state.request.SourceSlots[0].Inputs[0].Read.Selectors[0].Value != "initial" {
		t.Fatal("source slots changed after binding")
	}
}

func TestBindTargetRejectsChangedTarget(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	read := DecisionTarget{ResourceID: "one"}
	write := DecisionRequest{Route: "delete", Target: DecisionTarget{ResourceID: "two"}}
	evidence := DecisionEvidence{state: &decisionEvidenceState{scope: scope, target: read, policy: SameCredential, routes: map[DecisionRouteID]DecisionRoute{"delete": {Policy: SameCredential, NeedsGuard: true}}}}
	if _, err := BindTarget(ctx, []DecisionEvidence{evidence}, write); err == nil {
		t.Fatal("accepted a different target")
	}
}
