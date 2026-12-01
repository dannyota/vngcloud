package jsonresponse

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ExactSchema describes the consumed fields at one object level.
type ExactSchema struct {
	// Required names fields that must be present and non-null.
	Required []string
	// RequiredNull names fields that must be present and null.
	RequiredNull []string
	// Fields supplies schemas for consumed nested fields and array elements.
	Fields map[string]ExactSchema
	// Aliases maps exact alternative names to canonical field names.
	Aliases map[string]string
	// Ignored names explicitly allowed unconsumed fields.
	Ignored []string
	// Open permits other unconsumed fields.
	Open bool
}

// DeclaredField returns the schema of an explicitly consumed object member.
func (schema ExactSchema) DeclaredField(name string) (ExactSchema, bool) {
	if canonical, ok := schema.Aliases[name]; ok {
		name = canonical
	}
	if child, ok := schema.Fields[name]; ok {
		return child, true
	}
	for _, required := range append(append([]string(nil), schema.Required...), schema.RequiredNull...) {
		if required == name {
			return ExactSchema{}, true
		}
	}
	return ExactSchema{}, false
}

var errExact = errors.New("invalid exact JSON response")
var textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

const exactMaxDepth = 64

// DecodeExact validates one exact JSON value before decoding it into out.
func DecodeExact(raw []byte, out any, schema ExactSchema) error {
	return DecodeExactScreened(raw, out, schema, nil)
}

//nolint:revive
func DecodeExactScreened(raw []byte, out any, schema ExactSchema, credentials []string) error {
	v := reflect.ValueOf(out)
	if !v.IsValid() || v.Kind() != reflect.Pointer || v.IsNil() || !utf8.Valid(raw) {
		return errExact
	}
	for _, credential := range credentials {
		if credential != "" && bytes.Contains(raw, []byte(credential)) {
			return errExact
		}
	}
	if err := validateStrictType(v.Type(), make(map[reflect.Type]bool)); err != nil || !validExactType(v.Type(), make(map[reflect.Type]bool)) {
		return errExact
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	d := &exactDecoder{Decoder: decoder, raw: raw, credentials: credentials}
	var normalized bytes.Buffer
	nonNull, err := exactValue(d, v.Type().Elem(), schema, 0, &normalized)
	if err != nil || !nonNull {
		return errExact
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errExact
	}
	tmp := reflect.New(v.Type().Elem())
	if err := json.Unmarshal(normalized.Bytes(), tmp.Interface()); err != nil {
		return errExact
	}
	v.Elem().Set(tmp.Elem())
	return nil
}

func exactValue(d *exactDecoder, typ reflect.Type, schema ExactSchema, depth int, dst *bytes.Buffer) (bool, error) {
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	token, err := d.Token()
	if err != nil {
		return false, errExact
	}
	if token == nil && (len(schema.Required) > 0 || len(schema.RequiredNull) > 0) {
		return false, errExact
	}
	delim, composite := token.(json.Delim)
	if !composite {
		if typ != nil && token != nil && !validExactScalar(token, typ) {
			return false, errExact
		}
		if typ != nil && token != nil && (typ.Kind() == reflect.Struct || typ.Kind() == reflect.Map || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Interface) {
			return false, errExact
		}
		if dst != nil {
			encoded, err := json.Marshal(token)
			if err != nil {
				return false, errExact
			}
			dst.Write(encoded)
		}
		return token != nil, nil
	}
	if depth >= exactMaxDepth {
		return false, errExact
	}
	switch delim {
	case '{':
		if typ != nil && typ.Kind() != reflect.Struct && (typ.Kind() != reflect.Map || typ.Key().Kind() != reflect.String) {
			return false, errExact
		}
		if err := exactObject(d, typ, schema, depth+1, dst); err != nil {
			return false, err
		}
		return true, nil
	case '[':
		if typ != nil && typ.Kind() != reflect.Array && typ.Kind() != reflect.Slice {
			return false, errExact
		}
		if dst != nil {
			dst.WriteByte('[')
		}
		first := true
		count := 0
		for d.More() {
			var child reflect.Type
			if typ != nil {
				child = typ.Elem()
			}
			if dst != nil && !first {
				dst.WriteByte(',')
			}
			first = false
			count++
			if _, err := exactValue(d, child, schema, depth+1, dst); err != nil {
				return false, err
			}
		}
		if typ != nil && typ.Kind() == reflect.Array && count != typ.Len() {
			return false, errExact
		}
		if token, err := d.Token(); err != nil || token != json.Delim(']') {
			return false, errExact
		}
		if dst != nil {
			dst.WriteByte(']')
		}
		return true, nil
	default:
		return false, errExact
	}
}

type exactObjectSchema struct {
	known   map[string]reflect.Type
	folded  map[string]bool
	ignored map[string]bool
}

func prepareExactObject(typ reflect.Type, schema ExactSchema) (exactObjectSchema, error) {
	result := exactObjectSchema{known: make(map[string]reflect.Type), folded: make(map[string]bool), ignored: make(map[string]bool)}
	for _, field := range strictFields(typ) {
		result.known[field.name] = field.typ
		tag := typ.FieldByIndex(field.index).Tag.Get("json")
		for _, option := range strings.Split(tag, ",")[1:] {
			if option == "string" {
				return exactObjectSchema{}, errExact
			}
		}
		result.folded[exactFold(field.name)] = true
	}
	for _, name := range schema.Required {
		if _, ok := result.known[name]; !ok {
			return result, errExact
		}
	}
	for _, name := range schema.RequiredNull {
		if _, ok := result.known[name]; !ok {
			return result, errExact
		}
	}
	for name := range schema.Fields {
		if _, ok := result.known[name]; !ok {
			return result, errExact
		}
	}
	for alias, name := range schema.Aliases {
		if _, ok := result.known[name]; !ok || alias == "" {
			return result, errExact
		}
		if _, ok := result.known[alias]; ok {
			return result, errExact
		}
		result.folded[exactFold(alias)] = true
	}
	for _, name := range schema.Ignored {
		result.ignored[name] = true
	}
	return result, nil
}

func exactFold(s string) string {
	var folded []rune
	for _, r := range s {
		minRune := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minRune {
				minRune = next
			}
		}
		folded = append(folded, minRune)
	}
	return string(folded)
}

func exactObject(d *exactDecoder, typ reflect.Type, schema ExactSchema, depth int, dst *bytes.Buffer) error {
	var fields exactObjectSchema
	if typ != nil && typ.Kind() == reflect.Struct {
		var err error
		fields, err = prepareExactObject(typ, schema)
		if err != nil {
			return err
		}
	}
	keys := make(map[string]bool)
	assigned := make(map[string]bool)
	present := make(map[string]bool)
	if dst != nil {
		dst.WriteByte('{')
	}
	first := true
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || keys[key] {
			return errExact
		}
		keys[key] = true
		name := key
		var child reflect.Type
		var childSchema ExactSchema
		consumed := false
		if typ != nil && typ.Kind() == reflect.Map {
			child, childSchema, consumed = typ.Elem(), schema, true
		} else if typ != nil {
			if canonical, ok := schema.Aliases[key]; ok {
				name = canonical
			}
			child, consumed = fields.known[name]
			if !consumed && (fields.folded[exactFold(key)] || (!schema.Open && !fields.ignored[key])) {
				return errExact
			}
			childSchema = schema.Fields[name]
		}
		var childDst *bytes.Buffer
		if consumed {
			if assigned[name] {
				return errExact
			}
			assigned[name] = true
			childDst = dst
			if dst != nil {
				if !first {
					dst.WriteByte(',')
				}
				first = false
				encoded, err := json.Marshal(name)
				if err != nil {
					return errExact
				}
				dst.Write(encoded)
				dst.WriteByte(':')
			}
		}
		nonNull, err := exactValue(d, child, childSchema, depth, childDst)
		if err != nil {
			return err
		}
		if consumed {
			present[name] = nonNull
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return errExact
	}
	if typ != nil && typ.Kind() == reflect.Struct {
		for _, name := range schema.Required {
			if !present[name] {
				return errExact
			}
		}
		for _, name := range schema.RequiredNull {
			if !keys[name] || !assigned[name] || present[name] {
				return errExact
			}
		}
	}
	if dst != nil {
		dst.WriteByte('}')
	}
	return nil
}

func validExactUnicode(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return false
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		n, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if n >= 0xdc00 && n <= 0xdfff {
			return false
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+6 >= len(raw) || !strings.HasPrefix(string(raw[i+1:]), `\u`) {
				return false
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func validExactType(t reflect.Type, seen map[reflect.Type]bool) bool {
	if seen[t] {
		return true
	}
	seen[t] = true
	if t.Implements(unmarshalerType) || t.Implements(textUnmarshalerType) {
		return false
	}
	if t.Kind() != reflect.Pointer && (reflect.PointerTo(t).Implements(unmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType)) {
		return false
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return validExactType(t.Elem(), seen)
	case reflect.Map:
		return validExactType(t.Key(), seen) && validExactType(t.Elem(), seen)
	case reflect.Struct:
		for _, f := range strictFields(t) {
			if !validExactType(f.typ, seen) {
				return false
			}
		}
	case reflect.Interface:
		return false
	}
	return true
}

func validExactScalar(token any, typ reflect.Type) bool {
	switch typ.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.String:
	default:
		return false
	}
	encoded, err := json.Marshal(token)
	if err != nil {
		return false
	}
	return json.Unmarshal(encoded, reflect.New(typ).Interface()) == nil
}

type exactDecoder struct {
	*json.Decoder
	raw         []byte
	offset      int
	credentials []string
}

func (d *exactDecoder) Token() (json.Token, error) {
	token, err := d.Decoder.Token()
	end := int(d.InputOffset())
	if err == io.EOF {
		end = len(d.raw)
	}
	if end < d.offset || end > len(d.raw) {
		return nil, errExact
	}
	chunk := d.raw[d.offset:end]
	if !validExactUnicode(chunk) {
		return nil, errExact
	}
	for _, credential := range d.credentials {
		if credential == "" {
			continue
		}
		if value, ok := token.(string); ok && strings.Contains(value, credential) {
			return nil, errExact
		}
	}
	d.offset = end
	return token, err
}
