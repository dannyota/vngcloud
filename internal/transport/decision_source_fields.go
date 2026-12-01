package transport

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
)

type retainedSource struct {
	raw, canonical, text string
	invalidNumber        bool
}

func retainDecisionFields(body []byte, declarations []ReplyField) (map[ReplyField]retainedSource, int, bool) {
	return retainSelectedDecisionFields(body, declarations, nil)
}

func retainSchemaDecisionFields(body []byte, declarations []ReplyField, schema jsonresponse.ExactSchema) (map[ReplyField]retainedSource, int, bool) {
	return retainSelectedDecisionFields(body, declarations, &schema)
}

func retainSelectedDecisionFields(body []byte, declarations []ReplyField, schema *jsonresponse.ExactSchema) (map[ReplyField]retainedSource, int, bool) {
	fields := make(map[ReplyField]retainedSource)
	size := 0
	for _, declaration := range declarations {
		if declaration.Key && declaration.ArrayLength {
			return nil, 0, false
		}
		parts, ok := sourcePointer(declaration.Pointer)
		if !ok {
			return nil, 0, false
		}
		if !collectDecisionFields(json.RawMessage(body), parts, "", "", declaration, fields, &size, schema) {
			return nil, 0, false
		}
	}
	return fields, size, true
}

func sourcePointer(pointer string) ([]string, bool) {
	if pointer == "" {
		return nil, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	parts := strings.Split(pointer[1:], "/")
	for i, part := range parts {
		var b strings.Builder
		for j := 0; j < len(part); j++ {
			if part[j] != '~' {
				b.WriteByte(part[j])
				continue
			}
			j++
			if j >= len(part) || (part[j] != '0' && part[j] != '1') {
				return nil, false
			}
			if part[j] == '0' {
				b.WriteByte('~')
			} else {
				b.WriteByte('/')
			}
		}
		parts[i] = b.String()
	}
	return parts, true
}

func sourceEscape(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "~", "~0"), "/", "~1")
}

func collectDecisionFields(raw json.RawMessage, parts []string, pointer, rawKey string, declaration ReplyField, fields map[ReplyField]retainedSource, size *int, schema *jsonresponse.ExactSchema) bool {
	raw = bytes.TrimSpace(raw)
	if len(parts) == 0 {
		var value any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&value) != nil {
			return false
		}
		selectedRaw := string(raw)
		if declaration.Key {
			if rawKey == "" {
				return false
			}
			selectedRaw = rawKey
			if json.Unmarshal([]byte(rawKey), &value) != nil {
				return false
			}
		} else if declaration.ArrayLength {
			array, ok := value.([]any)
			if !ok {
				return false
			}
			value = json.Number(strconv.Itoa(len(array)))
		}
		switch value.(type) {
		case string, bool, json.Number, nil:
		default:
			return false
		}
		invalidNumber := false
		if number, ok := value.(json.Number); ok {
			invalidNumber = len(number) > 64 || strings.ContainsAny(string(number), "eE")
			if !invalidNumber {
				normal, valid := canonicalSourceNumber(string(number))
				if !valid {
					return false
				}
				value = json.Number(normal)
			}
		}
		canonical, err := json.Marshal(value)
		if err != nil {
			return false
		}
		text := string(canonical)
		if s, ok := value.(string); ok {
			text = s
		}
		field := declaration
		field.Pointer = pointer
		if _, exists := fields[field]; exists {
			return false
		}
		if len(selectedRaw) > (1<<20)-*size {
			return false
		}
		*size += len(selectedRaw)
		fields[field] = retainedSource{raw: strings.Clone(selectedRaw), canonical: string(canonical), text: text, invalidNumber: invalidNumber}
		return true
	}
	part := parts[0]
	switch {
	case len(raw) > 0 && raw[0] == '[':
		var array []json.RawMessage
		if json.Unmarshal(raw, &array) != nil {
			return false
		}
		for i, child := range array {
			index := strconv.Itoa(i)
			if part != "*" && part != index {
				continue
			}
			if !collectDecisionFields(child, parts[1:], pointer+"/"+index, "", declaration, fields, size, schema) {
				return false
			}
		}
		return true
	case len(raw) > 0 && raw[0] == '{':
		childSchema := schema
		if schema != nil {
			child, ok := schema.DeclaredField(part)
			if !ok {
				return true
			}
			childSchema = &child
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if _, err := decoder.Token(); err != nil {
			return false
		}
		for decoder.More() {
			start := int(decoder.InputOffset())
			token, err := decoder.Token()
			if err != nil {
				return false
			}
			end := int(decoder.InputOffset())
			key, ok := token.(string)
			if !ok {
				return false
			}
			var child json.RawMessage
			if decoder.Decode(&child) != nil {
				return false
			}
			if key != part {
				continue
			}
			keyRaw := strings.TrimLeft(string(raw[start:end]), " \t\r\n,:")
			return collectDecisionFields(child, parts[1:], pointer+"/"+sourceEscape(key), keyRaw, declaration, fields, size, childSchema)
		}
		return true
	default:
		return false
	}
}
