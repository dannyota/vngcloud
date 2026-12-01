package transport

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
)

type decisionAttemptKey struct{}

func hasJSONDecision(d *DecisionRequest) bool {
	if hasJSONSelector(d.Selectors) {
		return true
	}
	for _, slot := range d.SourceSlots {
		if slot.Slot.Kind == JSONValue || slot.Slot.Kind == JSONKey {
			return true
		}
	}
	return false
}

func hasJSONSelector(selectors []SlotValue) bool {
	for _, selector := range selectors {
		if selector.Slot.Kind == JSONValue || selector.Slot.Kind == JSONKey {
			return true
		}
	}
	return false
}

func matchJSONSelector(selector SlotValue, body []byte) bool {
	if jsonresponse.Validate(body) != nil {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return false
	}
	pointer := selector.Slot.Name
	if pointer != "" && !strings.HasPrefix(pointer, "/") {
		return false
	}
	var key string
	var objectKey bool
	present := true
	if pointer != "" {
		parts := strings.Split(pointer[1:], "/")
		for partIndex, part := range parts {
			var decoded strings.Builder
			for i := 0; i < len(part); i++ {
				if part[i] != '~' {
					decoded.WriteByte(part[i])
					continue
				}
				i++
				if i >= len(part) || (part[i] != '0' && part[i] != '1') {
					return false
				}
				if part[i] == '0' {
					decoded.WriteByte('~')
				} else {
					decoded.WriteByte('/')
				}
			}
			key = decoded.String()
			objectKey = false
			switch container := value.(type) {
			case map[string]any:
				objectKey = true
				value, present = container[key]
			case []any:
				if selector.Slot.Kind == JSONKey && partIndex == len(parts)-1 {
					return false
				}
				index, err := strconv.Atoi(key)
				if err != nil || index < 0 || strconv.Itoa(index) != key {
					return false
				}
				if index >= len(container) {
					present = false
				} else {
					value = container[index]
				}
			default:
				return false
			}
			if !present {
				if partIndex != len(parts)-1 {
					return false
				}
				break
			}
		}
	}
	if selector.Absent {
		return !present
	}
	if !present {
		return false
	}
	if selector.Slot.Kind == JSONKey {
		return objectKey && key == selector.Value
	}
	expectedDecoder := json.NewDecoder(strings.NewReader(selector.Value))
	expectedDecoder.UseNumber()
	var expected any
	if jsonresponse.Validate([]byte(selector.Value)) != nil || expectedDecoder.Decode(&expected) != nil {
		return false
	}
	return decisionJSONEqual(value, expected)
}

func decisionJSONEqual(left, right any) bool {
	switch value := left.(type) {
	case json.Number:
		other, ok := right.(json.Number)
		if !ok {
			return false
		}
		a, validA := canonicalSourceNumber(string(value))
		b, validB := canonicalSourceNumber(string(other))
		return validA && validB && a == b
	case []any:
		other, ok := right.([]any)
		if !ok || len(value) != len(other) {
			return false
		}
		for i := range value {
			if !decisionJSONEqual(value[i], other[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		other, ok := right.(map[string]any)
		if !ok || len(value) != len(other) {
			return false
		}
		for key, item := range value {
			counterpart, found := other[key]
			if !found || !decisionJSONEqual(item, counterpart) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(left, right)
	}
}
