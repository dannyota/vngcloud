package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"

	"danny.vn/vngcloud/internal/jsonresponse"
)

// maxCLIInputJSONSize caps how much a --cli-input-json file:// value reads,
// so a mistakenly huge file cannot exhaust memory decoding an Input.
const maxCLIInputJSONSize = 1 << 20 // 1 MiB

type inputPresenceKey struct{}

// applyCLIInputJSON decodes raw into target, which must be a pointer to an
// Input struct. raw is either a literal JSON object or, prefixed with
// file://, a path read from disk (capped at maxCLIInputJSONSize). Keys are
// the Input's own Go field names, matched exactly (case-sensitively): unlike
// encoding/json's own struct decoding, which matches a field
// case-insensitively when no exact match exists, "id" must never set a field
// named ID. Trailing, non-whitespace data after the first JSON value is
// itself a usage error, so a mistake such as `{"Name":"n"}}` (an extra
// closing brace) or two concatenated objects fails loudly instead of the
// first value winning silently. An empty raw is a no-op, so a command with no
// --cli-input-json flag simply skips this step.
func applyCLIInputJSON(raw string, target any, presence ...map[string]bool) error {
	if raw == "" {
		return nil
	}

	data, err := cliInputJSONBytes(raw)
	if err != nil {
		return err
	}

	if err := jsonresponse.ValidateStrict(data, target); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return newUsageError("--cli-input-json: invalid JSON at byte %d", syntax.Offset)
		}
		return newUsageError("--cli-input-json: %s", err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	var fields map[string]json.RawMessage
	if err := dec.Decode(&fields); err != nil {
		return newUsageError("--cli-input-json must be a valid JSON object with supported fields")
	}
	if err := rejectTrailingJSON(dec); err != nil {
		return err
	}

	names := exportedFieldNames(target)
	secrets := secretFieldNames(target)
	for key := range fields {
		if !names[key] {
			return newUsageError("--cli-input-json must contain only supported fields")
		}
		// A vngcloud.Secret field is refused here regardless of how raw was
		// given, inline or file://: flags.go already gives none of these
		// fields a flag of its own, and this closes the other input path, so
		// a secret always arrives through its own dedicated file flag, one
		// path that is easier to review.
		if secrets[key] {
			return newUsageError("--cli-input-json: %q holds a secret value and cannot be set through --cli-input-json", key)
		}
	}

	body, err := json.Marshal(fields)
	if err != nil {
		return newUsageError("--cli-input-json must be a valid JSON object with supported fields")
	}
	// Every top-level key in body is now known to match a field name of
	// target exactly, so this final decode cannot fall back to
	// encoding/json's case-insensitive matching for any key that survived
	// the check above. DisallowUnknownFields extends that refusal below the
	// top level: without it, this decode is a plain json.Unmarshal, which
	// silently drops a key inside a nested struct that names no field there
	// (for example "InAlarm" inside Notifications, whose field is tagged
	// "In-alarm") instead of refusing the whole command before any request.
	finalDec := json.NewDecoder(bytes.NewReader(body))
	finalDec.DisallowUnknownFields()
	if err := finalDec.Decode(target); err != nil {
		return newUsageError("--cli-input-json must be a valid JSON object with supported fields")
	}
	if len(presence) > 0 {
		for key, value := range fields {
			presence[0][key] = string(value) != "null"
		}
	}
	return nil
}

// rejectTrailingJSON reports a usage error when dec still has non-whitespace
// data left after its first Decode call: either a second JSON value or plain
// garbage, both of which mean raw was not exactly one JSON object.
func rejectTrailingJSON(dec *json.Decoder) error {
	var extra json.RawMessage
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return nil
	case err == nil:
		return newUsageError("--cli-input-json: unexpected data after the JSON value")
	default:
		return newUsageError("--cli-input-json: unexpected data after the JSON value")
	}
}

// exportedFieldNames lists every exported top-level field name of the struct
// targetPtr points to, the exact set of keys --cli-input-json may set.
func exportedFieldNames(targetPtr any) map[string]bool {
	t := reflect.TypeOf(targetPtr).Elem()
	names := make(map[string]bool, t.NumField())
	for i := range t.NumField() {
		if f := t.Field(i); f.IsExported() {
			names[f.Name] = true
		}
	}
	return names
}

func cliInputJSONBytes(raw string) ([]byte, error) {
	path, isFile := strings.CutPrefix(raw, "file://")
	if !isFile {
		return []byte(raw), nil
	}

	f, err := openRegularFileNonBlocking(path)
	if err != nil {
		return nil, newUsageError("--cli-input-json must be a valid JSON object with supported fields")
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, newUsageError("--cli-input-json: path must be a regular file")
	}

	limited := io.LimitReader(f, maxCLIInputJSONSize+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, newUsageError("--cli-input-json must name a readable regular file")
	}
	if len(data) > maxCLIInputJSONSize {
		return nil, newUsageError("--cli-input-json file is larger than %d bytes", maxCLIInputJSONSize)
	}
	return data, nil
}
