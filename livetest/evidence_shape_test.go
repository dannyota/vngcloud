package livetest_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

const (
	evidenceMaxBody   = 1 << 20
	evidenceMaxDepth  = 8
	evidenceMaxKeys   = 64
	evidenceRedacted  = "<redacted>"
	evidenceKeyMasked = "<key>"
)

var (
	evidenceUUIDPart  = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	evidenceUUIDShape = regexp.MustCompile(`^(.*-)?` + evidenceUUIDPart + `$`)
	evidenceUUIDAny   = regexp.MustCompile(`(?i)` + evidenceUUIDPart)
	evidenceHexRun    = regexp.MustCompile(`(?i)[0-9a-f]{12,}`)
	evidenceDigit     = regexp.MustCompile(`[0-9]`)
	evidenceKeyName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,47}$`)
	evidenceEnumText  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
	evidenceMediaType = regexp.MustCompile(`^[a-z0-9.+-]+/[a-z0-9.+-]+(; ?charset=[A-Za-z0-9_-]+)?$`)
)

type evidenceRoute struct {
	Label       string
	Template    string
	URL         string
	IDShape     string
	Probes      []string
	Speculative bool
}

type evidenceResult struct {
	Route       evidenceRoute
	Status      int
	ContentType string
	BodyBucket  string
	Shape       string
	Reflects    bool
	Note        string
}

type evidenceDoer interface {
	DoRaw(ctx context.Context, req transport.Request) (int, string, []byte, error)
}

func evidenceBucket(n int) string {
	switch {
	case n <= 0:
		return "0"
	case n <= 64:
		return "1-64"
	case n <= 256:
		return "65-256"
	case n <= 1024:
		return "257-1024"
	case n <= 4096:
		return "1025-4096"
	case n <= 16384:
		return "4097-16384"
	default:
		return ">16384"
	}
}

func evidenceContentType(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "none"
	}
	if evidenceMediaType.MatchString(value) {
		return value
	}
	return "other"
}

func evidenceRandomID(real, fallbackPrefix string) (string, string) {
	prefix := fallbackPrefix
	if match := evidenceUUIDShape.FindStringSubmatch(strings.ToLower(real)); match != nil {
		prefix = match[1]
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("evidence: random source unavailable")
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	text := hex.EncodeToString(raw[:])
	return prefix + text[0:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:], prefix + "<uuid>"
}

func evidenceCores(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id == "" {
			continue
		}
		out = append(out, id)
		if match := evidenceUUIDAny.FindString(id); match != "" && match != id {
			out = append(out, match)
		}
	}
	return out
}

func evidenceContains(haystack string, needles []string) bool {
	lower := strings.ToLower(haystack)
	for _, needle := range needles {
		if needle != "" && strings.Contains(lower, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

func evidenceLeaks(credentials []string, values ...string) bool {
	var wire []string
	for _, credential := range credentials {
		if trimmed := strings.TrimRight(credential, " \t"); trimmed != "" && trimmed != credential {
			wire = append(wire, trimmed)
		}
	}
	return core.ContainsCredential(credentials, values...) || core.ContainsCredential(wire, values...)
}

type evidenceWalker struct {
	credentials []string
	known       []string
	leaked      bool
}

func (w *evidenceWalker) safeText(text string) bool {
	if evidenceLeaks(w.credentials, text) {
		w.leaked = true
		return false
	}
	return !evidenceContains(text, w.known) && !evidenceUUIDAny.MatchString(text) && !evidenceHexRun.MatchString(text)
}

func (w *evidenceWalker) key(name string, index int) string {
	if evidenceLeaks(w.credentials, name) {
		w.leaked = true
	}
	if evidenceKeyName.MatchString(name) && w.safeText(name) {
		return name
	}
	return fmt.Sprintf("%s%d", evidenceKeyMasked, index)
}

func evidenceInteger(number json.Number) (string, bool) {
	text := number.String()
	if len(text) == 0 || len(text) > 6 {
		return "", false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return text, true
}

func (w *evidenceWalker) scalar(key string, value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if key == "success" {
			return fmt.Sprintf("bool=%t", typed)
		}
		return "bool"
	case json.Number:
		if text, ok := evidenceInteger(typed); ok && (key == "code" || key == "errorCode" || key == "status") {
			return "number=" + text
		}
		return "number"
	case string:
		if evidenceLeaks(w.credentials, typed) {
			w.leaked = true
			return "string"
		}
		switch key {
		case "code", "errorCode", "status":
			if evidenceEnumText.MatchString(typed) && w.safeText(typed) {
				return "string=" + typed
			}
			return "string=" + evidenceRedacted
		case "message":
			if len(typed) <= 80 && !evidenceDigit.MatchString(typed) && !strings.ContainsAny(typed, "@/\\") && w.safeText(typed) {
				return "string=" + typed
			}
			return "string=" + evidenceRedacted
		}
		return "string"
	default:
		return "unknown"
	}
}

func (w *evidenceWalker) shape(key string, value any, depth int) any {
	switch typed := value.(type) {
	case map[string]any:
		if depth >= evidenceMaxDepth {
			return "object"
		}
		names := make([]string, 0, len(typed))
		for name := range typed {
			names = append(names, name)
		}
		sort.Strings(names)
		out := make(map[string]any, len(names))
		for index, name := range names {
			if index >= evidenceMaxKeys {
				out["@truncated"] = len(names) - evidenceMaxKeys
				break
			}
			out[w.key(name, index)] = w.shape(name, typed[name], depth+1)
		}
		return out
	case []any:
		out := map[string]any{"@array": evidenceBucket(len(typed))}
		if len(typed) > 0 && depth < evidenceMaxDepth {
			out["@item"] = w.shape(key, typed[0], depth+1)
		}
		return out
	default:
		return w.scalar(key, value)
	}
}

func evidenceShape(body []byte, credentials, known []string) (shape string, leaked bool) {
	if len(body) == 0 {
		return "empty", false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "not-json", evidenceLeaks(credentials, string(body))
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "not-json", evidenceLeaks(credentials, string(body))
	}
	walker := &evidenceWalker{credentials: credentials, known: known}
	var rendered bytes.Buffer
	encoder := json.NewEncoder(&rendered)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(walker.shape("", value, 0)); err != nil {
		return "unrenderable", walker.leaked
	}
	text := strings.TrimSpace(rendered.String())
	return text, walker.leaked || evidenceLeaks(credentials, text)
}

func probeEvidence(ctx context.Context, doer evidenceDoer, route evidenceRoute, credentials func() ([]string, error), known []string) evidenceResult {
	result := evidenceResult{Route: route}
	var sent []string
	defer func() { clear(sent) }()
	status, contentType, body, err := doer.DoRaw(ctx, transport.Request{
		Operation:          "livetest.Evidence404",
		Method:             http.MethodGet,
		URL:                route.URL,
		Once:               true,
		NoRedirect:         true,
		NoCookies:          true,
		Sensitive:          true,
		KeepObservedStatus: true,
		MaxBody:            evidenceMaxBody,
		SentCredentials:    &sent,
		WithholdMessage:    "evidence response withheld",
	})
	defer clear(body)
	if err != nil {
		result.Note = "request failed"
		return result
	}
	snapshot, err := credentials()
	if err != nil {
		result.Note = "aborted: credential snapshot unavailable"
		return result
	}
	all := slices.Concat(snapshot, sent)
	text := string(body)
	if evidenceLeaks(all, text, contentType) {
		result.Note = "aborted: credential match"
		return result
	}
	allKnown := slices.Concat(known, evidenceCores(route.Probes))
	shape, leaked := evidenceShape(body, all, allKnown)
	if leaked {
		result.Note = "aborted: credential match"
		return result
	}
	result.Status = status
	result.ContentType = evidenceContentType(contentType)
	result.BodyBucket = evidenceBucket(len(body))
	result.Shape = shape
	result.Reflects = evidenceContains(text, evidenceCores(route.Probes))
	return result
}

func (r evidenceResult) String() string {
	var out strings.Builder
	fmt.Fprintf(&out, "## %s\n", r.Route.Label)
	fmt.Fprintf(&out, "route: GET %s\n", r.Route.Template)
	if r.Route.IDShape != "" {
		fmt.Fprintf(&out, "probe-id-shape: %s\n", r.Route.IDShape)
	}
	if r.Route.Speculative {
		out.WriteString("speculative: no SDK or design route; a 404 or 405 says nothing about absence\n")
	}
	if r.Note != "" {
		fmt.Fprintf(&out, "note: %s\n", r.Note)
		return out.String()
	}
	fmt.Fprintf(&out, "status: %d\n", r.Status)
	fmt.Fprintf(&out, "content-type: %s\n", r.ContentType)
	fmt.Fprintf(&out, "body-bytes: %s\n", r.BodyBucket)
	fmt.Fprintf(&out, "reflects-probe-id: %t\n", r.Reflects)
	fmt.Fprintf(&out, "shape: %s\n", r.Shape)
	return out.String()
}

func evidenceOutputPath(raw string) (string, error) {
	if raw == "" || !filepath.IsAbs(raw) {
		return "", errors.New("VNGCLOUD_EVIDENCE_OUT must be an absolute path")
	}
	path := filepath.Clean(raw)
	dir := filepath.Dir(path)
	info, err := os.Lstat(dir) //nolint:gosec // the owner sets VNGCLOUD_EVIDENCE_OUT; only a 0700 directory is accepted
	if err != nil {
		return "", errors.New("evidence directory is not readable")
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		return "", errors.New("evidence directory must be a real directory with mode 0700")
	}
	return path, nil
}

func TestEvidenceShapeDropsValuesOutsideAllowlist(t *testing.T) {
	const secret = "tok-secret-value-1"
	probe := "ins-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	body := `{"code":"NOT_FOUND","errorCode":"E_MISSING","success":false,"status":404,` +
		`"message":"Cannot get server","detail":"private text","owner":{"email":"a@b.c","status":"ACTIVE","count":42},` +
		`"items":[{"name":"hidden","code":7}],"` + probe + `":"keyed by id"}`
	shape, leaked := evidenceShape([]byte(body), []string{secret}, evidenceCores([]string{probe}))
	if leaked {
		t.Fatal("unexpected leak")
	}
	for _, want := range []string{`"code":"string=NOT_FOUND"`, `"errorCode":"string=E_MISSING"`, `"success":"bool=false"`, `"status":"number=404"`, `"message":"string=Cannot get server"`, `"detail":"string"`, `"email":"string"`, `"count":"number"`, `"@array":"1-64"`, `"status":"string=ACTIVE"`, `"code":"number=7"`} {
		if !strings.Contains(shape, want) {
			t.Fatalf("shape missing %s: %s", want, shape)
		}
	}
	for _, banned := range []string{"private text", "a@b.c", "hidden", "keyed by id", probe, "42"} {
		if strings.Contains(shape, banned) {
			t.Fatalf("shape leaked %q: %s", banned, shape)
		}
	}
	if !strings.Contains(shape, evidenceKeyMasked) {
		t.Fatalf("id-like key not masked: %s", shape)
	}
}

func TestEvidenceShapeRedactsMessagesWithDigitsAndIDs(t *testing.T) {
	probe := "vol-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	for _, message := range []string{
		"Cannot get volume with id " + probe,
		"Not found 12",
		"see https://example.test/x",
		strings.Repeat("a", 81),
		"Route Table with uuid abcdef0123456789 missing",
		"real project-id here",
	} {
		known := evidenceCores([]string{probe})
		if strings.Contains(message, "project-id") {
			known = append(known, "project-id")
		}
		encoded, err := json.Marshal(map[string]string{"message": message})
		if err != nil {
			t.Fatal(err)
		}
		shape, _ := evidenceShape(encoded, nil, known)
		if shape != `{"message":"string=`+evidenceRedacted+`"}` {
			t.Fatalf("message %q not redacted: %s", message, shape)
		}
	}
	shape, _ := evidenceShape([]byte(`{"message":"Not found synthetic quota"}`), nil, nil)
	if shape != `{"message":"string=Not found synthetic quota"}` {
		t.Fatalf("plain message dropped: %s", shape)
	}
}

func TestEvidenceShapeFlagsCredentialMatches(t *testing.T) {
	const secret = "tok-secret-value-1"
	for _, body := range []string{
		`{"message":"bad ` + secret + `"}`,
		`{"` + secret + `":1}`,
		`{"data":["` + secret + `"]}`,
		`{"detail":"` + secret + `"}`,
	} {
		if _, leaked := evidenceShape([]byte(body), []string{secret}, nil); !leaked {
			t.Fatalf("credential not flagged in %s", body)
		}
	}
	if _, leaked := evidenceShape([]byte("not json "+secret), []string{secret}, nil); !leaked {
		t.Fatal("credential in non-JSON body not flagged")
	}
}

func TestEvidenceShapeBoundsDepthAndKeys(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20)
	if shape, _ := evidenceShape([]byte(deep), nil, nil); !strings.Contains(shape, `"object"`) {
		t.Fatalf("depth not bounded: %s", shape)
	}
	var wide strings.Builder
	wide.WriteString("{")
	for i := range evidenceMaxKeys + 5 {
		if i > 0 {
			wide.WriteString(",")
		}
		fmt.Fprintf(&wide, `"k%03d":1`, i)
	}
	wide.WriteString("}")
	shape, _ := evidenceShape([]byte(wide.String()), nil, nil)
	if !strings.Contains(shape, `"@truncated":5`) {
		t.Fatalf("keys not bounded: %s", shape)
	}
	for _, body := range []string{"", "plain", `{"a":1} {"b":2}`} {
		if got, _ := evidenceShape([]byte(body), nil, nil); got != "empty" && got != "not-json" {
			t.Fatalf("body %q gave %s", body, got)
		}
	}
}

func TestEvidenceRandomIDFollowsRealShape(t *testing.T) {
	id, shape := evidenceRandomID("vol-11111111-2222-4333-8444-555555555555", "x-")
	if !strings.HasPrefix(id, "vol-") || shape != "vol-<uuid>" || len(id) != len("vol-")+36 {
		t.Fatalf("unexpected id shape %q %q", id, shape)
	}
	id, shape = evidenceRandomID("11111111-2222-4333-8444-555555555555", "x-")
	if shape != "<uuid>" || len(id) != 36 {
		t.Fatalf("unexpected bare id %q %q", id, shape)
	}
	id, shape = evidenceRandomID("opaque", "ins-")
	if shape != "ins-<uuid>" || !strings.HasPrefix(id, "ins-") {
		t.Fatalf("unexpected fallback %q %q", id, shape)
	}
	other, _ := evidenceRandomID("", "ins-")
	if other == id {
		t.Fatal("ids repeat")
	}
}

func TestEvidenceOutputPathRequiresPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	want := filepath.Join(dir, "out.txt")
	if got, err := evidenceOutputPath(want); err != nil || got != want {
		t.Fatalf("private directory refused: %v", err)
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	if _, err := evidenceOutputPath(filepath.Join(dir, "out.txt")); err == nil {
		t.Fatal("group-readable directory accepted")
	}
	for _, raw := range []string{"", "relative/out.txt"} {
		if _, err := evidenceOutputPath(raw); err == nil {
			t.Fatalf("path %q accepted", raw)
		}
	}
}

func TestEvidenceProbeThroughHTTPTest(t *testing.T) {
	const secret = "tok-secret-value-1"
	probe := "ins-6f1c2b7e-0d4a-4a55-9c3e-2b7a1e5d9f10"
	var methods []string
	var auth []string
	handler := func(body string, status int) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			methods = append(methods, r.Method)
			auth = append(auth, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		})
	}
	credentials := func() ([]string, error) { return []string{secret}, nil }
	route := func(url string) evidenceRoute {
		return evidenceRoute{Label: "test.get", Template: "servers/{id}", URL: url + "servers/" + probe, IDShape: "ins-<uuid>", Probes: []string{probe}}
	}

	t.Run("drops values outside the allowlist", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler(`{"code":"NotFound","message":"Cannot get server `+probe+`","data":{"name":"private","status":"DELETED"}}`, http.StatusNotFound))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials, []string{"project-1"})
		text := result.String()
		if result.Status != http.StatusNotFound || result.ContentType != "application/json" || !result.Reflects {
			t.Fatalf("unexpected result: %s", text)
		}
		for _, banned := range []string{"private", probe} {
			if strings.Contains(text, banned) {
				t.Fatalf("output leaked %q: %s", banned, text)
			}
		}
		for _, want := range []string{`"code":"string=NotFound"`, `"message":"string=` + evidenceRedacted + `"`, `"status":"string=DELETED"`, "reflects-probe-id: true"} {
			if !strings.Contains(text, want) {
				t.Fatalf("output missing %s: %s", want, text)
			}
		}
		if len(methods) != 1 || methods[0] != http.MethodGet {
			t.Fatalf("methods = %v", methods)
		}
	})

	t.Run("runs inside a credential scope", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler(`{"code":"NotFound"}`, http.StatusNotFound))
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
		result := probeEvidence(scopeCtx, client, route(client.Endpoint("vserver")), snapshot, nil)
		if result.Status != http.StatusNotFound || result.Note != "" {
			t.Fatalf("scoped probe failed: %s", result.String())
		}
	})

	t.Run("aborts on a credential match", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler(`{"message":"echo `+secret+`"}`, http.StatusBadRequest))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials, nil)
		text := result.String()
		if result.Note != "aborted: credential match" || result.Status != 0 || strings.Contains(text, secret) || strings.Contains(text, "status:") {
			t.Fatalf("credential match not aborted: %s", text)
		}
	})

	t.Run("aborts when the snapshot is unavailable", func(t *testing.T) {
		client := testutil.NewCoreClient(t, handler(`{}`, http.StatusOK))
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), func() ([]string, error) { return nil, transport.ErrCredentialLimit }, nil)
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
		result := probeEvidence(context.Background(), client, route(client.Endpoint("vserver")), credentials, nil)
		if requests != 1 {
			t.Fatalf("redirect followed: %d requests, %s", requests, result.String())
		}
	})
}
