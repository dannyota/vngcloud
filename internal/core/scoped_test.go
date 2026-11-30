package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
			out, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*map[string]string, error) { return &tc.value, nil })
			if (err != nil) != tc.wantErr || (out == nil) != tc.wantErr {
				t.Fatalf("out=%v err=%v", out, err)
			}
		})
	}
}

func TestScopedAllowsCredentialMatchingStructFieldName(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe("Items")
	out, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*struct{ Items string }, error) {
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
	out, err := Scoped(ctx, "test.Write", WriteScope, func(context.Context) (*string, error) {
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
	out, err := Scoped(context.Background(), "test.Outer", WriteScope, func(ctx context.Context) (*string, error) {
		return Scoped(ctx, "test.Inner", WriteScope, func(context.Context) (*string, error) {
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
	out, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*float64, error) {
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
	out, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*string, error) {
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
		out, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*any, error) { return &value, nil })
		if out != nil || err == nil {
			t.Errorf("value=%T %v out=%v err=%v", value, value, out, err)
		}
	}
}

func TestScopedExhaustionUsesOnlySendEvidenceForNotSettled(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	_, err := Scoped(ctx, "test.Read", ReadScope, func(context.Context) (*string, error) { return nil, ErrNotSettled }, func(_ []string, _ bool, _ bool, _ **string, err *error) { *err = errors.Join(*err, ErrNotSettled) })
	if errors.Is(err, ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("err=%v", err)
	}
}

func TestScopedExhaustionFinalizesOnceAfterHook(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	original := errors.New("original cause")
	calls := 0
	out, err := Scoped(ctx, "test.Write", WriteScope, func(context.Context) (*string, error) { v := "unsafe"; return &v, original }, func(_ []string, _ bool, exhausted bool, out **string, err *error) {
		calls++
		var previousAPI *APIError
		if !exhausted || !errors.Is(*err, original) || errors.As(*err, &previousAPI) {
			t.Errorf("hook exhausted=%v err=%v", exhausted, *err)
		}
		*err = errors.Join(*err, ErrNotSettled)
	})
	var api *APIError
	if out != nil || calls != 1 || !errors.As(err, &api) || errors.Is(err, ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("out=%v calls=%d err=%v", out, calls, err)
	}
	var cause *credentialOutcomeCause
	if !errors.As(api.Err, &cause) {
		t.Fatalf("cause=%T", api.Err)
	}
	var previousAPI *APIError
	if errors.As(cause.original, &previousAPI) {
		t.Fatalf("finalized twice: %v", cause.original)
	}
}

func TestReadScopeWithMutationEvidenceDoesNotCapture(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	scope.RestoreMutationEvidence()
	var captures int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	client := transport.New(transport.Config{HTTPClient: server.Client(), Capture: func(transport.Capture) { captures++ }})
	_, err := Scoped(ctx, "test.Read", ReadScope, func(ctx context.Context) (*string, error) {
		if err := client.DoJSON(ctx, transport.Request{Operation: "test.Read", Method: http.MethodGet, URL: server.URL}, nil); err != nil {
			return nil, err
		}
		value := "ok"
		return &value, nil
	})
	if err != nil || captures != 0 {
		t.Fatalf("err=%v captures=%d", err, captures)
	}
}

func TestReadScopeAfterNestedWriteScopeDoesNotCapture(t *testing.T) {
	var captures int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	client := transport.New(transport.Config{HTTPClient: server.Client(), Capture: func(transport.Capture) { captures++ }})
	_, err := Scoped(context.Background(), "test.Read", ReadScope, func(ctx context.Context) (*string, error) {
		_, err := Scoped(ctx, "test.Write", WriteScope, func(context.Context) (*string, error) { value := "safe"; return &value, nil })
		if err != nil {
			return nil, err
		}
		if err := client.DoJSON(ctx, transport.Request{Operation: "test.Read", Method: http.MethodGet, URL: server.URL}, nil); err != nil {
			return nil, err
		}
		value := "safe"
		return &value, nil
	})
	if err != nil || captures != 0 {
		t.Fatalf("err=%v captures=%d", err, captures)
	}
}
