package core

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/transport"
)

func TestScopedScreensMapKeysAndValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   map[string]string
		wantErr bool
	}{
		{"key", map[string]string{"Items": "safe"}, true},
		{"value", map[string]string{"safe": "Items"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			_, _ = scope.Observe("Items")
			out, err := Scoped(ctx, "test.Read", func(context.Context) (*map[string]string, error) { return &tc.value, nil })
			if (err != nil) != tc.wantErr || (out == nil) != tc.wantErr {
				t.Fatalf("out=%v err=%v", out, err)
			}
		})
	}
}

func TestScopedAllowsCredentialMatchingStructFieldName(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe("Items")
	out, err := Scoped(ctx, "test.Read", func(context.Context) (*struct{ Items string }, error) {
		return &struct{ Items string }{Items: "safe"}, nil
	})
	if err != nil || out == nil {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestScopedExhaustionCannotBeOverriddenByHook(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	scope.RestoreMutationEvidence()
	out, err := Scoped(ctx, "test.Write", func(context.Context) (*string, error) {
		value := "result"
		return &value, nil
	}, func(_ []string, _ bool, _ bool, out **string, err *error) {
		value := "unsafe"
		*out = &value
		*err = nil
	})
	var api *APIError
	if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestScopedNestedOperationUsesOuterFinalizer(t *testing.T) {
	outer, inner := 0, 0
	out, err := Scoped(context.Background(), "test.Outer", func(ctx context.Context) (*string, error) {
		return Scoped(ctx, "test.Inner", func(context.Context) (*string, error) {
			value := "result"
			return &value, nil
		}, func([]string, bool, bool, **string, *error) { inner++ })
	}, func([]string, bool, bool, **string, *error) { outer++ })
	if err != nil || out == nil || outer != 1 || inner != 0 {
		t.Fatalf("out=%v err=%v outer=%d inner=%d", out, err, outer, inner)
	}
}

func TestScopedScreensNumericCredentialInDecodedOutput(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe("1e+20")
	out, err := Scoped(ctx, "test.Read", func(context.Context) (*float64, error) {
		value := 1e20
		return &value, nil
	})
	var api *APIError
	if out != nil || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestScopedReadFinalizesInheritedScope(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	out, err := Scoped(ctx, "test.Read", func(context.Context) (*string, error) {
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		value := "response-value"
		return &value, nil
	})
	var api *APIError
	if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestScopedScreensIntegerCredentials(t *testing.T) {
	for _, value := range []any{int(12345), int8(12), int16(12345), int32(12345), int64(12345), uint(12345), uint8(12), uint16(12345), uint32(12345), uint64(12345), uintptr(12345)} {
		credential := "12345"
		if value == int8(12) || value == uint8(12) {
			credential = "12"
		}
		if !scopedValueReflects(reflect.ValueOf(value), []string{credential}, true) {
			t.Errorf("numeric reflection missed %T %v", value, value)
		}
		ctx, scope := transport.WithCredentialScope(context.Background())
		_, _ = scope.Observe(credential)
		out, err := Scoped(ctx, "test.Read", func(context.Context) (*any, error) { return &value, nil })
		if out != nil || err == nil {
			t.Errorf("value=%T %v out=%v err=%v", value, value, out, err)
		}
	}
}

func TestScopedExhaustionUsesOnlySendEvidenceForNotSettled(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	_, err := Scoped(ctx, "test.Read", func(context.Context) (*string, error) { return nil, ErrNotSettled }, func(_ []string, _ bool, _ bool, _ **string, err *error) { *err = errors.Join(*err, ErrNotSettled) })
	if errors.Is(err, ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("err=%v", err)
	}
}
