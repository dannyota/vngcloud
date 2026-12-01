package volume

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
)

func TestDeleteVolumeRejectsEndpointOverrideBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithEndpointOverrides(vngcloud.EndpointOverrides{VServer: server.URL}), vngcloud.WithRetry(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
	var api *core.APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" || requests.Load() != 0 {
		t.Fatalf("requests=%d err=%v", requests.Load(), err)
	}
}

func TestDeleteVolumeDecisionGuard(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		notFound   bool
	}{
		{"proven absence", `{"message":"` + strings.Repeat("x", 45) + ` volume-1 not found"}`, 404, true},
		{"unproven absence", `{"message":"not found"}`, 404, false},
		{"redirect", "", 307, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					writes++
					w.WriteHeader(202)
					return
				}
				if tc.status == 307 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
			if err == nil || errors.Is(err, vngcloud.ErrNotFound) != tc.notFound || writes != 0 {
				t.Fatalf("err=%v writes=%d", err, writes)
			}
		})
	}
}

func TestDeleteVolumeRejectsUnprovenDelete404(t *testing.T) {
	client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
	}))
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
	var apiErr *core.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "InvalidResponse" || errors.Is(err, vngcloud.ErrNotFound) {
		t.Fatalf("expected an invalid response, got %v", err)
	}
}

type volumeBindingCredentials struct{ calls int }

func (p *volumeBindingCredentials) Token(context.Context) (vngcloud.Token, error) {
	p.calls++
	if p.calls == 1 {
		return vngcloud.Token{AccessToken: "first-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	return vngcloud.Token{AccessToken: "second-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*volumeBindingCredentials) Invalidate(string) {}

func TestDeleteVolumeRefusesPrincipalChangeOnRetry(t *testing.T) {
	writes := 0
	client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			writes++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
	}))
	base := client.Transport
	client.Transport = snapshotTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") && r.Header.Get("Authorization") == "Bearer second-secret" {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"userId":"bob","accountId":2,"userType":"iam-user"}`)), Request: r}, nil
		}
		return base.RoundTrip(r)
	})
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithCredentialsProvider(&volumeBindingCredentials{}), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
	var api *core.APIError
	if !errors.As(err, &api) || api.Code != "Unauthorized" || api.StatusCode != http.StatusUnauthorized || writes != 1 {
		t.Fatalf("writes=%d err=%v", writes, err)
	}
}

func TestDeleteVolumeRefusesRedirectedDelete(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			writes := 0
			client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					writes++
					w.Header().Set("Location", strings.Replace(r.URL.String(), "volume-1", "volume-2", 1))
					w.WriteHeader(status)
					return
				}
				_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
			}))
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
			var apiErr *core.APIError
			if !errors.As(err, &apiErr) || apiErr.Code != "InvalidResponse" || writes != 1 {
				t.Fatalf("err=%v writes=%d", err, writes)
			}
		})
	}
}
