package livetest_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

type evidenceGuard struct {
	next    http.RoundTripper
	mu      sync.Mutex
	methods []string
	urls    []string
	cookies int
}

func (g *evidenceGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		return nil, errors.New("evidence probe sends GET only")
	}
	if len(req.Header.Values("Cookie")) > 0 || len(req.Header.Values("Cookie2")) > 0 {
		g.mu.Lock()
		g.cookies++
		g.mu.Unlock()
		return nil, errors.New("evidence probe sends no cookies")
	}
	g.mu.Lock()
	g.methods = append(g.methods, req.Method)
	g.urls = append(g.urls, req.URL.Host+req.URL.Path)
	g.mu.Unlock()
	resp, err := g.next.RoundTrip(req)
	if resp != nil {
		resp.Header.Del("Set-Cookie")
	}
	return resp, err
}

type evidenceRefuse struct{}

func (evidenceRefuse) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("evidence probe never logs in; refresh the CLI token cache first")
}

func evidenceSafeID(id string) string {
	if core.CheckPathID("evidence", "id", id) != nil {
		return ""
	}
	return id
}

type evidenceOutput struct {
	root *os.Root
	name string
	file *os.File
}

func evidenceOpenOutput(raw string) (*evidenceOutput, error) {
	if raw == "" || !filepath.IsAbs(raw) {
		return nil, errors.New("VNGCLOUD_EVIDENCE_OUT must be an absolute path")
	}
	path := filepath.Clean(raw)
	name := filepath.Base(path)
	if name == "." || name == ".." || name == string(filepath.Separator) || strings.ContainsRune(name, filepath.Separator) {
		return nil, errors.New("VNGCLOUD_EVIDENCE_OUT must name a file")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, errors.New("evidence directory cannot be opened")
	}
	dir, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, errors.New("evidence directory cannot be opened")
	}
	info, err := dir.Stat()
	_ = dir.Close()
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 || !evidenceOwnedByCaller(info) {
		_ = root.Close()
		return nil, errors.New("evidence directory must be a directory you own with mode 0700")
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = root.Close()
		return nil, errors.New("cannot create the evidence file; it must not exist yet")
	}
	return &evidenceOutput{root: root, name: name, file: file}, nil
}

func (o *evidenceOutput) Close(keep bool) {
	_ = o.file.Close()
	if !keep {
		_ = o.root.Remove(o.name)
	}
	_ = o.root.Close()
}

func TestEvidenceOpenOutputRequiresOwnedPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	path := filepath.Join(dir, "out.txt")
	out, err := evidenceOpenOutput(path)
	if err != nil {
		t.Fatalf("private directory refused: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, %v", info, err)
	}
	if _, err := evidenceOpenOutput(path); err == nil {
		t.Fatal("existing file accepted")
	}
	out.Close(false)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file not removed")
	}
	out, err = evidenceOpenOutput(path)
	if err != nil {
		t.Fatal(err)
	}
	out.Close(true)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("kept file removed")
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // the test needs a directory mode above 0600
		t.Fatal(err)
	}
	if _, err := evidenceOpenOutput(filepath.Join(dir, "other.txt")); err == nil {
		t.Fatal("group-readable directory accepted")
	}
	for _, raw := range []string{"", "relative/out.txt", string(filepath.Separator), filepath.Join(dir, "..")} {
		if _, err := evidenceOpenOutput(raw); err == nil {
			t.Fatalf("path %q accepted", raw)
		}
	}
}

func TestEvidenceGuardRefusesWritesAndCookies(t *testing.T) {
	seen := 0
	next := evidenceTripFunc(func(*http.Request) (*http.Response, error) {
		seen++
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Set-Cookie": {"session=x"}}, Body: http.NoBody}, nil
	})
	guard := &evidenceGuard{next: next}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, err := http.NewRequestWithContext(t.Context(), method, "https://example.test/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := guard.RoundTrip(req); err == nil { //nolint:bodyclose // the guard refuses before any response exists
			t.Fatalf("%s accepted", method)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "session=x")
	if _, err := guard.RoundTrip(req); err == nil { //nolint:bodyclose // the guard refuses before any response exists
		t.Fatal("cookie request accepted")
	}
	clean, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := guard.RoundTrip(clean)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Set-Cookie") != "" || seen != 1 || guard.cookies != 1 {
		t.Fatalf("seen=%d cookies=%d set-cookie=%q", seen, guard.cookies, resp.Header.Get("Set-Cookie"))
	}
}

func TestEvidenceRefuseBlocksLogin(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.test/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (evidenceRefuse{}).RoundTrip(req); err == nil { //nolint:bodyclose // the refusal returns no response
		t.Fatal("login transport accepted a request")
	}
}

func TestEvidenceSafeIDRefusesPathTricks(t *testing.T) {
	for _, bad := range []string{"", "..", ".", "a/b", "a b", "a?b", "a#b", "%2e%2e", "a\\b", "a\nb"} {
		if evidenceSafeID(bad) != "" {
			t.Fatalf("%q accepted", bad)
		}
	}
	if evidenceSafeID("vpc-11111111-2222-4333-8444-555555555555") == "" {
		t.Fatal("valid ID refused")
	}
}

type evidenceTripFunc func(*http.Request) (*http.Response, error)

func (f evidenceTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
