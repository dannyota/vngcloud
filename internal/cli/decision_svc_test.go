package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

func newDecisionSvcRoot(t *testing.T, fixture *svcFixture) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	withCleanEnv(t)
	client := testutil.DecisionHTTPClient(t, "proj-1", http.StripPrefix("/vserver/iam-vlb-gateway", fixture.mux))
	withTestOptions(t, vngcloud.WithStaticToken("test-token"), vngcloud.WithTransport(client.Transport), vngcloud.WithRetry(0, time.Millisecond))
	stderr := &bytes.Buffer{}
	return newRootCmd(strings.NewReader(""), &bytes.Buffer{}, stderr), stderr
}
