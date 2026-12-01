package monitor

import (
	"context"
	"net/http"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
)

func newQuotaConfig(t testing.TB, handler http.Handler) core.Config {
	t.Helper()
	client := testutil.DecisionHTTPClient(t, "project-1", handler)
	return newQuotaConfigWith(t, client)
}

func newQuotaConfigWith(t testing.TB, client *http.Client, options ...core.Option) core.Config {
	t.Helper()
	options = append([]core.Option{vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(3, time.Millisecond)}, options...)
	cfg, err := vngcloud.NewConfig(options...)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

type monitorRefreshProvider struct{ source *monitorRefreshTokens }

func (p monitorRefreshProvider) Token(ctx context.Context) (vngcloud.Token, error) {
	return p.source.Token(ctx)
}

func (monitorRefreshProvider) Invalidate(string) {}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
