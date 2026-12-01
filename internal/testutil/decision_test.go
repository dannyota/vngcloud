package testutil

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDecisionHTTPClientUsesLoopbackAndIdentityFixtures(t *testing.T) {
	var received int
	client := DecisionHTTPClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received++
		if r.URL.Path != "/resource" || r.Host != "unreachable.example" {
			t.Errorf("unexpected request %s host %s", r.URL.Path, r.Host)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	for _, tc := range []struct{ url, fragment string }{
		{"https://dashboard.console.greennode.ai/accounts-api/v1/auth/userinfo", `"userId":"alice"`},
		{"https://hcm-3.console.greennode.ai/vserver/iam-vserver-gateway/v1/projects", `"projectId":"project-1"`},
		{"https://unreachable.example/resource", `"ok":true`},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || !strings.Contains(string(b), tc.fragment) {
			t.Fatalf("body=%s err=%v", b, err)
		}
	}
	if received != 1 {
		t.Fatalf("resource calls=%d", received)
	}
}
