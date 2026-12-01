package loadbalancer

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/testutil"
)

const decisionGatewayPrefix = "/vserver/iam-vlb-gateway"

func newDecisionTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	return newDecisionTestClientRetry(t, handler, 0)
}

func newDecisionTestClientRetry(t *testing.T, handler http.Handler, retries int) *Client {
	t.Helper()
	client := testutil.DecisionHTTPClient(t, "project-1", http.StripPrefix(decisionGatewayPrefix, handler))
	cfg, err := vngcloud.NewConfig(vngcloud.WithRegion("hcm-3"), vngcloud.WithProjectID("project-1"), vngcloud.WithStaticToken("test-token"), vngcloud.WithTransport(client.Transport), vngcloud.WithRetry(retries, time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	return New(cfg)
}

func missingLoadBalancerBody(id string) string {
	return fmt.Sprintf(`{"message":"Cannot get load balancer with id %s in this project or it was deleted"}`, id)
}

type absenceCase struct {
	name   string
	status int
	header map[string]string
	body   string
	proven bool
}

func writeAbsenceCase(w http.ResponseWriter, tc absenceCase) {
	for key, value := range tc.header {
		w.Header().Set(key, value)
	}
	w.WriteHeader(tc.status)
	_, _ = fmt.Fprint(w, tc.body)
}

func loadBalancerAbsenceCases(id string) []absenceCase {
	json := map[string]string{"Content-Type": "application/json"}
	return []absenceCase{
		{name: "evidenced message", status: 404, header: json, body: missingLoadBalancerBody(id), proven: true},
		{name: "short message", status: 404, header: json, body: `{"message":"Cannot get load balancer with id ` + id + `"}`},
		{name: "other id", status: 404, header: json, body: missingLoadBalancerBody("lb-other")},
		{name: "id inside a longer token", status: 404, header: json, body: strings.Replace(missingLoadBalancerBody(id), "id "+id, "id "+id+"-2", 1)},
		{name: "extra key", status: 404, header: json, body: strings.Replace(missingLoadBalancerBody(id), "}", `,"code":404}`, 1)},
		{name: "text body", status: 404, body: "Cannot get load balancer with id " + id + " in this project or it was deleted"},
		{name: "empty body", status: 404},
		{name: "reflected bearer", status: 404, header: json, body: strings.Replace(missingLoadBalancerBody(id), "deleted", "test-token", 1)},
		{name: "over cap", status: 404, header: json, body: `{"message":"` + strings.Repeat("x", 2<<20) + id + `"}`},
		{name: "redirect", status: 302, header: map[string]string{"Location": "/v2/project-1/loadBalancers/other"}},
	}
}

type replyStep struct {
	status int
	header map[string]string
	body   string
}

func (r replyStep) write(w http.ResponseWriter) {
	writeAbsenceCase(w, absenceCase{status: r.status, header: r.header, body: r.body})
}

type childDeleteCase struct {
	name   string
	list   []replyStep
	detail []replyStep
	lb     []replyStep
	want   string
	max    int
}

type childDeleteTarget struct {
	kind, lbPath, childPath, childID string
	call                             func(c *Client) error
}

func jsonReply(body string) replyStep {
	return replyStep{status: 200, header: map[string]string{"Content-Type": "application/json"}, body: body}
}

func childListBody(rows ...string) string { return `{"data":[` + strings.Join(rows, ",") + `]}` }

func childRowBody(id, status string) string {
	return fmt.Sprintf(`{"uuid":%q,"name":"n","progressStatus":%q,"members":[{"uuid":"m-1"}]}`, id, status)
}

func childDetailReply(id, status string) replyStep {
	return jsonReply(fmt.Sprintf(`{"data":{"uuid":%q,"progressStatus":%q}}`, id, status))
}

func lbReply(status string) replyStep {
	return jsonReply(fmt.Sprintf(`{"data":{"uuid":"lb-1","progressStatus":%q}}`, status))
}

func childDeleteCases(id string) []childDeleteCase {
	empty := jsonReply(childListBody())
	ready := lbReply(lbStatusCreated)
	json := map[string]string{"Content-Type": "application/json"}
	deleting := childDetailReply(id, lbStatusDeleting)
	rows := make([]string, 1001)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"uuid":"other-%d"}`, i)
	}
	return []childDeleteCase{
		{name: "omitted with the load balancer present", list: []replyStep{empty}, lb: []replyStep{ready}, want: "settled"},
		{name: "only other children listed", list: []replyStep{jsonReply(childListBody(childRowBody("other", lbStatusCreated)))}, lb: []replyStep{ready}, want: "settled"},
		{name: "listed then omitted", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusDeleting))), empty}, detail: []replyStep{deleting}, lb: []replyStep{ready}, want: "settled"},
		{name: "listed with an unproven detail 404", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusDeleting))), empty}, detail: []replyStep{{status: 404, header: json, body: `{"message":"gone"}`}}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "omitted while the load balancer is busy", list: []replyStep{empty}, lb: []replyStep{lbReply(lbStatusUpdating), ready}, want: "settled"},
		{name: "still listed until the bound", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusDeleting)))}, detail: []replyStep{deleting}, lb: []replyStep{ready}, want: "notsettled"},
		{name: "listed as CREATED but detail ERROR", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusCreated)))}, detail: []replyStep{childDetailReply(id, lbStatusError)}, lb: []replyStep{ready}, want: "failed", max: 1},
		{name: "listed with a foreign detail", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusCreated)))}, detail: []replyStep{childDetailReply("other", lbStatusError)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "listed with a detail redirect", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusCreated)))}, detail: []replyStep{{status: 302, header: map[string]string{"Location": "/elsewhere"}}}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "listed with an empty detail", list: []replyStep{jsonReply(childListBody(childRowBody(id, lbStatusCreated)))}, detail: []replyStep{jsonReply(`{"data":{}}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "omitted with an unknown load balancer status", list: []replyStep{empty}, lb: []replyStep{lbReply("UNKNOWN")}, want: "notsettled"},
		{name: "omitted while the load balancer is creating", list: []replyStep{empty}, lb: []replyStep{lbReply(lbStatusCreating), lbReply(lbStatusCreatingBilling), ready}, want: "settled"},
		{name: "omitted with the load balancer in ERROR", list: []replyStep{empty}, lb: []replyStep{lbReply(lbStatusError)}, want: "failed"},
		{name: "omitted with an empty load balancer detail", list: []replyStep{empty}, lb: []replyStep{jsonReply(`{"data":{}}`)}, want: "notsettled", max: 1},
		{name: "omitted with another load balancer's detail", list: []replyStep{empty}, lb: []replyStep{jsonReply(`{"data":{"uuid":"lb-other","progressStatus":"CREATED"}}`)}, want: "notsettled", max: 1},
		{name: "omitted with a load balancer detail without status", list: []replyStep{empty}, lb: []replyStep{jsonReply(`{"data":{"uuid":"lb-1"}}`)}, want: "notsettled", max: 1},
		{name: "omitted with a malformed load balancer status", list: []replyStep{empty}, lb: []replyStep{lbReply("created")}, want: "notsettled", max: 1},
		{name: "list 404", list: []replyStep{{status: 404, header: json, body: missingLoadBalancerBody("lb-1")}}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list redirect", list: []replyStep{{status: 302, header: map[string]string{"Location": "/elsewhere"}}}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list says more pages", list: []replyStep{jsonReply(`{"data":[],"totalPage":2}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list on a page before the last", list: []replyStep{jsonReply(`{"data":[],"page":1,"totalPage":2}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list total above the rows", list: []replyStep{jsonReply(`{"data":[],"totalItem":3}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list on a later page", list: []replyStep{jsonReply(`{"data":[],"page":2}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with a negative total page", list: []replyStep{jsonReply(`{"data":[],"totalPage":-1}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with a negative page", list: []replyStep{jsonReply(`{"data":[],"page":-1}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with a negative total", list: []replyStep{jsonReply(`{"data":[],"totalItem":-1}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with zero pages and rows", list: []replyStep{jsonReply(`{"data":[{"uuid":"other"}],"totalPage":0}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with zero pages and no rows", list: []replyStep{jsonReply(`{"data":[],"totalPage":0}`)}, lb: []replyStep{ready}, want: "settled"},
		{name: "list that has more", list: []replyStep{jsonReply(`{"data":[],"hasMore":true}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list total below the rows", list: []replyStep{jsonReply(`{"data":[{"uuid":"other"}],"totalItem":0}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with complete paging metadata", list: []replyStep{jsonReply(`{"data":[],"page":1,"totalPage":1,"totalItem":0}`)}, lb: []replyStep{ready}, want: "settled"},
		{name: "list data null", list: []replyStep{jsonReply(`{"data":null}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list data missing", list: []replyStep{jsonReply(`{}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list row without uuid", list: []replyStep{jsonReply(`{"data":[{"name":"x"}]}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list with duplicate keys", list: []replyStep{jsonReply(`{"data":[],"data":[]}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list over the row cap", list: []replyStep{jsonReply(childListBody(rows...))}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list over the body cap", list: []replyStep{jsonReply(`{"data":[{"uuid":"other","name":"` + strings.Repeat("x", 3<<20) + `"}]}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "list reflecting the bearer", list: []replyStep{jsonReply(`{"data":[{"uuid":"other","name":"test-token"}]}`)}, lb: []replyStep{ready}, want: "notsettled", max: 1},
		{name: "omitted with the load balancer proven absent", list: []replyStep{empty}, lb: []replyStep{{status: 404, header: json, body: missingLoadBalancerBody("lb-1")}}, want: "notsettled", max: 1},
		{name: "omitted with an unproven load balancer 404", list: []replyStep{empty}, lb: []replyStep{{status: 404, header: json, body: `{"message":"gone"}`}}, want: "notsettled", max: 1},
		{name: "omitted with a load balancer redirect", list: []replyStep{empty}, lb: []replyStep{{status: 302, header: map[string]string{"Location": "/elsewhere"}}}, want: "notsettled", max: 1},
	}
}

func runChildDeleteCase(t *testing.T, tc childDeleteCase, target childDeleteTarget) {
	t.Helper()
	var deletes, listReads, lbReads, detailReads atomic.Int32
	step := func(steps []replyStep, n int32) replyStep { return steps[min(int(n)-1, len(steps)-1)] }
	c := newDecisionTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == target.childPath:
			deletes.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && r.URL.Path == target.lbPath+"/"+target.kind+"s" && deletes.Load() > 0:
			step(tc.list, listReads.Add(1)).write(w)
		case r.Method == http.MethodGet && r.URL.Path == target.lbPath+"/listeners":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == target.lbPath && deletes.Load() > 0:
			step(tc.lb, lbReads.Add(1)).write(w)
		case r.Method == http.MethodGet && r.URL.Path == target.lbPath:
			lbReply(lbStatusCreated).write(w)
		case r.Method == http.MethodGet && r.URL.Path == target.childPath && deletes.Load() > 0:
			step(tc.detail, detailReads.Add(1)).write(w)
		case r.Method == http.MethodGet && r.URL.Path == target.childPath:
			jsonReply(fmt.Sprintf(`{"data":{"uuid":%q,"progressStatus":"CREATED"}}`, target.childID)).write(w)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	withInstantSleep(c)
	err := target.call(c)
	if deletes.Load() != 1 {
		t.Fatalf("DELETE calls = %d, want 1", deletes.Load())
	}
	if vngcloud.IsNotFound(err) {
		t.Fatalf("err = %v, must not be NotFound", err)
	}
	switch tc.want {
	case "settled":
		if err != nil {
			t.Fatalf("err = %v, want success", err)
		}
	case "failed":
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("err = %v, want ErrFailed", err)
		}
	default:
		if !errors.Is(err, ErrNotSettled) {
			t.Fatalf("err = %v, want ErrNotSettled", err)
		}
	}
	if tc.max > 0 && int(listReads.Load()) > tc.max {
		t.Fatalf("list reads = %d, want at most %d: an unproven reply must end the wait", listReads.Load(), tc.max)
	}
}
