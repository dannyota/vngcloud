package core

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// CheckRequired returns an error wrapping ErrInvalidInput for the first field
// tagged vngcloud:"required" that holds its zero value. A nil pointer counts
// as all fields empty. in must be a pointer to a struct.
func CheckRequired(op string, in any) error {
	v := reflect.ValueOf(in)
	t := v.Type().Elem()
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Tag.Get("vngcloud") != "required" {
			continue
		}
		if v.IsNil() || v.Elem().Field(i).IsZero() {
			return fmt.Errorf("%w: %s requires %s", ErrInvalidInput, op, f.Name)
		}
	}
	return nil
}

var pathIDPattern = regexp.MustCompile("^[A-Za-z0-9-]+$")

// CheckPathID returns an error wrapping ErrInvalidInput when value does not
// match ^[A-Za-z0-9-]+$. routes.URL escapes "/" in a path segment but not
// "." or "..", so this check keeps a write from reaching a different path
// than the caller named.
func CheckPathID(op, field, value string) error {
	if pathIDPattern.MatchString(value) {
		return nil
	}
	return InvalidInput(op, field, "to match "+pathIDPattern.String())
}

var typeIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]+$")

// CheckTypeID is CheckPathID for a body ID whose live values hold an
// underscore, such as the encryption type "aes-xts-plain64_256". It matches
// ^[A-Za-z0-9_-]+$, which still refuses ".", "..", "/", "?", and control
// characters.
func CheckTypeID(op, field, value string) error {
	if typeIDPattern.MatchString(value) {
		return nil
	}
	return InvalidInput(op, field, "to match "+typeIDPattern.String())
}

// CheckDate returns an error wrapping ErrInvalidInput when value is not a
// valid YYYY-MM-DD date, the only format the API's date fields take.
func CheckDate(op, field, value string) error {
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return InvalidInput(op, field, "to be a YYYY-MM-DD date")
	}
	return nil
}

// InvalidInput returns ErrInvalidInput naming op, field and expected form, without the rejected value.
func InvalidInput(op, field, expected string) error {
	return fmt.Errorf("%w: %s requires %s %s", ErrInvalidInput, op, field, expected)
}

// MatchMessageID matches the prefix and suffix case-insensitively and the path-safe ID byte-for-byte.
func MatchMessageID(message, prefix, suffix, id string) bool {
	if len(message) < len(prefix)+len(suffix) || !strings.EqualFold(message[:len(prefix)], prefix) || !strings.EqualFold(message[len(message)-len(suffix):], suffix) {
		return false
	}
	actual := message[len(prefix) : len(message)-len(suffix)]
	return pathIDPattern.MatchString(actual) && actual == id
}

// CheckRequiredFields returns an error wrapping ErrInvalidInput for the first
// of the named fields that holds its zero value, in the order given. A quote
// uses it to require only the fields that change a price, while the create it
// shares an Input with requires every tagged field. A nil pointer counts as
// all fields empty, and a name that is not a field of in is an error, so a
// renamed field cannot silently drop a check. in must be a pointer to a
// struct.
func CheckRequiredFields(op string, in any, fields ...string) error {
	v := reflect.ValueOf(in)
	for _, name := range fields {
		// SDK callers supply literal field names; input values cannot select them.
		f, ok := v.Type().Elem().FieldByName(name)
		if !ok {
			return fmt.Errorf("%w: %s: %s has no field %s", ErrInvalidInput, op, v.Type().Elem().Name(), name)
		}
		if v.IsNil() || v.Elem().FieldByIndex(f.Index).IsZero() {
			return fmt.Errorf("%w: %s requires %s", ErrInvalidInput, op, name)
		}
	}
	return nil
}
