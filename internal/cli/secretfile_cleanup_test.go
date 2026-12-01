package cli

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	keyPathS3Other        = keysPathS3 + "/key-2"
	cleanupSSHFixtureKey  = "-----BEGIN " + "PRIVATE KEY-----\nfake-key-material\n-----END " + "PRIVATE KEY-----\n"
	cleanupDeletedWording = "was deleted"
	cleanupFailedWording  = "could not be deleted"
)

type cleanupReply struct {
	name     string
	status   int
	body     string
	deleted  bool
	location string
}

func (r cleanupReply) handler(deletes *atomic.Int32, onDelete func()) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		deletes.Add(1)
		if onDelete != nil {
			onDelete()
		}
		if r.location != "" {
			w.Header().Set("Location", r.location)
		}
		jsonHandler(r.status, r.body)(w, req)
	}
}

func countingRoute(hits *atomic.Int32) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
}

func cleanupContexts() map[string]func() (context.Context, context.CancelFunc) {
	return map[string]func() (context.Context, context.CancelFunc){
		"live context":     func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
		"canceled context": func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
	}
}

func TestSSHKeyCleanupAcceptsOnlyProvenAbsence(t *testing.T) {
	replies := []cleanupReply{
		{"deleted", http.StatusNoContent, "", true, ""},
		{"cannot get this key", http.StatusBadRequest, `{"message":"Cannot get ssh key with id key-1"}`, true, ""},
		{"cannot get another key", http.StatusBadRequest, `{"message":"Cannot get ssh key with id key-10"}`, false, ""},
		{"other bad request", http.StatusBadRequest, `{"message":"Invalid ssh key"}`, false, ""},
		{"empty 404", http.StatusNotFound, "", false, ""},
		{"json 404", http.StatusNotFound, `{"message":"ssh key key-1 not found"}`, false, ""},
		{"forbidden", http.StatusForbidden, `{"message":"denied"}`, false, ""},
		{"ok with body", http.StatusOK, `{"data":null}`, false, ""},
		{"temporary redirect", http.StatusTemporaryRedirect, "", false, "/v2/proj-1/sshKeys/key-2"},
		{"permanent redirect", http.StatusPermanentRedirect, "", false, "/v2/proj-1/sshKeys/key-2"},
	}
	for mode, newCtx := range cleanupContexts() {
		for _, reply := range replies {
			t.Run(mode+"/"+reply.name, func(t *testing.T) {
				ctx, cancel := newCtx()
				defer cancel()
				var deletes, other atomic.Int32
				onDelete := func() {}
				if mode == "canceled context" {
					onDelete = cancel
				}
				fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
					"/v2/proj-1/sshKeys": func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusCreated)
						_, _ = w.Write([]byte(sshKeyJSON(cleanupSSHFixtureKey)))
					},
					"/v2/proj-1/sshKeys/key-1": reply.handler(&deletes, onDelete),
					"/v2/proj-1/sshKeys/key-2": countingRoute(&other),
				})
				root, stdout, stderr := newSvcRoot(t, fixture)
				root.SetArgs([]string{
					"--region", "hcm-3", "--project-id", "proj-1", "compute", "create-ssh-key",
					"--name", "my-key", "--secret-file", filepath.Join(unwritableSecretFileDir(t), "key.pem"),
				})
				err := root.ExecuteContext(ctx)
				if err == nil || classify(err).Code != "SecretFileFailed" {
					t.Fatalf("error = %v, want SecretFileFailed", err)
				}
				msg := classify(err).Message
				if reply.deleted != (strings.Contains(msg, cleanupDeletedWording) && !strings.Contains(msg, cleanupFailedWording)) {
					t.Fatalf("message = %q, want deleted=%t", msg, reply.deleted)
				}
				if !reply.deleted && !strings.Contains(msg, "key-1") {
					t.Fatalf("message = %q, want the key ID for manual cleanup", msg)
				}
				if got := deletes.Load(); got != 1 {
					t.Fatalf("DELETE requests = %d, want 1", got)
				}
				if other.Load() != 0 {
					t.Fatalf("redirect target requested %d times, want 0", other.Load())
				}
				if strings.Contains(stdout.String()+stderr.String()+msg, "fake-key-material") {
					t.Fatal("the private key leaked")
				}
			})
		}
	}
}

func TestServiceAccountCleanupAcceptsOnlyProvenAbsence(t *testing.T) {
	const notFoundSA = `{"errors":[{"code":"NOT_FOUND_SA","message":"Service account not found"}]}`
	replies := []cleanupReply{
		{"deleted", http.StatusNoContent, "", true, ""},
		{"evidenced 404 shape", http.StatusNotFound, notFoundSA, false, ""},
		{"empty 404", http.StatusNotFound, "", false, ""},
		{"404 repeating the ID", http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND_SA","message":"sa-4 not found"}]}`, false, ""},
		{"forbidden", http.StatusForbidden, `{"message":"denied"}`, false, ""},
		{"temporary redirect", http.StatusTemporaryRedirect, "", false, "/accounts-api/v1/service-accounts/sa-5"},
		{"permanent redirect", http.StatusPermanentRedirect, "", false, "/accounts-api/v1/service-accounts/sa-5"},
	}
	for mode, newCtx := range cleanupContexts() {
		for _, reply := range replies {
			t.Run(mode+"/"+reply.name, func(t *testing.T) {
				ctx, cancel := newCtx()
				defer cancel()
				var deletes, other atomic.Int32
				onDelete := func() {}
				if mode == "canceled context" {
					onDelete = cancel
				}
				fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
					"/accounts-api/v1/auth/userinfo":                                   jsonHandler(http.StatusOK, iamUserInfoJSON("user-1", "iam-user")),
					"/policies-api/v1/actions":                                         jsonHandler(http.StatusOK, iamWriteActionsJSON),
					"/policies-api/v1/user-attachments/service-accounts/sa-4/policies": jsonHandler(http.StatusOK, iamNoPoliciesJSON),
					"/accounts-api/v1/service-accounts": func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusCreated)
						_, _ = w.Write([]byte(`{"id":"sa-4","clientSecret":"issued-secret-material"}`))
					},
					"/accounts-api/v1/service-accounts/sa-4": func(w http.ResponseWriter, r *http.Request) {
						if r.Method == http.MethodGet {
							jsonHandler(http.StatusOK, serviceAccountJSON("sa-4", "client-4"))(w, r)
							return
						}
						reply.handler(&deletes, onDelete)(w, r)
					},
					"/accounts-api/v1/service-accounts/sa-5": countingRoute(&other),
				})
				root, stdout, stderr := newSvcRoot(t, fixture)
				root.SetArgs([]string{
					"--region", "hcm-3", "iam", "create-service-account", "--name", "app",
					"--secret-file", filepath.Join(unwritableSecretFileDir(t), "secret"),
				})
				err := root.ExecuteContext(ctx)
				if err == nil || classify(err).Code != "SecretFileFailed" {
					t.Fatalf("error = %v, want SecretFileFailed", err)
				}
				msg := classify(err).Message
				if reply.deleted != strings.Contains(msg, cleanupDeletedWording) {
					t.Fatalf("message = %q, want deleted=%t", msg, reply.deleted)
				}
				if !reply.deleted && !strings.Contains(msg, "cleanup could not be confirmed") {
					t.Fatalf("message = %q, want unconfirmed cleanup", msg)
				}
				if got := deletes.Load(); got != 1 {
					t.Fatalf("DELETE requests = %d, want 1", got)
				}
				if other.Load() != 0 {
					t.Fatalf("redirect target requested %d times, want 0", other.Load())
				}
				if strings.Contains(stdout.String()+stderr.String()+msg, "issued-secret-material") {
					t.Fatal("the issued secret leaked")
				}
			})
		}
	}
}

func TestServiceAccountCleanupGuardReadNotFoundIsUnconfirmed(t *testing.T) {
	var deletes atomic.Int32
	fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
		"/accounts-api/v1/auth/userinfo": jsonHandler(http.StatusOK, iamUserInfoJSON("user-1", "iam-user")),
		"/policies-api/v1/actions":       jsonHandler(http.StatusOK, iamWriteActionsJSON),
		"/policies-api/v1/user-attachments/service-accounts/sa-4/policies": jsonHandler(http.StatusNotFound,
			`{"errors":[{"code":"NOT_FOUND_SA","message":"Service account not found"}]}`),
		"/accounts-api/v1/service-accounts": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"sa-4","clientSecret":"issued-secret-material"}`))
		},
		"/accounts-api/v1/service-accounts/sa-4": func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				jsonHandler(http.StatusOK, serviceAccountJSON("sa-4", "client-4"))(w, r)
				return
			}
			deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		},
	})
	root, _, _ := newSvcRoot(t, fixture)
	root.SetArgs([]string{
		"--region", "hcm-3", "iam", "create-service-account", "--name", "app",
		"--secret-file", filepath.Join(unwritableSecretFileDir(t), "secret"),
	})
	err := root.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(classify(err).Message, "cleanup could not be confirmed") {
		t.Fatalf("error = %v, want unconfirmed cleanup", err)
	}
	if deletes.Load() != 0 {
		t.Fatalf("DELETE requests = %d, want 0", deletes.Load())
	}
}

func TestS3KeyCleanupAcceptsOnlyProvenAbsence(t *testing.T) {
	replies := []cleanupReply{
		{"deleted", http.StatusOK, s3KeyDeleteBody, true, ""},
		{"code 114", http.StatusOK, s3KeyRepeatDeleteBody, true, ""},
		{"404 json", http.StatusNotFound, `{"message":"not found"}`, false, ""},
		{"404 accounts shape", http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND_S3_KEY","message":"S3 key not found"}]}`, false, ""},
		{"empty 404", http.StatusNotFound, "", false, ""},
		{"other envelope failure", http.StatusOK, `{"code":115,"success":false,"errorMsg":"Could not delete s3 keys."}`, false, ""},
		{"404 with code 114", http.StatusNotFound, s3KeyRepeatDeleteBody, false, ""},
		{"500 with code 114", http.StatusInternalServerError, s3KeyRepeatDeleteBody, false, ""},
		{"temporary redirect", http.StatusTemporaryRedirect, s3KeyDeleteBody, false, keyPathS3Other},
		{"permanent redirect", http.StatusPermanentRedirect, s3KeyDeleteBody, false, keyPathS3Other},
	}
	triggers := map[string]func(*testing.T, *attachSetup) []string{
		"no secret": func(t *testing.T, s *attachSetup) []string {
			s.create = s3KeyCreateNoSecretBody
			return []string{"--project-id", "proj-s1", "storage", "create-s3-key", "--secret-file", filepath.Join(t.TempDir(), "credentials")}
		},
		"write failure": func(t *testing.T, _ *attachSetup) []string {
			return []string{"--project-id", "proj-s1", "storage", "create-s3-key", "--secret-file", filepath.Join(unwritableSecretFileDir(t), "credentials")}
		},
		"failed attach": func(t *testing.T, s *attachSetup) []string {
			s.attach = s3AttachElsewhere
			return []string{"--project-id", "proj-s1", "storage", "create-s3-key", "--service-account-id", "sa-1", "--secret-file", filepath.Join(t.TempDir(), "credentials")}
		},
	}
	for mode, newCtx := range cleanupContexts() {
		for trigger, arrange := range triggers {
			for _, reply := range replies {
				t.Run(mode+"/"+trigger+"/"+reply.name, func(t *testing.T) {
					ctx, cancel := newCtx()
					defer cancel()
					var deletes, other atomic.Int32
					onDelete := func() {}
					if mode == "canceled context" {
						onDelete = cancel
					}
					setup := defaultAttachSetup()
					args := arrange(t, &setup)
					routes, rec := attachRoutes(t, setup)
					deleteRoute := reply.handler(&deletes, onDelete)
					routes[keyPathS3] = func(w http.ResponseWriter, r *http.Request) {
						rec.record(r, "")
						deleteRoute(w, r)
					}
					routes[keyPathS3Other] = countingRoute(&other)
					routes["/internal/v1/regions"] = jsonHandler(http.StatusOK, storageRegionsBody)
					fixture := newSvcFixture(routes)
					root, stdout, stderr := newSvcRoot(t, fixture)
					root.SetArgs(append([]string{"--region", "hcm-3"}, args...))
					err := root.ExecuteContext(ctx)
					if err == nil {
						t.Fatal("expected an error")
					}
					msg := err.Error()
					failed := strings.Contains(msg, cleanupFailedWording)
					if reply.deleted == failed || (reply.deleted && !strings.Contains(msg, cleanupDeletedWording)) {
						t.Fatalf("message = %q, want deleted=%t", msg, reply.deleted)
					}
					if got := deletes.Load(); got != 1 {
						t.Fatalf("DELETE requests = %d, want 1", got)
					}
					if other.Load() != 0 {
						t.Fatalf("redirect target requested %d times, want 0", other.Load())
					}
					if strings.Contains(stdout.String()+stderr.String()+msg, keyFixtureToken) {
						t.Fatal("the secret leaked")
					}
				})
			}
		}
	}
}
