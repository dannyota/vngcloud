package transport

import (
	"context"
	"testing"
)

func TestInvalidDecisionEvidenceRefuses(t *testing.T) {
	ctx := context.Background()
	if _, err := SelectSource(ctx, DecisionEvidence{}, ReplyField{}); err == nil {
		t.Fatal("selected an unverified source")
	}
	if _, err := BindSource(ctx, SourceSlot{}, nil, nil); err == nil {
		t.Fatal("bound an unverified source")
	}
	if _, err := (&IdentityProbe{}).Read(ctx, CallerProbe, nil); err == nil {
		t.Fatal("accepted an unimplemented probe")
	}
	if _, _, err := New(Config{}).ResolveDecisionIdentity(ctx, Request{}); err == nil {
		t.Fatal("accepted an unverified identity")
	}
}
