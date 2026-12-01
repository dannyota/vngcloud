package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/transport"
)

func TestDeleteServiceAccountRefusesRedirects(t *testing.T) {
	const (
		userinfo    = "/accounts-api/v1/auth/userinfo"
		actions     = "/policies-api/v1/actions"
		attachments = "/policies-api/v1/user-attachments/service-accounts/sa-1/policies"
		target      = "/accounts-api/v1/service-accounts/sa-1"
	)
	for _, redirected := range []string{userinfo, actions, attachments, target} {
		for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			t.Run(redirected+"/"+http.StatusText(status), func(t *testing.T) {
				var other, deletes atomic.Int32
				mux := http.NewServeMux()
				answer := func(path, body string) {
					mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
						if path == redirected {
							w.Header().Set("Location", "/other"+path)
							w.WriteHeader(status)
							return
						}
						_, _ = w.Write([]byte(body))
					})
				}
				answer(userinfo, `{"userId":"user-1","userType":"iam-user"}`)
				answer(actions, `[{"action":"CreatePolicy","label":"Write","resources":["*"]}]`)
				answer(attachments, `{"data":[],"totalItems":0,"totalPages":0}`)
				mux.HandleFunc("DELETE "+target, func(w http.ResponseWriter, _ *http.Request) {
					if redirected == target {
						w.Header().Set("Location", "/other"+target)
						w.WriteHeader(status)
						return
					}
					deletes.Add(1)
					w.WriteHeader(http.StatusNoContent)
				})
				mux.HandleFunc("/other/", func(w http.ResponseWriter, _ *http.Request) {
					other.Add(1)
					w.WriteHeader(http.StatusNoContent)
				})
				server := httptest.NewServer(mux)
				defer server.Close()
				cfg := core.NewTestConfig("hcm-3", "project-1", endpoints.Set{Region: "hcm-3", Dashboard: server.URL + "/", IAM: server.URL + "/"},
					transport.New(transport.Config{HTTPClient: server.Client()}))
				if _, err := New(cfg).DeleteServiceAccount(context.Background(), &DeleteServiceAccountInput{ServiceAccountID: "sa-1"}); err == nil {
					t.Fatal("a redirected request was accepted")
				}
				if other.Load() != 0 {
					t.Fatalf("redirect target requested %d times, want 0", other.Load())
				}
				if redirected != target && deletes.Load() != 0 {
					t.Fatalf("DELETE requests = %d, want 0 after a redirected guard read", deletes.Load())
				}
			})
		}
	}
}
