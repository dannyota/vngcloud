package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
)

func TestSelectSourceFromPublishedReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"first"},{"id":"second"}]}`))
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	field := ReplyField{Pointer: "/items/*/id"}
	req := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, ReplyFields: []ReplyField{field}, Schema: jsonresponse.ExactSchema{Required: []string{"items"}, Fields: map[string]jsonresponse.ExactSchema{"items": {Required: []string{"id"}}}}}}
	var out struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	receipt, err := client.DoDecisionJSON(ctx, req, &out)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := SelectSource(ctx, receipt, ReplyField{Pointer: "/items/1/id"})
	if err != nil {
		t.Fatal(err)
	}
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "id"}, Inputs: []SourceInput{{Receipt: receipt.ID(), Read: DecisionRead{Route: "read", URL: server.URL}, Field: ReplyField{Pointer: "/items/1/id"}}}}
	binding, err := BindSource(ctx, slot, []Source{selected}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	if binding.Value() != "second" {
		t.Fatalf("value = %q", binding.Value())
	}
}

func sourceFixture(t *testing.T, ctx context.Context, route DecisionRoute, url, pointer, raw string) (Source, SourceInput) {
	t.Helper()
	scope := CredentialScopeOf(ctx)
	field := ReplyField{Pointer: pointer}
	retained, _, ok := retainDecisionFields([]byte(raw), []ReplyField{field})
	if !ok {
		t.Fatal("retain failed")
	}
	read := DecisionRead{Route: "read", URL: url}
	receipt := DecisionEvidence{state: &decisionEvidenceState{scope: scope, route: "read", request: DecisionRequest{Route: "read", URL: url}, routes: map[DecisionRouteID]DecisionRoute{"read": route}, publication: &decisionPublication{accepted: true}, fields: retained}}
	source, err := SelectSource(ctx, receipt, field)
	if err != nil {
		t.Fatal(err)
	}
	return source, SourceInput{Read: read, Receipt: receipt.ID(), Field: field}
}

func TestSourceReceiptProvenanceAndBounds(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	route := DecisionRoute{MaxPages: 2, MaxRows: 2}
	first, input1 := sourceFixture(t, ctx, route, "https://example.test/?page=1", "/n", `{"n":2}`)
	second, input2 := sourceFixture(t, ctx, route, "https://example.test/?page=2", "/n", `{"n":3}`)
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "page"}, Inputs: []SourceInput{input1, input2}}
	sum := func(values []string) (string, error) {
		if values[0] != "2" || values[1] != "3" {
			t.Fatalf("values=%v", values)
		}
		a, err := strconv.Atoi(values[0])
		if err != nil {
			return "", err
		}
		b, err := strconv.Atoi(values[1])
		if err != nil {
			return "", err
		}
		return strconv.Itoa(a + b), nil
	}
	binding, err := BindSource(ctx, slot, []Source{first, second}, sum)
	if err != nil || binding.Value() != "5" {
		t.Fatalf("binding=%v err=%v", binding.Value(), err)
	}
	for name, sources := range map[string][]Source{"swapped": {second, first}, "page-one-twice": {first, first}} {
		t.Run(name, func(t *testing.T) {
			if _, err := BindSource(ctx, slot, sources, sum); err == nil {
				t.Fatal("accepted wrong receipts")
			}
		})
	}
	rereadSource, rereadInput := sourceFixture(t, ctx, route, "https://example.test/?page=1", "/n", `{"n":3}`)
	reread := slot
	reread.Inputs = []SourceInput{input1, rereadInput}
	if _, err := BindSource(ctx, reread, []Source{first, first}, sum); err == nil {
		t.Fatal("accepted baseline for reread")
	}
	if _, err := BindSource(ctx, reread, []Source{first, rereadSource}, sum); err != nil {
		t.Fatalf("rejected reread: %v", err)
	}
	for _, limits := range []DecisionRoute{{MaxPages: 1, MaxRows: 2}, {MaxPages: 2, MaxRows: 1}, {}} {
		first.state.receipt.routes["read"] = limits
		second.state.receipt.routes["read"] = limits
		if _, err := BindSource(ctx, slot, []Source{first, second}, sum); err == nil {
			t.Fatalf("accepted limits %+v", limits)
		}
	}
}

func TestSourceHandoffMatchesSlots(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	src, input := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/read", "/name", `{"name":"alpha"}`)
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "id"}, Inputs: []SourceInput{input}}
	binding, err := BindSource(ctx, slot, []Source{src}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	actual, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/?id=alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	request := &DecisionRequest{SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}
	if !decisionSourceHandoff(scope, request, actual, nil, "", VerifiedIdentity{}) {
		t.Fatal("rejected valid binding")
	}
	request.Sources = nil
	if decisionSourceHandoff(scope, request, actual, nil, "", VerifiedIdentity{}) {
		t.Fatal("accepted missing binding")
	}
	request.Sources = []SourceBinding{binding}
	actual.URL.RawQuery = "id=other"
	if decisionSourceHandoff(scope, request, actual, nil, "", VerifiedIdentity{}) {
		t.Fatal("accepted wrong wire value")
	}
}

func TestSourceHandoffPreservesJSONKeysAndValues(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	fieldKey := ReplyField{Pointer: "/settings/name", Key: true}
	fieldValue := ReplyField{Pointer: "/settings/name"}
	fields, _, ok := retainDecisionFields([]byte(`{"settings":{"name":"alpha"}}`), []ReplyField{fieldKey, fieldValue})
	if !ok {
		t.Fatal("retain failed")
	}
	receipt := DecisionEvidence{state: &decisionEvidenceState{scope: scope, route: "read", request: DecisionRequest{URL: "https://example.test/read"}, routes: map[DecisionRouteID]DecisionRoute{"read": {MaxRows: 2}}, publication: &decisionPublication{accepted: true}, fields: fields}}
	var slots []SourceSlot
	var bindings []SourceBinding
	for _, tc := range []struct {
		kind  SlotKind
		field ReplyField
	}{{JSONKey, fieldKey}, {JSONValue, fieldValue}} {
		source, err := SelectSource(ctx, receipt, tc.field)
		if err != nil {
			t.Fatal(err)
		}
		slot := SourceSlot{Slot: RequestSlot{Kind: tc.kind, Name: "/settings/name"}, Inputs: []SourceInput{{Read: DecisionRead{Route: "read", URL: "https://example.test/read"}, Receipt: receipt.ID(), Field: tc.field}}}
		binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
		if err != nil {
			t.Fatal(err)
		}
		slots = append(slots, slot)
		bindings = append(bindings, binding)
	}
	actual, _ := http.NewRequestWithContext(ctx, http.MethodPut, "https://example.test/", nil)
	request := &DecisionRequest{SourceSlots: slots, Sources: bindings}
	if !decisionSourceHandoff(scope, request, actual, []byte(`{"settings":{"name":"alpha"}}`), "", VerifiedIdentity{}) {
		t.Fatal("rejected preserved JSON")
	}
	if decisionSourceHandoff(scope, request, actual, []byte(`{"settings":{"name":"other"}}`), "", VerifiedIdentity{}) {
		t.Fatal("accepted changed value")
	}
	if decisionSourceHandoff(scope, request, actual, []byte(`{"settings":{"other":"alpha"}}`), "", VerifiedIdentity{}) {
		t.Fatal("accepted changed key")
	}
}

func TestSourceCredentialRotationBlocksHandoff(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	source, input := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/read", "/name", `{"name":"alpha"}`)
	source.state.receipt.credential = "old"
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "id"}, Inputs: []SourceInput{input}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	scope.decisionBearerBound = true
	scope.decisionBearer = "old"
	req := Request{Decision: &DecisionRequest{SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}}
	actual, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/?id=alpha", nil)
	if release, err := req.authorizeCredential(ctx, "new", actual, nil); err == nil {
		release()
		t.Fatal("accepted rotated credential")
	}
}

func TestSourceRetainedBytesPerScope(t *testing.T) {
	payload := strings.Repeat("x", (1<<20)-2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"v":"`+payload+`"}`) }))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	req := Request{URL: server.URL, SkipAuth: true, MaxBody: 2 << 20, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, ReplyFields: []ReplyField{{Pointer: "/v"}}, Schema: jsonresponse.ExactSchema{Required: []string{"v"}}}}
	var out struct {
		V string `json:"v"`
	}
	if _, err := client.DoDecisionJSON(ctx, req, &out); err != nil {
		t.Fatalf("exact limit: %v", err)
	}
	if _, err := client.DoDecisionJSON(ctx, req, &out); err == nil {
		t.Fatal("accepted bytes above scope limit")
	}
}

func TestSourceBindingDispatch(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; _, _ = io.WriteString(w, `{"id":"alpha"}`) }))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	schema := jsonresponse.ExactSchema{Required: []string{"id"}}
	initial := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, ReplyFields: []ReplyField{{Pointer: "/id"}}, Schema: schema}}
	var out struct {
		ID string `json:"id"`
	}
	receipt, err := client.DoDecisionJSON(ctx, initial, &out)
	if err != nil {
		t.Fatal(err)
	}
	field := ReplyField{Pointer: "/id"}
	source, err := SelectSource(ctx, receipt, field)
	if err != nil {
		t.Fatal(err)
	}
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "id"}, Inputs: []SourceInput{{Read: DecisionRead{Route: "read", URL: server.URL}, Receipt: receipt.ID(), Field: field}}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	url := server.URL + "?id=" + binding.Value()
	req := Request{URL: url, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: url, Schema: schema, SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}}
	if _, err := client.DoDecisionJSON(ctx, req, &out); err != nil {
		t.Fatalf("valid dispatch: %v", err)
	}
	badURL := server.URL + "?id=wrong"
	req.URL = badURL
	req.Decision.URL = badURL
	if _, err := client.DoDecisionJSON(ctx, req, &out); err == nil {
		t.Fatal("accepted wrong value")
	}
	if calls != 2 {
		t.Fatalf("sent %d calls", calls)
	}
}

func TestZeroSourceLimitsForbidCrossRouteAccumulation(t *testing.T) {
	ctx, _ := WithCredentialScope(context.Background())
	first, input1 := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/one", "/n", `{"n":1}`)
	second, input2 := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/two", "/n", `{"n":2}`)
	second.state.receipt.route = "other"
	second.state.receipt.request.Route = "other"
	second.state.receipt.routes["other"] = DecisionRoute{}
	input2.Read.Route = "other"
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "x"}, Inputs: []SourceInput{input1, input2}}
	if _, err := BindSource(ctx, slot, []Source{first, second}, func([]string) (string, error) { return "3", nil }); err == nil {
		t.Fatal("zero limits allowed accumulation across routes")
	}
}

func TestSelectSourceRejectsUnboundedNumbers(t *testing.T) {
	for _, number := range []string{"1e3", strings.Repeat("9", 65)} {
		t.Run(number, func(t *testing.T) {
			ctx, scope := WithCredentialScope(context.Background())
			field := ReplyField{Pointer: "/n"}
			fields, _, ok := retainDecisionFields([]byte(`{"n":`+number+`}`), []ReplyField{field})
			if !ok {
				t.Fatal("receipt retention failed")
			}
			receipt := DecisionEvidence{state: &decisionEvidenceState{scope: scope, publication: &decisionPublication{accepted: true}, fields: fields}}
			if _, err := SelectSource(ctx, receipt, field); err == nil {
				t.Fatal("accepted unbounded number")
			}
		})
	}
}

func TestSelectSourceArrayLength(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	field := ReplyField{Pointer: "/items", ArrayLength: true}
	fields, _, ok := retainDecisionFields([]byte(`{"items":[1,2,3]}`), []ReplyField{field})
	if !ok {
		t.Fatal("retain failed")
	}
	receipt := DecisionEvidence{state: &decisionEvidenceState{scope: scope, route: "read", request: DecisionRequest{URL: "https://example.test/read"}, routes: map[DecisionRouteID]DecisionRoute{"read": {}}, publication: &decisionPublication{accepted: true}, fields: fields}}
	source, err := SelectSource(ctx, receipt, field)
	if err != nil {
		t.Fatal(err)
	}
	slot := SourceSlot{Slot: RequestSlot{Kind: JSONValue, Name: "/length"}, Inputs: []SourceInput{{Read: DecisionRead{Route: "read", URL: "https://example.test/read"}, Receipt: receipt.ID(), Field: field}}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil || binding.Value() != "3" {
		t.Fatalf("value=%q err=%v", binding.Value(), err)
	}
}

func TestSourceHandoffRejectsMixedIdentities(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	first, input1 := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/one", "/v", `{"v":"one"}`)
	second, input2 := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/two", "/v", `{"v":"two"}`)
	first.state.receipt.identity.Principal.UserID = "first"
	second.state.receipt.identity.Principal.UserID = "second"
	var slots []SourceSlot
	var bindings []SourceBinding
	for _, entry := range []struct {
		name   string
		source Source
		input  SourceInput
	}{{"a", first, input1}, {"b", second, input2}} {
		slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: entry.name}, Inputs: []SourceInput{entry.input}}
		binding, err := BindSource(ctx, slot, []Source{entry.source}, func(values []string) (string, error) { return values[0], nil })
		if err != nil {
			t.Fatal(err)
		}
		slots = append(slots, slot)
		bindings = append(bindings, binding)
	}
	actual, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/?a=one&b=two", nil)
	if decisionSourceHandoff(scope, &DecisionRequest{SourceSlots: slots, Sources: bindings}, actual, nil, "", VerifiedIdentity{}) {
		t.Fatal("accepted mixed identities")
	}
}

func TestSourceRejectsUndeclaredOpenField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"known":"yes","extension":"hidden"}`)
	}))
	defer server.Close()
	ctx, _ := WithCredentialScope(context.Background())
	client := New(Config{DecisionRoutes: map[DecisionRouteID]DecisionRoute{"read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	field := ReplyField{Pointer: "/extension"}
	req := Request{URL: server.URL, SkipAuth: true, Decision: &DecisionRequest{Route: "read", Method: http.MethodGet, URL: server.URL, ReplyFields: []ReplyField{field}, Schema: jsonresponse.ExactSchema{Required: []string{"known"}, Open: true}}}
	var out struct {
		Known string `json:"known"`
	}
	receipt, err := client.DoDecisionJSON(ctx, req, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SelectSource(ctx, receipt, field); err == nil {
		t.Fatal("selected undeclared field")
	}
}

func TestSourceHandoffRejectsDifferentConsumerProject(t *testing.T) {
	ctx, scope := WithCredentialScope(context.Background())
	source, input := sourceFixture(t, ctx, DecisionRoute{}, "https://example.test/read", "/name", `{"name":"alpha"}`)
	source.state.receipt.credential = "bearer"
	source.state.receipt.identity = VerifiedIdentity{Principal: Principal{UserID: "user", AccountID: 1}, Project: ProjectScope{Product: routes.ProductVServer, Region: "han-1", ID: "project-a"}}
	slot := SourceSlot{Slot: RequestSlot{Kind: QueryValue, Name: "id"}, Inputs: []SourceInput{input}}
	binding, err := BindSource(ctx, slot, []Source{source}, func(values []string) (string, error) { return values[0], nil })
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/?id=alpha", nil)
	req := Request{Decision: &DecisionRequest{Target: DecisionTarget{Project: ProjectScope{Product: routes.ProductVServer, Region: "han-1", ID: "project-b"}}, SourceSlots: []SourceSlot{slot}, Sources: []SourceBinding{binding}}, decisionVerified: VerifiedIdentity{Principal: source.state.receipt.identity.Principal, Project: ProjectScope{Product: routes.ProductVServer, Region: "han-1", ID: "project-b"}}}
	if release, err := req.authorizeCredential(ctx, "bearer", actual, nil); err == nil {
		release()
		t.Fatal("accepted source from another project")
	}
	req.Decision.Target.Project = source.state.receipt.identity.Project
	req.decisionVerified = source.state.receipt.identity
	release, err := req.authorizeCredential(ctx, "bearer", actual, nil)
	if err != nil {
		t.Fatalf("rejected source from same project: %v", err)
	}
	release()
	_ = scope
}
