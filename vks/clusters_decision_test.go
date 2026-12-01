package vks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud"
)

type deleteConfirmation struct {
	status int
	header map[string]string
	body   string
	loc    string
}

func serveDeleteConfirmation(t *testing.T, confirm deleteConfirmation, deletes, reads *int) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			*deletes++
			w.WriteHeader(http.StatusAccepted)
		case http.MethodGet:
			*reads++
			if *reads == 1 {
				_, _ = fmt.Fprint(w, `{"id":"cluster-1","status":"ACTIVE"}`)
				return
			}
			for key, value := range confirm.header {
				w.Header().Set(key, value)
			}
			if confirm.loc != "" {
				w.Header().Set("Location", confirm.loc)
			}
			w.WriteHeader(confirm.status)
			_, _ = fmt.Fprint(w, confirm.body)
		default:
			t.Errorf("method %s", r.Method)
		}
	}
}

func TestDeleteClusterConfirmationAbsenceShapes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		confirm deleteConfirmation
		deleted bool
	}{
		{"empty 404", deleteConfirmation{status: 404}, true},
		{"plain text 404", deleteConfirmation{status: 404, header: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, body: "404 page not found\n"}, false},
		{"JSON 404", deleteConfirmation{status: 404, header: map[string]string{"Content-Type": "application/json"}, body: `{"message":"cluster-1 not found"}`}, false},
		{"empty 404 with content type", deleteConfirmation{status: 404, header: map[string]string{"Content-Type": "application/json"}}, false},
		{"reflected bearer", deleteConfirmation{status: 404, body: "test-token"}, false},
		{"over cap", deleteConfirmation{status: 404, body: strings.Repeat("x", 2<<20)}, false},
		{"redirect", deleteConfirmation{status: 302, loc: "/vks-api/v1/clusters/other"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deletes, reads := 0, 0
			c := writeTestClient(t, serveDeleteConfirmation(t, tc.confirm, &deletes, &reads))
			fakeVKSClock(c, nil)
			clock := 0
			c.sleep = func(context.Context, time.Duration) error { clock++; return nil }
			out, err := c.DeleteCluster(context.Background(), &DeleteClusterInput{ClusterID: "cluster-1"})
			if deletes != 1 {
				t.Fatalf("deletes=%d", deletes)
			}
			if tc.deleted {
				if err != nil || out == nil || !out.Deleted {
					t.Fatalf("out=%+v err=%v", out, err)
				}
				return
			}
			if !errors.Is(err, ErrNotSettled) || errors.Is(err, vngcloud.ErrNotFound) || (out != nil && out.Deleted) || reads != 2 || clock != 0 {
				t.Fatalf("out=%+v err=%v reads=%d sleeps=%d", out, err, reads, clock)
			}
		})
	}
}

func TestDeleteClusterPreflightNeedsProvenAbsenceAndSendsNoWrite(t *testing.T) {
	for _, tc := range []struct {
		name     string
		confirm  deleteConfirmation
		notFound bool
	}{
		{"empty 404", deleteConfirmation{status: 404}, true},
		{"text 404", deleteConfirmation{status: 404, header: map[string]string{"Content-Type": "text/plain"}, body: "404 page not found"}, false},
		{"redirect", deleteConfirmation{status: 302, loc: "/elsewhere"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deletes, reads := 0, 1
			c := writeTestClient(t, serveDeleteConfirmation(t, tc.confirm, &deletes, &reads))
			out, err := c.DeleteCluster(context.Background(), &DeleteClusterInput{ClusterID: "cluster-1"})
			if deletes != 0 || out != nil {
				t.Fatalf("deletes=%d out=%+v", deletes, out)
			}
			var api *vngcloud.APIError
			if vngcloud.IsNotFound(err) != tc.notFound || err == nil || errors.Is(err, ErrNotSettled) || !tc.notFound && (!errors.As(err, &api) || api.Code != "InvalidResponse") {
				t.Fatalf("err=%v, want NotFound=%v, code InvalidResponse otherwise, and no settlement", err, tc.notFound)
			}
		})
	}
}

func TestDeleteClusterSendsNoCookiesAndOneDelete(t *testing.T) {
	deletes := 0
	cookies := ""
	c := writeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			deletes++
			cookies = r.Header.Get("Cookie")
			w.WriteHeader(http.StatusAccepted)
		default:
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "x", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			_, _ = fmt.Fprint(w, `{"id":"cluster-1","status":"ACTIVE"}`)
		}
	})
	out, err := c.DeleteCluster(context.Background(), &DeleteClusterInput{ClusterID: "cluster-1", NoWait: true})
	if err != nil || out == nil || deletes != 1 || cookies != "" {
		t.Fatalf("out=%+v err=%v deletes=%d cookie=%q", out, err, deletes, cookies)
	}
}
