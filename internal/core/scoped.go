package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/transport"
)

func scopedValueReflects(value reflect.Value, values []string, mapKeys bool) bool {
	if !value.IsValid() {
		return false
	}
	switch value.Kind() {
	case reflect.String:
		for _, credential := range values {
			if credential != "" && strings.Contains(value.String(), credential) {
				return true
			}
		}
	case reflect.Float32, reflect.Float64:
		text := strconv.FormatFloat(value.Float(), 'g', -1, value.Type().Bits())
		for _, credential := range values {
			if credential != "" && strings.Contains(text, credential) {
				return true
			}
		}
	case reflect.Pointer, reflect.Interface:
		if !value.IsNil() {
			return scopedValueReflects(value.Elem(), values, mapKeys)
		}
	case reflect.Struct:
		for i := range value.NumField() {
			if value.Type().Field(i).IsExported() && scopedValueReflects(value.Field(i), values, mapKeys) {
				return true
			}
		}
	case reflect.Array, reflect.Slice:
		for i := range value.Len() {
			if scopedValueReflects(value.Index(i), values, mapKeys) {
				return true
			}
		}
	case reflect.Map:
		for rows := value.MapRange(); rows.Next(); {
			if (mapKeys && scopedValueReflects(rows.Key(), values, mapKeys)) || scopedValueReflects(rows.Value(), values, mapKeys) {
				return true
			}
		}
	}
	return false
}

//nolint:revive // Internal service finalizer hook.
type ScopedFinalizer[T any] func([]string, bool, bool, **T, *error)

type scopedContextKey struct{}

// Scoped starts or inherits a scope and finalizes an operation from one snapshot.
func Scoped[T any](ctx context.Context, op string, call func(context.Context) (*T, error), finalizers ...ScopedFinalizer[T]) (out *T, err error) {
	if ctx.Value(scopedContextKey{}) != nil {
		return call(ctx)
	}
	ctx, scope := transport.WithCredentialScope(ctx)
	ctx = context.WithValue(ctx, scopedContextKey{}, true)
	defer FinalizeCredentialScope(scope, op, &err, func(values []string, sent bool, exhausted bool) {
		guaranteedErr := err
		for _, finalize := range finalizers {
			finalize(values, sent, exhausted, &out, &err)
		}
		if exhausted {
			out = nil
			if len(finalizers) > 0 {
				err = errors.Join(guaranteedErr, err)
			}
			return
		}
		if out == nil {
			return
		}
		raw, marshalErr := json.Marshal(out)
		unsafe := marshalErr != nil || scopedValueReflects(reflect.ValueOf(out), values, true)
		if marshalErr == nil {
			var rendered any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			unsafe = unsafe || decoder.Decode(&rendered) != nil || scopedValueReflects(reflect.ValueOf(rendered), values, false)
		}
		if unsafe {
			out = nil
			err = errors.Join(&APIError{Operation: op, Code: "InvalidResponse", Message: "response withheld because credential safety could not be confirmed"}, err)
			if sent {
				err = errors.Join(ErrNotSettled, err)
			}
		}
	})
	return call(ctx)
}
