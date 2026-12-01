package transport

import (
	"context"
	"net/http"
	"testing"
)

func TestDecisionJSONSelectorDoesNotTreatInvalidParentAsAbsent(t *testing.T) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	selector := []SlotValue{{Slot: RequestSlot{Kind: JSONValue, Name: "/project/id"}, Absent: true}}
	if decisionSelectors(selector, req, []byte(`{"project":"not-an-object"}`)) {
		t.Fatal("accepted an invalid parent as an absent field")
	}
	if !decisionSelectors(selector, req, []byte(`{"project":{}}`)) {
		t.Fatal("rejected a field that is actually absent")
	}
}

func TestDecisionJSONSelectorMatchesValue(t *testing.T) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	selector := []SlotValue{{Slot: RequestSlot{Kind: JSONValue, Name: "/project/id"}, Value: `"project-1"`}}
	if !decisionSelectors(selector, req, []byte(`{"project":{"id":"project-1"}}`)) {
		t.Fatal("rejected matching selector")
	}
	if decisionSelectors(selector, req, []byte(`{"project":{"id":"project-2"}}`)) {
		t.Fatal("accepted a different selector")
	}
	if decisionSelectors(selector, req, []byte(`{"project":{"id":"project-1","id":"project-2"}}`)) {
		t.Fatal("accepted duplicate JSON keys")
	}
}

func TestDecisionJSONSelectorDecimalEquivalence(t *testing.T) {
	if !matchJSONSelector(SlotValue{Slot: RequestSlot{Kind: JSONValue, Name: "/amount"}, Value: "123456789012345678900"}, []byte(`{"amount":1.234567890123456789e20}`)) {
		t.Fatal("equal decimals did not match")
	}
	if matchJSONSelector(SlotValue{Slot: RequestSlot{Kind: JSONValue, Name: "/amount"}, Value: "123456789012345678901"}, []byte(`{"amount":1.234567890123456789e20}`)) {
		t.Fatal("distinct decimals matched")
	}
}
