package cli

import (
	"errors"
	"net/http"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/transport"
)

func TestListenerDeleteRefusalEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name, message  string
		status, writes int
		code           string
		class          transport.RefusalClass
	}{
		{"in use", "pool id listener-1 is used in listener another", 400, 1, "BadRequest", transport.InUse},
		{"second busy", "listener id listener-1 is not ready", 409, 2, "Conflict", transport.Busy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes, parentReads, listenerReads := 0, 0, 0
			fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
				"/v2/proj-1/loadBalancers/lb-1": func(w http.ResponseWriter, r *http.Request) {
					parentReads++
					_, _ = w.Write([]byte(`{"data":{"uuid":"lb-1","progressStatus":"CREATED"}}`))
				},
				"/v2/proj-1/loadBalancers/lb-1/listeners/listener-1": func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						listenerReads++
						_, _ = w.Write([]byte(`{"data":{"uuid":"listener-1","progressStatus":"CREATED"}}`))
						return
					}
					writes++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message":"` + tc.message + `"}`))
				},
			})
			root, stderr := newDecisionSvcRoot(t, fixture)
			root.SetArgs([]string{"--region", "hcm-3", "--project-id", "proj-1", "--yes", "loadbalancer", "delete-listener", "--load-balancer-id", "lb-1", "--listener-id", "listener-1", "--no-wait"})
			err := root.ExecuteContext(t.Context())
			var api *vngcloud.APIError
			var refusal *transport.DecisionRefusal
			env := classify(err)
			if !errors.As(err, &api) || !errors.As(err, &refusal) || api.StatusCode != tc.status || api.Operation != "loadbalancer.DeleteListener" || vngcloud.ErrorCode(err) != tc.code || refusal.Class != tc.class || writes != tc.writes || parentReads != tc.writes || listenerReads != tc.writes || env.Status != tc.status || env.Operation != api.Operation || env.Code != tc.code {
				t.Fatalf("err=%v api=%+v refusal=%+v env=%+v writes=%d parentReads=%d listenerReads=%d stderr=%s", err, api, refusal, env, writes, parentReads, listenerReads, stderr.String())
			}
		})
	}
}

func TestVPCDeleteRefusalEnvelope(t *testing.T) {
	fixture := newSvcFixture(map[string]func(http.ResponseWriter, *http.Request){
		"/v2/proj-1/networks/vpc-1": func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(vpcJSON("vpc", "DISABLED")))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"VPC contains the subnet"}`))
		},
		"/v2/proj-1/networks/vpc-1/subnets": jsonHandler(http.StatusOK, `[]`),
	})
	root, stderr := networkDecisionRoot(t, fixture)
	root.SetArgs([]string{"--region", "hcm-3", "--project-id", "proj-1", "--yes", "network", "delete-vpc", "--vpc-id", "vpc-1", "--no-wait"})
	err := root.ExecuteContext(t.Context())
	var api *vngcloud.APIError
	var refusal *transport.DecisionRefusal
	if classify(err).Code != "ResourceInUse" || !errors.As(err, &api) || api.StatusCode != 400 || !errors.As(err, &refusal) || refusal.Class != transport.InUse {
		t.Fatalf("err=%v api=%+v refusal=%+v env=%+v stderr=%s", err, api, refusal, classify(err), stderr.String())
	}
}
