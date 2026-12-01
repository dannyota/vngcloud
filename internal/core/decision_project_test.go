package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud/internal/transport"
)

func TestRequireDecisionProjectReentrantProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	provider := &decisionReentrantProvider{}
	client, err := newClient(WithRegion("han-1"), WithProjectID("project-one"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}), WithCredentialsProvider(provider))
	if err != nil {
		t.Fatal(err)
	}
	provider.client = client
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, _ = transport.WithCredentialScope(ctx)
	project, err := client.RequireDecisionProject(ctx, true, nil)
	if err != nil || project.Value.ID != "project-one" || project.Value.UserID != 7 || provider.calls != 1 {
		t.Fatalf("project=%+v calls=%d err=%v", project.Value, provider.calls, err)
	}
}

func TestRequireDecisionProjectProvenanceAndAccountChange(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(strconv.FormatBool(configured), func(t *testing.T) {
			var account atomic.Int64
			account.Store(1)
			var projectReads atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/userinfo") {
					_, _ = fmt.Fprintf(w, `{"userId":"alice","accountId":%d,"userType":"iam-user"}`, account.Load())
					return
				}
				projectReads.Add(1)
				_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
			}))
			defer server.Close()
			endpoint, _ := url.Parse(server.URL)
			opts := []Option{WithRegion("han-1"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}})}
			if configured {
				opts = append(opts, WithProjectID("project-one"))
			}
			client, err := newClient(opts...)
			if err != nil {
				t.Fatal(err)
			}
			if !configured {
				client.projectID = "legacy-project"
			}
			ctx, _ := transport.WithCredentialScope(t.Context())
			result, err := client.RequireDecisionProject(ctx, true, nil)
			if err != nil || result.Value.ID != "project-one" || (result.IDSource == (transport.Source{})) != configured || result.UserIDSource == (transport.Source{}) {
				t.Fatalf("project=%+v err=%v", result.Value, err)
			}
			account.Store(2)
			ctx2, _ := transport.WithCredentialScope(context.Background())
			result, err = client.RequireDecisionProject(ctx2, true, nil)
			if err != nil || result.Value.ID != "project-one" || client.decisionProject.principal.AccountID != 2 || projectReads.Load() != 2 {
				t.Fatalf("project=%+v reads=%d err=%v", result.Value, projectReads.Load(), err)
			}
		})
	}
}

func TestRequireDecisionProjectConcurrentCommit(t *testing.T) {
	var reads atomic.Int64
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		n := reads.Add(1)
		if n == 1 {
			close(blocked)
			<-release
		}
		if n == 1 {
			_, _ = w.Write([]byte(`{"projects":[{"projectId":"older","userId":7}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"newer","userId":7}]}`))
	}))
	defer server.Close()
	defer releaseOnce.Do(func() { close(release) })
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		scoped, _ := transport.WithCredentialScope(ctx)
		p, e := client.RequireDecisionProject(scoped, true, nil)
		if e == nil && p.Value.ID != "older" {
			e = fmt.Errorf("unexpected project %q", p.Value.ID)
		}
		done <- e
	}()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	scoped, _ := transport.WithCredentialScope(ctx)
	second, err := client.RequireDecisionProject(scoped, true, nil)
	if err != nil || second.Value.ID != "newer" {
		releaseOnce.Do(func() { close(release) })
		t.Fatalf("second=%+v err=%v", second.Value, err)
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := client.ProjectID(); got != "newer" {
		t.Fatalf("cached %q", got)
	}
}

func TestRequireDecisionProjectRejectsWrongRegion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","region":"hcm-3","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithProjectID("project-one"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := transport.WithCredentialScope(t.Context())
	_, err = client.RequireDecisionProject(ctx, true, nil)
	if err == nil || client.decisionProject != nil {
		t.Fatalf("err=%v cache=%v", err, client.decisionProject)
	}
}

type decisionRefreshingProvider struct{ calls atomic.Int64 }

func (p *decisionRefreshingProvider) Token(context.Context) (Token, error) {
	n := p.calls.Add(1)
	token := "first-bearer"
	if n > 1 {
		token = "second-bearer"
	}
	return Token{AccessToken: token, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (*decisionRefreshingProvider) Invalidate(string) {}

func TestRequireDecisionProjectRefreshesCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		if r.Header.Get("Authorization") == "Bearer first-bearer" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	provider := &decisionRefreshingProvider{}
	client, err := newClient(WithRegion("han-1"), WithCredentialsProvider(provider), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := transport.WithCredentialScope(t.Context())
	project, err := client.RequireDecisionProject(ctx, true, nil)
	if err != nil || project.Value.ID != "project-one" || provider.calls.Load() != 2 {
		t.Fatalf("project=%+v calls=%d err=%v", project.Value, provider.calls.Load(), err)
	}
}

func TestRequireDecisionProjectCancellationDoesNotCommit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, _ = transport.WithCredentialScope(ctx)
	count := 0
	_, err = client.RequireDecisionProject(ctx, true, func(context.Context) error {
		count++
		if count == 2 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || client.decisionProject != nil || client.ProjectID() != "" {
		t.Fatalf("err=%v project=%s", err, client.ProjectID())
	}
}

func TestRequireDecisionProjectSourceIsBindable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := transport.WithCredentialScope(t.Context())
	project, err := client.RequireDecisionProject(ctx, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		source transport.Source
		input  transport.SourceInput
		want   string
	}{{project.IDSource, project.IDInput, "project-one"}, {project.UserIDSource, project.UserIDInput, "7"}} {
		slot := transport.SourceSlot{Slot: transport.RequestSlot{Kind: transport.QueryValue, Name: "id"}, Inputs: []transport.SourceInput{item.input}}
		binding, err := transport.BindSource(ctx, slot, []transport.Source{item.source}, func(values []string) (string, error) { return values[0], nil })
		if err != nil || binding.Value() != item.want {
			t.Fatalf("binding=%v err=%v", binding.Value(), err)
		}
	}
}

func TestRequireDecisionProjectRetainsCacheOnHookFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := transport.WithCredentialScope(t.Context())
	if _, err = client.RequireDecisionProject(ctx, true, nil); err != nil {
		t.Fatal(err)
	}
	previous := client.decisionProject
	for _, failure := range []error{context.Canceled, transport.ErrCredentialLimit} {
		scoped, _ := transport.WithCredentialScope(t.Context())
		_, err = client.RequireDecisionProject(scoped, true, func(context.Context) error { return failure })
		if !errors.Is(err, failure) || client.decisionProject != previous || client.ProjectID() != "project-one" {
			t.Fatalf("error=%v cache=%v", err, client.decisionProject)
		}
	}
}

func TestRequireDecisionProjectInvalidatesOnMatchedMembershipFailure(t *testing.T) {
	var missing atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		if missing.Load() {
			_, _ = w.Write([]byte(`{"projects":[{"projectId":"other","userId":7}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[{"projectId":"project-one","userId":7}]}`))
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	client, err := newClient(WithRegion("han-1"), WithProjectID("project-one"), WithStaticToken("synthetic-bearer"), WithHTTPClient(&http.Client{Transport: identityTestTransport{endpoint}}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := transport.WithCredentialScope(t.Context())
	if _, err = client.RequireDecisionProject(ctx, true, nil); err != nil {
		t.Fatal(err)
	}
	missing.Store(true)
	ctx2, _ := transport.WithCredentialScope(t.Context())
	_, err = client.RequireDecisionProject(ctx2, true, nil)
	if err == nil || client.decisionProject != nil || client.ProjectID() != "project-one" {
		t.Fatalf("err=%v cache=%v id=%s", err, client.decisionProject, client.ProjectID())
	}
}
