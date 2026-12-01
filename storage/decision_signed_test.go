package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

func TestSignedDecisionDeleteMetadata(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 204, http.Header{"X-Amz-Version-Id": []string{"v1"}}, strings.NewReader(""))
	tr.before = func(r *http.Request) { tr.response.Request = r }
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, err := c.objectURL("bucket", "key")
	if err != nil {
		t.Fatal(err)
	}
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
	}
	headers, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
	if err != nil || headers.Get("X-Amz-Version-Id") != "v1" || tr.calls != 1 {
		t.Fatalf("headers=%v calls=%d err=%v", headers, tr.calls, err)
	}
}

func TestSignedDecisionAbsence(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		wantNotFound bool
	}{
		{"declared XML", `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code></Error>`, true},
		{"empty", "", true},
		{"lookalike", `<Error><Code>AccessDenied</Code></Error>`, false},
		{"unknown route", `{"message":"not found"}`, false},
		{"reflected secret", `<Error><Code>NoSuchKey</Code><Message>synthetic-se&#99;ret-key</Message></Error>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, tr, _ := deleteTestClient(t, 404, nil, strings.NewReader(tc.body))
			tr.before = func(r *http.Request) { tr.response.Request = r }
			ctx, _ := transport.WithCredentialScope(t.Context())
			u, err := c.objectURL("bucket", "key")
			if err != nil {
				t.Fatal(err)
			}
			descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
			creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
			signer := func(req *http.Request, _ transport.SigV4Credential) {
				sum := sha256.Sum256(nil)
				c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
			}
			_, err = transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
			var api *transport.APIError
			found := errors.As(err, &api) && api.Code == "NotFound"
			if found != tc.wantNotFound || (tc.wantNotFound && !errors.Is(err, vngcloud.ErrNotFound)) || (!tc.wantNotFound && !errors.Is(err, ErrObjectDeleteUnconfirmed)) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestSignedDecisionRefusesOpaqueURL(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 204, nil, strings.NewReader(""))
	tr.before = func(r *http.Request) { tr.response.Request = r }
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, _ := c.objectURL("bucket", "key")
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
		req.URL.Opaque = "//other.invalid/other"
	}
	_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
	if err == nil || tr.calls != 0 {
		t.Fatalf("calls=%d err=%v", tr.calls, err)
	}
}

func TestSignedDecisionWrongSigner(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 204, nil, strings.NewReader(""))
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, err := c.objectURL("bucket", "key")
	if err != nil {
		t.Fatal(err)
	}
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	_, err = transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, func(*http.Request, transport.SigV4Credential) {})
	if err == nil || tr.calls != 0 {
		t.Fatalf("calls=%d err=%v", tr.calls, err)
	}
}

func TestSignedDecisionProofCap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra int
		want  bool
	}{{"at cap", 0, true}, {"over cap", 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			prefix, suffix := `<Error><Code>NoSuchKey</Code><Ignored>`, `</Ignored></Error>`
			body := prefix + strings.Repeat("x", 64*1024-len(prefix)-len(suffix)+tc.extra) + suffix
			c, tr, _ := deleteTestClient(t, 404, nil, strings.NewReader(body))
			tr.before = func(r *http.Request) { tr.response.Request = r }
			ctx, _ := transport.WithCredentialScope(t.Context())
			u, _ := c.objectURL("bucket", "key")
			descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
			creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
			signer := func(req *http.Request, _ transport.SigV4Credential) {
				sum := sha256.Sum256(nil)
				c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
			}
			_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
			var api *transport.APIError
			found := errors.As(err, &api) && api.Code == "NotFound"
			if found != tc.want {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

type signedBrokenBody struct{ failRead, failClose bool }

func (b signedBrokenBody) Read([]byte) (int, error) {
	if b.failRead {
		return 0, errors.New("read failed")
	}
	return 0, io.EOF
}
func (b signedBrokenBody) Close() error {
	if b.failClose {
		return errors.New("close failed")
	}
	return nil
}

type signedReadError struct{ err error }

func (b signedReadError) Read([]byte) (int, error) { return 0, b.err }
func (signedReadError) Close() error               { return nil }

func TestSignedDecisionHeaderTimeoutPreservesCause(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	defer server.Close()
	client := server.Client()
	tr := client.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	tr.ResponseHeaderTimeout = 50 * time.Millisecond
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	defer tr.CloseIdleConnections()
	client.Transport = tr
	c := objectTestClient(t)
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, _ := c.objectURL("bucket", "key")
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
	}
	notSent := true
	_, err := transport.DoSignedDecision(ctx, client, transport.Request{Method: http.MethodDelete, URL: u.String(), NotSent: &notSent, Decision: &descriptor}, creds, signer)
	select {
	case <-entered:
	default:
		t.Fatal("request did not reach loopback server")
	}
	if ctx.Err() != nil || notSent || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrObjectDeleteUnconfirmed) {
		t.Fatalf("context=%v notSent=%v err=%v", ctx.Err(), notSent, err)
	}
}

func TestSignedDecisionDialAndBodyCauses(t *testing.T) {
	for _, mode := range []string{"unknown dial", "traced dial", "canceled body", "deadline body"} {
		t.Run(mode, func(t *testing.T) {
			c, tr, _ := deleteTestClient(t, 404, nil, strings.NewReader(""))
			tr.before = func(r *http.Request) { tr.response.Request = r }
			if mode == "unknown dial" {
				tr.response = nil
				tr.before = nil
				tr.err = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic failure")}
			}
			if mode == "traced dial" {
				c.httpClient.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic failure")}
				}}
			}
			var cause error
			if mode == "canceled body" {
				cause = context.Canceled
			}
			if mode == "deadline body" {
				cause = context.DeadlineExceeded
			}
			if cause != nil {
				tr.response.Body = signedReadError{err: cause}
			}
			ctx, _ := transport.WithCredentialScope(t.Context())
			u, _ := c.objectURL("bucket", "key")
			descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
			creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
			signer := func(req *http.Request, _ transport.SigV4Credential) {
				sum := sha256.Sum256(nil)
				c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
			}
			notSent := false
			_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), NotSent: &notSent, Decision: &descriptor}, creds, signer)
			if err == nil || notSent != (mode == "traced dial") || mode != "traced dial" && !errors.Is(err, ErrObjectDeleteUnconfirmed) || cause != nil && !errors.Is(err, cause) {
				t.Fatalf("notSent=%v err=%v", notSent, err)
			}
		})
	}
}

func TestSignedDecisionReadCloseFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		body signedBrokenBody
	}{{"read", signedBrokenBody{failRead: true}}, {"close", signedBrokenBody{failClose: true}}} {
		t.Run(tc.name, func(t *testing.T) {
			c, tr, _ := deleteTestClient(t, 404, nil, strings.NewReader(""))
			tr.response.Body = tc.body
			tr.before = func(r *http.Request) { tr.response.Request = r }
			ctx, _ := transport.WithCredentialScope(t.Context())
			u, _ := c.objectURL("bucket", "key")
			descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
			creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
			signer := func(req *http.Request, _ transport.SigV4Credential) {
				sum := sha256.Sum256(nil)
				c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
			}
			_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
			if !errors.Is(err, ErrObjectDeleteUnconfirmed) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestSignedDecisionAccepted204IgnoresCloseFailure(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 204, http.Header{"X-Amz-Version-Id": []string{"v1"}}, strings.NewReader(""))
	tr.response.Body = signedBrokenBody{failClose: true}
	tr.before = func(r *http.Request) { tr.response.Request = r }
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, _ := c.objectURL("bucket", "key")
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
	}
	headers, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
	if err != nil || headers.Get("X-Amz-Version-Id") != "v1" {
		t.Fatalf("headers=%v err=%v", headers, err)
	}
}

func TestSignedDecisionAccessIDWithSlash(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 204, nil, strings.NewReader(""))
	c.credentials.AccessKeyID = vngcloud.Secret("key/part")
	tr.before = func(r *http.Request) { tr.response.Request = r }
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, _ := c.objectURL("bucket", "key")
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
	}
	_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
	if err != nil || tr.calls != 1 {
		t.Fatalf("calls=%d err=%v", tr.calls, err)
	}
}

func TestSignedDecisionScreensSplitXMLValue(t *testing.T) {
	c, tr, _ := deleteTestClient(t, 404, nil, strings.NewReader(`<Error><Code>No<![CDATA[Such]]>Key</Code></Error>`))
	c.credentials.AccessKeyID = vngcloud.Secret("NoSuchKey")
	tr.before = func(r *http.Request) { tr.response.Request = r }
	ctx, _ := transport.WithCredentialScope(t.Context())
	u, _ := c.objectURL("bucket", "key")
	descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
	creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
	signer := func(req *http.Request, _ transport.SigV4Credential) {
		sum := sha256.Sum256(nil)
		c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
	}
	_, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
	if !errors.Is(err, ErrObjectDeleteUnconfirmed) {
		t.Fatalf("err=%v", err)
	}
}

func TestSignedDecisionFiltersMetadataLikeObjectClient(t *testing.T) {
	for _, header := range []http.Header{
		{"X-Amz-Version-Id": {"safe"}, "x-amz-version-id": {"other"}},
		{"X-Amz-Version-Id": {`{"client_secret":"hidden"}`}},
	} {
		c, tr, _ := deleteTestClient(t, 204, header, strings.NewReader(""))
		tr.before = func(r *http.Request) { tr.response.Request = r }
		ctx, _ := transport.WithCredentialScope(t.Context())
		u, _ := c.objectURL("bucket", "key")
		descriptor := transport.DecisionRequest{Route: "storage.object.delete", Method: http.MethodDelete, URL: u.String(), Target: transport.DecisionTarget{Product: routes.ProductStorage, Region: c.region, ResourceID: "key", ParentIDs: []string{"bucket"}}}
		creds := transport.SigV4Credential{Region: c.region, AccessKeyID: c.credentials.AccessKeyID.Reveal(), SecretAccessKey: c.credentials.SecretAccessKey.Reveal()}
		signer := func(req *http.Request, _ transport.SigV4Credential) {
			sum := sha256.Sum256(nil)
			c.signObjectRequest(req, hex.EncodeToString(sum[:]), c.now())
		}
		got, err := transport.DoSignedDecision(ctx, c.httpClient, transport.Request{Method: http.MethodDelete, URL: u.String(), Decision: &descriptor}, creds, signer)
		if err != nil || got.Get("X-Amz-Version-Id") != "" {
			t.Fatalf("headers=%v err=%v", got, err)
		}
	}
}
