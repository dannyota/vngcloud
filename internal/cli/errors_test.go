package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/compute"
	"danny.vn/vngcloud/containerregistry"
	"danny.vn/vngcloud/dns"
	"danny.vn/vngcloud/iam"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/loadbalancer"
	"danny.vn/vngcloud/monitor"
	"danny.vn/vngcloud/network"
	"danny.vn/vngcloud/pricing"
	"danny.vn/vngcloud/storage"
)

func TestCredentialExhaustionOverridesNotFound(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sent  bool
		quota bool
		code  string
	}{
		{"read", false, false, "InvalidResponse"},
		{"write", true, false, "NotSettled"},
		{"quota", false, true, "QuotaStatusIncomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := core.ErrNotFound
			core.FinalizeSnapshot("test.operation", transport.ErrCredentialLimit, tc.sent, &err, nil)
			if tc.quota {
				err = errors.Join(monitor.ErrQuotaStatusIncomplete, err)
			}
			if env := classify(err); env.Code != tc.code || exitCode(err) != 1 {
				t.Fatalf("env=%+v exit=%d err=%v", env, exitCode(err), err)
			}
		})
	}
}

func TestEstimateErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
		exit int
	}{
		{pricing.ErrEstimateLimit, "EstimateLimit", 1},
		{&pricing.EstimateArithmeticError{Stage: "multiplication", ItemKey: "safe"}, "EstimateOverflow", 1},
		{&pricing.EstimateArithmeticError{Stage: "subtotal"}, "EstimateOverflow", 1},
		{&pricing.DiscoveryError{Errors: []error{pricing.ErrEstimateOverflow}}, "DiscoveryIncomplete", 1},
		{&pricing.DiscoveryError{Errors: []error{vngcloud.ErrAuth}}, "DiscoveryIncomplete", 1},
		{&vngcloud.APIError{StatusCode: 401, Code: "Unauthorized", Err: vngcloud.ErrAuth}, "Unauthorized", 3},
		{&vngcloud.APIError{StatusCode: 404, Code: "NotFound", Err: vngcloud.ErrNotFound}, "NotFound", 4},
		{vngcloud.ErrInvalidInput, "InvalidUsage", 2},
	} {
		t.Run(tc.code+strconv.Itoa(tc.exit), func(t *testing.T) {
			if env := classify(tc.err); env.Code != tc.code || exitCode(tc.err) != tc.exit {
				t.Fatalf("classification=%+v exit=%d", env, exitCode(tc.err))
			}
		})
	}
}

func TestHistoryIncompleteClassification(t *testing.T) {
	for _, err := range []error{vngcloud.ErrHistoryIncomplete, fmt.Errorf("wrapped: %w", vngcloud.ErrHistoryIncomplete), &vngcloud.APIError{Operation: "billing.ListTransactions", Code: "HistoryIncomplete", Err: vngcloud.ErrHistoryIncomplete}} {
		if classify(err).Code != "HistoryIncomplete" || exitCode(err) != 1 {
			t.Fatal("history incomplete classification lost")
		}
	}
}

// realStatusUnconfirmedErr drives one real monitor.PauseCheck call to the
// error TestExitCode and TestClassify assert on below, instead of only a
// synthetic fmt.Errorf: the pre-read returns StatusEnabled, and the toggle
// PUT's own fixture handler cancels the call's context, mirroring the
// monitor package's own canceled-context toggle test.
//
// The monitor package exposes no way to inject a fake clock from outside
// it (Client.sleep is unexported), so a 502-then-lagging-reads case would
// need the confirm reads' real 1, 2, and 4 second waits to elapse. Canceling
// the context during the PUT avoids that: contextSleep sees the context
// already done and returns at once, so every confirm-read wait ends
// immediately and this case stays fast.
func realStatusUnconfirmedErr(t *testing.T) error {
	t.Helper()
	withCleanEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
		"/vmonitor-uptime-manager/v1/uptimes/chk-1": jsonHandler(http.StatusOK, monitorUptimesJSON("chk-1", monitor.StatusEnabled)),
		"/vmonitor-uptime-manager/v1/uptimes/status/chk-1": func(_ http.ResponseWriter, _ *http.Request) {
			cancel()
			// The client's context is now canceled; whatever this handler
			// writes next may never reach it, so nothing more is written.
		},
	})
	opts := newFakeServer(t, fixture.mux)
	opts = append(opts, vngcloud.WithRegion("hcm-3"), vngcloud.WithStaticToken("test-token"))
	cfg, err := vngcloud.LoadConfig(ctx, opts...)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	_, err = monitor.New(cfg).PauseCheck(ctx, &monitor.PauseCheckInput{CheckID: "chk-1"})
	if err == nil {
		t.Fatal("PauseCheck: expected an error")
	}
	return err
}

func TestExitCode(t *testing.T) {
	realUnconfirmed := realStatusUnconfirmedErr(t)
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"context canceled bare", context.Canceled, 1},
		{"context deadline exceeded bare", context.DeadlineExceeded, 1},
		{
			"context canceled wrapped in APIError",
			&vngcloud.APIError{Operation: "compute.ListServers", Err: context.Canceled},
			1,
		},
		{
			"context canceled wrapped in LoginError",
			&vngcloud.LoginError{Reason: "sign-in request failed", Err: context.Canceled},
			1,
		},
		{"no credentials", vngcloud.ErrNoCredentials, 3},
		{"credentials file", vngcloud.ErrCredentialsFile, 3},
		{"login error", &vngcloud.LoginError{Reason: "sign-in failed", Status: 401, Err: vngcloud.ErrAuth}, 3},
		{
			"401 after retry",
			&vngcloud.APIError{Operation: "compute.ListServers", StatusCode: 401, Code: "Unauthorized", Err: vngcloud.ErrAuth},
			3,
		},
		{
			"not found",
			&vngcloud.APIError{Operation: "compute.GetServer", StatusCode: 404, Code: "NotFound", Err: vngcloud.ErrNotFound},
			4,
		},
		{
			// monitor.GetChannel has no get-by-ID call: a missing ID is
			// discovered by paging through the list and never reaches an
			// *APIError at all, unlike every other service's not-found result.
			"not found via a bare sentinel, not an APIError",
			fmt.Errorf("%w: channel %s", vngcloud.ErrNotFound, "missing"),
			4,
		},
		{"usage error", usageError{msg: "bad flag"}, 2},
		{"read only error", readOnlyError{source: "--read-only"}, 2},
		{"invalid input", fmt.Errorf("%w: Name is required", vngcloud.ErrInvalidInput), 2},
		{"invalid config", fmt.Errorf("%w: region is required", vngcloud.ErrInvalidConfig), 2},
		{"project ambiguous", fmt.Errorf("%w: hcm-3", vngcloud.ErrProjectAmbiguous), 2},
		{
			"query failed after write succeeded falls through to 1",
			&queryFailedError{writeSucceeded: true},
			1,
		},
		{
			"server error",
			&vngcloud.APIError{Operation: "billing.ListBudgets", StatusCode: 500, Code: "ServerError"},
			1,
		},
		{"plain error", errors.New("boom"), 1},
		{"unexpected check status", fmt.Errorf("%w: chk-1 is %q", monitor.ErrUnexpectedStatus, "UNKNOWN"), 1},
		{"status unconfirmed", fmt.Errorf("%w: toggle sent, check still ENABLED", monitor.ErrStatusUnconfirmed), 1},
		{
			// A Ctrl-C during the toggle PUT or a confirm read leaves the
			// real error wrapping both ErrStatusUnconfirmed and a canceled
			// context; it must still exit like every other unconfirmed
			// toggle (1), checked ahead of the context-canceled rule above.
			"status unconfirmed after a canceled context",
			fmt.Errorf("%w: %w", monitor.ErrStatusUnconfirmed, context.Canceled),
			1,
		},
		{"status unconfirmed via a real SDK toggle canceled mid-PUT", realUnconfirmed, 1},
		{"dns zone busy", fmt.Errorf("%w: zone-1 did not leave CREATING", dns.ErrZoneBusy), 1},
		{"dns write failed", fmt.Errorf("%w: zone-1 is ERROR", dns.ErrFailed), 1},
		{"dns not settled", fmt.Errorf("%w: zone-1 was accepted", dns.ErrNotSettled), 1},
		{
			// A Ctrl-C during a vDNS post-write wait must still exit like
			// every other not-settled write (1), checked ahead of the
			// context-canceled rule above, per the vDNS design.
			"dns not settled after a canceled context",
			fmt.Errorf("%w: %w", dns.ErrNotSettled, context.Canceled),
			1,
		},
		{"network write failed", fmt.Errorf("%w: secg-1 is ERROR", network.ErrFailed), 1},
		{"network not settled", fmt.Errorf("%w: secg-1 was accepted", network.ErrNotSettled), 1},
		{
			// A Ctrl-C during network's post-create wait must exit the same
			// way (1), checked ahead of the context-canceled rule above, the
			// same rule the vDNS case above follows.
			"network not settled after a canceled context",
			fmt.Errorf("%w: %w", network.ErrNotSettled, context.Canceled),
			1,
		},
		{"network system group", fmt.Errorf("%w: security group secg-1 is a system group", network.ErrSystemGroup), 1},
		{
			"network security group in use",
			fmt.Errorf("%w: security group secg-1 has 1 server(s) attached", network.ErrSecurityGroupInUse),
			1,
		},
		{"network resource in use (VPC)", fmt.Errorf("%w: VPC vpc-1 has 1 subnet(s); delete them first", network.ErrInUse), 1},
		{"network resource in use (route table)", fmt.Errorf("%w: route table rt-1 is named by a subnet", network.ErrInUse), 1},
		{
			"loadbalancer certificate in use",
			fmt.Errorf("%w: loadbalancer.DeleteCertificate: certificate cert-1 is in use", loadbalancer.ErrCertificateInUse),
			1,
		},
		{
			"network resource in use (ACL)",
			fmt.Errorf("%w: network ACL acl-1 has 2 associated subnet(s); disassociate them first", network.ErrInUse),
			1,
		},
		{"loadbalancer write failed", fmt.Errorf("%w: loadbalancer.CreateLoadBalancer: load balancer lb-1 is ERROR", loadbalancer.ErrFailed), 1},
		{"loadbalancer not settled", fmt.Errorf("%w: loadbalancer.CreateLoadBalancer: load balancer lb-1 did not reach CREATED", loadbalancer.ErrNotSettled), 1},
		{
			// A Ctrl-C during a vLB post-write wait must exit the same way (1),
			// checked ahead of the context-canceled rule above, the same rule
			// the vDNS, network, compute, containerregistry, and iam cases
			// above follow.
			"loadbalancer not settled after a canceled context",
			fmt.Errorf("%w: %w", loadbalancer.ErrNotSettled, context.Canceled),
			1,
		},
		{"loadbalancer resource busy", fmt.Errorf("%w: loadbalancer.ResizeLoadBalancer: load balancer lb-1 is not ready", loadbalancer.ErrBusy), 1},
		{"loadbalancer resource in use", fmt.Errorf("%w: loadbalancer.DeletePool: pool pool-1 is used in listener listener-1 as its default pool", loadbalancer.ErrInUse), 1},
		{"network default resource", fmt.Errorf("%w: route table rt-1 is the VPC's main route table", network.ErrDefaultResource), 1},
		{
			"network default resource (default ACL)",
			fmt.Errorf("%w: network ACL acl-1 is a default ACL", network.ErrDefaultResource),
			1,
		},
		{
			"network default resource (ACL default rule)",
			fmt.Errorf("%w: network ACL acl-1's inbound rule at priority 2000 is a default rule and cannot be removed", network.ErrDefaultResource),
			1,
		},
		{"network resource busy", fmt.Errorf("%w: route table rt-1 is not ACTIVE", network.ErrBusy), 1},
		{
			// wrapACLBusyErr (network/acls_write.go) rewraps the server's own
			// busy refusal, an *APIError, alongside ErrBusy when a rules or
			// subnets write finds the ACL still settling an earlier one.
			"network resource busy (ACL busy after a rules write)",
			fmt.Errorf("%w: %w", network.ErrBusy,
				&vngcloud.APIError{Operation: "network.AddNetworkACLRule", StatusCode: 400, Code: "BadRequest", Message: "ACL acl-1 is busy doing something"}),
			1,
		},
		{
			"network unexpected status",
			fmt.Errorf("%w: VPC vpc-1 dnsStatus is %q", network.ErrUnexpectedStatus, "UNKNOWN"),
			1,
		},
		{
			// A Ctrl-C right after EnableVPCPrivateDNS's pre-read observes an
			// unrecognized dnsStatus must still exit like every other
			// unexpected-status case (1), checked ahead of the
			// context-canceled rule above, per network's design.
			"network unexpected status after a canceled context",
			fmt.Errorf("%w: %w", network.ErrUnexpectedStatus, context.Canceled),
			1,
		},
		{
			"compute server group in use",
			fmt.Errorf("%w: server group sg-1 has 1 server(s) attached", compute.ErrServerGroupInUse),
			1,
		},
		{"compute not settled", fmt.Errorf("%w: server group sg-1 was accepted", compute.ErrNotSettled), 1},
		{
			// A Ctrl-C during UpdateServerGroup's confirm read must exit the
			// same way (1), checked ahead of the context-canceled rule above,
			// the same rule the vDNS and network cases above follow.
			"compute not settled after a canceled context",
			fmt.Errorf("%w: %w", compute.ErrNotSettled, context.Canceled),
			1,
		},
		{
			"containerregistry repository not empty",
			fmt.Errorf("%w: repository repo-1 has 1 image(s); delete them first", containerregistry.ErrRepositoryNotEmpty),
			1,
		},
		{"storage bucket not empty", fmt.Errorf("%w: storage.DeleteBucket: bucket holds 3 objects", storage.ErrBucketNotEmpty), 1},
		{"storage not settled", fmt.Errorf("%w: storage.DeleteBucket: still readable", storage.ErrNotSettled), 1},
		{
			// A Ctrl-C during the delete wait must still exit 1, checked
			// ahead of the context-canceled rule, as for the other packages.
			"storage not settled after a canceled context",
			fmt.Errorf("%w: %w", storage.ErrNotSettled, context.Canceled),
			1,
		},
		{
			"storage server input refusal",
			&vngcloud.APIError{Operation: "storage.CreateBucket", StatusCode: 200, Code: "112", Message: "Invalid input error", Err: vngcloud.ErrInvalidInput},
			2,
		},
		{"containerregistry not settled", fmt.Errorf("%w: repository repo-1 was accepted", containerregistry.ErrNotSettled), 1},
		{
			// A Ctrl-C during a vCR repository create's or delete's
			// post-write wait must exit the same way (1), checked ahead of
			// the context-canceled rule above, the same rule the vDNS,
			// network, and compute cases above follow.
			"containerregistry not settled after a canceled context",
			fmt.Errorf("%w: %w", containerregistry.ErrNotSettled, context.Canceled),
			1,
		},
		{
			"monitor log project price above max",
			fmt.Errorf("%w: monitor.CreateLogProject: quote 917000 VND exceeds MaxPrice 0 VND", monitor.ErrPriceAboveMax),
			1,
		},
		{
			// vngcloud.ErrPriceAboveMax is the same value monitor.ErrPriceAboveMax
			// aliases (see the root package), so a compute or volume paid
			// write's own quote guard exits the same way monitor's already does.
			"root price above max",
			fmt.Errorf("%w: compute.CreateServer: quote 347800 VND exceeds MaxPrice 0 VND", vngcloud.ErrPriceAboveMax),
			1,
		},
		{
			"root unpriced",
			fmt.Errorf("%w: volume.CreateVolume", vngcloud.ErrUnpriced),
			1,
		},
		{
			"monitor otp rejected",
			fmt.Errorf("%w: monitor.CreateChannel: the otp for Email was wrong or expired", monitor.ErrOTPRejected),
			1,
		},
		{
			"iam self change",
			fmt.Errorf("%w: iam.DeleteServiceAccount: the service account is the caller", iam.ErrSelfChange),
			1,
		},
		{
			"iam privileged change",
			fmt.Errorf("%w: iam.UpdateServiceAccount: the service account has a privileged policy attached", iam.ErrPrivilegedChange),
			1,
		},
		{
			"iam managed policy",
			fmt.Errorf("%w: iam.UpdatePolicy: the policy is managed", iam.ErrManagedPolicy),
			1,
		},
		{
			"iam policy in use",
			fmt.Errorf("%w: iam.DeletePolicy: the policy is attached", iam.ErrInUse),
			1,
		},
		{
			"iam not settled",
			fmt.Errorf("iam.CreatePolicy: policy policy-1 was created but the read to confirm it failed: %w: %w", iam.ErrNotSettled, errors.New("server error")),
			1,
		},
		{
			// A Ctrl-C during CreatePolicy's or UpdatePolicy's own confirm
			// GetPolicy read must still exit like every other not-settled
			// write (1), checked ahead of the context-canceled rule above,
			// the same rule the vDNS, network, and compute cases above
			// follow.
			"iam not settled after a canceled context",
			fmt.Errorf("%w: %w", iam.ErrNotSettled, context.Canceled),
			1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCode(tt.err); got != tt.want {
				t.Fatalf("exitCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	realUnconfirmed := realStatusUnconfirmedErr(t)
	tests := []struct {
		name       string
		err        error
		wantCode   string
		wantStatus int
		wantOp     string
	}{
		{"usage error", usageError{msg: "bad flag"}, "InvalidUsage", 0, ""},
		{"read only error", readOnlyError{source: "--read-only"}, "ReadOnly", 0, ""},
		{"no credentials", vngcloud.ErrNoCredentials, "NoCredentials", 0, ""},
		{"credentials file", vngcloud.ErrCredentialsFile, "NoCredentials", 0, ""},
		{"login error", &vngcloud.LoginError{Reason: "sign-in failed", Err: vngcloud.ErrAuth}, "LoginFailed", 0, ""},
		{"invalid input", fmt.Errorf("%w: Name is required", vngcloud.ErrInvalidInput), "InvalidUsage", 0, ""},
		{"invalid config", fmt.Errorf("%w: region is required", vngcloud.ErrInvalidConfig), "InvalidConfig", 0, ""},
		{"plain error falls back", errors.New("boom"), "RequestFailed", 0, ""},
		{
			"query failed",
			&queryFailedError{},
			"QueryFailed", 0, "",
		},
		{
			"api error with resolved code and status",
			&vngcloud.APIError{Operation: "compute.GetServer", StatusCode: 404, Code: "NotFound", Message: "server not found"},
			"NotFound", 404, "compute.GetServer",
		},
		{
			"api error with no code and no status falls back to RequestFailed",
			&vngcloud.APIError{Operation: "compute.GetServer", Err: errors.New("decode failed")},
			"RequestFailed", 0, "compute.GetServer",
		},
		{
			// See the matching case in TestExitCode: monitor.GetChannel's
			// not-found result is a bare sentinel, never an *APIError, so it
			// must reach "NotFound" through the check after the *APIError
			// branch rather than falling through to RequestFailed.
			"not found via a bare sentinel, not an APIError",
			fmt.Errorf("%w: channel %s", vngcloud.ErrNotFound, "missing"),
			"NotFound", 0, "",
		},
		{
			// monitor.DeleteChannel maps a 400 whose message says the
			// channel is already gone to vngcloud.ErrNotFound while keeping
			// the original *APIError (Code "BadRequest", Status 400) in the
			// same chain, so errors.As(err, &apiErr) finds it. Code must
			// still be "NotFound", not that APIError's own "BadRequest",
			// while Status and Operation are still filled from it.
			"not found wrapping an APIError",
			fmt.Errorf("%w: monitor.DeleteChannel: channel channel-1: %w", vngcloud.ErrNotFound,
				&vngcloud.APIError{
					Operation: "monitor.DeleteChannel", StatusCode: 400, Code: "BadRequest",
					Message: "Notification with id channel-1 is not found",
				}),
			"NotFound", 400, "monitor.DeleteChannel",
		},
		{
			"unexpected check status",
			fmt.Errorf("%w: chk-1 is %q", monitor.ErrUnexpectedStatus, "UNKNOWN"),
			"UnexpectedStatus", 0, "",
		},
		{
			"status unconfirmed",
			fmt.Errorf("%w: toggle sent, check still ENABLED", monitor.ErrStatusUnconfirmed),
			"StatusUnconfirmed", 0, "",
		},
		{
			"status unconfirmed after a canceled context",
			fmt.Errorf("%w: %w", monitor.ErrStatusUnconfirmed, context.Canceled),
			"StatusUnconfirmed", 0, "",
		},
		{
			// The real error PauseCheck/ResumeCheck return also wraps the
			// toggle PUT's own *APIError (here a 502) alongside
			// ErrStatusUnconfirmed. classify must still report
			// StatusUnconfirmed, not follow errors.As into that inner
			// APIError and report ServerError/502 instead.
			"status unconfirmed wrapping an inner APIError",
			fmt.Errorf("%w: %w", monitor.ErrStatusUnconfirmed,
				&vngcloud.APIError{Operation: "monitor.PauseCheck", StatusCode: 502, Code: "ServerError"}),
			"StatusUnconfirmed", 0, "",
		},
		{
			"status unconfirmed via a real SDK toggle canceled mid-PUT",
			realUnconfirmed,
			"StatusUnconfirmed", 0, "",
		},
		{
			"dns zone busy",
			fmt.Errorf("%w: zone-1 did not leave CREATING", dns.ErrZoneBusy),
			"ZoneBusy", 0, "",
		},
		{
			"dns write failed",
			fmt.Errorf("%w: zone-1 is ERROR", dns.ErrFailed),
			"WriteFailed", 0, "",
		},
		{
			"dns not settled",
			fmt.Errorf("%w: zone-1 was accepted", dns.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			"network write failed",
			fmt.Errorf("%w: secg-1 is ERROR", network.ErrFailed),
			"WriteFailed", 0, "",
		},
		{
			"network not settled",
			fmt.Errorf("%w: secg-1 was accepted", network.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			"network system group",
			fmt.Errorf("%w: security group secg-1 is a system group", network.ErrSystemGroup),
			"SystemSecurityGroup", 0, "",
		},
		{
			"network security group in use",
			fmt.Errorf("%w: security group secg-1 has 1 server(s) attached", network.ErrSecurityGroupInUse),
			"SecurityGroupInUse", 0, "",
		},
		{
			// wrapSecurityGroupInUse (network/security_groups_write.go)
			// rewraps the server's own refusal, an *APIError, alongside
			// ErrSecurityGroupInUse; Code must still be SecurityGroupInUse,
			// not that inner APIError's own status-derived code, the same
			// way monitor.ErrStatusUnconfirmed wins over its own inner
			// APIError above.
			"network security group in use wrapping an inner APIError",
			fmt.Errorf("%w: %w", network.ErrSecurityGroupInUse,
				&vngcloud.APIError{Operation: "network.DeleteSecurityGroup", StatusCode: 409, Code: "Conflict", Message: "SecurityGroupInUse"}),
			"SecurityGroupInUse", 0, "",
		},
		{
			"compute server group in use",
			fmt.Errorf("%w: server group sg-1 has 1 server(s) attached", compute.ErrServerGroupInUse),
			"ServerGroupInUse", 0, "",
		},
		{
			// wrapServerGroupInUse (compute/server_groups_write.go) rewraps
			// the server's own refusal, an *APIError, alongside
			// ErrServerGroupInUse; Code must still be ServerGroupInUse, not
			// that inner APIError's own status-derived code, the same way
			// network.ErrSecurityGroupInUse's equivalent case above does.
			"compute server group in use wrapping an inner APIError",
			fmt.Errorf("%w: %w", compute.ErrServerGroupInUse,
				&vngcloud.APIError{Operation: "compute.DeleteServerGroup", StatusCode: 409, Code: "Conflict", Message: "server group is in use"}),
			"ServerGroupInUse", 0, "",
		},
		{
			"compute not settled",
			fmt.Errorf("%w: server group sg-1 was accepted", compute.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			"containerregistry repository not empty",
			fmt.Errorf("%w: repository repo-1 has 1 image(s); delete them first", containerregistry.ErrRepositoryNotEmpty),
			"RepositoryNotEmpty", 0, "",
		},
		{
			"storage bucket not empty",
			fmt.Errorf("%w: storage.DeleteBucket: bucket holds 3 objects", storage.ErrBucketNotEmpty),
			"BucketNotEmpty", 0, "",
		},
		{
			"containerregistry not settled",
			fmt.Errorf("%w: repository repo-1 was accepted", containerregistry.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			"storage not settled",
			fmt.Errorf("%w: storage.DeleteBucket: still readable", storage.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			// The server's input refusal matches ErrInvalidInput yet keeps
			// its own code, not the generic InvalidUsage.
			"storage server input refusal keeps code 112",
			&vngcloud.APIError{Operation: "storage.CreateBucket", StatusCode: 200, Code: "112", Message: "Invalid input error", Err: vngcloud.ErrInvalidInput},
			"112", 200, "storage.CreateBucket",
		},
		{
			"network resource in use (VPC)",
			fmt.Errorf("%w: VPC vpc-1 has 1 subnet(s); delete them first", network.ErrInUse),
			"ResourceInUse", 0, "",
		},
		{
			// wrapVPCContainsSubnet (network/vpcs_write.go) rewraps the
			// server's own refusal, an *APIError, alongside ErrInUse; Code
			// must still be ResourceInUse, not that inner APIError's own
			// status-derived code, the same way network.ErrSecurityGroupInUse
			// wins over its own inner APIError above.
			"network resource in use wrapping an inner APIError",
			fmt.Errorf("%w: %w", network.ErrInUse,
				&vngcloud.APIError{Operation: "network.DeleteVPC", StatusCode: 400, Code: "BadRequest", Message: "Cannot delete this VPC because it contains the subnet."}),
			"ResourceInUse", 0, "",
		},
		{
			// A route table delete's ErrInUse is only ever returned bare
			// today (network/route_tables_write.go sends nothing before
			// building it), but the sentinel is shared, and the wrapping
			// case just above already confirms Code stays ResourceInUse
			// ahead of the generic *APIError branch regardless of which
			// resource produced the wrap.
			"network resource in use (route table)",
			fmt.Errorf("%w: route table rt-1 is named by a subnet of its VPC", network.ErrInUse),
			"ResourceInUse", 0, "",
		},
		{
			"loadbalancer certificate in use (pre-delete read)",
			fmt.Errorf("%w: loadbalancer.DeleteCertificate: certificate cert-1 is in use", loadbalancer.ErrCertificateInUse),
			"ResourceInUse", 0, "",
		},
		{
			// wrapCertificateDeleteErr (loadbalancer/certificates_write.go)
			// rewraps the server's own refusal of the DELETE itself, an
			// *APIError, alongside ErrCertificateInUse; Code must still be
			// ResourceInUse, not that inner APIError's own status-derived code,
			// the same way network.ErrInUse wins over its own inner APIError
			// above.
			"loadbalancer certificate in use wrapping an inner APIError",
			fmt.Errorf("%w: loadbalancer.DeleteCertificate: certificate cert-1: %w", loadbalancer.ErrCertificateInUse,
				&vngcloud.APIError{Operation: "loadbalancer.DeleteCertificate", StatusCode: 409, Code: "Conflict", Message: "certificate is used by a listener"}),
			"ResourceInUse", 0, "",
		},
		{
			"loadbalancer write failed",
			fmt.Errorf("%w: loadbalancer.CreateLoadBalancer: load balancer lb-1 is ERROR", loadbalancer.ErrFailed),
			"WriteFailed", 0, "",
		},
		{
			"loadbalancer not settled",
			fmt.Errorf("%w: loadbalancer.CreateLoadBalancer: load balancer lb-1 did not reach CREATED", loadbalancer.ErrNotSettled),
			"NotSettled", 0, "",
		},
		{
			"loadbalancer resource busy",
			fmt.Errorf("%w: loadbalancer.ResizeLoadBalancer: load balancer lb-1 is not ready within 10m0s; nothing sent", loadbalancer.ErrBusy),
			"ResourceBusy", 0, "",
		},
		{
			"loadbalancer resource in use (pool named as a listener's default pool)",
			fmt.Errorf("%w: loadbalancer.DeletePool: pool pool-1 is used in listener listener-1 as its default pool", loadbalancer.ErrInUse),
			"ResourceInUse", 0, "",
		},
		{
			// wrapPoolInUse (loadbalancer/pools_write.go) rewraps the server's
			// own refusal of the DELETE itself, an *APIError, alongside
			// ErrInUse; Code must still be ResourceInUse, not that inner
			// APIError's own status-derived code, the same way
			// network.ErrInUse wins over its own inner APIError above.
			"loadbalancer resource in use wrapping an inner APIError",
			fmt.Errorf("%w: loadbalancer.DeletePool: pool pool-1: %w", loadbalancer.ErrInUse,
				&vngcloud.APIError{Operation: "loadbalancer.DeletePool", StatusCode: 409, Code: "Conflict", Message: "pool is used in listener listener-1"}),
			"ResourceInUse", 0, "",
		},
		{
			"network resource in use (ACL)",
			fmt.Errorf("%w: network ACL acl-1 has 2 associated subnet(s); disassociate them first", network.ErrInUse),
			"ResourceInUse", 0, "",
		},
		{
			"network default resource",
			fmt.Errorf("%w: route table rt-1 is the VPC's main route table and a subnet relies on it", network.ErrDefaultResource),
			"DefaultResource", 0, "",
		},
		{
			// DeleteNetworkACL's own guard (network/acls_write.go) returns this
			// bare, before ever sending a request, when the ACL is a project's
			// default ACL.
			"network default resource (default ACL)",
			fmt.Errorf("%w: network ACL acl-1 is a default ACL", network.ErrDefaultResource),
			"DefaultResource", 0, "",
		},
		{
			// RemoveNetworkACLRule's own guard returns this bare for a rule the
			// server protects (Priority 2000 or above, or System true).
			"network default resource (ACL default rule)",
			fmt.Errorf("%w: network ACL acl-1's inbound rule at priority 2000 is a default rule and cannot be removed", network.ErrDefaultResource),
			"DefaultResource", 0, "",
		},
		{
			"network resource busy",
			fmt.Errorf("%w: route table rt-1 is not ACTIVE within 1m0s; nothing sent", network.ErrBusy),
			"ResourceBusy", 0, "",
		},
		{
			// wrapACLBusyErr (network/acls_write.go) rewraps the server's own
			// busy refusal, an *APIError, alongside ErrBusy; Code must still be
			// ResourceBusy, not that inner APIError's own status-derived code,
			// the same way network.ErrInUse wins over its own inner APIError
			// above.
			"network resource busy (ACL busy after a rules write)",
			fmt.Errorf("%w: %w", network.ErrBusy,
				&vngcloud.APIError{Operation: "network.AddNetworkACLRule", StatusCode: 400, Code: "BadRequest", Message: "ACL acl-1 is busy doing something"}),
			"ResourceBusy", 0, "",
		},
		{
			"network unexpected status",
			fmt.Errorf("%w: VPC vpc-1 dnsStatus is %q", network.ErrUnexpectedStatus, "UNKNOWN"),
			"UnexpectedStatus", 0, "",
		},
		{
			"monitor log project price above max",
			fmt.Errorf("%w: monitor.CreateLogProject: quote 917000 VND exceeds MaxPrice 0 VND", monitor.ErrPriceAboveMax),
			"PriceAboveMax", 0, "",
		},
		{
			// See the matching case in TestExitCode: classify checks
			// vngcloud.ErrPriceAboveMax directly, and monitor.ErrPriceAboveMax
			// is that same value, so both classify identically.
			"root price above max",
			fmt.Errorf("%w: compute.CreateServer: quote 347800 VND exceeds MaxPrice 0 VND", vngcloud.ErrPriceAboveMax),
			"PriceAboveMax", 0, "",
		},
		{
			"monitor otp rejected",
			fmt.Errorf("%w: monitor.CreateChannel: the otp for Email was wrong or expired", monitor.ErrOTPRejected),
			"OTPRejected", 0, "",
		},
		{
			"iam self change",
			fmt.Errorf("%w: iam.DeleteServiceAccount: the service account is the caller", iam.ErrSelfChange),
			"SelfChange", 0, "",
		},
		{
			"iam privileged change",
			fmt.Errorf("%w: iam.UpdateServiceAccount: the service account has a privileged policy attached", iam.ErrPrivilegedChange),
			"PrivilegedChange", 0, "",
		},
		{
			// iam.ErrSelfChange must win over its own error text ever
			// mentioning a privileged policy too: guardServiceAccountWrite
			// (iam/guard.go) checks self-change first and returns it alone,
			// but classify's own check order must still put SelfChange ahead
			// of PrivilegedChange in case that ever changes.
			"iam self change wins when both sentinels are chained",
			fmt.Errorf("%w: %w", iam.ErrSelfChange, iam.ErrPrivilegedChange),
			"SelfChange", 0, "",
		},
		{
			"iam managed policy",
			fmt.Errorf("%w: iam.UpdatePolicy: the policy is managed", iam.ErrManagedPolicy),
			"ManagedPolicy", 0, "",
		},
		{
			"iam policy in use",
			fmt.Errorf("%w: iam.DeletePolicy: the policy is attached", iam.ErrInUse),
			"ResourceInUse", 0, "",
		},
		{
			"iam not settled",
			fmt.Errorf("iam.CreatePolicy: policy policy-1 was created but the read to confirm it failed: %w: %w", iam.ErrNotSettled, errors.New("server error")),
			"NotSettled", 0, "",
		},
		{
			"iam not settled after a canceled context",
			fmt.Errorf("%w: %w", iam.ErrNotSettled, context.Canceled),
			"NotSettled", 0, "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := classify(tt.err)
			if env.Code != tt.wantCode {
				t.Errorf("Code = %q, want %q", env.Code, tt.wantCode)
			}
			if env.Status != tt.wantStatus {
				t.Errorf("Status = %d, want %d", env.Status, tt.wantStatus)
			}
			if env.Operation != tt.wantOp {
				t.Errorf("Operation = %q, want %q", env.Operation, tt.wantOp)
			}
			if env.Message == "" {
				t.Errorf("Message is empty")
			}
		})
	}
}

// TestClassifyAPIErrorMessage checks fillEnvelopeFromAPIError's own message
// rule directly: a plain *APIError, never wrapped, prints exactly the same
// Message it always has, while an *APIError wrapped with more text, the
// shape wrapAmbiguousServerCreateErr and its equivalents across compute,
// volume, dns, network, iam, containerregistry, monitor, and loadbalancer
// build for a create or order that got a 502 or a dropped connection, keeps
// that wrap's advice in Message, since Code and Status still come from the
// APIError underneath either way.
func TestClassifyAPIErrorMessage(t *testing.T) {
	t.Run("unwrapped keeps the bare APIError message", func(t *testing.T) {
		err := &vngcloud.APIError{Operation: "compute.GetServer", StatusCode: 502, Code: "ServerError", Message: "Bad Gateway"}
		env := classify(err)
		if env.Message != "Bad Gateway" {
			t.Fatalf("Message = %q, want %q", env.Message, "Bad Gateway")
		}
		if env.Code != "ServerError" || env.Status != 502 {
			t.Fatalf("Code/Status = %q/%d, want ServerError/502", env.Code, env.Status)
		}
	})

	t.Run("wrapped with create advice keeps the full text", func(t *testing.T) {
		inner := &vngcloud.APIError{Operation: "compute.CreateServer", StatusCode: 502, Code: "ServerError", Message: "Bad Gateway"}
		err := fmt.Errorf("%s: create may have already reached the server; list servers and match the name exactly before creating it again: %w",
			"compute.CreateServer", inner)
		env := classify(err)
		if env.Message != err.Error() {
			t.Fatalf("Message = %q, want the full wrapped text %q", env.Message, err.Error())
		}
		if !strings.Contains(env.Message, "list servers and match the name exactly before creating it again") {
			t.Fatalf("Message = %q, missing the create advice", env.Message)
		}
		if !strings.Contains(env.Message, "Bad Gateway") {
			t.Fatalf("Message = %q, missing the server's own text", env.Message)
		}
		if env.Code != "ServerError" || env.Status != 502 {
			t.Fatalf("Code/Status = %q/%d, want ServerError/502", env.Code, env.Status)
		}
	})
}

func TestPrintErrorShape(t *testing.T) {
	var buf bytes.Buffer
	printError(&buf, &vngcloud.APIError{Operation: "compute.GetServer", StatusCode: 404, Code: "NotFound", Message: "server not found"})

	out := buf.String()
	if n := bytes.Count(buf.Bytes(), []byte("\n")); n != 1 {
		t.Fatalf("expected exactly one line, got %d newlines in %q", n, out)
	}

	var decoded struct {
		Error errorEnvelope `json:"error"`
	}
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("output is not valid JSON: %v (%q)", err, out)
	}
	if decoded.Error.Code != "NotFound" || decoded.Error.Status != 404 || decoded.Error.Operation != "compute.GetServer" {
		t.Fatalf("unexpected envelope: %+v", decoded.Error)
	}
	if decoded.Error.Message != "server not found" {
		t.Fatalf("Message = %q", decoded.Error.Message)
	}
}

func TestPrintErrorOmitsStatusAndOperationForNonAPIError(t *testing.T) {
	var buf bytes.Buffer
	printError(&buf, usageError{msg: "unknown flag --nope"})

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	var inner map[string]json.RawMessage
	if err := json.Unmarshal(decoded["error"], &inner); err != nil {
		t.Fatalf("error field is not an object: %v", err)
	}
	if _, ok := inner["status"]; ok {
		t.Fatalf("status should be omitted for a non-API error, got %s", decoded["error"])
	}
	if _, ok := inner["operation"]; ok {
		t.Fatalf("operation should be omitted for a non-API error, got %s", decoded["error"])
	}
}

func TestServiceAccountNATFailureEnvelopeWithholdsCredentials(t *testing.T) {
	const marker = "synthetic-product-secret-marker"
	for _, status := range []int{200, 400} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			withCleanEnv(t)
			mux := http.NewServeMux()
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `{"success":false,"code":"client_secret=%s","message":"CLIENT-SECRET=%s"}`, marker, marker)
			})
			opts := newFakeServer(t, mux)
			opts = append(opts, vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("proj-1"), vngcloud.WithServiceAccount(&vngcloud.ServiceAccountAuth{ClientID: "client", ClientSecret: vngcloud.Secret(marker)}),
				core.WithServiceAccountTestTransport(saCLITransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-product-token","expires_in":1800}`))}, nil
				}), func() time.Time { return time.Unix(1700000000, 0) }))
			cfg, err := vngcloud.NewConfig(opts...)
			if err != nil {
				t.Fatal(err)
			}
			_, err = network.New(cfg).ListNATInstances(context.Background(), &network.ListNATInstancesInput{ZoneID: "zone-1"})
			if err == nil {
				t.Fatal("failure envelope accepted")
			}
			var apiErr *vngcloud.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected APIError: %v", err)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(apiErr.Code, marker) {
				t.Fatal("SDK error leaked credential")
			}
			var stderr bytes.Buffer
			printError(&stderr, err)
			if strings.Contains(stderr.String(), marker) {
				t.Fatal("CLI stderr leaked credential")
			}
			if apiErr.Message != "[redacted]" || apiErr.Code != "[redacted]" {
				t.Fatal("credential fields not withheld")
			}
		})
	}
}

func TestServiceAccountOverlappingTokenKeyWithholdsCredentials(t *testing.T) {
	const marker = "synthetic-product-secret-marker"
	for _, token := range []string{"client_secret", "CLIENT-SECRET", "client.secret", "client_se_cret"} {
		t.Run(token, func(t *testing.T) {
			withCleanEnv(t)
			mux := http.NewServeMux()
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"success":false,"code":"%s=%s","message":"%s=%s"}`, token, marker, token, marker)
			})
			opts := newFakeServer(t, mux)
			opts = append(opts, vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("proj-1"), vngcloud.WithServiceAccount(&vngcloud.ServiceAccountAuth{ClientID: "client", ClientSecret: vngcloud.Secret(marker)}),
				core.WithServiceAccountTestTransport(saCLITransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"access_token":"%s","expires_in":1800}`, token)))}, nil
				}), func() time.Time { return time.Unix(1700000000, 0) }))
			cfg, err := vngcloud.NewConfig(opts...)
			if err != nil {
				t.Fatal(err)
			}
			_, err = network.New(cfg).ListNATInstances(context.Background(), &network.ListNATInstancesInput{ZoneID: "zone-1"})
			if err == nil {
				t.Fatal("failure envelope accepted")
			}
			var apiErr *vngcloud.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected APIError: %v", err)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(apiErr.Code, marker) {
				t.Error("SDK error leaked credential")
			}
			var stderr bytes.Buffer
			printError(&stderr, err)
			if strings.Contains(stderr.String(), marker) {
				t.Error("CLI stderr leaked credential")
			}
			if apiErr.Message != "[redacted]" || apiErr.Code != "[redacted]" {
				t.Fatal("credential fields not withheld")
			}
		})
	}
}

func TestClassifyObjectWriteUnconfirmed(t *testing.T) {
	api := &vngcloud.APIError{Operation: "storage.PutObject", StatusCode: 404, Code: "NoSuchKey", Err: vngcloud.ErrNotFound}
	err := fmt.Errorf("%w: download and compare before retrying: %w", storage.ErrObjectWriteUnconfirmed, api)
	got := classify(err)
	if got.Code != "ObjectWriteUnconfirmed" || got.Status != 404 || got.Operation != "storage.PutObject" || !strings.Contains(got.Message, "compare before retrying") || exitCode(err) != 1 {
		t.Fatalf("envelope=%+v exit=%d", got, exitCode(err))
	}
}

func TestExitCodeObjectPrecedence(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{errors.Join(vngcloud.ErrInvalidConfig, vngcloud.ErrCredentialsFile), 3},
		{errors.Join(vngcloud.ErrInvalidConfig, vngcloud.ErrNoCredentials), 3},
		{errors.Join(vngcloud.ErrInvalidConfig, vngcloud.ErrAuth), 3},
		{errors.Join(context.Canceled, vngcloud.ErrAuth, vngcloud.ErrNotFound), 1},
		{errors.Join(context.DeadlineExceeded, vngcloud.ErrCredentialsFile), 1},
		{&vngcloud.APIError{StatusCode: 401, Err: vngcloud.ErrInvalidConfig}, 3},
		{storage.ErrObjectExists, 1}, {io.ErrUnexpectedEOF, 1}, {vngcloud.ErrPermission, 1},
	} {
		if got := exitCode(tc.err); got != tc.want {
			t.Errorf("%v exit=%d want=%d", tc.err, got, tc.want)
		}
	}
}

func TestExitCodeObjectStatusContext(t *testing.T) {
	for _, contextErr := range []error{context.Canceled, context.DeadlineExceeded} {
		for _, tc := range []struct {
			status int
			want   error
		}{
			{401, vngcloud.ErrAuth}, {403, vngcloud.ErrPermission},
			{404, vngcloud.ErrNotFound}, {412, storage.ErrObjectExists},
			{429, vngcloud.ErrRateLimited}, {500, nil},
		} {
			t.Run(fmt.Sprintf("%d/%s", tc.status, contextErr), func(t *testing.T) {
				for _, cause := range []error{errors.Join(tc.want, contextErr), errors.Join(contextErr, tc.want)} {
					api := &vngcloud.APIError{Operation: "storage.GetObject", StatusCode: tc.status, Code: "S3Error", Err: cause}
					for _, err := range []error{api, fmt.Errorf("object request failed: %w", api)} {
						if got := exitCode(err); got != 1 {
							t.Errorf("exit=%d want=1: %v", got, err)
						}
					}
					var stderr bytes.Buffer
					printError(&stderr, api)
					var decoded struct{ Error errorEnvelope }
					if err := json.Unmarshal(stderr.Bytes(), &decoded); err != nil {
						t.Fatal(err)
					}
					if decoded.Error.Status != tc.status || decoded.Error.Operation != api.Operation {
						t.Fatalf("lost API context: %+v", decoded.Error)
					}
				}
			})
		}
	}
}

func TestClassifyDeleteAmbiguity(t *testing.T) {
	for _, cause := range []error{vngcloud.ErrAuth, vngcloud.ErrNotFound, context.Canceled, context.DeadlineExceeded} {
		err := errors.Join(storage.ErrObjectDeleteUnconfirmed, &vngcloud.APIError{Operation: "storage.DeleteObject", StatusCode: 404, Code: "UnsafeCode", Err: cause})
		got := classify(err)
		if got.Code != "ObjectDeleteUnconfirmed" || got.Message != storage.ErrObjectDeleteUnconfirmed.Error() || got.Operation != "storage.DeleteObject" || got.Status != 404 {
			t.Fatalf("envelope=%+v", got)
		}
	}
}
func TestExitCodeDeleteAmbiguity(t *testing.T) {
	for _, cause := range []error{vngcloud.ErrAuth, vngcloud.ErrNotFound, context.Canceled, context.DeadlineExceeded} {
		if got := exitCode(errors.Join(storage.ErrObjectDeleteUnconfirmed, cause)); got != 1 {
			t.Fatalf("exit=%d cause=%v", got, cause)
		}
	}
}

func TestClassifyObjectCopyUnconfirmed(t *testing.T) {
	for _, cause := range []error{vngcloud.ErrAuth, vngcloud.ErrNotFound, context.Canceled, context.DeadlineExceeded} {
		err := errors.Join(storage.ErrObjectCopyUnconfirmed, &vngcloud.APIError{Operation: "unsafe", StatusCode: 401, Code: "unsafe", Message: "synthetic-secret", Err: cause})
		got := classify(err)
		if exitCode(err) != 1 || got.Code != "ObjectCopyUnconfirmed" || got.Message != storage.ErrObjectCopyUnconfirmed.Error() || got.Operation != "storage.CopyObject" || got.Status != 401 {
			t.Fatalf("exit=%d envelope=%+v", exitCode(err), got)
		}
	}
	if got := classify(storage.ErrObjectCopyUnconfirmed); got.Status != 0 || got.Operation != "storage.CopyObject" {
		t.Fatalf("envelope=%+v", got)
	}
}

func TestNotificationQuotaErrorPrecedence(t *testing.T) {
	for _, cause := range []error{context.Canceled, vngcloud.ErrAuth, vngcloud.ErrNotFound,
		&vngcloud.APIError{StatusCode: 404, Err: vngcloud.ErrNotFound}} {
		err := fmt.Errorf("monitor.CreateNotificationQuota: %w", errors.Join(dns.ErrNotSettled, cause))
		if classify(err).Code != "NotSettled" || exitCode(err) != 1 {
			t.Fatalf("class=%s exit=%d", classify(err).Code, exitCode(err))
		}
		if !errors.Is(err, dns.ErrNotSettled) || !errors.Is(err, cause) {
			t.Fatal("error identities lost")
		}
	}
}

func TestMonitorQuotaLifecycleErrorIdentities(t *testing.T) {
	for _, op := range []string{"monitor.SetNotificationQuotaAutoRenew", "monitor.SetSyntheticQuotaAutoRenew", "monitor.DeleteNotificationQuota"} {
		for _, tc := range []struct {
			status int
			code   string
			exit   int
		}{
			{400, "BadRequest", 1}, {404, "NotFound", 4}, {409, "Conflict", 1},
		} {
			err := &vngcloud.APIError{Operation: op, StatusCode: tc.status, Code: tc.code, Message: "quota response withheld"}
			if classify(err).Code != tc.code || exitCode(err) != tc.exit {
				t.Fatalf("%s: code=%s exit=%d", op, classify(err).Code, exitCode(err))
			}
			unsettled := fmt.Errorf("%s: %w: %w", op, dns.ErrNotSettled, err)
			if classify(unsettled).Code != "NotSettled" || exitCode(unsettled) != 1 || !errors.Is(unsettled, dns.ErrNotSettled) {
				t.Fatalf("partial error=%v", unsettled)
			}
			var api *vngcloud.APIError
			if !errors.As(unsettled, &api) || api.Operation != op || api.StatusCode != tc.status {
				t.Fatal("API identity lost")
			}
		}
	}
}

func TestIAMResetOutcomeAndFilePrecedence(t *testing.T) {
	for _, outcome := range []error{iam.ErrUserWriteUncertain, iam.ErrNotSettled} {
		for _, status := range []int{401, 404} {
			cause := &vngcloud.APIError{StatusCode: status}
			err := errors.Join(outcome, cause)
			want := "RequestFailed"
			if errors.Is(outcome, iam.ErrNotSettled) {
				want = "NotSettled"
			}
			if exitCode(err) != 1 || classify(err).Code != want {
				t.Fatalf("wrong outcome precedence: %v", err)
			}
			fileErr := fmt.Errorf("wrapped: %w", resetPasswordFileError{msg: "persistence failed", outcome: err})
			if exitCode(fileErr) != 1 || classify(fileErr).Code != "SecretFileFailed" || !errors.Is(fileErr, outcome) {
				t.Fatal("file failure lost precedence or outcome")
			}
		}
	}
}

func TestOpenLoginSharedMappingAndSettlementPrecedence(t *testing.T) {
	if !errors.Is(compute.ErrOpenLogin, network.ErrOpenLogin) || !errors.Is(network.ErrOpenLogin, compute.ErrOpenLogin) {
		t.Fatal("service exposure errors must share identity")
	}
	for _, sentinel := range []error{compute.ErrOpenLogin, network.ErrOpenLogin} {
		err := fmt.Errorf("refused: %w", sentinel)
		if classify(err).Code != "OpenLogin" || exitCode(err) != 1 {
			t.Fatalf("incorrect exposure mapping: %v", err)
		}
		uncertain := errors.Join(compute.ErrNotSettled, err)
		if classify(uncertain).Code != "NotSettled" || exitCode(uncertain) != 1 {
			t.Fatal("exposure cause overrode settlement")
		}
	}
}

func TestSettlementUncertaintyPrecedesNestedFailure(t *testing.T) {
	err := errors.Join(vngcloud.ErrNotSettled, vngcloud.ErrFailed)
	if got := classify(err).Code; got != "NotSettled" || exitCode(err) != 1 {
		t.Fatalf("code=%s exit=%d", got, exitCode(err))
	}
}

func TestCredentialLimitErrorMapping(t *testing.T) {
	cause := &core.APIError{Operation: "monitor.test", Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: transport.ErrCredentialLimit}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{cause, "InvalidResponse"},
		{errors.Join(monitor.ErrQuotaStatusIncomplete, cause), "QuotaStatusIncomplete"},
		{errors.Join(core.ErrNotSettled, cause), "NotSettled"},
	} {
		if !errors.Is(tc.err, transport.ErrCredentialLimit) || classify(tc.err).Code != tc.code || exitCode(tc.err) != 1 {
			t.Fatalf("error=%v envelope=%+v exit=%d", tc.err, classify(tc.err), exitCode(tc.err))
		}
	}
}

func TestCredentialLimitRealSDKErrorMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("exhausted request reached transport")
	}))
	defer server.Close()
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithServiceAccount(&vngcloud.ServiceAccountAuth{ClientID: "test", ClientSecret: vngcloud.Secret("test-secret")}), vngcloud.WithHTTPClient(server.Client()), vngcloud.WithEndpointOverrides(vngcloud.EndpointOverrides{VServer: server.URL, Portal: server.URL}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, scope := transport.WithCredentialScope(context.Background())
	_, _ = scope.Observe(strings.Repeat("x", (1<<20)+1))
	_, err = compute.New(cfg).GetServer(ctx, &compute.GetServerInput{ServerID: "server-1"})
	var api *vngcloud.APIError
	if !errors.Is(err, transport.ErrCredentialLimit) || !errors.As(err, &api) || api.Code != "InvalidResponse" || classify(err).Code != "InvalidResponse" || exitCode(err) != 1 {
		t.Fatalf("error=%v envelope=%+v", err, classify(err))
	}
}
