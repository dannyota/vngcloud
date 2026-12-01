package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

type deleteAbsenceCase struct {
	name     string
	body     string
	redirect bool
	detail   bool
	settles  bool
}

func deleteAbsenceCases(kind string) []deleteAbsenceCase {
	exact := `{"message":"Not found ` + kind + ` quota"}`
	return []deleteAbsenceCase{
		{name: "exact", body: exact, settles: true},
		{name: "wrong message", body: `{"message":"proxy not found"}`},
		{name: "other kind message", body: `{"message":"Not found other quota"}`},
		{name: "extra key", body: `{"message":"Not found ` + kind + ` quota","code":"x"}`},
		{name: "empty body", body: ``},
		{name: "redirect to exact shape", body: exact, redirect: true},
		{name: "detail only", detail: true},
	}
}

type quotaDeleteRig struct {
	kind                  string
	sends, reads          atomic.Int32
	swap                  atomic.Bool
	swapAt                string
	detailStatus          int
	after                 func(w http.ResponseWriter, r *http.Request) bool
	t                     *testing.T
	presentBody, detailOK func() string
}

func (s *quotaDeleteRig) handler() http.HandlerFunc {
	path := "/billing-api/v1/" + s.kind + "/quota"
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == path:
			s.sends.Add(1)
			if s.swapAt == "delete" {
				s.swap.Store(true)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == path && s.sends.Load() == 0:
			if n := s.reads.Add(1); n == 2 && s.swapAt == "preflight" {
				s.swap.Store(true)
			}
			_, _ = io.WriteString(w, s.presentBody())
		case r.Method == http.MethodGet && r.URL.Path == path:
			if s.after != nil && s.after(w, r) {
				return
			}
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"message":"Not found `+s.kind+` quota"}`)
		case strings.HasSuffix(r.URL.Path, "/quota-detail") && s.kind == "synthetic" && s.detailStatus != 0 && r.URL.RawQuery == "":
			if s.detailStatus >= 300 && s.detailStatus < 400 {
				w.Header().Set("Location", r.URL.Path+"?followed=1")
			}
			w.WriteHeader(s.detailStatus)
			_, _ = io.WriteString(w, `{"message":"Could not find resource quota"}`)
		case strings.HasSuffix(r.URL.Path, "/quota-detail") && s.kind == "synthetic":
			_, _ = io.WriteString(w, s.detailOK())
		default:
			s.t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	}
}

func newQuotaDeleteRig(t *testing.T, kind string) *quotaDeleteRig {
	s := &quotaDeleteRig{kind: kind, t: t}
	s.presentBody = func() string {
		if kind == "synthetic" {
			return testutil.FixtureBody(t, "../testdata/monitor/GetSyntheticQuotaCreated.json")
		}
		return lifecycleFixture(t, kind, map[string]any{"autoRenew": 0, "autoRenewPeriod": 0})
	}
	s.detailOK = func() string {
		return testutil.FixtureBody(t, "../testdata/monitor/GetSyntheticQuotaCreatedDetail.json")
	}
	return s
}

func (s *quotaDeleteRig) client(t *testing.T, switching bool) *Client {
	t.Helper()
	var options []core.Option
	hc := testutil.DecisionHTTPClient(t, "project-1", s.handler())
	if switching {
		base := hc.Transport
		hc.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/userinfo") && r.Header.Get("Authorization") == "Bearer second-secret" {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"userId":"bob","accountId":2,"userType":"iam-user"}`)), Request: r}, nil
			}
			return base.RoundTrip(r)
		})
		options = append(options, vngcloud.WithCredentialsProvider(&quotaSwitchProvider{swapped: &s.swap}))
	} else {
		options = append(options, vngcloud.WithStaticToken("synthetic-bearer"))
	}
	cfg, err := vngcloud.NewConfig(append([]core.Option{vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithHTTPClient(hc), vngcloud.WithRetry(0, 0)}, options...)...)
	if err != nil {
		t.Fatal(err)
	}
	c := New(cfg)
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	c.sleep = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
	return c
}

type quotaSwitchProvider struct{ swapped *atomic.Bool }

func (p *quotaSwitchProvider) Token(context.Context) (vngcloud.Token, error) {
	value := "first-secret"
	if p.swapped.Load() {
		value = "second-secret"
	}
	return vngcloud.Token{AccessToken: value, ExpiresAt: time.Now().Add(10 * time.Second)}, nil
}

func (*quotaSwitchProvider) Invalidate(string) {}

func (s *quotaDeleteRig) call(c *Client) (settled bool, err error) {
	if s.kind == "synthetic" {
		out, err := c.DeleteSyntheticQuota(context.Background(), &DeleteSyntheticQuotaInput{ExpectedQuotaID: "quota-syn-2"})
		return out != nil && out.Stage == "settled", err
	}
	out, err := c.DeleteNotificationQuota(context.Background(), &DeleteNotificationQuotaInput{Kind: s.kind})
	return out != nil && out.Stage == "settled", err
}

func TestDeleteConfirmsOnlyExactAbsence(t *testing.T) {
	for _, kind := range []string{"email", "sms", "synthetic"} {
		for _, tc := range deleteAbsenceCases(kind) {
			if tc.detail && kind != "synthetic" {
				continue
			}
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				s := newQuotaDeleteRig(t, kind)
				path := "/billing-api/v1/" + kind + "/quota"
				s.after = func(w http.ResponseWriter, r *http.Request) bool {
					switch {
					case tc.detail:
						_, _ = io.WriteString(w, s.presentBody())
					case tc.redirect:
						w.Header().Set("Location", path+"-moved")
						w.WriteHeader(http.StatusFound)
					default:
						w.WriteHeader(404)
						_, _ = io.WriteString(w, tc.body)
					}
					return true
				}
				c := s.client(t, false)
				settled, err := s.call(c)
				if s.sends.Load() != 1 {
					t.Fatalf("sends=%d", s.sends.Load())
				}
				if tc.settles {
					if err != nil || !settled {
						t.Fatalf("settled=%v err=%v", settled, err)
					}
					return
				}
				if !errors.Is(err, core.ErrNotSettled) || vngcloud.IsNotFound(err) || settled {
					t.Fatalf("settled=%v err=%v", settled, err)
				}
			})
		}
	}
}

func TestDeletePreflightAbsence(t *testing.T) {
	for _, kind := range []string{"email", "sms", "synthetic"} {
		for _, tc := range deleteAbsenceCases(kind) {
			if tc.detail {
				continue
			}
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				s := newQuotaDeleteRig(t, kind)
				path := "/billing-api/v1/" + kind + "/quota"
				c := New(newQuotaConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == http.MethodDelete:
						s.sends.Add(1)
						w.WriteHeader(204)
					case r.URL.Path == path && tc.redirect:
						w.Header().Set("Location", path+"-moved")
						w.WriteHeader(http.StatusFound)
					case r.URL.Path == path:
						w.WriteHeader(404)
						_, _ = io.WriteString(w, tc.body)
					default:
						t.Errorf("unexpected %s %s", r.Method, r.URL)
						w.WriteHeader(500)
					}
				})))
				_, err := s.call(c)
				var api *core.APIError
				if s.sends.Load() != 0 || err == nil || errors.Is(err, core.ErrNotSettled) || vngcloud.IsNotFound(err) != tc.settles {
					t.Fatalf("sends=%d err=%v", s.sends.Load(), err)
				}
				if !tc.settles && (!errors.As(err, &api) || api.Code != "InvalidResponse") {
					t.Fatalf("err=%v", err)
				}
			})
		}
	}
}

func TestDeletePrincipalChangeAfterSendIsNotSettled(t *testing.T) {
	for _, kind := range []string{"email", "sms", "synthetic"} {
		t.Run(kind, func(t *testing.T) {
			s := newQuotaDeleteRig(t, kind)
			s.swapAt = "delete"
			c := s.client(t, true)
			settled, err := s.call(c)
			if s.sends.Load() != 1 || settled || !errors.Is(err, core.ErrNotSettled) || vngcloud.IsNotFound(err) {
				t.Fatalf("sends=%d settled=%v err=%v", s.sends.Load(), settled, err)
			}
		})
	}
}

func TestDeleteRefusesCredentialChangeBeforeSend(t *testing.T) {
	for _, kind := range []string{"email", "sms", "synthetic"} {
		t.Run(kind, func(t *testing.T) {
			s := newQuotaDeleteRig(t, kind)
			s.swapAt = "preflight"
			c := s.client(t, true)
			settled, err := s.call(c)
			var api *core.APIError
			if s.sends.Load() != 0 || settled || err == nil || errors.Is(err, core.ErrNotSettled) || vngcloud.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse" || len(c.quotaAttempts) != 0 {
				t.Fatalf("sends=%d settled=%v err=%v", s.sends.Load(), settled, err)
			}
		})
	}
}

func TestUnprovenQuota404IsNotNotFound(t *testing.T) {
	c := New(newQuotaConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"message":"proxy not found"}`)
	})))
	ctx, _ := transport.WithCredentialScope(context.Background())
	_, _, err := c.readSyntheticQuotaPresence(ctx, "monitor.test", new(monitorReadCredentials))
	if err == nil || vngcloud.IsNotFound(err) {
		t.Fatalf("err=%v", err)
	}
}

func TestDeleteRefusesInexactCounters(t *testing.T) {
	values := []struct {
		literal string
		ok      bool
	}{
		{"0", true}, {"-0", true},
		{"1e-400", false}, {"0.0", false}, {"1.0", false}, {`"1"`, false}, {`"0"`, false}, {"1e0", false}, {"0e0", false}, {"1E-400", false},
		{"99999999999999999999999999", false}, {"-1", false}, {"2", false}, {"true", false}, {"null", false},
	}
	for _, kind := range []string{"email", "sms", "synthetic"} {
		for _, field := range []string{"autoRenew", "poc", "autoRenewPeriod"} {
			for _, v := range values {
				t.Run(kind+" "+field+" "+v.literal, func(t *testing.T) {
					s := newQuotaDeleteRig(t, kind)
					present := s.presentBody
					s.presentBody = func() string {
						body := present()
						pattern := regexp.MustCompile(`"` + field + `"\s*:\s*[^,}\s]+`)
						if !pattern.MatchString(body) {
							t.Fatalf("fixture lacks %s", field)
						}
						return pattern.ReplaceAllLiteralString(body, `"`+field+`":`+v.literal)
					}
					c := s.client(t, false)
					settled, err := s.call(c)
					if v.ok || field == "autoRenewPeriod" && (v.literal == "-1" || v.literal == "2") {
						if err != nil || !settled || s.sends.Load() != 1 {
							t.Fatalf("settled=%v sends=%d err=%v", settled, s.sends.Load(), err)
						}
						return
					}
					var api *core.APIError
					if s.sends.Load() != 0 || settled || err == nil || vngcloud.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
						t.Fatalf("sends=%d settled=%v err=%v", s.sends.Load(), settled, err)
					}
				})
			}
		}
	}
}

func TestSyntheticDeleteDetail404IsNotAbsence(t *testing.T) {
	for _, status := range []int{404, 500, 301, 302, 307, 308} {
		s := newQuotaDeleteRig(t, "synthetic")
		s.detailStatus = status
		settled, err := s.call(s.client(t, false))
		var api *core.APIError
		if s.sends.Load() != 0 || settled || err == nil || vngcloud.IsNotFound(err) || errors.Is(err, core.ErrNotSettled) || !errors.As(err, &api) || (status == 404 || status < 400) && api.Code != "InvalidResponse" {
			t.Fatalf("status=%d sends=%d err=%v", status, s.sends.Load(), err)
		}
	}
}
