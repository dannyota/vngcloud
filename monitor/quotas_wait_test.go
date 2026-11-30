package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func emailFakeClock(c *Client) *time.Time {
	now := time.Unix(0, 0)
	c.now = func() time.Time { return now }
	c.sleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now = now.Add(d)
		return nil
	}
	return &now
}

func TestCreateNotificationQuotaSettlement404CreatingActive(t *testing.T) {
	s := &emailOrderServer{send: freeEmailSend(t), quota: func(n int32) string {
		if n <= 3 {
			return ""
		}
		if n == 4 {
			return emailSnapshot(t, "CREATING", "p")
		}
		return emailSnapshot(t, "ACTIVE", "p")
	}}
	c := New(testutil.NewRetryConfig(t, s.handler(t)))
	emailFakeClock(c)
	out, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email"})
	if err != nil || out == nil || out.Quota == nil || out.Quota.Status != "ACTIVE" || s.mutations.Load() != 1 || s.reads.Load() != 5 {
		t.Fatalf("out=%+v err=%v reads=%d", out, err, s.reads.Load())
	}
}

func TestCreateNotificationQuotaSettlementBoundAndPackage(t *testing.T) {
	for _, status := range []string{"CREATING", "ACTIVE"} {
		t.Run(status, func(t *testing.T) {
			s := &emailOrderServer{send: freeEmailSend(t), quota: func(n int32) string {
				if n <= 2 {
					return ""
				}
				return emailSnapshot(t, status, "other")
			}}
			c := New(testutil.NewRetryConfig(t, s.handler(t)))
			now := emailFakeClock(c)
			out, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email"})
			if out == nil || out.Quota != nil || !errors.Is(err, core.ErrNotSettled) || now.Sub(time.Unix(0, 0)) > 120*time.Second || s.mutations.Load() != 1 {
				t.Fatalf("out=%+v err=%v elapsed=%v", out, err, *now)
			}
		})
	}
}

func TestCreateNotificationQuotaSettlementReadFailureAndCancellation(t *testing.T) {
	for _, cancelWait := range []bool{false, true} {
		t.Run(map[bool]string{false: "read error", true: "cancel"}[cancelWait], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &emailOrderServer{send: freeEmailSend(t)}
			handler := s.handler(t)
			c := New(testutil.NewRetryConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == emailQuotaPath && s.mutations.Load() > 0 {
					if cancelWait {
						cancel()
						<-r.Context().Done()
					} else {
						w.WriteHeader(403)
						_, _ = io.WriteString(w, `{"message":"private-canary"}`)
					}
					return
				}
				handler(w, r)
			})))
			out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email"})
			if out == nil || !errors.Is(err, core.ErrNotSettled) {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if cancelWait && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if !cancelWait {
				var api *core.APIError
				if !errors.As(err, &api) || api.StatusCode != 403 {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestQuotaSettlementHardDeadlineDuringRead(t *testing.T) {
	c := New(testutil.NewConfig(t, http.NotFoundHandler()))
	seen := false
	_, err := c.waitQuotaAttempt(context.Background(), "monitor.test", func(ctx context.Context) (quotaAttemptResolution, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 120*time.Second {
			t.Error("missing hard deadline")
		}
		seen = true
		// A short injected bound proves that a blocked read is interrupted.
		<-ctx.Done()
		return quotaAttemptResolution{}, ctx.Err()
	}, 20*time.Millisecond)
	c.finalizeQuota(nil, "", "monitor.test", &err, quotaWriteResult{}, nil)
	if !seen || !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("seen=%v err=%v", seen, err)
	}
}

func TestQuotaAttemptMatchingChangedAndDifferentOperation(t *testing.T) {
	for _, different := range []bool{false, true} {
		t.Run(map[bool]string{false: "matching", true: "different"}[different], func(t *testing.T) {
			active := atomic.Bool{}
			s := &emailOrderServer{send: freeEmailSend(t), quota: func(n int32) string {
				if active.Load() {
					return emailSnapshot(t, "ACTIVE", "p")
				}
				return ""
			}}
			c := New(testutil.NewRetryConfig(t, s.handler(t)))
			_, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email", NoWait: true})
			if err != nil {
				t.Fatal(err)
			}
			active.Store(true)
			pkg := "p"
			if different {
				pkg = "other"
			}
			out, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email", PackageID: pkg})
			if different {
				if out != nil || !errors.Is(err, core.ErrInvalidInput) {
					t.Fatalf("out=%+v err=%v", out, err)
				}
			} else if err != nil || out == nil || out.Quota == nil {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if s.mutations.Load() != 1 || len(c.quotaAttempts) != 0 {
				t.Fatal("attempt not reconciled")
			}
		})
	}
	c := New(testutil.NewConfig(t, http.NotFoundHandler()))
	prior := quotaAttemptKey{operation: "monitor.RenewNotificationQuota", kind: "email", packageID: "p", quotaID: "quota-1", monthPeriod: 1, expectedEndTime: time.Unix(1, 0)}
	c.quotaAttempts = map[string]*quotaAttempt{"email": {key: prior, reconcile: func(context.Context) (quotaAttemptResolution, error) {
		return quotaAttemptResolution{confirmed: true}, nil
	}}}
	result, err, handled := c.reconcileQuotaAttempt(context.Background(), quotaAttemptKey{operation: "monitor.CreateNotificationQuota", kind: "email"})
	if !handled || result != nil || !errors.Is(err, core.ErrInvalidInput) {
		t.Fatalf("result=%v err=%v handled=%v", result, err, handled)
	}
}

func TestQuotaAttemptInconclusiveAndKnownRejection(t *testing.T) {
	c := New(testutil.NewConfig(t, http.NotFoundHandler()))
	key := quotaAttemptKey{operation: "monitor.test", kind: "email", packageID: "p", monthPeriod: 1}
	rejection := errors.New("known rejection")
	for _, rejected := range []error{nil, rejection} {
		c.quotaAttempts = map[string]*quotaAttempt{"email": {key: key, reconcile: func(context.Context) (quotaAttemptResolution, error) {
			return quotaAttemptResolution{rejected: rejected}, nil
		}}}
		_, err, handled := c.reconcileQuotaAttempt(context.Background(), key)
		_, scope := transport.WithCredentialScope(context.Background())
		c.finalizeQuota(scope, key.kind, key.operation, &err, quotaWriteResult{}, func(bool, []string) {})
		if !handled {
			t.Fatal("attempt ignored")
		}
		if rejected == nil {
			if !errors.Is(err, core.ErrNotSettled) || len(c.quotaAttempts) != 1 {
				t.Fatal(err)
			}
		} else if !errors.Is(err, rejection) || len(c.quotaAttempts) != 0 {
			t.Fatal(err)
		}
	}
}

func TestQuotaWriteLockCancellationAndHeldThroughSettlement(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	s := &emailOrderServer{send: freeEmailSend(t), quota: func(n int32) string {
		if n <= 2 {
			return ""
		}
		close(entered)
		<-release
		return emailSnapshot(t, "ACTIVE", "p")
	}}
	c := New(testutil.NewRetryConfig(t, s.handler(t)))
	finished := make(chan error, 1)
	go func() {
		_, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email"})
		finished <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email"})
	if out != nil || !errors.Is(err, context.Canceled) || s.reads.Load() != 3 || s.mutations.Load() != 1 {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestQuotaAttemptExpiryIdentityUsesInstants(t *testing.T) {
	c := New(testutil.NewConfig(t, http.NotFoundHandler()))
	end := time.Unix(1, 0).UTC()
	key := quotaAttemptKey{operation: "monitor.RenewNotificationQuota", kind: "email", packageID: "p", monthPeriod: 1, quotaID: "quota-1", expectedEndTime: end}
	c.quotaAttempts = map[string]*quotaAttempt{"email": {key: key, reconcile: func(context.Context) (quotaAttemptResolution, error) {
		return quotaAttemptResolution{confirmed: true}, nil
	}}}
	key.expectedEndTime = end.In(time.FixedZone("offset", 3600))
	_, err, handled := c.reconcileQuotaAttempt(context.Background(), key)
	if err != nil || !handled {
		t.Fatalf("err=%v handled=%v", err, handled)
	}
}

func TestQuotaWriteConcurrentCallsSendOneMutation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	s := &emailOrderServer{send: freeEmailSend(t), quota: func(n int32) string {
		if n <= 2 {
			return ""
		}
		if n == 3 {
			close(entered)
			<-release
		}
		return emailSnapshot(t, "ACTIVE", "p")
	}}
	c := New(testutil.NewRetryConfig(t, s.handler(t)))
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() {
		_, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email"})
		first <- err
	}()
	<-entered
	go func() {
		_, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email"})
		second <- err
	}()
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, core.ErrInvalidInput) {
		t.Fatal(err)
	}
	if s.mutations.Load() != 1 {
		t.Fatalf("sends=%d", s.mutations.Load())
	}
}

func TestQuotaWriteLockWaitCancellation(t *testing.T) {
	var lock quotaWriteLock
	if err := lock.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() { close(started); done <- lock.acquire(ctx) }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	lock.release()
	if err := lock.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	lock.release()
}

func TestQuotaAttemptReadErrorNeverClearsRecord(t *testing.T) {
	c := New(testutil.NewConfig(t, http.NotFoundHandler()))
	key := quotaAttemptKey{operation: "monitor.test", kind: "email", packageID: "p", monthPeriod: 1}
	c.quotaAttempts = map[string]*quotaAttempt{"email": {key: key, reconcile: func(context.Context) (quotaAttemptResolution, error) {
		return quotaAttemptResolution{}, core.ErrNotFound
	}}}
	_, err, handled := c.reconcileQuotaAttempt(context.Background(), key)
	_, scope := transport.WithCredentialScope(context.Background())
	c.finalizeQuota(scope, key.kind, key.operation, &err, quotaWriteResult{}, func(bool, []string) {})
	if !handled || !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, core.ErrNotFound) || len(c.quotaAttempts) != 1 {
		t.Fatalf("err=%v handled=%v", err, handled)
	}
}

func TestQuotaAttemptRenewalBaselineAndOperationReconciliation(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		for _, operation := range []string{"monitor.RenewNotificationQuota", "monitor.CreateNotificationQuota"} {
			t.Run(operation+map[bool]string{false: " inconclusive", true: " confirmed"}[confirmed], func(t *testing.T) {
				c := New(testutil.NewConfig(t, http.NotFoundHandler()))
				prior := quotaAttemptKey{operation: "monitor.RenewNotificationQuota", kind: "email", packageID: "p", monthPeriod: 1, quotaID: "quota-1", expectedEndTime: time.Unix(1, 0)}
				reads := 0
				c.recordQuotaAttempt(&quotaAttempt{key: prior, reconcile: func(context.Context) (quotaAttemptResolution, error) {
					reads++
					return quotaAttemptResolution{confirmed: confirmed}, nil
				}})
				changed := prior
				changed.operation = operation
				changed.expectedEndTime = time.Unix(2, 0)
				_, err, handled := c.reconcileQuotaAttempt(context.Background(), changed)
				_, scope := transport.WithCredentialScope(context.Background())
				c.finalizeQuota(scope, changed.kind, changed.operation, &err, quotaWriteResult{}, func(bool, []string) {})
				if !handled || reads != 1 {
					t.Fatal("prior attempt was not read first")
				}
				if confirmed {
					if !errors.Is(err, core.ErrInvalidInput) || len(c.quotaAttempts) != 0 {
						t.Fatal(err)
					}
				} else if !errors.Is(err, core.ErrNotSettled) || len(c.quotaAttempts) != 1 {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestQuotaSettlementContextHasHardBoundAndCallerLimit(t *testing.T) {
	for _, callerLimited := range []bool{false, true} {
		ctx := context.Background()
		cancel := func() {}
		if callerLimited {
			ctx, cancel = context.WithTimeout(ctx, time.Second)
		}
		c := New(testutil.NewConfig(t, http.NotFoundHandler()))
		_, err := c.waitQuotaAttempt(ctx, "monitor.test", func(child context.Context) (quotaAttemptResolution, error) {
			deadline, ok := child.Deadline()
			if !ok {
				t.Fatal("read has no deadline")
			}
			remaining := time.Until(deadline)
			if callerLimited {
				if remaining > time.Second {
					t.Fatal("caller deadline not honored")
				}
			} else if remaining > 120*time.Second || remaining < 119*time.Second {
				t.Fatalf("wait bound=%v", remaining)
			}
			return quotaAttemptResolution{confirmed: true}, nil
		}, quotaSettlementBound)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreateNotificationQuotaSettlementRefreshScrubsRetainedOrder(t *testing.T) {
	const first, second = "synthetic-token-A", "synthetic-token-B"
	for _, noWait := range []bool{false, true} {
		t.Run(map[bool]string{false: "wait", true: "reconcile"}[noWait], func(t *testing.T) {
			s := &emailOrderServer{send: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"orderId":`+jsonString(second)+`,"paymentUrl":`+jsonString(emailRedirect)+`}`)
			}, quota: func(n int32) string {
				if n <= 2 {
					return ""
				}
				return changedEmailFixture(t, map[string]any{"name": first + " " + second, "packageId": "p"})
			}}
			handler := s.handler(t)
			refreshes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.mutations.Load() > 0 && r.Method == http.MethodGet {
					refreshes++
					if refreshes == 1 {
						w.WriteHeader(401)
						return
					}
				}
				handler(w, r)
			}))
			defer server.Close()
			source := &monitorRefreshTokens{first: first, second: second}
			c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{Monitor: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: source})))
			emailFakeClock(c)
			in := &CreateNotificationQuotaInput{Kind: "Email", NoWait: noWait}
			out, err := c.CreateNotificationQuota(context.Background(), in)
			if noWait {
				if err != nil {
					t.Fatal(err)
				}
				assertMonitorCredentialsAbsent(t, out, err, first)
				in.NoWait = false
				out, err = c.CreateNotificationQuota(context.Background(), in)
			}
			if err != nil || out == nil || out.Quota == nil || s.mutations.Load() != 1 || refreshes != 2 || source.calls != 2 {
				t.Fatalf("out=%v err=%v sends=%d refreshes=%d token calls=%d", out, err, s.mutations.Load(), refreshes, source.calls)
			}
			assertMonitorCredentialsAbsent(t, out, err, first, second)
		})
	}
}

func TestQuotaAttemptCredentialLimitWithholdsRetainedOutput(t *testing.T) {
	const first, second = "synthetic-token-A", "synthetic-token-B"
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		_, _ = io.WriteString(w, emailSnapshot(t, "ACTIVE", "p"))
	}))
	t.Cleanup(server.Close)
	source := &monitorRefreshTokens{first: first, second: second}
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{Monitor: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: source})))
	credentials := make(monitorReadCredentials, 256)
	for i := range credentials {
		credentials[i] = jsonNumber(float64(i)) + "-synthetic-credential"
	}
	_, scope := transport.WithCredentialScope(context.Background())
	for _, credential := range credentials {
		if _, err := scope.Observe(credential); err != nil {
			t.Fatal(err)
		}
	}
	terms := notificationCreateTerms{kind: "email", packageID: "p", monthPeriod: 1}
	attempt := &quotaAttempt{
		scope:       scope,
		key:         quotaAttemptKey{operation: "monitor.CreateNotificationQuota", kind: "email", packageID: "p", monthPeriod: 1},
		credentials: &credentials,
		result:      quotaWriteResult{orderID: first},
		reconcile:   c.notificationCreateReconciler("monitor.CreateNotificationQuota", terms, &credentials),
	}
	c.recordQuotaAttempt(attempt)
	out, err := c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email", PackageID: "p"})
	if out != nil || !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) || len(credentials) != 256 {
		t.Fatalf("out=%v err=%v credentials=%d", out, err, len(credentials))
	}
	assertMonitorCredentialsAbsent(t, out, err, first, second)
	assertMonitorCredentialsAbsent(t, createQuotaOutput(&attempt.result), nil, first, second)
	if attempt.key != (quotaAttemptKey{}) || attempt.reconcile != nil || attempt.credentials != nil || attempt.scope != nil {
		t.Fatal("exhausted ledger retained its key, closure, or credential history")
	}
	_, err = c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email", PackageID: "p"})
	if !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("retained observer lost exhaustion: %v", err)
	}
	if sends.Load() != 0 {
		t.Fatalf("exhausted observer dispatched %d requests", sends.Load())
	}
}

func TestSMSQuoteFixturesAndAbsenceRouting(t *testing.T) {
	const packageID = "5cc24133-938e-11eb-aad3-e0071b70d291"
	for _, absent := range []bool{true, false} {
		var requests, quotes atomic.Int32
		c := New(testutil.NewRetryConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			switch r.URL.Path {
			case "/billing-api/v1/sms/quota":
				w.WriteHeader(404)
				if absent {
					testutil.WriteFixture(t, w, "../testdata/monitor/GetNotificationQuotaSMSNotFound.json")
				} else {
					_, _ = io.WriteString(w, `{"message":"Not found email quota"}`)
				}
			case "/billing-api/v1/sms/packages":
				testutil.WriteFixture(t, w, "../testdata/monitor/ListNotificationPackagesSMS.json")
			case "/billing-api/v2/sms/prices/created-price":
				quotes.Add(1)
				testutil.WriteFixture(t, w, "../testdata/monitor/QuoteCreateNotificationQuotaSMS.json")
			default:
				t.Errorf("unexpected path=%s", r.URL.Path)
			}
		})))
		out, e := c.QuoteCreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "SMS", PackageID: packageID})
		if !absent {
			if out != nil || !errors.Is(e, core.ErrNotFound) || requests.Load() != 1 || quotes.Load() != 0 {
				t.Fatalf("out=%v err=%v", out, e)
			}
			continue
		}
		var v1 struct {
			TotalCost float64 `json:"totalCost"`
		}
		if err := json.Unmarshal([]byte(testutil.FixtureBody(t, "../testdata/monitor/QuoteCreateNotificationQuotaSMSV1.json")), &v1); err != nil {
			t.Fatal(err)
		}
		if e != nil || out == nil || out.OptimumPrice != 50000 || out.GuardPrice != v1.TotalCost || out.ListPrice != 55000 || requests.Load() != 3 {
			t.Fatalf("out=%v err=%v", out, e)
		}
	}
}

func TestMonitorReadCredentialLimitBeforeDispatch(t *testing.T) {
	for _, checkAlarm := range []bool{false, true} {
		t.Run(map[bool]string{false: "quota", true: "check-alarm"}[checkAlarm], func(t *testing.T) {
			var sends atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends.Add(1)
				_, _ = io.WriteString(w, `{}`)
			}))
			defer server.Close()
			source := &monitorRefreshTokens{first: "new-credential"}
			c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{Monitor: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: source})))
			credentials := make(monitorReadCredentials, 256)
			for i := range credentials {
				credentials[i] = jsonNumber(float64(i)) + "-credential"
			}
			var err error
			if checkAlarm {
				var out json.RawMessage
				_, err = c.readCheckAlarmJSON(monitorTestContext(), "monitor.test", server.URL, 1024, &out, &credentials)
			} else {
				var notSent bool
				_, _, err, notSent = c.quotaRequestOutcome(monitorTestContext(), transport.Request{Operation: "monitor.test", URL: server.URL}, &credentials)
				if !notSent {
					t.Error("quota refusal reported sent")
				}
			}
			var api *core.APIError
			if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable || sends.Load() != 0 {
				t.Fatalf("err=%v sends=%d", err, sends.Load())
			}
		})
	}
}

func TestMonitorReadCredentialLimitAfterUnauthorized(t *testing.T) {
	for _, checkAlarm := range []bool{false, true} {
		t.Run(map[bool]string{false: "quota", true: "check-alarm"}[checkAlarm], func(t *testing.T) {
			var sends atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer server.Close()
			source := &monitorRefreshTokens{first: "first-token", second: "second-token"}
			c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{Monitor: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: source})))
			credentials := make(monitorReadCredentials, 255)
			for i := range credentials {
				credentials[i] = jsonNumber(float64(i)) + "-credential"
			}
			var err error
			if checkAlarm {
				var out json.RawMessage
				_, err = c.readCheckAlarmJSON(monitorTestContext(), "monitor.test", server.URL, 1024, &out, &credentials)
			} else {
				var notSent bool
				_, _, err, notSent = c.quotaRequestOutcome(monitorTestContext(), transport.Request{Operation: "monitor.test", URL: server.URL}, &credentials)
				if notSent {
					t.Error("401 attempt was reported not sent")
				}
			}
			if !errors.Is(err, transport.ErrCredentialLimit) || sends.Load() != 1 || len(credentials) != 256 {
				t.Fatalf("err=%v sends=%d credentials=%d", err, sends.Load(), len(credentials))
			}
		})
	}
}

func TestQuotaStatusExhaustionClearsEarlierRows(t *testing.T) {
	var sends atomic.Int32
	quota := testutil.FixtureBody(t, "../testdata/monitor/GetSyntheticQuota.json")
	detail := strings.Replace(testutil.FixtureBody(t, "../testdata/monitor/GetSyntheticQuotaDetailNullable.json"), `"price": 0.0`, `"price": 1.0`, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch sends.Add(1) {
		case 1:
			_, _ = io.WriteString(w, quota)
		case 2:
			_, _ = io.WriteString(w, detail)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	source := &monitorRefreshTokens{first: "first-token", second: "second-token"}
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{Monitor: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: source})))
	ctx, scope := transport.WithCredentialScope(context.Background())
	for i := range 255 {
		if _, err := scope.Observe(jsonNumber(float64(i)) + "-credential"); err != nil {
			t.Fatal(err)
		}
	}
	out, err := c.GetQuotaStatus(ctx, nil)
	if !errors.Is(err, ErrQuotaStatusIncomplete) || !errors.Is(err, transport.ErrCredentialLimit) || sends.Load() != 3 || out != nil {
		t.Fatalf("out=%v err=%v sends=%d", out, err, sends.Load())
	}
}

func TestSyntheticNotSentCredentialLimitClassification(t *testing.T) {
	err := syntheticNotSentError(&core.APIError{Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: transport.ErrCredentialLimit})
	var api *core.APIError
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
		t.Fatalf("error=%v api=%+v", err, api)
	}
}

func TestQuotaWaitPreservesCredentialLimitAtCancellation(t *testing.T) {
	c := &Client{now: time.Now}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := c.waitQuotaAttempt(ctx, "monitor.test", func(context.Context) (quotaAttemptResolution, error) {
		cancel()
		return quotaAttemptResolution{}, transport.ErrCredentialLimit
	}, time.Minute)
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, context.Canceled) {
		t.Fatalf("lost exhaustion or cancellation: %v", err)
	}
}

func TestSyntheticExhaustionClearsLedgerAndProjection(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	credentials := monitorReadCredentials{}
	end := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	c.now = time.Now
	var reconciled bool
	a := &quotaAttempt{scope: scope, credentials: &credentials, key: quotaAttemptKey{kind: "synthetic", expectedEndTime: end, quotaID: "secret-id"}, result: quotaWriteResult{sent: "yes", status: 200, orderID: "secret-order", paymentPending: true}, reconcile: func(context.Context) (quotaAttemptResolution, error) {
		reconciled = true
		return quotaAttemptResolution{}, transport.ErrCredentialLimit
	}}
	c.recordQuotaAttempt(a)
	result, _, err := c.runSyntheticMutationLocked(context.Background(), syntheticMutationInput{op: "monitor.RenewSyntheticQuota"}, end)
	if !errors.Is(err, transport.ErrCredentialLimit) || result.previous != nil || result.paymentPending || result.orderID != "" || result.quota != nil {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if reconciled {
		t.Fatal("exhausted attempt was reconciled")
	}
	if a.key != (quotaAttemptKey{}) || a.reconcile != nil || a.scope != nil || a.credentials != nil || c.quotaMu.syntheticEvidence.key != (quotaAttemptKey{}) {
		t.Fatal("synthetic ledger retained source data")
	}
}

func TestQuotaExhaustionDuringExpiredReconciliationClearsLedger(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	credentials := make(monitorReadCredentials, 256)
	for i := range credentials {
		credentials[i] = jsonNumber(float64(i)) + "-credential"
		if _, err := scope.Observe(credentials[i]); err != nil {
			t.Fatal(err)
		}
	}
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	a := &quotaAttempt{scope: scope, credentials: &credentials, key: quotaAttemptKey{operation: "monitor.CreateNotificationQuota", kind: "email", packageID: "p", monthPeriod: 1}, result: quotaWriteResult{orderID: "overflow-token", paymentPending: true}, bound: time.Minute}
	now := time.Now()
	c.now = func() time.Time { return now }
	a.reconcile = func(context.Context) (quotaAttemptResolution, error) {
		_, err := scope.Observe("overflow-token")
		now = now.Add(2 * time.Minute)
		return quotaAttemptResolution{}, err
	}
	c.recordQuotaAttempt(a)
	out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email", PackageID: "p"})
	if out != nil || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, transport.ErrCredentialLimit) || !a.blocked || a.key != (quotaAttemptKey{}) || a.reconcile != nil {
		t.Fatalf("out=%+v err=%v blocked=%t", out, err, a.blocked)
	}
}

func TestQuotaConfirmationKeepsExhaustedAttemptBlocked(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	scope.RestoreMutationEvidence()
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	a := &quotaAttempt{scope: scope, key: quotaAttemptKey{kind: "synthetic", quotaID: "unsafe-id"}, result: quotaWriteResult{sent: "yes"}}
	c.recordQuotaAttempt(a)
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	c.completeQuotaAttempt("synthetic")
	var err error
	c.finalizeQuota(scope, "synthetic", "monitor.test", &err, quotaWriteResult{}, func(bool, []string) {})
	if got := c.quotaAttempts["synthetic"]; got == nil || !got.blocked || got.key != (quotaAttemptKey{}) {
		t.Fatalf("exhausted attempt was cleared: %+v", got)
	}
}

func TestSyntheticEarlyEvidenceWithholdsExhaustedScope(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	c.recordQuotaAttempt(&quotaAttempt{scope: scope, key: quotaAttemptKey{kind: "synthetic", expectedEndTime: time.Now()}, result: quotaWriteResult{sent: "yes"}})
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	result, err := c.runSyntheticMutation(context.Background(), syntheticMutationInput{op: "monitor.RenewSyntheticQuota"})
	if result.previous != nil || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestQuotaStatusCanceledWithExhaustedScope(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	out, err := c.GetQuotaStatus(ctx, nil)
	if out != nil || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, context.Canceled) {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestQuotaExhaustionConcurrentWithLedgerReaders(t *testing.T) {
	for _, readEarly := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirmation", true: "early-evidence"}[readEarly], func(t *testing.T) {
			_, scope := transport.WithCredentialScope(context.Background())
			scope.RestoreMutationEvidence()
			c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
			c.recordQuotaAttempt(&quotaAttempt{scope: scope, key: quotaAttemptKey{kind: "synthetic", expectedEndTime: time.Now()}, result: quotaWriteResult{sent: "yes"}})
			exhausted := make(chan struct{})
			result := make(chan bool, 1)
			go func() {
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				close(exhausted)
			}()
			go func() {
				<-exhausted
				if readEarly {
					out, err := c.runSyntheticMutation(context.Background(), syntheticMutationInput{op: "monitor.RenewSyntheticQuota"})
					result <- errors.Is(err, transport.ErrCredentialLimit) && errors.Is(err, core.ErrNotSettled) && out.previous == nil
					return
				}
				c.completeQuotaAttempt("synthetic")
				var err error
				c.finalizeQuota(scope, "synthetic", "monitor.test", &err, quotaWriteResult{}, func(bool, []string) {})
				result <- errors.Is(err, transport.ErrCredentialLimit) && c.quotaAttempts["synthetic"].blocked
			}()
			if !<-result {
				t.Fatal("exhaustion was not reflected in ledger access")
			}
		})
	}
}

func TestQuotaStatusConcurrentExhaustionAtReturn(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	entered, resume := make(chan struct{}), make(chan struct{})
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	c.now = func() time.Time {
		close(entered)
		<-resume
		return time.Now()
	}
	result := make(chan error, 1)
	go func() {
		_, err := c.GetQuotaStatus(ctx, nil)
		result <- err
	}()
	<-entered
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	close(resume)
	err := <-result
	if !errors.Is(err, context.Canceled) || !errors.Is(err, transport.ErrCredentialLimit) {
		t.Fatalf("error=%v", err)
	}
}

func TestQuotaConfirmationKeepsEvidenceUntilFinalize(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	scope.RestoreMutationEvidence()
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	c.recordQuotaAttempt(&quotaAttempt{scope: scope, key: quotaAttemptKey{kind: "synthetic"}, result: quotaWriteResult{sent: "yes"}})
	c.completeQuotaAttempt("synthetic")
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	var err error
	c.finalizeQuota(scope, "synthetic", "monitor.test", &err, quotaWriteResult{}, func(bool, []string) {})
	if a := c.quotaAttempts["synthetic"]; a == nil || !a.blocked {
		t.Fatalf("lost send evidence before finalization: %+v", a)
	}
}

func TestQuotaFinalizeUsesOneExhaustionSnapshot(t *testing.T) {
	for _, noWait := range []bool{false, true} {
		for _, window := range []string{"before-completion", "after-completion", "after-finalize"} {
			t.Run(fmt.Sprintf("noWait=%t/%s", noWait, window), func(t *testing.T) {
				_, scope := transport.WithCredentialScope(context.Background())
				scope.RestoreMutationEvidence()
				c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
				c.recordQuotaAttempt(&quotaAttempt{scope: scope, key: quotaAttemptKey{kind: "synthetic"}, result: quotaWriteResult{sent: "yes", orderID: "peer-order"}})
				exhaust := func() {
					done := make(chan struct{})
					go func() { _, _ = scope.Observe(strings.Repeat("x", (1<<20)+1)); close(done) }()
					<-done
				}
				if window == "before-completion" {
					exhaust()
				}
				if !noWait {
					c.completeQuotaAttempt("synthetic")
				}
				if window == "after-completion" {
					exhaust()
				}
				out := "peer-order"
				var err error
				c.finalizeQuota(scope, "synthetic", "monitor.test", &err, quotaWriteResult{sent: "yes"}, func(exhausted bool, _ []string) {
					if exhausted {
						out = ""
					}
				})
				if window == "after-finalize" {
					exhaust()
					if err != nil || out != "peer-order" || (!noWait && c.quotaAttempts["synthetic"] != nil) {
						t.Fatalf("out=%q err=%v attempt=%+v", out, err, c.quotaAttempts["synthetic"])
					}
					return
				}
				a := c.quotaAttempts["synthetic"]
				if out != "" || !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) || a == nil || !a.blocked {
					t.Fatalf("out=%q err=%v attempt=%+v", out, err, a)
				}
			})
		}
	}
}

func TestMonitorPrivacyLaterValueRedactsTransportError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"late-secret"}`)
	}))
	defer server.Close()
	ctx, _ := transport.WithCredentialScope(context.Background())
	ctx, privacy := monitorPrivateContext(ctx, "initial-secret")
	privacy.add("late-secret")
	err := transport.New(transport.Config{HTTPClient: server.Client()}).DoJSON(ctx, transport.Request{URL: server.URL}, nil)
	if err == nil || strings.Contains(err.Error(), "late-secret") {
		t.Fatalf("transport error exposed a later value: %v", err)
	}
}

func TestCreateQuotaExhaustionAfterSendBlocksRetries(t *testing.T) {
	for _, noWait := range []bool{false, true} {
		t.Run(fmt.Sprintf("noWait=%t", noWait), func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			s := &emailOrderServer{send: func(w http.ResponseWriter, _ *http.Request) {
				done := make(chan struct{})
				go func() { _, _ = scope.Observe(strings.Repeat("x", (1<<20)+1)); close(done) }()
				<-done
				_, _ = io.WriteString(w, `{"orderId":"response-order","paymentUrl":""}`)
			}}
			c := New(testutil.NewConfig(t, s.handler(t)))
			out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email", NoWait: noWait})
			if out != nil || !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) || s.mutations.Load() != 1 {
				t.Fatalf("out=%+v err=%v sends=%d", out, err, s.mutations.Load())
			}
			_, err = c.CreateNotificationQuota(context.Background(), &CreateNotificationQuotaInput{Kind: "Email", NoWait: noWait})
			if !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) || !strings.Contains(err.Error(), "reconcile reads and inspect billing before another write") || s.mutations.Load() != 1 {
				t.Fatalf("repeat err=%v sends=%d", err, s.mutations.Load())
			}
		})
	}
}

func TestQuotaInvalidConfigurationIsNotSent(t *testing.T) {
	c := New(core.Config{})
	var credentials monitorReadCredentials
	_, _, err, notSent := c.quotaRequestOutcome(monitorTestContext(), transport.Request{Operation: "monitor.test", URL: "http://localhost/"}, &credentials)
	if err == nil || !notSent {
		t.Fatalf("err=%v notSent=%t", err, notSent)
	}
}

func TestQuotaExhaustionDecisionOverridesEarlierAPIClassification(t *testing.T) {
	_, scope := transport.WithCredentialScope(context.Background())
	scope.RestoreMutationEvidence()
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{})))
	var err error = &core.APIError{Operation: "monitor.test", StatusCode: 403, Code: "Forbidden", Err: core.ErrPermission}
	c.finalizeQuota(scope, "email", "monitor.test", &err, quotaWriteResult{sent: "yes"}, func(bool, []string) {})
	var api *core.APIError
	if !errors.Is(err, core.ErrNotSettled) || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrPermission) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
		t.Fatalf("err=%v api=%+v", err, api)
	}
}

func TestMonitorPrivacyRedactionsDoNotBlockDispatch(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()
	ctx, _ := transport.WithCredentialScope(context.Background())
	ctx, privacy := monitorPrivateContext(ctx)
	for i := range 300 {
		privacy.add(fmt.Sprintf("redaction-%03d", i))
	}
	err := transport.New(transport.Config{HTTPClient: server.Client()}).DoJSON(ctx, transport.Request{URL: server.URL}, nil)
	if err != nil || sends.Load() != 1 {
		t.Fatalf("err=%v sends=%d", err, sends.Load())
	}
}
