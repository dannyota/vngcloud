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
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64:
		var text string
		switch value.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			text = strconv.FormatInt(value.Int(), 10)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			text = strconv.FormatUint(value.Uint(), 10)
		default:
			text = strconv.FormatFloat(value.Float(), 'g', -1, value.Type().Bits())
		}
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

// ScopeKind identifies whether an operation may write.
type ScopeKind uint8

// Scope kinds default to write when unset.
const (
	WriteScope ScopeKind = iota
	ReadScope
)

// Scoped starts or inherits a scope and finalizes an operation from one snapshot.
func Scoped[T any](ctx context.Context, op string, kind ScopeKind, call func(context.Context) (*T, error), finalizers ...ScopedFinalizer[T]) (out *T, err error) {
	if ctx.Value(scopedContextKey{}) != nil {
		if kind != ReadScope {
			transport.CredentialScopeOf(ctx).ForbidCapture()
		}
		return call(transport.WithPrivateResponses(ctx))
	}
	ctx, scope := transport.WithCredentialScope(ctx)
	if kind != ReadScope {
		scope.ForbidCapture()
	}
	ctx = context.WithValue(ctx, scopedContextKey{}, true)
	ctx = transport.WithScopedOperation(ctx, op, kind == ReadScope)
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
