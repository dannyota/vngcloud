package livetest_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
)

const (
	evidenceMaxBody  = 1 << 20
	evidenceMaxDepth = 8
	evidenceMaxScan  = 64
	evidenceMaxKeys  = 64
	evidencePrefixOK = "copied"
	evidencePrefixNo = "fallback"
)

var (
	evidenceUUIDPart  = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	evidenceUUIDShape = regexp.MustCompile(`^(.*-)?` + evidenceUUIDPart + `$`)
)

type evidenceAllow struct {
	Keys     []string
	Literals map[string][]string
}

func (a evidenceAllow) keyAllowed(key string) bool {
	if slices.Contains(a.Keys, key) {
		return true
	}
	_, ok := a.Literals[key]
	return ok
}

func (a evidenceAllow) literalAllowed(key, text string) bool {
	return slices.Contains(a.Literals[key], text)
}

type evidenceRoute struct {
	Label       string
	Template    string
	URL         string
	Prefix      string
	TargetID    string
	Probes      []string
	Speculative bool
	Allow       evidenceAllow
}

type evidenceResult struct {
	Route           evidenceRoute
	Status          int
	ContentType     string
	BodyBucket      string
	Shape           string
	TargetInBody    bool
	TargetInMessage bool
	Note            string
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
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), " ", "")) {
	case "":
		return "none"
	case "application/json":
		return "json"
	case "application/json;charset=utf-8":
		return "json-utf8"
	default:
		return "other"
	}
}

func evidenceRandomID(real, fallbackPrefix string) (id, prefix string) {
	prefix = evidencePrefixNo
	text := fallbackPrefix
	if match := evidenceUUIDShape.FindStringSubmatch(strings.ToLower(real)); match != nil {
		prefix = evidencePrefixOK
		text = match[1]
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("evidence: random source unavailable")
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	hexed := hex.EncodeToString(raw[:])
	return text + hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:], prefix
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

func evidenceTokenIn(messages []string, id string) bool {
	if id == "" {
		return false
	}
	for _, message := range messages {
		tokens := strings.FieldsFunc(message, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
		})
		for _, token := range tokens {
			if strings.EqualFold(token, id) {
				return true
			}
		}
	}
	return false
}

func evidenceNesting(body []byte) int {
	depth, deepest := 0, 0
	inString, escaped := false, false
	for _, b := range body {
		switch {
		case inString && escaped:
			escaped = false
		case inString && b == '\\':
			escaped = true
		case inString && b == '"':
			inString = false
		case inString:
		case b == '"':
			inString = true
		case b == '{' || b == '[':
			depth++
			deepest = max(deepest, depth)
		case b == '}' || b == ']':
			depth--
		}
	}
	return deepest
}

type evidenceWalker struct {
	credentials []string
	allow       evidenceAllow
	leaked      bool
	messages    []string
}

func (w *evidenceWalker) key(name string, index int) string {
	if evidenceLeaks(w.credentials, name) {
		w.leaked = true
		return fmt.Sprintf("<key%d>", index)
	}
	if w.allow.keyAllowed(name) {
		return name
	}
	return fmt.Sprintf("<key%d>", index)
}

func (w *evidenceWalker) scalar(key string, value any) string {
	var kind, text string
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		kind, text = "bool", strconv.FormatBool(typed)
	case json.Number:
		kind, text = "number", typed.String()
	case string:
		kind, text = "string", typed
		if evidenceLeaks(w.credentials, typed) {
			w.leaked = true
			return kind
		}
		if key == "message" {
			w.messages = append(w.messages, typed)
		}
	default:
		return "unknown"
	}
	if w.allow.literalAllowed(key, text) {
		return kind + "=" + text
	}
	return kind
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

type evidenceShaped struct {
	Shape    string
	Messages []string
	Leaked   bool
}

func evidenceShape(body []byte, credentials []string, allow evidenceAllow) evidenceShaped {
	if len(body) == 0 {
		return evidenceShaped{Shape: "empty"}
	}
	leaked := evidenceLeaks(credentials, string(body))
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return evidenceShaped{Shape: "not-json", Leaked: leaked}
	}
	if _, err := decoder.Token(); err != io.EOF {
		return evidenceShaped{Shape: "not-json", Leaked: leaked}
	}
	if evidenceNesting(body) > evidenceMaxScan {
		return evidenceShaped{Shape: "refused: too deep", Leaked: leaked}
	}
	if jsonresponse.Validate(body) != nil {
		return evidenceShaped{Shape: "refused: duplicate key", Leaked: leaked}
	}
	walker := &evidenceWalker{credentials: credentials, allow: allow}
	var rendered bytes.Buffer
	encoder := json.NewEncoder(&rendered)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(walker.shape("", value, 0)); err != nil {
		return evidenceShaped{Shape: "unrenderable", Leaked: leaked || walker.leaked}
	}
	text := strings.TrimSpace(rendered.String())
	return evidenceShaped{Shape: text, Messages: walker.messages, Leaked: leaked || walker.leaked || evidenceLeaks(credentials, text)}
}

func probeEvidence(ctx context.Context, doer evidenceDoer, route evidenceRoute, credentials func() ([]string, error)) evidenceResult {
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
	if evidenceLeaks(all, contentType) {
		result.Note = "aborted: credential match"
		return result
	}
	shaped := evidenceShape(body, all, route.Allow)
	if shaped.Leaked {
		result.Note = "aborted: credential match"
		return result
	}
	result.Status = status
	result.ContentType = evidenceContentType(contentType)
	result.BodyBucket = evidenceBucket(len(body))
	result.Shape = shaped.Shape
	result.TargetInBody = evidenceContains(string(body), []string{route.TargetID})
	result.TargetInMessage = evidenceTokenIn(shaped.Messages, route.TargetID)
	return result
}

func (r evidenceResult) String() string {
	var out strings.Builder
	fmt.Fprintf(&out, "## %s\n", r.Route.Label)
	fmt.Fprintf(&out, "route: GET %s\n", r.Route.Template)
	if r.Route.Prefix != "" {
		fmt.Fprintf(&out, "probe-id-prefix: %s\n", r.Route.Prefix)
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
	fmt.Fprintf(&out, "target-id-in-body: %t\n", r.TargetInBody)
	fmt.Fprintf(&out, "target-id-token-in-message: %t\n", r.TargetInMessage)
	fmt.Fprintf(&out, "shape: %s\n", r.Shape)
	return out.String()
}
