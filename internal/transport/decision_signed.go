package transport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/s3xml"
)

// SigV4Credential contains the S3 signing region and credential pair.
type SigV4Credential struct{ Region, AccessKeyID, SecretAccessKey string }

// SigV4Signer signs a request using the provided credential pair.
type SigV4Signer func(*http.Request, SigV4Credential)

// ErrNotFound reports a missing resource.
var ErrNotFound = errors.New("vngcloud: resource not found")

// ErrObjectDeleteUnconfirmed reports an unconfirmed S3 deletion.
var ErrObjectDeleteUnconfirmed = errors.New("storage: object delete is unconfirmed; inspect the current key and version history before deciding whether to delete again")

// DoSignedDecision sends one signed S3 deletion and returns filtered metadata.
func DoSignedDecision(ctx context.Context, client *http.Client, req Request, credential SigV4Credential, signer SigV4Signer) (http.Header, error) {
	if req.NotSent != nil {
		*req.NotSent = true
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope := CredentialScopeOf(ctx)
	if scope == nil || client == nil || req.Decision == nil || signer == nil || !signedTargetValid(req, credential) {
		return nil, decisionFailure(req, 0)
	}
	if _, err := scope.Observe(credential.AccessKeyID); err != nil {
		return nil, &APIError{Operation: req.Operation, Code: "InvalidResponse", Err: err}
	}
	if _, err := scope.Observe(credential.SecretAccessKey); err != nil {
		return nil, &APIError{Operation: req.Operation, Code: "InvalidResponse", Err: err}
	}
	actual, err := http.NewRequestWithContext(ctx, http.MethodDelete, req.URL, io.NopCloser(strings.NewReader("")))
	if err != nil {
		return nil, decisionFailure(req, 0)
	}
	actual.GetBody = nil
	emptyBody := actual.Body
	signer(actual, credential)
	if actual.Body != emptyBody || actual.GetBody != nil || actual.ContentLength != 0 || len(actual.TransferEncoding) != 0 || !decisionIdentity(req.Decision, actual, nil) || !signedValid(actual, credential) {
		return nil, decisionFailure(req, 0)
	}
	scope.mu.Lock()
	hasher := sha256.New()
	_, _ = fmt.Fprintf(hasher, "%d:%s%d:%s%d:%s", len(credential.Region), credential.Region, len(credential.AccessKeyID), credential.AccessKeyID, len(credential.SecretAccessKey), credential.SecretAccessKey)
	var pair [32]byte
	copy(pair[:], hasher.Sum(nil))
	if scope.decisionSignedPairBound && scope.decisionSignedPair != pair {
		scope.decisionRevoked = true
	}
	if scope.decisionRevoked || scope.exhausted || scope.redactionFailed || ctx.Err() != nil {
		cause := signedScopeError(ctx, scope)
		scope.mu.Unlock()
		return nil, &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "decision scope unavailable", Err: cause}
	}
	scope.decisionSignedPair = pair
	scope.decisionSignedPairBound = true
	scope.mutationSent = true
	scope.mutationSends++
	scope.mu.Unlock()
	var connecting, connected atomic.Bool
	actual = actual.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GetConn: func(string) { connecting.Store(true) }, GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}))
	cp := *client
	cp.Jar = nil
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := cp.Do(actual)
	base := cp.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	_, traced := base.(*http.Transport)
	definiteDial := traced && response == nil && connecting.Load() && !connected.Load() && isDialError(err)
	if req.NotSent != nil {
		*req.NotSent = definiteDial
	}
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		cause := ctx.Err()
		if cause == nil && errors.Is(err, context.Canceled) {
			cause = context.Canceled
		}
		if cause == nil && errors.Is(err, context.DeadlineExceeded) {
			cause = context.DeadlineExceeded
		}
		if definiteDial {
			if cause != nil {
				return nil, cause
			}
			return nil, decisionFailure(req, 0)
		}
		return nil, fmt.Errorf("%w: %w", ErrObjectDeleteUnconfirmed, errors.Join(decisionFailure(req, 0), cause))
	}
	if response.Body == nil || response.Request == nil || !decisionIdentity(req.Decision, response.Request, nil) || !signedValid(response.Request, credential) {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, fmt.Errorf("%w: %w", ErrObjectDeleteUnconfirmed, decisionFailure(req, 0))
	}
	if response.StatusCode == http.StatusNoContent {
		_ = response.Body.Close()
		var filtered http.Header
		for {
			snapshot, err := Credentials(ctx)
			filtered = make(http.Header)
			if err == nil {
				for _, key := range []string{"X-Amz-Version-Id", "X-Amz-Delete-Marker"} {
					limit := 1024
					if key == "X-Amz-Delete-Marker" {
						limit = 5
					}
					value := ObjectScalarHeader(response.Header, key, limit, snapshot...)
					if value == "" || key == "X-Amz-Delete-Marker" && value != "true" && value != "false" {
						continue
					}
					filtered.Set(key, value)
				}
			}
			scope.mu.Lock()
			if !slices.Equal(snapshot, scope.values) {
				scope.mu.Unlock()
				continue
			}
			break
		}
		defer scope.mu.Unlock()
		if scope.decisionRevoked || scope.exhausted || scope.redactionFailed || ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrObjectDeleteUnconfirmed, errors.Join(decisionFailure(req, 0), signedScopeError(ctx, scope)))
		}
		return filtered, nil
	}
	body, readErr := readBody(response.Body, 64<<10)
	closeErr := response.Body.Close()
	absent := false
	for {
		snapshot, err := Credentials(ctx)
		if err == nil && response.StatusCode == http.StatusNotFound && readErr == nil && closeErr == nil && response.Header.Get("Content-Encoding") == "" {
			absent = signedAbsent(body, snapshot)
		}
		scope.mu.Lock()
		if !slices.Equal(snapshot, scope.values) {
			scope.mu.Unlock()
			continue
		}
		break
	}
	defer scope.mu.Unlock()
	if response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != http.StatusNotFound && readErr == nil && closeErr == nil && !scope.decisionRevoked && !scope.exhausted && !scope.redactionFailed && ctx.Err() == nil {
		return nil, decisionStatusError(req, response.StatusCode)
	}
	if response.StatusCode == http.StatusNotFound && readErr == nil && closeErr == nil && !scope.decisionRevoked && !scope.exhausted && !scope.redactionFailed && ctx.Err() == nil && absent {
		descriptor := *req.Decision
		descriptor.Target.ParentIDs = append([]string(nil), descriptor.Target.ParentIDs...)
		descriptor.Selectors = append([]SlotValue(nil), descriptor.Selectors...)
		descriptor.SourceSlots = cloneSourceSlots(descriptor.SourceSlots)
		descriptor.Sources = append([]SourceBinding(nil), descriptor.Sources...)
		descriptor.ReplyFields = append([]ReplyField(nil), descriptor.ReplyFields...)
		schema, ok := cloneDecisionSchema(descriptor.Schema, 0)
		if !ok {
			return nil, fmt.Errorf("%w: %w", ErrObjectDeleteUnconfirmed, decisionFailure(req, 0))
		}
		descriptor.Schema = schema
		state := &decisionEvidenceState{scope: scope, request: descriptor, target: descriptor.Target, credential: hex.EncodeToString(pair[:]), policy: SignedS3}
		proof := &AbsenceProof{state: state, kind: Absent}
		state.absence = proof
		return nil, &APIError{Operation: req.Operation, StatusCode: http.StatusNotFound, Code: "NotFound", Message: "object bucket or key not found", Err: errors.Join(ErrNotFound, proof), KeptObservedStatus: true}
	}
	cause := signedScopeError(ctx, scope)
	if cause == nil && errors.Is(readErr, context.Canceled) {
		cause = context.Canceled
	}
	if cause == nil && errors.Is(readErr, context.DeadlineExceeded) {
		cause = context.DeadlineExceeded
	}
	return nil, fmt.Errorf("%w: %w", ErrObjectDeleteUnconfirmed, errors.Join(decisionFailure(req, 0), cause))
}

func signedScopeError(ctx context.Context, scope *CredentialScope) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if scope.decisionRevoked {
		return ErrDecisionRevoked
	}
	if scope.exhausted {
		return ErrCredentialLimit
	}
	if scope.redactionFailed {
		return ErrRedactionLimit
	}
	return nil
}

func signedTargetValid(req Request, c SigV4Credential) bool {
	d := req.Decision
	if (c.Region != "HCM04" && c.Region != "HAN02") || (!validSignedCredential(c.AccessKeyID) || !validSignedCredential(c.SecretAccessKey)) || req.Method != http.MethodDelete || req.Body != nil || len(req.Headers) != 0 || d.Route == "" || d.Method != req.Method || d.URL != req.URL || d.Target.Product != routes.ProductStorage || d.Target.Region != c.Region || d.Target.Project != (ProjectScope{}) || d.Missing != FailClosed || d.Guard != nil || d.AbsenceRule != "" || len(d.SourceSlots) != 0 || len(d.Sources) != 0 || len(d.ReplyFields) != 0 || d.Target.ResourceID == "" || len(d.Target.ParentIDs) != 1 || !validSignedBucket(d.Target.ParentIDs[0]) || !utf8.ValidString(d.Target.ResourceID) || len(d.Target.ResourceID) > 1024 {
		return false
	}
	u, err := url.Parse(req.URL)
	return err == nil && u.Scheme == "https" && u.Host == strings.ToLower(c.Region)+".vstorage.vngcloud.vn" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.Path == "/"+d.Target.ParentIDs[0]+"/"+d.Target.ResourceID && u.EscapedPath() == signedPath(u.Path)
}

func validSignedCredential(value string) bool {
	if value == "" {
		return false
	}
	for i := range len(value) {
		if value[i] < 0x20 || value[i] == 0x7f {
			return false
		}
	}
	return true
}

func validSignedBucket(value string) bool {
	if len(value) == 0 || len(value) > 255 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || !strings.ContainsRune("._-", rune(c))) {
			return false
		}
	}
	return true
}

func signedPath(path string) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~/", rune(c)) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&15])
		}
	}
	return b.String()
}

func signedValid(req *http.Request, c SigV4Credential) bool {
	if len(req.Header) != 3 || len(req.Header.Values("Authorization")) != 1 || len(req.Header.Values("X-Amz-Date")) != 1 || len(req.Header.Values("X-Amz-Content-Sha256")) != 1 {
		return false
	}
	stamp := req.Header.Get("X-Amz-Date")
	sum := sha256.Sum256(nil)
	hash := hex.EncodeToString(sum[:])
	if _, err := time.Parse("20060102T150405Z", stamp); err != nil {
		return false
	}
	if len(stamp) != 16 || req.Header.Get("X-Amz-Content-Sha256") != hash {
		return false
	}
	headers := map[string][]string{"host": {req.Host}}
	for name, entries := range req.Header {
		name = strings.ToLower(name)
		if name == "host" || name == "authorization" {
			continue
		}
		for _, value := range entries {
			headers[name] = append(headers[name], strings.Join(strings.Fields(value), " "))
		}
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, name := range names {
		canonicalHeaders.WriteString(name + ":" + strings.Join(headers[name], ",") + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{req.Method, signedPath(req.URL.Path), req.URL.RawQuery, canonicalHeaders.String(), signed, hash}, "\n")
	digest := sha256.Sum256([]byte(canonical))
	scope := stamp[:8] + "/" + c.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(digest[:])
	key := []byte("AWS4" + c.SecretAccessKey)
	for _, part := range []string{stamp[:8], c.Region, "s3", "aws4_request"} {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(toSign))
	expected := "AWS4-HMAC-SHA256 Credential=" + c.AccessKeyID + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(req.Header.Get("Authorization")), []byte(expected))
}

func signedAbsent(body []byte, credentials []string) bool {
	values := make(map[string]bool, len(credentials))
	for _, value := range credentials {
		if value != "" {
			values[value] = true
		}
	}
	if !utf8.Valid(body) || unsafeAbsenceBody(body, values) {
		return false
	}
	if len(body) == 0 {
		return true
	}
	decoder := s3xml.NewDecoder(strings.NewReader(string(body)), int64(len(body)), "Error")
	depth, count := 0, 0
	inCode := false
	rootNamespace, code := "", ""
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return count == 1 && (code == "NoSuchKey" || code == "NoSuchBucket")
		}
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case xml.StartElement:
			if inCode {
				return false
			}
			depth++
			if depth == 1 {
				rootNamespace = t.Name.Space
			}
			if depth == 2 && t.Name.Local == "Code" && t.Name.Space == rootNamespace {
				count++
				inCode = true
			}
		case xml.EndElement:
			if inCode && depth == 2 {
				inCode = false
			}
			depth--
		case xml.CharData:
			if inCode {
				code += string(t)
				if len(code) > 64 {
					return false
				}
			}
		}
	}
}
