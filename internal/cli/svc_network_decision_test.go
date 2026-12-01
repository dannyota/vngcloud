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

func networkDecisionRoot(t *testing.T, fixture *svcFixture) (root *cobra.Command, stderr *bytes.Buffer) {
	t.Helper()
	withCleanEnv(t)
	client := testutil.DecisionHTTPClient(t, "proj-1", http.StripPrefix("/vserver/iam-vserver-gateway", fixture.mux))
	withTestOptions(t, vngcloud.WithRetry(3, time.Millisecond), vngcloud.WithHTTPClient(client), vngcloud.WithStaticToken("test-token"))
	stderr = &bytes.Buffer{}
	root = newRootCmd(strings.NewReader(""), &bytes.Buffer{}, stderr)
	return root, stderr
}

func networkAbsenceJSON(id string) string {
	return `{"message":"Resource with uuid ` + id + ` was not found in project proj-1, check the ID again"}`
}

func TestNetworkDeleteVPCUnprovenNotFoundIsNotSettled(t *testing.T) {
	getCalls := 0
	fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
		"/v2/proj-1/networks/vpc-1": func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusOK)
				return
			}
			if getCalls++; getCalls == 1 {
				_, _ = w.Write([]byte(vpcJSON("my-vpc", "DISABLED")))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		},
		"/v2/proj-1/networks/vpc-1/subnets": jsonHandler(http.StatusOK, `[]`),
	})
	root, stderr := networkDecisionRoot(t, fixture)
	root.SetArgs([]string{"--region", "hcm-3", "--project-id", "proj-1", "--yes", "network", "delete-vpc", "--vpc-id", "vpc-1"})
	err := root.ExecuteContext(t.Context())
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("err=%v exit=%d stderr=%s, want exit 1 and an unconfirmed outcome", err, exitCode(err), stderr.String())
	}
}
