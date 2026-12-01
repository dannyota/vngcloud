package volume

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func TestDeleteVolumeRefusesChangedConfirmationIdentity(t *testing.T) {
	for _, changed := range []string{"control", "principal", "project", "bearer"} {
		t.Run(changed, func(t *testing.T) {
			var writes atomic.Int32
			client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					writes.Add(1)
					w.WriteHeader(http.StatusAccepted)
					return
				}
				if writes.Load() > 0 {
					if changed != "control" && r.Header.Get("Authorization") == "Bearer first-secret" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("x", 45) + ` volume-1 not found"}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
			}))
			base := client.Transport
			client.Transport = snapshotTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") == "Bearer second-secret" {
					var body string
					switch {
					case changed == "principal" && strings.HasSuffix(r.URL.Path, "/userinfo"):
						body = `{"userId":"bob","accountId":2,"userType":"iam-user"}`
					case changed == "project" && strings.HasSuffix(r.URL.Path, "/v1/projects"):
						body = `{"projects":[{"projectId":"project-2","userId":7}]}`
					}
					if body != "" {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
					}
				}
				return base.RoundTrip(r)
			})
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithCredentialsProvider(&volumeBindingCredentials{}), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(1, 0))
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1"})
			if writes.Load() != 1 || changed == "control" && err != nil || changed != "control" && !errors.Is(err, ErrNotSettled) || changed == "principal" && !errors.Is(err, transport.ErrDecisionRevoked) {
				t.Fatalf("writes=%d err=%v", writes.Load(), err)
			}
			if changed == "principal" && !strings.Contains(err.Error(), ErrNotSettled.Error()) {
				t.Fatalf("missing unsettled message: %v", err)
			}
		})
	}
}
