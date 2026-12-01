package monitor

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func monitorTestContext() context.Context {
	ctx, _ := transport.WithCredentialScope(context.Background())
	return ctx
}

type exhaustedMonitorTokenSource struct{}

func (exhaustedMonitorTokenSource) Token(context.Context) (transport.Token, error) {
	return transport.Token{}, errors.Join(&core.APIError{StatusCode: http.StatusForbidden, Code: "Forbidden"}, transport.ErrCredentialLimit)
}

func (exhaustedMonitorTokenSource) Invalidate(string) {}

func TestNotificationQuotaCreateExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	s := &emailOrderServer{send: freeEmailSend(t)}
	s.quota = func(int32) string {
		if s.mutations.Load() == 0 {
			return ""
		}
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		return emailSnapshot(t, "ACTIVE", "p")
	}
	c := New(testutil.NewRetryConfig(t, s.handler(t)))
	emailFakeClock(c)
	out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email"})
	var api *core.APIError
	if out != nil || s.mutations.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v sends=%d err=%v", out, s.mutations.Load(), err)
	}
}

func TestSyntheticDeleteExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	var sends atomic.Int32
	c := New(testutil.NewRetryConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/billing-api/v1/synthetic/quota":
			sends.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/billing-api/v1/synthetic/quota":
			if sends.Load() > 0 {
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			}
			testutil.WriteFixture(t, w, "../testdata/monitor/GetSyntheticQuotaCreated.json")
		case r.URL.Path == "/billing-api/v2/synthetic/quota-syn-2/quota-detail":
			testutil.WriteFixture(t, w, "../testdata/monitor/GetSyntheticQuotaCreatedDetail.json")
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})))
	now := emailFakeClock(c)
	*now = time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	out, err := c.DeleteSyntheticQuota(ctx, &DeleteSyntheticQuotaInput{ExpectedQuotaID: "quota-syn-2"})
	var api *core.APIError
	if out != nil || sends.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v sends=%d err=%v", out, sends.Load(), err)
	}
}

func TestQuotaLifecycleExhaustsAtConfirmation(t *testing.T) {
	tests := []struct {
		name, kind string
		delete     bool
		call       func(*Client, context.Context) (bool, error)
	}{
		{"SetNotificationQuotaAutoRenew", "sms", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.SetNotificationQuotaAutoRenew(ctx, &SetNotificationQuotaAutoRenewInput{Kind: "sms", Enabled: boolPointer(false)})
			return out == nil, err
		}},
		{"SetSyntheticQuotaAutoRenew", "synthetic", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.SetSyntheticQuotaAutoRenew(ctx, &SetSyntheticQuotaAutoRenewInput{Enabled: boolPointer(true)})
			return out == nil, err
		}},
		{"DeleteNotificationQuota", "sms", true, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteNotificationQuota(ctx, &DeleteNotificationQuotaInput{Kind: "sms"})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			s := &lifecycleServer{kind: tt.kind, delete: tt.delete}
			s.quota = func(int32) string {
				if s.sends.Load() > 0 {
					_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				}
				changes := map[string]any{}
				if tt.delete {
					changes["autoRenew"] = 0
				}
				return lifecycleFixture(t, tt.kind, changes)
			}
			s.send = func(w http.ResponseWriter, _ *http.Request) {
				if tt.delete {
					w.WriteHeader(http.StatusNoContent)
				} else {
					w.WriteHeader(http.StatusOK)
				}
			}
			c := New(testutil.NewRetryConfig(t, s.handler(t)))
			emailFakeClock(c)
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || s.sends.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v sends=%d err=%v", cleared, s.sends.Load(), err)
			}
		})
	}
}

func TestRetainedQuotaOperationsUseSharedExhaustionRule(t *testing.T) {
	const reason = "retained scope; uses FinalizeSnapshot under attemptMu"
	on, off := true, false
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"CreateNotificationQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email"})
			return out == nil, err
		}},
		{"CreateSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateSyntheticQuota(ctx, syntheticCreateInput())
			return out == nil, err
		}},
		{"SetNotificationQuotaAutoRenew", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.SetNotificationQuotaAutoRenew(ctx, &SetNotificationQuotaAutoRenewInput{Kind: "Email", Enabled: &off})
			return out == nil, err
		}},
		{"SetSyntheticQuotaAutoRenew", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.SetSyntheticQuotaAutoRenew(ctx, &SetSyntheticQuotaAutoRenewInput{Enabled: &on})
			return out == nil, err
		}},
		{"DeleteNotificationQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteNotificationQuota(ctx, &DeleteNotificationQuotaInput{Kind: "Email"})
			return out == nil, err
		}},
		{"DeleteSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.DeleteSyntheticQuota(ctx, &DeleteSyntheticQuotaInput{ExpectedQuotaID: "quota-1"})
			return out == nil, err
		}},
		{"RenewSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RenewSyntheticQuota(ctx, &RenewSyntheticQuotaInput{ExpectedEndTime: "2026-12-01T05:19:45Z"})
			return out == nil, err
		}},
		{"RecoverSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RecoverSyntheticQuota(ctx, &RecoverSyntheticQuotaInput{ExpectedQuotaID: "quota-1"})
			return out == nil, err
		}},
		{"EnsureSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.EnsureSyntheticQuota(ctx, &EnsureSyntheticQuotaInput{})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			c := newTestClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("exhausted scope sent a request") }))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("reason=%s cleared=%v err=%v", reason, cleared, err)
			}
		})
	}
}

func TestSyntheticCreateExhaustsAtConfirmation(t *testing.T) {
	ctx, scope := transport.WithCredentialScope(context.Background())
	s := &syntheticCreateServer{}
	s.quota = func(int32) string {
		if s.sends.Load() == 0 {
			return ""
		}
		_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
		return testutil.FixtureBody(t, "../testdata/monitor/GetSyntheticQuotaCreated.json")
	}
	s.send = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}
	in := syntheticCreateInput()
	in.NoWait = false
	out, err := syntheticCreateClient(t, s).CreateSyntheticQuota(ctx, in)
	var api *core.APIError
	if out != nil || s.sends.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v sends=%d err=%v", out, s.sends.Load(), err)
	}
}

func TestRetainedQuotaMutationsExhaustAtConfirmation(t *testing.T) {
	const reason = "retained scope; uses FinalizeSnapshot under attemptMu"
	tests := []struct {
		name     string
		recovery bool
		call     func(*Client, context.Context) (bool, error)
	}{
		{"RenewSyntheticQuota", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RenewSyntheticQuota(ctx, &RenewSyntheticQuotaInput{ExpectedEndTime: "2026-12-01T05:19:45Z"})
			return out == nil, err
		}},
		{"RecoverSyntheticQuota", true, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.RecoverSyntheticQuota(ctx, &RecoverSyntheticQuotaInput{ExpectedQuotaID: "quota-syn-1"})
			return out == nil, err
		}},
		{"EnsureSyntheticQuota", false, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.EnsureSyntheticQuota(ctx, &EnsureSyntheticQuotaInput{})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			s := &syntheticOrderServer{recovery: tt.recovery}
			s.quota = func(int32) string {
				if s.sends.Load() > 0 {
					_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				}
				return syntheticFixture(t, tt.recovery)
			}
			s.send = func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}
			cleared, err := tt.call(syntheticTestClient(t, s), ctx)
			var api *core.APIError
			if !cleared || s.sends.Load() != 1 || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("reason=%s cleared=%v sends=%d err=%v", reason, cleared, s.sends.Load(), err)
			}
		})
	}
}

func TestMonitorReadsExhaustAtResponse(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"GetCheckAlarm", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetCheckAlarm(ctx, &GetCheckAlarmInput{CheckID: "check-1"})
			return out == nil, err
		}},
		{"GetQuotaUsage", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetQuotaUsage(ctx, nil)
			return out == nil, err
		}},
		{"GetSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetSyntheticQuota(ctx, nil)
			return out == nil, err
		}},
		{"GetSyntheticQuotaUsage", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetSyntheticQuotaUsage(ctx, nil)
			return out == nil, err
		}},
		{"ListCheckAlarmHistory", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListCheckAlarmHistory(ctx, &ListCheckAlarmHistoryInput{CheckID: "check-1"})
			return out == nil, err
		}},
		{"ListCheckResponseTimes", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListCheckResponseTimes(ctx, &ListCheckResponseTimesInput{CheckID: "check-1"})
			return out == nil, err
		}},
		{"ListNotificationPackages", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListNotificationPackages(ctx, &ListNotificationPackagesInput{Kind: "Email"})
			return out == nil, err
		}},
		{"GetNotificationQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetNotificationQuota(ctx, &GetNotificationQuotaInput{Kind: "Email"})
			return out == nil, err
		}},
		{"GetNotificationQuotaUsage", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.GetNotificationQuotaUsage(ctx, &GetNotificationQuotaUsageInput{Kind: "Email"})
			return out == nil, err
		}},
		{"QuoteCreateNotificationQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateNotificationQuota(ctx, &CreateNotificationQuotaInput{Kind: "Email"})
			return out == nil, err
		}},
		{"QuoteCreateSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteCreateSyntheticQuota(ctx, syntheticCreateInput())
			return out == nil, err
		}},
		{"QuoteRenewSyntheticQuota", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.QuoteRenewSyntheticQuota(ctx, &RenewSyntheticQuotaInput{ExpectedEndTime: "2026-12-01T05:19:45Z"})
			return out == nil, err
		}},
		{"ListSyntheticPackages", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.ListSyntheticPackages(ctx, nil)
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var sends atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sends.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				_, _ = w.Write([]byte(`{}`))
			}))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if sends.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("sends=%d cleared=%v err=%v", sends.Load(), cleared, err)
			}
		})
	}
}

func TestMonitorReadAdaptersPreserveCredentialLimit(t *testing.T) {
	c := New(core.NewTestConfig("hcm-3", "", endpoints.Set{}, transport.New(transport.Config{TokenSource: exhaustedMonitorTokenSource{}})))
	for _, alarm := range []bool{false, true} {
		t.Run(map[bool]string{false: "quota", true: "alarm"}[alarm], func(t *testing.T) {
			ctx := monitorTestContext()
			var credentials monitorReadCredentials
			var err error
			if alarm {
				var out map[string]any
				_, err = c.readCheckAlarmJSON(ctx, "monitor.test", "https://example.invalid", 1024, &out, &credentials)
			} else {
				_, _, err, _ = c.quotaRequestOutcome(ctx, transport.Request{Operation: "monitor.test", URL: "https://example.invalid"}, &credentials)
			}
			var api *core.APIError
			if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestMonitorStatusAdapterPreservesCredentialExhaustion(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 429} {
		cause := errors.Join(&core.APIError{StatusCode: status, Code: "Forbidden"}, transport.ErrCredentialLimit)
		err := monitorReadError("monitor.test", status, "Forbidden", "withheld", cause)
		var api *core.APIError
		if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || api.Retryable {
			t.Fatalf("status=%d err=%v", status, err)
		}
	}
}

func TestPrivacyUpdatesExhaustAtPreflight(t *testing.T) {
	name := "new-name"
	tests := []struct {
		name string
		call func(*Client, context.Context) (bool, error)
	}{
		{"UpdateChannel", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.UpdateChannel(ctx, &UpdateChannelInput{ChannelID: "channel-1", Name: &name})
			return out == nil, err
		}},
		{"UpdateCheck", func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.UpdateCheck(ctx, &UpdateCheckInput{CheckID: "check-1", Name: &name})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			var reads atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				reads.Add(1)
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				_, _ = w.Write([]byte(`{}`))
			}))
			cleared, err := tt.call(c, ctx)
			var api *core.APIError
			if reads.Load() != 1 || !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("reads=%d cleared=%v err=%v", reads.Load(), cleared, err)
			}
		})
	}
}

func TestPrivacyMutationExhaustsAfterHandoff(t *testing.T) {
	tests := []struct {
		name string
		body string
		call func(*Client, context.Context) (bool, error)
	}{
		{"SendChannelOTP", `{"ref":"reply-ref","expiredAt":1790000000000}`, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.SendChannelOTP(ctx, &SendChannelOTPInput{Type: ChannelTypeEmail, Address: "user@example.com"})
			return out == nil, err
		}},
		{"CreateCheck", `{"id":"check-1"}`, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateCheck(ctx, &CreateCheckInput{Name: "sample", URL: "https://example.com", Locations: []string{"location-1"}})
			return out == nil, err
		}},
		{"CreateChannel", `{"id":"0123456789abcdef0123456789abcdef","name":"sample","address":"https://example.com/hook"}`, func(c *Client, ctx context.Context) (bool, error) {
			out, err := c.CreateChannel(ctx, &CreateChannelInput{Name: "sample", Type: ChannelTypeWebhook, Address: "https://example.com/hook"})
			return out == nil, err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
				if tt.name == "CreateCheck" {
					w.WriteHeader(http.StatusCreated)
				}
				_, _ = w.Write([]byte(tt.body))
			}))
			cleared, err := tt.call(client, ctx)
			var api *core.APIError
			if !cleared || !errors.Is(err, transport.ErrCredentialLimit) || !errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v err=%v", cleared, err)
			}
		})
	}
}

func TestPrivacyOperationsClearOutputOnCredentialExhaustion(t *testing.T) {
	c := &Client{}
	tests := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"SendChannelOTP", func(ctx context.Context) (bool, error) {
			out, err := c.SendChannelOTP(ctx, nil)
			return out == nil, err
		}},
		{"CreateChannel", func(ctx context.Context) (bool, error) { out, err := c.CreateChannel(ctx, nil); return out == nil, err }},
		{"UpdateChannel", func(ctx context.Context) (bool, error) { out, err := c.UpdateChannel(ctx, nil); return out == nil, err }},
		{"CreateCheck", func(ctx context.Context) (bool, error) { out, err := c.CreateCheck(ctx, nil); return out == nil, err }},
		{"UpdateCheck", func(ctx context.Context) (bool, error) { out, err := c.UpdateCheck(ctx, nil); return out == nil, err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, scope := transport.WithCredentialScope(context.Background())
			_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
			cleared, err := tt.call(ctx)
			var api *core.APIError
			if !cleared || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("cleared=%v err=%v", cleared, err)
			}
		})
	}
}
