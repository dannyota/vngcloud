package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/jsonresponse"
)

type lockFlow struct {
	t      *testing.T
	ctx    context.Context
	scope  *CredentialScope
	client *Client
	table  map[DecisionRouteID]DecisionRoute
	sent   []string
	reply  func(*http.Request) (int, string)
}

func lockFlowRoutes(create *CreateRule, once bool) map[DecisionRouteID]DecisionRoute {
	match := func(DecisionTarget, *http.Request) bool { return true }
	absence := &AbsenceRule{Name: "lookup", Match: func(status int, _ string, body []byte, _ DecisionTarget) AbsenceMatch {
		if status == http.StatusNotFound && string(body) == "missing" {
			return Absent
		}
		return NoAbsence
	}}
	return map[DecisionRouteID]DecisionRoute{
		"inventory": {Policy: ExactAPIKey, Match: match, MaxPages: 1, MaxRows: 8},
		"lookup":    {Policy: ExactAPIKey, Match: match, Absence: absence},
		"detail":    {Policy: ExactAPIKey, Match: match},
		"create":    {Policy: ExactAPIKey, NeedsGuard: true, Once: once, Match: match, Create: create},
		"write":     {Policy: ExactAPIKey, NeedsGuard: true, Once: once, Match: match},
		"write2":    {Policy: ExactAPIKey, NeedsGuard: true, Once: once, Match: match},
	}
}

func newLockFlow(t *testing.T, table map[DecisionRouteID]DecisionRoute, reply func(*http.Request) (int, string)) *lockFlow {
	t.Helper()
	f := &lockFlow{t: t, table: table, reply: reply}
	f.ctx, f.scope = WithCredentialScope(context.Background())
	rt := observedRoundTripper(func(r *http.Request) (*http.Response, error) {
		f.sent = append(f.sent, r.Method+" "+r.URL.Path)
		status, body := f.reply(r)
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	f.client = New(Config{HTTPClient: &http.Client{Transport: rt}, DecisionRoutes: table})
	return f
}

var lockFlowSchema = jsonresponse.ExactSchema{Fields: map[string]jsonresponse.ExactSchema{"items": {Required: []string{"id"}}}}

func (f *lockFlow) request(route DecisionRouteID, method, path string, target DecisionTarget) DecisionRequest {
	d := DecisionRequest{Route: route, Method: method, URL: "http://example.test/" + path, Target: target, Schema: lockFlowSchema, ReplyFields: []ReplyField{{Pointer: "/items/*/id"}}}
	if route == "lookup" {
		d.AbsenceRule = "lookup"
	}
	return d
}

func (f *lockFlow) do(d DecisionRequest) (DecisionEvidence, error) {
	f.t.Helper()
	var out struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	return f.client.DoDecisionJSON(f.ctx, Request{Method: d.Method, URL: d.URL, APIKey: "fixed-token", Once: f.table[d.Route].Once, Decision: &d}, &out)
}

func (f *lockFlow) mustRead(d DecisionRequest) DecisionEvidence {
	f.t.Helper()
	evidence, err := f.do(d)
	if err != nil {
		f.t.Fatalf("%s: %v", d.Route, err)
	}
	return evidence
}

func (f *lockFlow) inventory(target DecisionTarget, ids ...string) (DecisionEvidence, InventoryScan) {
	f.t.Helper()
	evidence := f.mustRead(f.request("inventory", http.MethodGet, "items", target))
	return evidence, f.scan([]DecisionEvidence{evidence}, ids)
}

func (f *lockFlow) scan(pages []DecisionEvidence, ids ...[]string) InventoryScan {
	f.t.Helper()
	scan, err := VerifyInventoryScan(f.ctx, pages, ids)
	if err != nil {
		f.t.Fatal(err)
	}
	return scan
}

func (f *lockFlow) guarded(d DecisionRequest, lock *TargetLock) (DecisionEvidence, error) {
	d.Guard = lock
	return f.do(d)
}

func itemsJSON(ids ...string) string {
	rows := make([]string, len(ids))
	for i, id := range ids {
		rows[i] = `{"id":"` + id + `"}`
	}
	return `{"items":[` + strings.Join(rows, ",") + `]}`
}

func TestLockRefusesSecondMutationRoute(t *testing.T) {
	f := newLockFlow(t, lockFlowRoutes(nil, false), func(*http.Request) (int, string) { return 200, `{}` })
	target := DecisionTarget{ResourceID: "one"}
	preflight := f.mustRead(f.request("detail", http.MethodGet, "one", target))
	lock, err := BindTarget(f.ctx, []DecisionEvidence{preflight}, f.request("write", http.MethodDelete, "one", target))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("write", http.MethodDelete, "one", target), lock); err != nil {
		t.Fatal(err)
	}
	before := len(f.sent)
	if _, err = f.guarded(f.request("write2", http.MethodPost, "one", target), lock); err == nil || len(f.sent) != before {
		t.Fatalf("second mutation route sent: error=%v sent=%v", err, f.sent)
	}
	if _, err = f.guarded(f.request("write", http.MethodDelete, "one", target), lock); err == nil || len(f.sent) != before {
		t.Fatalf("mutation repeated: error=%v sent=%v", err, f.sent)
	}
}

func TestLockRefusesUnregisteredWaitRoute(t *testing.T) {
	f := newLockFlow(t, lockFlowRoutes(nil, false), func(*http.Request) (int, string) { return 200, `{}` })
	target := DecisionTarget{ResourceID: "one"}
	preflight := f.mustRead(f.request("detail", http.MethodGet, "one", target))
	lock, err := BindTarget(f.ctx, []DecisionEvidence{preflight}, f.request("write", http.MethodDelete, "one", target))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("detail", http.MethodGet, "one", target), lock); err == nil {
		t.Fatal("wait read before the mutation was sent")
	}
	if _, err = f.guarded(f.request("write", http.MethodDelete, "one", target), lock); err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("detail", http.MethodGet, "one", target), lock); err != nil {
		t.Fatalf("declared wait read refused: %v", err)
	}
	if _, err = f.guarded(f.request("missing", http.MethodGet, "one", target), lock); err == nil {
		t.Fatal("unregistered wait route accepted")
	}
}

func TestLockRefusesAcceptanceAsPreflight(t *testing.T) {
	f := newLockFlow(t, lockFlowRoutes(nil, false), func(*http.Request) (int, string) { return 200, `{}` })
	target := DecisionTarget{ResourceID: "one"}
	preflight := f.mustRead(f.request("detail", http.MethodGet, "one", target))
	lock, err := BindTarget(f.ctx, []DecisionEvidence{preflight}, f.request("write", http.MethodDelete, "one", target))
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("write", http.MethodDelete, "one", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	wait, err := f.guarded(f.request("detail", http.MethodGet, "one", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	for name, receipt := range map[string]DecisionEvidence{"acceptance": acceptance, "wait read": wait} {
		for _, route := range []DecisionRouteID{"write", "write2"} {
			if _, err = BindTarget(f.ctx, []DecisionEvidence{receipt}, f.request(route, http.MethodDelete, "one", target)); err == nil {
				t.Fatalf("%s receipt minted a lock for %s", name, route)
			}
		}
	}
}

func TestLockTargetWithoutIDAllowsConfirmation(t *testing.T) {
	f := newLockFlow(t, lockFlowRoutes(nil, true), func(*http.Request) (int, string) { return 200, `{}` })
	target := DecisionTarget{Action: "quota", Region: "han-1"}
	preflight := f.mustRead(f.request("detail", http.MethodGet, "quota", target))
	lock, err := BindTarget(f.ctx, []DecisionEvidence{preflight}, f.request("write", http.MethodDelete, "quota", target))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("write", http.MethodDelete, "quota", target), lock); err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("detail", http.MethodGet, "quota", target), lock); err != nil {
		t.Fatalf("confirmation of a target without an ID refused: %v", err)
	}
	other := target
	other.ResourceID = "invented"
	before := len(f.sent)
	if _, err = f.guarded(f.request("detail", http.MethodGet, "quota", other), lock); err == nil || len(f.sent) != before {
		t.Fatalf("confirmation retargeted: error=%v", err)
	}
}

func createFlowTarget() DecisionTarget {
	return DecisionTarget{Action: "create", Region: "han-1", ParentIDs: []string{"vpc-1"}}
}

func TestCreateFlowBindsIDFromInventory(t *testing.T) {
	inventory := []string{"old"}
	status := 200
	rule := &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDRoutes: []DecisionRouteID{"inventory"}, IDFromInventory: true}
	f := newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return status, `{}`
		}
		return 200, itemsJSON(inventory...)
	})
	target := createFlowTarget()
	baseline, baselineScan := f.inventory(target, "old")
	lock, err := BindTarget(f.ctx, []DecisionEvidence{baseline}, f.request("create", http.MethodPost, "orders", target))
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("create", http.MethodPost, "orders", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	inventory = []string{"old", "new"}
	stale, err := f.guarded(f.request("inventory", http.MethodGet, "items", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	staleScan := f.scan([]DecisionEvidence{stale}, []string{"old", "new", "another"})
	pick := func(receipt DecisionEvidence, index string) Source {
		source, selectErr := SelectSource(f.ctx, receipt, ReplyField{Pointer: "/items/" + index + "/id"})
		if selectErr != nil {
			t.Fatal(selectErr)
		}
		return source
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, staleScan, pick(stale, "1")); err == nil {
		t.Fatal("bound an ID from an ambiguous inventory")
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, baselineScan, pick(baseline, "0")); err == nil {
		t.Fatal("bound an ID from the baseline inventory")
	}
	after, err := f.guarded(f.request("inventory", http.MethodGet, "items", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, InventoryScan{}, pick(after, "1")); err == nil {
		t.Fatal("bound an ID without a verified scan")
	}
	afterScan := f.scan([]DecisionEvidence{after}, []string{"old", "new"})
	if _, err = VerifyInventoryScan(f.ctx, []DecisionEvidence{after}, [][]string{{"old", "new"}}); err == nil {
		t.Fatal("verified one receipt twice")
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, pick(after, "0")); err == nil {
		t.Fatal("bound an ID present in the baseline")
	}
	source := pick(after, "1")
	if _, err = f.scope.Observe("new"); err != nil {
		t.Fatal(err)
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, source); err == nil {
		t.Fatal("bound an ID that reflects an observed credential")
	}
}

func TestCreateFlowBindsOnceAfterRescreen(t *testing.T) {
	inventory := []string{"old"}
	rule := &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDRoutes: []DecisionRouteID{"inventory"}, IDFromInventory: true}
	f := newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return 200, `{}`
		}
		return 200, itemsJSON(inventory...)
	})
	target := createFlowTarget()
	baseline, baselineScan := f.inventory(target, "old")
	lock, err := BindTarget(f.ctx, []DecisionEvidence{baseline}, f.request("create", http.MethodPost, "orders", target))
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("create", http.MethodPost, "orders", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	inventory = []string{"old", "new"}
	after, err := f.guarded(f.request("inventory", http.MethodGet, "items", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	afterScan := f.scan([]DecisionEvidence{after}, []string{"old", "new"})
	source, err := SelectSource(f.ctx, after, ReplyField{Pointer: "/items/1/id"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, source)
	if err != nil || id != "new" {
		t.Fatalf("id=%q error=%v", id, err)
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, afterScan, source); err == nil {
		t.Fatal("accepted repeated binding")
	}
	resolved := target
	resolved.ResourceID = "new"
	if _, err = f.guarded(f.request("detail", http.MethodGet, "orders/new", resolved), lock); err != nil {
		t.Fatalf("wait on the bound ID refused: %v", err)
	}
	if _, err = f.guarded(f.request("detail", http.MethodGet, "orders/other", DecisionTarget{Action: "create", Region: "han-1", ParentIDs: []string{"vpc-1"}, ResourceID: "other"}), lock); err == nil {
		t.Fatal("wait on another ID accepted")
	}
}

func TestCreateFlowBindsIDFromAcceptance(t *testing.T) {
	rule := &CreateRule{IDRoutes: []DecisionRouteID{"create"}}
	f := newLockFlow(t, lockFlowRoutes(rule, true), func(*http.Request) (int, string) { return 200, itemsJSON("made") })
	target := createFlowTarget()
	preflight := f.mustRead(f.request("detail", http.MethodGet, "orders", target))
	lock, err := BindTarget(f.ctx, []DecisionEvidence{preflight}, f.request("create", http.MethodPost, "orders", target))
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("create", http.MethodPost, "orders", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	source, err := SelectSource(f.ctx, acceptance, ReplyField{Pointer: "/items/0/id"})
	if err != nil {
		t.Fatal(err)
	}
	if id, bindErr := lock.BindCreatedID(f.ctx, acceptance, InventoryScan{}, InventoryScan{}, source); bindErr != nil || id != "made" {
		t.Fatalf("id=%q error=%v", id, bindErr)
	}
}

func TestCreateFlowRequireAbsence(t *testing.T) {
	rule := &CreateRule{Baseline: []DecisionRouteID{"lookup"}, RequireAbsence: true, IDRoutes: []DecisionRouteID{"create"}}
	missing := true
	f := newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
		if r.URL.Path == "/lookup" && missing {
			return 404, "missing"
		}
		return 200, `{}`
	})
	target := createFlowTarget()
	_, err := f.do(f.request("lookup", http.MethodGet, "lookup", target))
	var proof *AbsenceProof
	if !errors.As(err, &proof) {
		t.Fatalf("no proof: %v", err)
	}
	absent, _ := f.do(f.request("lookup", http.MethodGet, "lookup", target))
	if absent.Absence() == nil {
		t.Fatal("receipt has no proof")
	}
	present := f.mustRead(f.request("detail", http.MethodGet, "orders", target))
	if _, err = BindTarget(f.ctx, []DecisionEvidence{present}, f.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("locked a create without an absence proof")
	}
	if _, err = BindTarget(f.ctx, []DecisionEvidence{absent}, f.request("create", http.MethodPost, "orders", target)); err != nil {
		t.Fatalf("valid absence proof refused: %v", err)
	}
	plain := newLockFlow(t, lockFlowRoutes(&CreateRule{IDRoutes: []DecisionRouteID{"create"}}, true), func(*http.Request) (int, string) { return 404, "missing" })
	_, _ = plain.do(plain.request("lookup", http.MethodGet, "lookup", target))
	plainAbsent, _ := plain.do(plain.request("lookup", http.MethodGet, "lookup", target))
	if _, err = BindTarget(plain.ctx, []DecisionEvidence{plainAbsent}, plain.request("create", http.MethodPost, "orders", target)); err == nil {
		t.Fatal("accepted an absence receipt for a create that does not require one")
	}
	write := newLockFlow(t, lockFlowRoutes(nil, true), func(*http.Request) (int, string) { return 404, "missing" })
	one := DecisionTarget{ResourceID: "one"}
	writeAbsent, _ := write.do(write.request("lookup", http.MethodGet, "lookup", one))
	if _, err = BindTarget(write.ctx, []DecisionEvidence{writeAbsent}, write.request("write", http.MethodDelete, "one", one)); err == nil {
		t.Fatal("accepted an absence receipt for a non-create write")
	}
}

func TestCreateFlowRecoveryAfterUnknownSend(t *testing.T) {
	rule := &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDRoutes: []DecisionRouteID{"inventory"}, IDFromInventory: true}
	f := newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return 503, `{}`
		}
		return 200, itemsJSON("old", "new")
	})
	target := createFlowTarget()
	baseline, baselineScan := f.inventory(target, "old")
	lock, err := BindTarget(f.ctx, []DecisionEvidence{baseline}, f.request("create", http.MethodPost, "orders", target))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.guarded(f.request("inventory", http.MethodGet, "items", target), lock); err == nil {
		t.Fatal("recovery read before any send")
	}
	if _, err = f.guarded(f.request("create", http.MethodPost, "orders", target), lock); err == nil {
		t.Fatal("create unexpectedly accepted")
	}
	recovery, err := f.guarded(f.request("inventory", http.MethodGet, "items", target), lock)
	if err != nil {
		t.Fatalf("read-only recovery after an uncertain send refused: %v", err)
	}
	recoveryScan := f.scan([]DecisionEvidence{recovery}, []string{"old", "new"})
	source, err := SelectSource(f.ctx, recovery, ReplyField{Pointer: "/items/1/id"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.BindCreatedID(f.ctx, recovery, baselineScan, recoveryScan, source); err == nil {
		t.Fatal("bound an ID without an acceptance")
	}
	before := len(f.sent)
	if _, err = f.guarded(f.request("create", http.MethodPost, "orders", target), lock); err == nil || len(f.sent) != before {
		t.Fatalf("mutation resent after an uncertain send: error=%v", err)
	}
}

func TestCreateFlowRejectsInventoryReadDuringSend(t *testing.T) {
	rule := &CreateRule{Baseline: []DecisionRouteID{"inventory"}, IDRoutes: []DecisionRouteID{"inventory"}, IDFromInventory: true}
	var f *lockFlow
	var lock *TargetLock
	var early DecisionEvidence
	target := createFlowTarget()
	f = newLockFlow(t, lockFlowRoutes(rule, true), func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			var err error
			if early, err = f.guarded(f.request("inventory", http.MethodGet, "items", target), lock); err != nil {
				t.Error(err)
			}
			return 200, `{}`
		}
		return 200, itemsJSON("old", "new")
	})
	baseline, baselineScan := f.inventory(target, "old")
	var err error
	if lock, err = BindTarget(f.ctx, []DecisionEvidence{baseline}, f.request("create", http.MethodPost, "orders", target)); err != nil {
		t.Fatal(err)
	}
	acceptance, err := f.guarded(f.request("create", http.MethodPost, "orders", target), lock)
	if err != nil {
		t.Fatal(err)
	}
	earlyScan := f.scan([]DecisionEvidence{early}, []string{"old", "new"})
	source, err := SelectSource(f.ctx, early, ReplyField{Pointer: "/items/1/id"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.BindCreatedID(f.ctx, acceptance, baselineScan, earlyScan, source); err == nil {
		t.Fatal("bound an ID from an inventory read before acceptance")
	}
}
