package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
)

func pagedFlow(t *testing.T, pages map[string][]string) *lockFlow {
	t.Helper()
	rule := &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDRoutes: []DecisionRouteID{"inventory"}, IDFromInventory: true}
	table := lockFlowRoutes(rule, true)
	inventory := table["inventory"]
	inventory.MaxPages = 2
	table["inventory"] = inventory
	f := newLockFlow(t, table, func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return 200, `{}`
		}
		return 200, itemsJSON(pages[r.URL.Query().Get("page")]...)
	})
	return f
}

func (f *lockFlow) page(target DecisionTarget, page string, lock *TargetLock) DecisionEvidence {
	f.t.Helper()
	d := f.request("inventory", http.MethodGet, "items?page="+page, target)
	d.Guard = lock
	evidence, err := f.do(d)
	if err != nil {
		f.t.Fatalf("page %s: %v", page, err)
	}
	return evidence
}

func (f *lockFlow) source(receipt DecisionEvidence, index string) Source {
	f.t.Helper()
	source, err := SelectSource(f.ctx, receipt, ReplyField{Pointer: "/items/" + index + "/id"})
	if err != nil {
		f.t.Fatal(err)
	}
	return source
}

func (f *lockFlow) baselinePages(target DecisionTarget) ([]DecisionEvidence, InventoryScan) {
	f.t.Helper()
	pages := []DecisionEvidence{f.page(target, "1", nil), f.page(target, "2", nil)}
	return pages, f.scan(pages, []string{"old1"}, []string{"old2"})
}

func (f *lockFlow) lockedCreate(target DecisionTarget, baseline []DecisionEvidence) (*TargetLock, DecisionEvidence) {
	f.t.Helper()
	lock, err := BindTarget(f.ctx, baseline, f.request("create", http.MethodPost, "orders", target))
	if err != nil {
		f.t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("create", http.MethodPost, "orders", target), lock)
	if err != nil {
		f.t.Fatal(err)
	}
	return lock, acceptance
}

func TestCreateFlowCountsNewIDsAcrossPages(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	baseline, baselineScan := f.baselinePages(target)
	lock, acceptance := f.lockedCreate(target, baseline)
	pages["1"], pages["2"] = []string{"old1", "new"}, []string{"old2", "another"}
	a1 := f.page(target, "1", lock)
	a2 := f.page(target, "2", lock)
	afterScan := f.scan([]DecisionEvidence{a1, a2}, []string{"old1", "new"}, []string{"old2", "another"})
	if _, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, f.source(a1, "1")); err == nil {
		t.Fatal("bound an ID while another new ID sat on a second page")
	}
}

func TestCreateFlowBindsIDOnSecondPage(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	baseline, baselineScan := f.baselinePages(target)
	lock, acceptance := f.lockedCreate(target, baseline)
	pages["2"] = []string{"old2", "new"}
	a1 := f.page(target, "1", lock)
	a2 := f.page(target, "2", lock)
	third := f.request("inventory", http.MethodGet, "items?page=3", target)
	third.Guard = lock
	before := len(f.sent)
	if _, err := f.do(third); err == nil || len(f.sent) != before {
		t.Fatalf("a third page exceeded MaxPages: error=%v", err)
	}
	afterScan := f.scan([]DecisionEvidence{a1, a2}, []string{"old1"}, []string{"old2", "new"})
	if _, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, f.source(a1, "0")); err == nil {
		t.Fatal("bound with a source outside the new ID's page")
	}
	id, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, f.source(a2, "1"))
	if err != nil || id != "new" {
		t.Fatalf("id=%q error=%v", id, err)
	}
}

func TestCreateFlowBindsIDWhenInventoryShrinksToOnePage(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	baseline, baselineScan := f.baselinePages(target)
	lock, acceptance := f.lockedCreate(target, baseline)
	pages["1"] = []string{"old1", "new"}
	a1 := f.page(target, "1", lock)
	afterScan := f.scan([]DecisionEvidence{a1}, []string{"old1", "new"})
	id, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, f.source(a1, "1"))
	if err != nil || id != "new" {
		t.Fatalf("id=%q error=%v", id, err)
	}
}

func TestInventoryScanNeedsEveryPageOfTheScan(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	p1 := f.page(target, "1", nil)
	p2 := f.page(target, "2", nil)
	if _, err := BindTarget(f.ctx, []DecisionEvidence{p1, p2}, f.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("locked a create on pages that form no scan")
	}
	f.scan([]DecisionEvidence{p1, p2}, []string{"old1"}, []string{"old2"})
	if _, err := BindTarget(f.ctx, []DecisionEvidence{p1}, f.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("locked a create on a scan with its last page omitted")
	}
	if _, err := BindTarget(f.ctx, []DecisionEvidence{p1, p2}, f.request("create", http.MethodPost, "orders", target)); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyInventoryScanRefusals(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}, "3": {"old3"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	p1, p2, p3 := f.page(target, "1", nil), f.page(target, "2", nil), f.page(target, "3", nil)
	other := f.mustRead(f.request("detail", http.MethodGet, "orders", target))
	for name, tc := range map[string]struct {
		pages []DecisionEvidence
		ids   [][]string
	}{
		"no pages":            {nil, nil},
		"ids length":          {[]DecisionEvidence{p1}, [][]string{{"a"}, {"b"}}},
		"over MaxPages":       {[]DecisionEvidence{p1, p2, p3}, [][]string{{"a"}, {"b"}, {"c"}}},
		"duplicate receipt":   {[]DecisionEvidence{p1, p1}, [][]string{{"a"}, {"b"}}},
		"mixed routes":        {[]DecisionEvidence{p1, other}, [][]string{{"a"}, {"b"}}},
		"repeated ID":         {[]DecisionEvidence{p1, p2}, [][]string{{"a"}, {"a"}}},
		"empty ID":            {[]DecisionEvidence{p1}, [][]string{{""}}},
		"zero receipt":        {[]DecisionEvidence{{}}, [][]string{{"a"}}},
		"too many rows":       {[]DecisionEvidence{p1}, [][]string{{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}},
		"reused absent route": {[]DecisionEvidence{other}, [][]string{{"a"}}},
	} {
		if _, err := VerifyInventoryScan(f.ctx, tc.pages, tc.ids); err == nil {
			t.Fatalf("%s: formed a scan", name)
		}
	}
	if _, err := VerifyInventoryScan(f.ctx, []DecisionEvidence{p1, p2}, [][]string{{"old1"}, {"old2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyInventoryScan(f.ctx, []DecisionEvidence{p1}, [][]string{{"old1"}}); err == nil {
		t.Fatal("reused a page in a second scan")
	}
}

func TestCreateFlowAbsenceProofMustComeFromBaselineRoute(t *testing.T) {
	target := createFlowTarget()
	build := func(baseline ...DecisionRouteID) *lockFlow {
		rule := &CreateRule{Baseline: baseline, RequireAbsence: true, IDRoutes: []DecisionRouteID{"create"}}
		return newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
			if r.URL.Path == "/lookup" {
				return 404, "missing"
			}
			return 200, itemsJSON("old")
		})
	}
	f := build("inventory")
	inventory, _ := f.inventory(target, "old")
	_, _ = f.do(f.request("lookup", http.MethodGet, "lookup", target))
	absent, _ := f.do(f.request("lookup", http.MethodGet, "lookup", target))
	if absent.Absence() == nil {
		t.Fatal("no proof")
	}
	if _, err := BindTarget(f.ctx, []DecisionEvidence{inventory, absent}, f.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("accepted a proof from a route outside the baseline")
	}
	g := build("inventory", "lookup")
	inventory, _ = g.inventory(target, "old")
	absent, _ = g.do(g.request("lookup", http.MethodGet, "lookup", target))
	if _, err := BindTarget(g.ctx, []DecisionEvidence{inventory, absent}, g.request("create", http.MethodPost, "orders", target)); err != nil {
		t.Fatalf("proof from a baseline route refused: %v", err)
	}
}

func TestLockRefusesIdentityProbeReceiptAsPreflight(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			_, _ = w.Write([]byte(`{"userId":"alice","accountId":1,"userType":"iam-user"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":"result"}`))
	}))
	defer server.Close()
	serverURL, _ := url.Parse(server.URL)
	verifier := func(ctx context.Context, p *IdentityProbe, _ Principal, _ ProjectScope) (VerifiedIdentity, DecisionEvidence, error) {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		evidence, err := p.Read(ctx, CallerProbe, &caller)
		return VerifiedIdentity{Principal: Principal{Authority: "dashboard.console.greennode.ai", UserID: caller.UserID, UserType: caller.UserType, AccountID: caller.AccountID}}, evidence, err
	}
	target := DecisionTarget{Product: routes.ProductMonitor, Region: "han-1"}
	resourceURL := endpoints.DefaultMonitor + "billing-api/v1/synthetic/quota"
	match := func(DecisionTarget, *http.Request) bool { return true }
	table := map[DecisionRouteID]DecisionRoute{
		"monitor.synthetic.get":    {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match},
		"monitor.synthetic.delete": {Policy: VerifyPrincipal, Probes: []ProbeKind{CallerProbe}, Match: match, NeedsGuard: true, Once: true},
	}
	client := New(Config{HTTPClient: &http.Client{Transport: probeServerTransport{server: serverURL, base: http.DefaultTransport}}, TokenSource: fixedDecisionToken{}, VerifyIdentity: verifier, DecisionRoutes: table})
	ctx, _ := WithCredentialScope(context.Background())
	read := DecisionRequest{Route: "monitor.synthetic.get", Method: http.MethodGet, URL: resourceURL, Target: target, Schema: jsonresponse.ExactSchema{Required: []string{"value"}}}
	write := DecisionRequest{Route: "monitor.synthetic.delete", Method: http.MethodDelete, URL: resourceURL, Target: target, Schema: read.Schema}
	_, probe, err := client.ResolveDecisionIdentity(ctx, Request{Method: http.MethodGet, URL: resourceURL, Decision: &read})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = BindTarget(ctx, []DecisionEvidence{probe}, write); err == nil {
		t.Fatal("an identity probe receipt authorized a write")
	}
	var out struct {
		Value string `json:"value"`
	}
	resource, err := client.DoDecisionJSON(ctx, Request{Method: http.MethodGet, URL: resourceURL, Decision: &read}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = BindTarget(ctx, []DecisionEvidence{probe, resource}, write); err == nil {
		t.Fatal("a probe receipt joined a resource receipt")
	}
	if _, err = BindTarget(ctx, []DecisionEvidence{resource}, write); err != nil {
		t.Fatalf("resource read refused: %v", err)
	}
}

func TestBindTargetRefusesDuplicateScanReceipt(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	p1 := f.page(target, "1", nil)
	p2 := f.page(target, "2", nil)
	f.scan([]DecisionEvidence{p1, p2}, []string{"old1"}, []string{"old2"})
	if _, err := BindTarget(f.ctx, []DecisionEvidence{p1, p1}, f.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("locked a create on a duplicated page standing in for a scan")
	}
}

func TestCreateFlowSourceMustSitOnThePageThatVerifiedTheID(t *testing.T) {
	pages := map[string][]string{"1": {"old1"}, "2": {"old2"}}
	f := pagedFlow(t, pages)
	target := createFlowTarget()
	baseline, baselineScan := f.baselinePages(target)
	lock, acceptance := f.lockedCreate(target, baseline)
	pages["1"] = []string{"old1", "new"}
	a1 := f.page(target, "1", lock)
	a2 := f.page(target, "2", lock)
	afterScan := f.scan([]DecisionEvidence{a1, a2}, []string{"old1"}, []string{"old2", "new"})
	if _, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, f.source(a1, "1")); err == nil {
		t.Fatal("bound a field from a page whose verified IDs do not contain it")
	}
}
