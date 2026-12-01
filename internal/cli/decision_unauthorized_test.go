package cli

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

type refreshingProvider struct{ calls int }

func (p *refreshingProvider) Token(context.Context) (vngcloud.Token, error) {
	p.calls++
	name := "first-secret"
	if p.calls > 1 {
		name = "second-secret"
	}
	return vngcloud.Token{AccessToken: name, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*refreshingProvider) Invalidate(string) {}

func TestDeleteVolumeRefusedWith401IsUnauthorizedAndExitsThree(t *testing.T) {
	withCleanEnv(t)
	client := testutil.DecisionHTTPClient(t, "proj-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
	}))
	withTestOptions(t, vngcloud.WithHTTPClient(client), vngcloud.WithCredentialsProvider(&refreshingProvider{}), vngcloud.WithRetry(1, time.Millisecond))
	root := newRootCmd(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	root.SetArgs([]string{"--region", "hcm-3", "--project-id", "proj-1", "volume", "delete-volume", "--volume-id", "volume-1", "--yes", "--no-wait"})
	err := root.ExecuteContext(context.Background())
	env := classify(err)
	if err == nil || exitCode(err) != 3 || env.Code != "Unauthorized" || env.Status != http.StatusUnauthorized || !strings.Contains(env.Message, "request refused and the credential changed") {
		t.Fatalf("exit=%d envelope=%+v err=%v", exitCode(err), env, err)
	}
}
