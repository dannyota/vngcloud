package volume

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func deleteWithAttempts(t *testing.T, attempts func(call int32, w http.ResponseWriter)) (*DeleteVolumeOutput, int32, error) {
	t.Helper()
	var writes atomic.Int32
	client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			attempts(writes.Add(1), w)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
	}))
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithCredentialsProvider(&volumeBindingCredentials{}), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(2, 0))
	if err != nil {
		t.Fatal(err)
	}
	out, err := New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true})
	return out, writes.Load(), err
}

func TestDeleteVolumeUnauthorizedDeleteIsADefiniteRefusal(t *testing.T) {
	out, writes, err := deleteWithAttempts(t, func(_ int32, w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
	var api *core.APIError
	if out != nil || writes != 1 || errors.Is(err, ErrNotSettled) || errors.Is(err, vngcloud.ErrAuth) || !errors.As(err, &api) || api.StatusCode != http.StatusUnauthorized || api.Code != "Unauthorized" || api.Message != "request refused and the credential changed; response withheld" || !errors.Is(err, transport.ErrDecisionRevoked) {
		t.Fatalf("out=%v writes=%d err=%#v", out, writes, err)
	}
}

func TestDeleteVolumeUnauthorizedAfterAnEarlierAttemptStaysUnsettled(t *testing.T) {
	for name, first := range map[string]func(http.ResponseWriter){
		"502": func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		"network error": func(w http.ResponseWriter) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, writes, err := deleteWithAttempts(t, func(call int32, w http.ResponseWriter) {
				if call == 1 {
					first(w)
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
			})
			var api *core.APIError
			if writes != 2 || !errors.Is(err, ErrNotSettled) || !errors.As(err, &api) || api.StatusCode != 0 || strings.Contains(err.Error(), "network request failed") {
				t.Fatalf("writes=%d err=%#v", writes, err)
			}
		})
	}
}
