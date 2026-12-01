package database

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/transport"
)

func TestDeleteVerifiesThePrincipalBeforeSendingAnything(t *testing.T) {
	s := &script{detail: []string{detailBody("ACTIVE", nil), "404"}}
	h := newHarnessHooked(t, s, func(r *http.Request) *http.Response {
		if r.URL.Path == "/accounts-api/v1/auth/userinfo" {
			return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}")), Request: r}
		}
		return nil
	})
	out, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
	if err == nil || out != nil || h.posts() != 0 || h.count("GET", pathDetail) != 0 {
		t.Fatalf("out=%v err=%v posts=%d detail reads=%d", out, err, h.posts(), h.count("GET", pathDetail))
	}
}

func newHarnessHooked(t *testing.T, s *script, hook func(*http.Request) *http.Response) *harness {
	t.Helper()
	return newHarnessWithHook(t, s.handler(), hook)
}

func TestDeletePreflightMissingInstanceSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		detail   string
		notFound bool
	}{
		{"proven absence", "404", true},
		{"lookalike 404", "404-lookalike", false},
		{"plain text 404", "404-text", false},
		{"redirect", "302", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, (&script{detail: []string{tc.detail}}).handler())
			out, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
			if out != nil || err == nil || vngcloud.IsNotFound(err) != tc.notFound || errors.Is(err, ErrNotSettled) || h.posts() != 0 {
				t.Fatalf("out=%v err=%v posts=%d, want NotFound=%v", out, err, h.posts(), tc.notFound)
			}
		})
	}
}

func TestInstanceDecisionReadAcceptsTheRecordedDetailEnvelope(t *testing.T) {
	raw, err := os.ReadFile("../testdata/database/instance.json")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request, _ *harness) {
		if r.URL.Path != "/vdb-relational/v1/database-instances/id/instance" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		writeJSON(w, 200, string(raw))
	})
	ctx, _ := transport.WithCredentialScope(context.Background())
	got, _, err := h.client.instanceDecisionRead(ctx, "x", "instance", transport.FailClosed, nil)
	if err != nil || got.Instance.ID != "instance" || got.Instance.Status != "ACTIVE" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestDeleteSendsNothingWhenThePrincipalChangesBeforeTheSend(t *testing.T) {
	var flipped atomic.Bool
	h := newHarnessHooked(t, &script{detail: []string{detailBody("ACTIVE", nil), "404"}}, func(r *http.Request) *http.Response {
		if flipped.Load() && r.URL.Path == "/accounts-api/v1/auth/userinfo" {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"userId":"bob","accountId":2,"userType":"iam-user"}`)), Request: r}
		}
		if r.URL.Path == "/vdb/vdb-relational/v1/backups/insId/db-1" {
			flipped.Store(true)
		}
		return nil
	})
	out, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
	var api *vngcloud.APIError
	if err == nil || out != nil && out.Deleted || h.posts() != 0 || errors.Is(err, ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("out=%v err=%v posts=%d, want an InvalidResponse refusal with nothing sent", out, err, h.posts())
	}
}

func TestDeletePreflightKeepsTheInvalidResponseCode(t *testing.T) {
	h := newHarness(t, (&script{detail: []string{"404-lookalike"}}).handler())
	_, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
	var api *vngcloud.APIError
	if !errors.As(err, &api) || api.Code != "InvalidResponse" {
		t.Fatalf("err = %v, want code InvalidResponse", err)
	}
}

func TestDeleteGuardReadsNeverReportNotFound(t *testing.T) {
	for name, s := range map[string]*script{
		"backups": {detail: []string{detailBody("ACTIVE", nil)}, backupsStatus: 404},
		"list": {detail: []string{detailBody("ACTIVE", nil)}, list: func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 404, notFoundBody)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, s.handler())
			out, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
			var api *vngcloud.APIError
			if out != nil || err == nil || vngcloud.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse" || h.posts() != 0 {
				t.Fatalf("out=%v err=%v posts=%d, want InvalidResponse and no write", out, err, h.posts())
			}
		})
	}
}

func TestDeleteProjectDiscoveryNotFoundIsInvalidResponse(t *testing.T) {
	s := &script{detail: []string{detailBody("ACTIVE", nil)}}
	h := newHarnessBuilt(t, s.handler(), false, func(r *http.Request) *http.Response {
		if strings.HasSuffix(r.URL.Path, "/vserver/iam-vserver-gateway/v1/projects") {
			header := make(http.Header)
			header.Set("Content-Type", "application/json")
			return &http.Response{StatusCode: http.StatusNotFound, Header: header, Body: io.NopCloser(strings.NewReader(notFoundBody)), Request: r}
		}
		return nil
	})
	out, err := h.client.DeleteDatabaseInstance(context.Background(), &DeleteDatabaseInstanceInput{ID: "db-1"})
	var api *vngcloud.APIError
	if out != nil || err == nil || vngcloud.IsNotFound(err) || !errors.As(err, &api) || api.Code != "InvalidResponse" || h.posts() != 0 {
		t.Fatalf("out=%v err=%v posts=%d, want InvalidResponse and no write", out, err, h.posts())
	}
}

func TestDeleteWriteRefusesAnyOtherBodyShape(t *testing.T) {
	good := deleteBody{DatabaseInstances: []deleteDetail{{InstancesID: "db-1"}}, Action: "delete", ResType: "dbaas"}
	two := good
	two.DatabaseInstances = []deleteDetail{{InstancesID: "db-1"}, {InstancesID: "db-2"}}
	other := good
	other.DatabaseInstances = []deleteDetail{{InstancesID: "db-2"}}
	backup := good
	backup.DatabaseInstances = []deleteDetail{{InstancesID: "db-1", Config: deleteConfig{DeleteAllBackup: true}}}
	for name, tc := range map[string]struct {
		body deleteBody
		sent bool
	}{"exact body": {good, true}, "two instances": {two, false}, "another instance": {other, false}, "backups purged": {backup, false}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, (&script{detail: []string{detailBody("ACTIVE", nil)}}).handler())
			ctx, _ := transport.WithCredentialScope(context.Background())
			_, evidence, err := h.client.instanceDecisionRead(ctx, deleteOp, "db-1", transport.FailClosed, nil)
			if err != nil {
				t.Fatal(err)
			}
			write := h.client.deleteWrite("db-1")
			lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{evidence}, write)
			if err != nil {
				t.Fatal(err)
			}
			write.Guard = lock
			var reply deleteReplyBody
			_, err = h.client.c.DoDecisionJSON(ctx, transport.Request{Operation: deleteOp, Method: http.MethodPost, URL: write.URL, Body: tc.body, OK: okStatuses2xx(), AllowEmptyBody: true, Once: true, NoRedirect: true, NoCookies: true, Decision: &write}, &reply)
			if tc.sent != (h.posts() == 1) || tc.sent != (err == nil) {
				t.Fatalf("err=%v posts=%d, want sent=%v", err, h.posts(), tc.sent)
			}
		})
	}
}
