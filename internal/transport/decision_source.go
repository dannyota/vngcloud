package transport

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// SelectSource selects a declared field from a published receipt.
func SelectSource(ctx context.Context, evidence DecisionEvidence, field ReplyField) (Source, error) {
	if err := ctx.Err(); err != nil {
		return Source{}, err
	}
	receipt := evidence.state
	if receipt == nil || receipt.scope == nil || receipt.scope != CredentialScopeOf(ctx) {
		return Source{}, errDecisionUnavailable
	}
	receipt.scope.mu.Lock()
	defer receipt.scope.mu.Unlock()
	if receipt.scope.decisionRevoked || receipt.scope.exhausted || receipt.scope.redactionFailed || receipt.publication == nil || !receipt.publication.accepted {
		return Source{}, errDecisionUnavailable
	}
	retained, ok := receipt.fields[field]
	if !ok || retained.invalidNumber || !screenSource(receipt.scope, retained.raw, retained.canonical, retained.text) {
		return Source{}, errDecisionUnavailable
	}
	return Source{state: &sourceState{receipt: receipt, value: retained.text, field: field, raw: retained.raw}}, nil
}

func screenSource(scope *CredentialScope, values ...string) bool {
	for _, secret := range scope.values {
		if secret == "" {
			continue
		}
		for _, value := range values {
			if strings.Contains(value, secret) {
				return false
			}
		}
	}
	return true
}

// BindSource freezes a derived value from ordered receipt fields.
func BindSource(ctx context.Context, slot SourceSlot, sources []Source, transform SourceTransform) (SourceBinding, error) {
	if err := ctx.Err(); err != nil {
		return SourceBinding{}, err
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil || len(sources) == 0 || len(slot.Inputs) != len(sources) || transform == nil {
		return SourceBinding{}, errDecisionUnavailable
	}
	scope.mu.Lock()
	if scope.decisionRevoked || scope.exhausted || scope.redactionFailed {
		scope.mu.Unlock()
		return SourceBinding{}, errDecisionUnavailable
	}
	values := make([]string, len(sources))
	pages := map[*decisionEvidenceState]bool{}
	rows := map[DecisionRouteID]int{}
	var first *decisionEvidenceState
	for i, source := range sources {
		if source.state == nil || source.state.receipt == nil {
			scope.mu.Unlock()
			return SourceBinding{}, errDecisionUnavailable
		}
		s := source.state
		receipt := s.receipt
		input := slot.Inputs[i]
		if first == nil {
			first = receipt
		}
		read := DecisionRead{Route: receipt.route, Target: receipt.target, URL: receipt.request.URL, Selectors: receipt.request.Selectors}
		field, ok := receipt.fields[s.field]
		route, routeOK := receipt.routes[receipt.route]
		if receipt.scope != scope || receipt.policy != first.policy || receipt.identity != first.identity || receipt.credential != first.credential || input.Receipt.state != receipt || input.Field != s.field || !reflect.DeepEqual(input.Read, read) || !ok || !routeOK || route.MaxPages < 0 || route.MaxRows < 0 || !screenSource(scope, field.raw, field.canonical, field.text) {
			scope.mu.Unlock()
			return SourceBinding{}, errDecisionUnavailable
		}
		if (route.MaxPages == 0 || route.MaxRows == 0) && len(sources) > 1 {
			scope.mu.Unlock()
			return SourceBinding{}, errDecisionUnavailable
		}
		pages[receipt] = true
		rows[receipt.route]++
		maxPages, maxRows := route.MaxPages, route.MaxRows
		if maxPages == 0 {
			maxPages = 1
		}
		if maxRows == 0 {
			maxRows = 1
		}
		routePages := 0
		for page := range pages {
			if page.route == receipt.route {
				routePages++
			}
		}
		if routePages > maxPages || rows[receipt.route] > maxRows {
			scope.mu.Unlock()
			return SourceBinding{}, errDecisionUnavailable
		}
		values[i] = field.canonical
	}
	scope.mu.Unlock()
	result, err := transform(slices.Clone(values))
	if err != nil {
		return SourceBinding{}, errDecisionUnavailable
	}
	if len(result) > 1<<20 || !json.Valid([]byte(result)) {
		return SourceBinding{}, errDecisionUnavailable
	}
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(result))
	decoder.UseNumber()
	if decoder.Decode(&decoded) != nil {
		return SourceBinding{}, errDecisionUnavailable
	}
	switch decoded.(type) {
	case string, bool, json.Number, nil:
	default:
		return SourceBinding{}, errDecisionUnavailable
	}
	if number, ok := decoded.(json.Number); ok {
		normal, valid := canonicalSourceNumber(string(number))
		if !valid {
			return SourceBinding{}, errDecisionUnavailable
		}
		decoded = json.Number(normal)
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		return SourceBinding{}, errDecisionUnavailable
	}
	value := string(canonical)
	if slot.Slot.Kind != JSONValue && slot.Slot.Kind != JSONKey {
		if text, ok := decoded.(string); ok {
			value = text
		}
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if ctx.Err() != nil || scope.decisionRevoked || scope.exhausted || scope.redactionFailed || !screenSource(scope, result, value) {
		return SourceBinding{}, errDecisionUnavailable
	}
	frozen := cloneSourceSlots([]SourceSlot{slot})[0]
	return SourceBinding{state: &sourceBindingState{slot: frozen, sources: slices.Clone(sources), value: value}}, nil
}

// Value returns the frozen derived value.
func (binding SourceBinding) Value() string {
	if binding.state == nil {
		return ""
	}
	return binding.state.value
}
