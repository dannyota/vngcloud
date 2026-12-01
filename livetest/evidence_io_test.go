package livetest_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

type evidenceGuard struct {
	next    http.RoundTripper
	mu      sync.Mutex
	methods []string
	urls    []string
	cookies int
	sent    map[string]bool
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
	target := req.URL.String()
	g.mu.Lock()
	if g.sent[target] {
		g.mu.Unlock()
		return nil, errors.New("evidence probe never repeats a request")
	}
	if g.sent == nil {
		g.sent = map[string]bool{}
	}
	g.sent[target] = true
	g.methods = append(g.methods, req.Method)
	g.urls = append(g.urls, req.URL.Host+req.URL.Path)
	g.mu.Unlock()
	resp, err := g.next.RoundTrip(req)
	if resp != nil {
		resp.Header.Del("Set-Cookie")
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			_ = resp.Body.Close()
			return nil, errors.New("evidence probe never follows redirects")
		}
	}
	return resp, err
}

func evidenceTransport(base http.RoundTripper) *http.Transport {
	var transport *http.Transport
	if typed, ok := base.(*http.Transport); ok {
		transport = typed.Clone()
	} else {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	transport.DisableKeepAlives = true
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return transport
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

func TestEvidenceGuardRefusesRedirectsAndRepeats(t *testing.T) {
	status := http.StatusFound
	calls := 0
	next := evidenceTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"/elsewhere"}}, Body: http.NoBody, Request: req}, nil
	})
	guard := &evidenceGuard{next: next}
	get := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return guard.RoundTrip(req) //nolint:bodyclose // closed below when a response exists
	}
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		status = code
		if resp, err := get("https://example.test/redirect" + strconv.Itoa(code)); err == nil {
			_ = resp.Body.Close()
			t.Fatalf("status %d returned instead of refused", code)
		}
	}
	status = http.StatusUnauthorized
	resp, err := get("https://example.test/unauthorized")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	before := calls
	if resp, err := get("https://example.test/unauthorized"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("a 401 resend reached the network")
	}
	if calls != before {
		t.Fatal("repeat request was forwarded")
	}
	if resp, err := get("https://example.test/unauthorized?page=2"); err != nil {
		t.Fatal(err)
	} else {
		_ = resp.Body.Close()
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

func TestEvidenceTransportUsesAFreshConnectionPerRequest(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "http", true: "https"}[secure], func(t *testing.T) {
			var accepted atomic.Int32
			var protocols []string
			var mu sync.Mutex
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				protocols = append(protocols, r.Proto)
				mu.Unlock()
				_, _ = w.Write([]byte("{}"))
			}))
			server.Config.ConnState = func(conn net.Conn, state http.ConnState) {
				if state == http.StateNew {
					accepted.Add(1)
				}
			}
			if secure {
				server.EnableHTTP2 = true
				server.StartTLS()
			} else {
				server.Start()
			}
			t.Cleanup(server.Close)
			transport := evidenceTransport(http.DefaultTransport)
			if secure {
				pool := x509.NewCertPool()
				pool.AddCert(server.Certificate())
				transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
			}
			t.Cleanup(transport.CloseIdleConnections)
			guard := &evidenceGuard{next: transport}
			const requests = 4
			for i := range requests {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/r/"+strconv.Itoa(i), nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := guard.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			if got := accepted.Load(); got != requests {
				t.Fatalf("%d connections for %d requests", got, requests)
			}
			for _, proto := range protocols {
				if proto != "HTTP/1.1" {
					t.Fatalf("protocol %s", proto)
				}
			}
		})
	}
}
