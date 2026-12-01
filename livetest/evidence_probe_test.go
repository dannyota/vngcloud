package livetest_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

const evidenceSecret = "tok-secret-value-1"

func TestEvidenceShapePrintsOnlyDeclaredKeysAndLiterals(t *testing.T) {
	allow := evidenceAllow{Keys: []string{"errors", "fieldError"}, Literals: map[string][]string{"code": {"404"}, "success": {"false"}}}
	body := `{"code":404,"success":false,"message":"Owner is Alice","errors":[{"fieldError":null,"email":"a@b.c","count":42}],"extra":{"note":"x"}}`
	shaped := evidenceShape([]byte(body), []string{evidenceSecret}, allow)
	if shaped.Leaked {
		t.Fatal("unexpected leak")
	}
	for _, want := range []string{`"code":"number=404"`, `"success":"bool=false"`, `"errors":{"@array":"1-64"`, `"fieldError":"null"`} {
		if !strings.Contains(shaped.Shape, want) {
			t.Fatalf("shape missing %s: %s", want, shaped.Shape)
		}
	}
	for _, banned := range []string{"Alice", "a@b.c", "42", "email", "count", "extra", "note", `"message"`} {
		if strings.Contains(shaped.Shape, banned) {
			t.Fatalf("shape leaked %q: %s", banned, shaped.Shape)
		}
	}
	if !strings.Contains(shaped.Shape, "<key") {
		t.Fatalf("unknown keys not masked: %s", shaped.Shape)
	}
}

func TestEvidenceShapeKeepsAccountDataOut(t *testing.T) {
	allow := evidenceAllow{Literals: map[string][]string{"code": {"404"}}}
	shaped := evidenceShape([]byte(`{"code":123456,"message":"Owner is Alice"}`), nil, allow)
	if shaped.Shape != `{"<key1>":"string","code":"number"}` {
		t.Fatalf("account data not dropped: %s", shaped.Shape)
	}
	if strings.Contains(shaped.Shape, "123456") || strings.Contains(shaped.Shape, "Alice") {
		t.Fatal("value printed")
	}
	shaped = evidenceShape([]byte(`{"code":"404","message":"not_found"}`), nil, evidenceAllow{Literals: map[string][]string{"code": {"404"}, "message": {"not_found"}}})
	if shaped.Shape != `{"code":"string=404","message":"string=not_found"}` {
		t.Fatalf("declared literals dropped: %s", shaped.Shape)
	}
	shaped = evidenceShape([]byte(`{"code":405,"message":"not_found "}`), nil, evidenceAllow{Literals: map[string][]string{"code": {"404"}, "message": {"not_found"}}})
	if shaped.Shape != `{"code":"number","message":"string"}` {
		t.Fatalf("near-miss literal printed: %s", shaped.Shape)
	}
}

func TestEvidenceShapeMasksKeysNamedAfterIDs(t *testing.T) {
	shaped := evidenceShape([]byte(`{"ins-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10":{"message":"x"}}`), nil, evidenceAllow{Keys: []string{"message"}})
	if strings.Contains(shaped.Shape, "ins-") || !strings.Contains(shaped.Shape, `"<key0>":{"message":"string"}`) {
		t.Fatalf("id key printed: %s", shaped.Shape)
	}
}

func TestEvidenceShapeFlagsCredentialMatches(t *testing.T) {
	allow := evidenceAllow{Keys: []string{"message"}}
	for _, body := range []string{
		`{"message":"bad ` + evidenceSecret + `"}`,
		`{"` + evidenceSecret + `":1}`,
		`{"data":["` + evidenceSecret + `"]}`,
		"not json " + evidenceSecret,
	} {
		if !evidenceShape([]byte(body), []string{evidenceSecret}, allow).Leaked {
			t.Fatalf("credential not flagged in %s", body)
		}
	}
}

func TestEvidenceShapeRefusesDuplicatesDepthAndBadJSON(t *testing.T) {
	allow := evidenceAllow{Keys: []string{"message"}}
	cases := map[string]string{
		`{"message":"a","message":"b"}`:                   "refused: duplicate key",
		`{"a":{"b":1,"b":2}}`:                             "refused: duplicate key",
		strings.Repeat(`[`, 70) + strings.Repeat(`]`, 70): "refused: too deep",
		"":                "empty",
		"plain":           "not-json",
		`{"a":1} {"b":2}`: "not-json",
	}
	for body, want := range cases {
		if got := evidenceShape([]byte(body), nil, allow).Shape; got != want {
			t.Fatalf("body %.30q gave %s, want %s", body, got, want)
		}
	}
	deep := strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20)
	if shape := evidenceShape([]byte(deep), nil, allow).Shape; !strings.Contains(shape, `"object"`) {
		t.Fatalf("depth not bounded: %s", shape)
	}
}

func TestEvidenceTokenMatchesWholeTargetIDOnly(t *testing.T) {
	const target = "ins-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	const parent = "6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	cases := []struct {
		message string
		want    bool
	}{
		{"Cannot get server with id " + target, true},
		{"Cannot get server with id " + strings.ToUpper(target) + ".", true},
		{"server '" + target + "' not found", true},
		{"parent " + parent + " missing", false},
		{"x" + target, false},
		{target + "y", false},
		{"no id here", false},
	}
	for _, tc := range cases {
		if got := evidenceTokenIn([]string{tc.message}, target); got != tc.want {
			t.Fatalf("%q = %t, want %t", tc.message, got, tc.want)
		}
	}
	if evidenceTokenIn([]string{target}, "") {
		t.Fatal("empty target matched")
	}
}

func TestEvidenceContentTypeIsAFixedSet(t *testing.T) {
	for raw, want := range map[string]string{
		"": "none", "application/json": "json", "Application/JSON": "json", "application/json; charset=UTF-8": "json-utf8",
		"application/json;charset=utf-8": "json-utf8", "text/html": "other", "application/json; charset=latin-1": "other",
		"application/x-secret-" + evidenceSecret: "other",
	} {
		if got := evidenceContentType(raw); got != want {
			t.Fatalf("%q = %s, want %s", raw, got, want)
		}
	}
}

func TestEvidenceRandomIDRecordsPrefixSourceOnly(t *testing.T) {
	id, source := evidenceRandomID("vol-11111111-2222-4333-8444-555555555555", "x-")
	if !strings.HasPrefix(id, "vol-") || source != "copied" || len(id) != len("vol-")+36 {
		t.Fatalf("unexpected copied id %q %q", id, source)
	}
	id, source = evidenceRandomID("11111111-2222-4333-8444-555555555555", "x-")
	if source != "copied" || len(id) != 36 {
		t.Fatalf("unexpected bare id %q %q", id, source)
	}
	id, source = evidenceRandomID("opaque", "ins-")
	if source != "fallback" || !strings.HasPrefix(id, "ins-") {
		t.Fatalf("unexpected fallback %q %q", id, source)
	}
	other, _ := evidenceRandomID("", "ins-")
	if other == id {
		t.Fatal("ids repeat")
	}
	out := evidenceResult{Route: evidenceRoute{Label: "l", Template: "t", Prefix: "copied"}, Status: 404, ContentType: "json", BodyBucket: "1-64", Shape: "{}"}.String()
	if !strings.Contains(out, "probe-id-prefix: copied") || strings.Contains(out, "vol-") {
		t.Fatalf("prefix printed: %s", out)
	}
}

func TestEvidenceProbeThroughHTTPTest(t *testing.T) {
	const target = "ins-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	var methods []string
	handler := func(contentType, body string, status int) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			methods = append(methods, r.Method)
			if contentType != "" {
				w.Header().Set("Content-Type", contentType)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		})
	}
	credentials := func() ([]string, error) { return []string{evidenceSecret}, nil }
	route := func(url string) evidenceRoute {
		return evidenceRoute{Label: "test.get", Template: "servers/{id}", URL: url + "servers/" + target, Prefix: "copied", TargetID: target, Probes: []string{target},
			Allow: evidenceAllow{Literals: map[string][]string{"code": {"NotFound"}, "status": {"DELETED"}}}}
	}

	t.Run("prints declared values and records target tokens", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/json; charset=UTF-8", `{"code":"NotFound","message":"Cannot get server `+target+`","data":{"name":"private","status":"DELETED"}}`, http.StatusNotFound))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials)
		text := result.String()
		if result.Status != http.StatusNotFound || result.ContentType != "json-utf8" || !result.TargetInBody || !result.TargetInMessage {
			t.Fatalf("unexpected result: %s", text)
		}
		for _, banned := range []string{"private", target, "Cannot get server"} {
			if strings.Contains(text, banned) {
				t.Fatalf("output leaked %q: %s", banned, text)
			}
		}
		for _, want := range []string{`"code":"string=NotFound"`, `"status":"string=DELETED"`, "target-id-token-in-message: true", "target-id-in-body: true"} {
			if !strings.Contains(text, want) {
				t.Fatalf("output missing %s: %s", want, text)
			}
		}
		if len(methods) != 1 || methods[0] != http.MethodGet {
			t.Fatalf("methods = %v", methods)
		}
	})

	t.Run("body mention outside message is not a message token", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/json", `{"detail":"`+target+`","message":"gone"}`, http.StatusNotFound))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials)
		if !result.TargetInBody || result.TargetInMessage {
			t.Fatalf("unexpected reflection: %s", result.String())
		}
	})

	t.Run("runs inside a credential scope", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/json", `{"code":"NotFound"}`, http.StatusNotFound))
		scopeCtx, scope := transport.WithCredentialScope(context.Background())
		snapshot := func() ([]string, error) {
			var values []string
			var failure error
			scope.WithFinalSnapshot(func(observed, redactions []string, _ bool, err error) {
				values = append(append(values, observed...), redactions...)
				failure = err
			})
			return values, failure
		}
		result := probeEvidence(scopeCtx, client, route(client.Endpoint("vserver")), snapshot)
		if result.Status != http.StatusNotFound || result.Note != "" {
			t.Fatalf("scoped probe failed: %s", result.String())
		}
	})

	t.Run("aborts on a credential match", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/json", `{"message":"echo `+evidenceSecret+`"}`, http.StatusBadRequest))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials)
		text := result.String()
		if result.Note != "aborted: credential match" || result.Status != 0 || strings.Contains(text, evidenceSecret) || strings.Contains(text, "status:") {
			t.Fatalf("credential match not aborted: %s", text)
		}
	})

	t.Run("aborts on a credential in the content type", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/x-"+evidenceSecret, `{}`, http.StatusOK))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials)
		if result.Note != "aborted: credential match" || strings.Contains(result.String(), evidenceSecret) {
			t.Fatalf("content type leak not aborted: %s", result.String())
		}
	})

	t.Run("aborts when the snapshot is unavailable", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler("application/json", `{}`, http.StatusOK))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), func() ([]string, error) { return nil, transport.ErrCredentialLimit })
		if result.Note == "" || result.Status != 0 {
			t.Fatalf("unavailable snapshot not aborted: %s", result.String())
		}
	})

	t.Run("never follows redirects", func(t *testing.T) {
		requests := 0
		client := testutil.NewCoreClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials)
		if requests != 1 {
			t.Fatalf("redirect followed: %d requests, %s", requests, result.String())
		}
	})
}
