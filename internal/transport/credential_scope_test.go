package transport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCredentialScreenRejectsJarCookies(t *testing.T) {
	var cookies []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookies = append(cookies, r.Header.Get("Cookie"))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "unobserved", Value: "cookie-secret", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}})
	client := server.Client()
	client.Jar = jar
	transportClient := New(Config{HTTPClient: client})
	ctx := WithCredentialScreen(context.Background(), func([]string) error { return nil })
	if err := transportClient.DoJSON(ctx, Request{URL: server.URL}, nil); err != nil {
		t.Fatal(err)
	}
	if err := transportClient.DoJSON(context.Background(), Request{URL: server.URL}, nil); err != nil {
		t.Fatal(err)
	}
	if len(cookies) != 2 || cookies[0] != "" || !strings.Contains(cookies[1], "cookie-secret") {
		t.Fatalf("cookies=%v", cookies)
	}
	notSent := false
	err = transportClient.DoJSON(ctx, Request{URL: server.URL, Headers: map[string]string{"Cookie": "explicit=secret"}, NotSent: &notSent}, nil)
	if err == nil || !notSent || len(cookies) != 2 {
		t.Fatalf("explicit cookie: err=%v notSent=%v sends=%d", err, notSent, len(cookies))
	}
}

func TestCredentialScopeConcurrentAdmission(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	_, nested := WithCredentialScope(ctx)
	if nested != scope {
		t.Fatal("nested scope was replaced")
	}
	var wg sync.WaitGroup
	for i := range 256 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := scope.Observe(fmt.Sprintf("token-%03d", i)); err != nil {
				t.Errorf("admission: %v", err)
			}
		}()
	}
	wg.Wait()
	values, err := scope.Observe("token-000")
	if err != nil || len(values) != 256 {
		t.Fatalf("duplicate: count=%d err=%v", len(values), err)
	}
	if _, err := scope.Observe("overflow"); !errors.Is(err, ErrCredentialLimit) {
		t.Fatalf("overflow: %v", err)
	}
	if _, err := scope.Observe("token-000"); !errors.Is(err, ErrCredentialLimit) {
		t.Fatalf("exhaustion not sticky: %v", err)
	}
}

func TestCredentialScopeByteLimit(t *testing.T) {
	_, scope := WithCredentialScope(context.Background())
	value := strings.Repeat("x", (1<<20)-1)
	if _, err := scope.Observe(value); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Observe("y"); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Observe("z"); !errors.Is(err, ErrCredentialLimit) {
		t.Fatalf("overflow: %v", err)
	}
	_, scope = WithCredentialScope(context.Background())
	if _, err := scope.Observe(strings.Repeat("x", (1<<20)+1)); !errors.Is(err, ErrCredentialLimit) {
		t.Fatalf("single value overflow: %v", err)
	}
}

func TestCredentialScopeRefusesBeforeDispatchAndAfter401(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("before=%t", before), func(t *testing.T) {
			ctx, scope := WithCredentialScope(context.Background())
			count := 255
			if before {
				count = 256
			}
			for i := range count {
				if _, err := scope.Observe(fmt.Sprintf("filler-%03d", i)); err != nil {
					t.Fatal(err)
				}
			}
			sends := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends++
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer server.Close()
			client := New(Config{HTTPClient: server.Client(), TokenSource: &longTokens{}})
			notSent := false
			err := client.DoJSON(ctx, Request{URL: server.URL, NotSent: &notSent}, nil)
			var api *APIError
			if !errors.Is(err, ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
				t.Fatalf("unexpected error: %v", err)
			}
			want := 1
			if before {
				want = 0
			}
			if sends != want || notSent != before {
				t.Fatalf("sends=%d notSent=%t", sends, notSent)
			}
		})
	}
}

func TestCredentialScopeConcurrentOverflow(t *testing.T) {
	_, scope := WithCredentialScope(context.Background())
	var wg sync.WaitGroup
	results := make(chan error, 257)
	for i := range 257 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := scope.Observe(fmt.Sprintf("credential-%03d", i))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, rejected := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrCredentialLimit):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 256 || rejected != 1 {
		t.Fatalf("accepted=%d rejected=%d", accepted, rejected)
	}
}

func TestCredentialScopeExhaustionDuringAdmissionCallback(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	for i := range 255 {
		if _, err := scope.Observe(fmt.Sprintf("filler-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := New(Config{HTTPClient: server.Client(), TokenSource: &longTokens{}})
	result := make(chan error, 1)
	go func() {
		_, err := client.DoDiscoveryJSONStatus(ctx, Request{URL: server.URL}, nil, func(context.Context) error {
			close(entered)
			<-resume
			return nil
		})
		result <- err
	}()
	<-entered
	_, err := scope.Observe("overflow")
	if err != nil {
		t.Fatal(err)
	}
	close(resume)
	err = <-result
	if !errors.Is(err, ErrCredentialLimit) || sends.Load() != 0 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
}

func TestCredentialScopeRawResponseWithheldAfterConcurrentExhaustion(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	for i := range 255 {
		if _, err := scope.Observe(fmt.Sprintf("filler-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-resume
		_, _ = w.Write([]byte("response"))
	}))
	defer server.Close()
	client := New(Config{HTTPClient: server.Client(), TokenSource: &longTokens{}})
	result := make(chan struct {
		body []byte
		err  error
	}, 1)
	go func() {
		_, _, body, err := client.DoRaw(ctx, Request{URL: server.URL})
		result <- struct {
			body []byte
			err  error
		}{body, err}
	}()
	<-entered
	_, _ = scope.Observe("overflow")
	close(resume)
	got := <-result
	if !errors.Is(got.err, ErrCredentialLimit) || len(got.body) != 0 {
		t.Fatalf("err=%v body=%q", got.err, got.body)
	}
}

func TestCredentialScreenUsesHandoffSnapshot(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	entered, resume := make(chan struct{}), make(chan struct{})
	ctx = WithCredentialScreen(ctx, func(values []string) error {
		if slices.Contains(values, "alarm-id") {
			return errors.New("response data reflects credential")
		}
		return nil
	})
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sends.Add(1) }))
	defer server.Close()
	client := New(Config{HTTPClient: server.Client(), TokenSource: &longTokens{}})
	result := make(chan error, 1)
	go func() {
		_, err := client.DoDiscoveryJSONStatus(ctx, Request{URL: server.URL}, nil, func(context.Context) error {
			close(entered)
			<-resume
			return nil
		})
		result <- err
	}()
	<-entered
	_, _ = scope.Observe("alarm-id")
	close(resume)
	if err := <-result; err == nil || sends.Load() != 0 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
}

func TestCredentialHistorySnapshotCannotChangeDispatch(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	_, _ = scope.Observe("known-credential")
	values, err := Credentials(ctx)
	if err != nil || len(values) != 1 {
		t.Fatalf("values=%v err=%v", values, err)
	}
	values[0] = "changed-copy"
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := New(Config{HTTPClient: server.Client(), TokenSource: &longTokens{}})
	if err := client.DoJSON(ctx, Request{URL: server.URL}, nil); err != nil || sends.Load() != 1 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
	values, err = Credentials(ctx)
	if err != nil || !slices.Contains(values, "known-credential") || slices.Contains(values, "changed-copy") {
		t.Fatalf("snapshot was mutated: values=%v err=%v", values, err)
	}
}

func TestCredentialScreensCompose(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	denied := errors.New("outer screen denied")
	ctx = WithCredentialScreen(ctx, func([]string) error { return denied })
	ctx = WithCredentialScreen(ctx, func([]string) error { return nil })
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sends.Add(1) }))
	defer server.Close()
	err := New(Config{HTTPClient: server.Client()}).DoJSON(ctx, Request{URL: server.URL}, nil)
	if !errors.Is(err, denied) || sends.Load() != 0 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
}

func TestRedactionsDoNotExhaustCredentials(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	for i := range 300 {
		if err := AddRedaction(ctx, fmt.Sprintf("input-secret-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	values, err := Credentials(ctx)
	if err != nil || len(values) != 0 {
		t.Fatalf("credentials=%d err=%v", len(values), err)
	}
	if _, err := scope.Observe("provider-token"); err != nil {
		t.Fatal(err)
	}
	ctx = WithCredentialScreen(ctx, func(values []string) error {
		if len(values) != 1 || values[0] != "provider-token" {
			return errors.New("redaction value entered credential screen")
		}
		return nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	if err := New(Config{HTTPClient: server.Client()}).DoJSON(ctx, Request{URL: server.URL}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRedactionLimitRefusesWithoutExhaustingCredentials(t *testing.T) {
	for _, byteLimit := range []bool{false, true} {
		t.Run(fmt.Sprintf("byteLimit=%t", byteLimit), func(t *testing.T) {
			ctx, _ := WithCredentialScope(context.Background())
			if byteLimit {
				if err := AddRedaction(ctx, strings.Repeat("x", 4<<20)); err != nil {
					t.Fatal(err)
				}
			} else {
				for i := range 1024 {
					if err := AddRedaction(ctx, fmt.Sprintf("secret-%04d", i)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := AddRedaction(ctx, "overflow"); !errors.Is(err, ErrRedactionLimit) {
				t.Fatalf("redaction overflow: %v", err)
			}
			if _, err := Credentials(ctx); err != nil {
				t.Fatalf("redactions exhausted credentials: %v", err)
			}
			var sends atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sends.Add(1) }))
			defer server.Close()
			err := New(Config{HTTPClient: server.Client()}).DoJSON(ctx, Request{URL: server.URL}, nil)
			if !errors.Is(err, ErrRedactionLimit) || sends.Load() != 0 {
				t.Fatalf("err=%v sends=%d", err, sends.Load())
			}
		})
	}
}

func TestCredentialScreensCannotMutateEachOthersSnapshot(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	_, _ = scope.Observe("credential")
	ctx = WithCredentialScreen(ctx, func(values []string) error { values[0] = "changed"; return nil })
	denied := errors.New("credential present")
	ctx = WithCredentialScreen(ctx, func(values []string) error {
		if slices.Contains(values, "credential") {
			return denied
		}
		return nil
	})
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sends.Add(1) }))
	defer server.Close()
	err := New(Config{HTTPClient: server.Client()}).DoJSON(ctx, Request{URL: server.URL}, nil)
	if !errors.Is(err, denied) || sends.Load() != 0 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
}

func TestCredentialScopeRecordsMutationHandoff(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("sideEffectFree=%t", readOnly), func(t *testing.T) {
			ctx, scope := WithCredentialScope(context.Background())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer server.Close()
			err := New(Config{HTTPClient: server.Client()}).DoJSON(ctx, Request{URL: server.URL, Method: http.MethodPost, SideEffectFree: readOnly}, nil)
			if err != nil {
				t.Fatal(err)
			}
			scope.WithFinalSnapshot(func(_ []string, _ []string, sent bool, _ error) {
				if sent == readOnly {
					t.Fatalf("mutationSent=%t sideEffectFree=%t", sent, readOnly)
				}
			})
		})
	}
}
