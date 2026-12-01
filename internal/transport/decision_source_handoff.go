package transport

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

func decisionResponseSources(request *DecisionRequest, actual *http.Request, body []byte) bool {
	if len(request.SourceSlots) != len(request.Sources) {
		return false
	}
	for i, slot := range request.SourceSlots {
		binding := request.Sources[i].state
		if binding == nil {
			return false
		}
		value := binding.value
		if slot.Slot.Kind == JSONKey && json.Unmarshal([]byte(value), &value) != nil {
			return false
		}
		if !decisionSelectors([]SlotValue{{Slot: slot.Slot, Value: value}}, actual, body) {
			return false
		}
	}
	return true
}

func decisionSourceHandoff(scope *CredentialScope, request *DecisionRequest, actual *http.Request, body []byte, credential string, identity VerifiedIdentity) bool {
	if len(request.SourceSlots) != len(request.Sources) {
		return false
	}
	seen := make(map[RequestSlot]bool, len(request.SourceSlots))
	var first *decisionEvidenceState
	for i, slot := range request.SourceSlots {
		normalized := slot.Slot
		if normalized.Kind == HeaderValue {
			normalized.Name = strings.ToLower(normalized.Name)
		}
		if seen[normalized] {
			return false
		}
		seen[normalized] = true
		binding := request.Sources[i].state
		if binding == nil || !reflect.DeepEqual(binding.slot, slot) || len(binding.sources) != len(slot.Inputs) || len(binding.sources) == 0 {
			return false
		}
		for j, source := range binding.sources {
			if source.state == nil || source.state.receipt == nil {
				return false
			}
			s := source.state
			receipt := s.receipt
			if first == nil {
				first = receipt
			}
			if receipt.policy != first.policy || receipt.identity != first.identity || receipt.credential != first.credential || receipt.identity != identity {
				return false
			}
			if request.Target.Project.ID != "" && (identity.Project != request.Target.Project || receipt.target.Project.ID != "" && receipt.target.Project != request.Target.Project) {
				return false
			}
			input := slot.Inputs[j]
			field, ok := receipt.fields[s.field]
			if !ok || receipt.scope != scope || receipt.credential != credential || input.Receipt.state != receipt || input.Field != s.field || !screenSource(scope, field.raw, field.canonical, field.text, binding.value) {
				return false
			}
			if request.Guard != nil && (request.Guard.state == nil || receipt.policy != request.Guard.state.policy || receipt.identity != request.Guard.state.identity) {
				return false
			}
		}
		value := binding.value
		if slot.Slot.Kind == JSONKey {
			if json.Unmarshal([]byte(value), &value) != nil {
				return false
			}
		}
		if !decisionSelectors([]SlotValue{{Slot: slot.Slot, Value: value}}, actual, body) {
			return false
		}
		if !screenSourceWire(scope, slot.Slot, actual, body) {
			return false
		}
	}
	return true
}

func screenSourceWire(scope *CredentialScope, slot RequestSlot, request *http.Request, body []byte) bool {
	switch slot.Kind {
	case PathSegment:
		index, err := strconv.Atoi(slot.Name)
		parts := strings.Split(strings.TrimPrefix(request.URL.EscapedPath(), "/"), "/")
		return err == nil && index >= 0 && index < len(parts) && screenSource(scope, parts[index])
	case QueryValue:
		for _, part := range strings.Split(request.URL.RawQuery, "&") {
			key, _, _ := strings.Cut(part, "=")
			decoded, err := url.QueryUnescape(key)
			if err != nil {
				return false
			}
			if decoded == slot.Name && !screenSource(scope, part) {
				return false
			}
		}
		return true
	case HeaderValue:
		return screenSource(scope, request.Header.Values(slot.Name)...)
	case JSONValue, JSONKey:
		field := ReplyField{Pointer: slot.Name, Key: slot.Kind == JSONKey}
		retained, _, ok := retainDecisionFields(body, []ReplyField{field})
		value, found := retained[field]
		return ok && found && screenSource(scope, value.raw, value.canonical, value.text)
	default:
		return false
	}
}
