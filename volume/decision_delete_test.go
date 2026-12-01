package volume

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

func TestDeleteVolumeWaitRefusesRedirect(t *testing.T) {
	reads, writes, redirected := 0, 0, 0
	client := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/volume-2") {
			redirected++
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodDelete {
			writes++
			w.WriteHeader(http.StatusAccepted)
			return
		}
		reads++
		if reads == 1 {
			_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
			return
		}
		w.Header().Set("Location", strings.Replace(r.URL.Path, "volume-1", "volume-2", 1))
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(client), vngcloud.WithRetry(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1"})
	if !errors.Is(err, ErrNotSettled) || writes != 1 || redirected != 0 {
		t.Fatalf("writes=%d redirected=%d err=%v", writes, redirected, err)
	}
}

func TestDeleteVolumeDecision(t *testing.T) {
	for _, tc := range []struct {
		name, confirmation string
		wantSettled        bool
	}{
		{"proven", `{"message":"` + strings.Repeat("x", 45) + ` volume-1 not found"}`, true},
		{"unproven", `{"message":"not found"}`, false},
		{"wrong ID", `{"message":"` + strings.Repeat("x", 45) + ` volume-2 not found"}`, false},
		{"reflected credential", `{"message":"` + strings.Repeat("x", 45) + ` volume-1 synthetic-bearer"}`, false},
		{"oversized", `{"message":"` + strings.Repeat("x", 300) + ` volume-1"}`, false},
		{"extra field", `{"message":"` + strings.Repeat("x", 45) + ` volume-1","other":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes := 0, 0
			httpClient := testutil.DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					writes++
					w.WriteHeader(http.StatusAccepted)
					return
				}
				reads++
				if reads == 1 {
					_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(tc.confirmation))
			}))
			cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("synthetic-bearer"), vngcloud.WithHTTPClient(httpClient), vngcloud.WithRetry(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(cfg).DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1"})
			if writes != 1 || tc.wantSettled && err != nil || !tc.wantSettled && !errors.Is(err, ErrNotSettled) {
				t.Fatalf("writes=%d settled=%v err=%v", writes, tc.wantSettled, err)
			}
		})
	}
}
