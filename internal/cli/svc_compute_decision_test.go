package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

func computeDecisionRoot(t *testing.T, fixture *svcFixture) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	withCleanEnv(t)
	client := testutil.DecisionHTTPClient(t, "proj-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		copy := r.Clone(r.Context())
		copy.URL.Path = strings.TrimPrefix(copy.URL.Path, "/vserver/iam-vserver-gateway")
		fixture.mux.ServeHTTP(w, copy)
	}))
	withTestOptions(t, vngcloud.WithHTTPClient(client), vngcloud.WithStaticToken("test-token"))
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	return newRootCmd(strings.NewReader(""), stdout, stderr), stdout, stderr
}
