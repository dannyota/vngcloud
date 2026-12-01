package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"
)

// Token holds an access token and its expiration.
type Token struct {
	AccessToken string
	ExpiresAt   time.Time
}

// NeedsRefresh reports whether t should be replaced before use. A zero
// ExpiresAt makes this always true, so a TokenSource that leaves it unset
// has Token called before every request.
func (t Token) NeedsRefresh() bool {
	return t.AccessToken == "" || time.Until(t.ExpiresAt) < 30*time.Second
}

// TokenSource supplies access tokens. Invalidate drops accessToken from
// every cache the source holds, but only while it is still the token the
// source would otherwise hand out; a token another call already replaced is
// left alone. Invalidate is never called with an empty string.
type TokenSource interface {
	// Token obtains an access token for a request.
	Token(ctx context.Context) (Token, error)
	// Invalidate removes the rejected token if it is still cached.
	Invalidate(accessToken string)
}

// Client sends requests with authentication, retry, and capture settings.
type Client struct {
	decisionRoutes map[DecisionRouteID]DecisionRoute
	verifyIdentity IdentityVerifier
	httpClient     *http.Client
	tokenSource    TokenSource
	retryCount     int
	retryInterval  time.Duration
	userAgent      string
	capture        CaptureFunc
	logger         *slog.Logger

	mu        sync.RWMutex
	token     *Token
	refreshMu Gate
}

// Capture holds one observed response.
type Capture struct {
	Operation  string
	Method     string
	URL        string
	StatusCode int
	Body       []byte
}

// CaptureFunc receives an observed response.
type CaptureFunc func(Capture)

// Request describes one transport request and its handling rules.
type Request struct {
	// NotSent is reset for each call and becomes true only on an error when
	// no request bytes could have reached a connection. Acquisition and local
	// construction refusals qualify. Unknown send outcomes and all responses
	// leave it false, including redirects and 401s. The pointer belongs to one
	// call and must not be shared.
	NotSent *bool

	notSentState *bool

	discovery            bool
	decisionPublication  *decisionPublication
	decisionProbe        *IdentityProbe
	decisionProbeKind    ProbeKind
	decisionBearer       string
	decisionVerified     VerifiedIdentity
	decisionRecovery     *bool
	mutationUndo         *mutationUndo
	discoveryErrorStatus bool
	beforeAttempt        func(context.Context) error

	Operation string
	Method    string
	URL       string
	Headers   map[string]string
	Body      any
	OK        []int
	SkipAuth  bool

	// Decision enables the exact decision response contract.
	Decision *DecisionRequest

	// Idempotent marks a request as safe to retry after a failure that may
	// have already reached the server. GET, HEAD, PUT, and DELETE are
	// idempotent regardless of this field; POST and PATCH are not unless it
	// is set true, which a caller does only when the call has no side
	// effect, such as a price quote.
	Idempotent bool

	// SideEffectFree marks a non-GET request that cannot change remote state.
	SideEffectFree bool

	// NoRedirect refuses redirects without changing retries.
	NoRedirect bool

	// NoCookies disables the HTTP client's cookie jar for the request.
	NoCookies bool

	// MaxBody caps the decompressed response; nonpositive values use 8 MiB.
	// The transport reads at most MaxBody+1 bytes, so it can tell a body
	// that exactly fills the cap from one that overflows it: reading that
	// many means the real body is larger, and the call fails with
	// an error instead of returning a partial body; see ErrBodyTooLarge for
	// HTTP error classification.
	MaxBody int64

	StrictJSON bool // Reject duplicate keys and aliases for the same struct field.

	// KeepObservedStatus retains the HTTP status on response body read or close
	// failures and token invalidation failures for Once requests. Unset requests
	// keep status zero for those failures.
	KeepObservedStatus bool

	// AllowEmptyBody skips JSON validation and decoding for zero-byte success bodies.
	AllowEmptyBody bool

	// BodyWasEmpty is reset for each JSON call and reports an allowed empty body.
	// The pointer belongs to one call and must not be shared.
	BodyWasEmpty *bool

	// BodyLimitOverridesStatus returns ErrBodyTooLarge on overflow even for
	// HTTP errors. The observed status is still returned, so the caller can
	// apply a contract that gives body overflow precedence over status mapping.
	BodyLimitOverridesStatus bool

	// Once sends req at most once, overriding every retry rule Idempotent
	// and the method would otherwise apply: no retry after any status or
	// network error, including 429 and a failed dial, no resend after a
	// 401 (the token is still invalidated, as for any other request), and
	// no resend after a 307 or 308 either, since net/http would otherwise
	// replay req's method and body at the redirect's Location on its own.
	// It is for a toggle write that must not be sent twice; see ADR 0003.
	// The resulting APIError.Retryable is true only for a 429 or a failed
	// dial, the two cases where the server provably never acted, never for
	// a 5xx or a non-dial network error, which Once still sent only once
	// but which may have reached a handler.
	Once bool

	// Sensitive marks a request whose successful response body carries a
	// value, such as a private key, that must never reach the configured
	// response-capture hook or an error message. DoJSONStatus still decodes
	// the body into out as normal; Sensitive only suppresses the capture
	// hook (see captureResponse) and, when that decode itself fails, the
	// underlying decode error, which could otherwise quote the body.
	Sensitive bool

	// Redact lists secret values, such as a private key or a passphrase, that
	// a failing response's error must never echo back. On failure decodeError
	// scrubs every occurrence of each value from the resulting APIError's
	// Message and Code; see decodeError and redact for the exact rule.
	Redact []string

	// WithholdMessage, when non-empty, replaces a failing response's Message
	// with this exact text on every failing status, leaving StatusCode and
	// the still-Redacted Code alone: for a call whose input must never reach
	// an error message, since Redact cannot be proven to catch every form a
	// server might echo a rejected value back in.
	WithholdMessage string

	// APIKey, when set, is sent as the bearer credential in place of the
	// IAM token; see apikey.go.
	APIKey string

	// SentCredential receives the final attempt's credential for compatibility.
	// Use SentCredentials for redaction across retries. The pointer belongs to
	// one call and must not be shared.
	SentCredential *string

	// SentCredentials receives every distinct non-empty credential sent during
	// the call, including retries and refresh. Earlier values are cleared at
	// the start of the call. The pointer belongs to one call and must not be
	// shared or retained beyond that call's response redaction.
	SentCredentials *[]string

	// ObserveErrorBody receives the status and raw body of a failing response
	// before the error is built, so a caller can extract fields the generic
	// message omits. It must not retain or log the body.
	ObserveErrorBody func(status int, body []byte)

	// ClassifyError returns a fixed code before credential redaction. An empty
	// result keeps the server code. Callers must not retain the raw message.
	ClassifyError func(status int, message string) string
}

// idempotent reports whether req may be retried after an ambiguous failure.
func (r Request) idempotent() bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	default:
		return r.Idempotent
	}
}

// retryable reports whether a response with status is one a caller should
// itself consider safe to retry by rerunning the whole operation, for the
// APIError.Retryable field. A 429 always is: the server never acted on it,
// whatever the method or Once. Once narrows this to 429 alone, since a 5xx
// on the single attempt it allows may have reached a handler, unlike the
// ordinary rule that also trusts an idempotent method's 5xx.
func (r Request) retryable(status int) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if r.Once {
		return false
	}
	return r.idempotent() && retryableStatus(status)
}

// DoJSON sends a request and decodes its JSON response.
func (c *Client) DoJSON(ctx context.Context, req Request, out any) error {
	_, err := c.DoJSONStatus(ctx, req, out)
	return err
}

// DoJSONStatus is DoJSON but also returns the final HTTP status, including
// on error, so a caller can build an error envelope that names the actual
// status a 2xx response carried.
func (c *Client) DoJSONStatus(ctx context.Context, req Request, out any) (int, error) {
	if req.Decision != nil && req.decisionPublication == nil {
		if req.NotSent != nil {
			*req.NotSent = true
		}
		return 0, decisionFailure(req, 0)
	}
	_, screened := ctx.Value(credentialScreenKey{}).(func([]string) error)
	if req.Decision != nil {
		ctx, _ = WithCredentialScope(ctx)
		req.Sensitive = true
	}
	if req.NoCookies || screened || req.Decision != nil {
		return c.doJSONStatus(ctx, req, out, c.rawClient())
	}
	return c.doJSONStatus(ctx, req, out, c.httpClient)
}

func (c *Client) doJSONStatus(ctx context.Context, req Request, out any, client *http.Client) (int, error) {
	if req.BodyWasEmpty != nil {
		*req.BodyWasEmpty = false
	}
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	if len(req.OK) == 0 {
		req.OK = []int{http.StatusOK}
	}

	req.resetSentCredentials()
	if err := req.observeCredential(ctx, ""); err != nil {
		if req.NotSent != nil {
			*req.NotSent = true
		}
		return 0, err
	}
	statusCode, contentType, body, err := c.doAuthenticated(ctx, req, client)
	if observeErr := req.observeCredential(ctx, ""); observeErr != nil {
		if unauthorizedRefusal(err) {
			return statusCode, err
		}
		return statusCode, observeErr
	}
	if err != nil {
		if errors.Is(err, ErrBodyTooLarge) && statusCode >= http.StatusBadRequest && !req.BodyLimitOverridesStatus && req.Decision == nil {
			// Classify from the status alone. The oversized body is discarded,
			// so neither its text nor a partial envelope can reach the error.
			return statusCode, decodeError(req, statusCode, nil)
		}
		return statusCode, err
	}

	if req.Decision != nil && req.decisionProbe == nil {
		rule := c.decisionRoutes[req.Decision.Route].Absence
		if rule != nil && req.Decision.Missing != ReportNotFound {
			if err := decisionScreen(ctx, req, body); err != nil {
				return 0, err
			}
			credentials, err := Credentials(ctx)
			if err != nil {
				return 0, err
			}
			values := make(map[string]bool, len(credentials))
			for _, value := range credentials {
				if value != "" {
					values[value] = true
				}
			}
			if unsafeAbsenceBody(body, values) {
				return 0, decisionFailure(req, 0)
			}
			match := rule.Match(statusCode, contentType, body, req.Decision.Target)
			switch match {
			case Absent, CorroboratesAbsence:
				req.decisionPublication.absence = match
				return 0, nil
			case AbsenceCandidate:
				return 0, decisionFailure(req, 0)
			case NoAbsence:
			default:
				return 0, decisionFailure(req, 0)
			}
		}
	}
	if !containsStatus(req.OK, statusCode) {
		if req.Decision != nil {
			return statusCode, c.decisionStatusFailure(ctx, req, statusCode, contentType, body)
		}
		return statusCode, decodeError(req, statusCode, body)
	}
	return c.decodeDecisionSuccess(ctx, req, statusCode, body, out)
}

// errNoToken backs the synthetic 401 DoJSONStatus returns when EnsureToken
// leaves the token empty, so an authenticated request is never sent without
// one. It carries StatusCode so the caller's status-to-sentinel mapping
// (401 -> ErrAuth) applies exactly as it would for a real 401 response.
var errNoToken = errors.New("no access token available")

const maxRetryDelay = 30 * time.Second

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// backoff doubles the base interval per attempt with equal jitter so
// concurrent clients do not retry in lockstep. A server Retry-After hint
// wins over the computed value; both are capped at maxRetryDelay.
func (c *Client) backoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > maxRetryDelay {
			return maxRetryDelay
		}
		return retryAfter
	}
	// Shift may overflow negative for very large attempt values; the <= 0
	// guard below caps it to maxRetryDelay intentionally.
	d := c.retryInterval << attempt
	if d <= 0 || d > maxRetryDelay {
		d = maxRetryDelay
	}
	half := d / 2
	return half + jitter(half)
}

// send sends req through client, retrying per the idempotency and status
// rules below. Its third return value is the raw body and its fourth is the
// exact access token placed in the Authorization header for the final
// attempt (empty when SkipAuth is set or no token was available), so a
// caller handling a 401 knows exactly which token to invalidate.
func (c *Client) send(ctx context.Context, req Request, client *http.Client) (int, string, []byte, string, error) {
	_, screened := ctx.Value(credentialScreenKey{}).(func([]string) error)
	if err := checkRequestHeaders(req, screened); err != nil {
		return 0, "", nil, "", err
	}
	body, err := jsonBody(req.Body)
	if err != nil {
		return 0, "", nil, "", &APIError{Operation: req.Operation, Err: sanitizeNetworkError(err, req.redactValues())}
	}

	// maxAttempts is the last attempt index the loop below may reach before
	// it must return whatever it has. Once forces it to 0: exactly one
	// attempt, whatever the response, per ADR 0003 rule 3.
	maxAttempts := c.retryCount
	sendClient := redirectClient(client)
	if req.Once {
		maxAttempts = 0
	}
	if req.Once || req.NoRedirect || screened || req.Decision != nil {
		// A redirect can replay the method and body at another route.
		sendClient = refuseRedirects(sendClient)
	}

	sendClient = decisionClient(req, sendClient)

	var lastErr error
	var lastRetryable bool
	var sentToken string
	for attempt := 0; attempt <= maxAttempts; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, bytes.NewReader(body))
		if err != nil {
			return 0, "", nil, "", &APIError{Operation: req.Operation, Err: sanitizeNetworkError(err, req.redactValues())}
		}
		if req.Body != nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}
		httpReq.Header.Set("Accept", "application/json")
		if c.userAgent != "" {
			httpReq.Header.Set("User-Agent", c.userAgent)
		}
		for key, value := range req.Headers {
			if key == "" || value == "" {
				continue
			}
			httpReq.Header.Set(key, value)
		}
		if req.Once || screened || req.Decision != nil {
			// net/http retries inside Do, below the SDK retry loop. A nil
			// body or http.NoBody permits replay even without GetBody; keep
			// an empty, non-rewindable stream so both HTTP versions refuse it.
			httpReq.GetBody = nil
			if len(body) == 0 {
				httpReq.Body = io.NopCloser(bytes.NewReader(body))
			}
			httpReq.Header.Del("Idempotency-Key")
			httpReq.Header.Del("X-Idempotency-Key")
		}
		if req.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+req.APIKey)
		} else if !req.SkipAuth {
			sentToken = c.currentToken().AccessToken
			if req.decisionBearer != "" {
				sentToken = req.decisionBearer
			}
			if sentToken == "" && c.tokenSource != nil {
				// A configured token source with nothing to hand out: never
				// send this request unauthenticated on its behalf.
				return 0, "", nil, "", &APIError{Operation: req.Operation, StatusCode: http.StatusUnauthorized, Err: errNoToken}
			}
			if sentToken != "" {
				httpReq.Header.Set("Authorization", "Bearer "+sentToken)
			}
		}

		if err := req.observeSelectedBearer(ctx, sentToken); err != nil {
			return 0, "", nil, sentToken, err
		}
		if err := beforeDiscoveryAttempt(ctx, req); err != nil {
			return 0, "", nil, sentToken, err
		}
		if err := c.checkDecisionRoute(req, httpReq); err != nil {
			return 0, "", nil, sentToken, err
		}
		if !decisionIdentity(req.Decision, httpReq, body) {
			return 0, "", nil, sentToken, decisionFailure(req, 0)
		}
		if req.NotSent != nil && ctx.Err() != nil {
			return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Err: ctx.Err()}
		}
		credential := sentToken
		if req.APIKey != "" {
			credential = req.APIKey
		}
		if req.Decision != nil && !safeWireHeaderValue(credential) {
			return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Code: "InvalidResponse", Message: "invalid credential header"}
		}
		if err := req.observeCredential(ctx, credential); err != nil {
			return 0, "", nil, sentToken, err
		}
		release, err := req.authorizeCredential(ctx, credential, httpReq, body)
		if err != nil {
			return 0, "", nil, sentToken, err
		}
		req.recordSentCredential(credential)
		start := time.Now()
		var attemptID *int
		if req.Decision != nil {
			attemptID = new(int)
			httpReq = httpReq.WithContext(context.WithValue(httpReq.Context(), decisionAttemptKey{}, attemptID))
		}
		httpReq, finishSend := req.observeSend(httpReq, sendClient)
		release()
		resp, err := sendClient.Do(httpReq)
		finishSend(resp != nil, err)
		duration := time.Since(start)
		if err != nil {
			c.logRequest(ctx, req, httpReq, 0, false, duration, req.redactValues())
			lastErr = err
			if req.Once {
				// A failed dial never reached the server, so rerunning the
				// whole operation is safe even though this one attempt is
				// not retried; any other network failure may have reached a
				// handler after connecting, so Once never marks it retryable.
				lastRetryable = isDialError(err)
			} else {
				lastRetryable = req.idempotent() || isDialError(err)
			}
			if lastRetryable && attempt < maxAttempts {
				if serr := sleepContext(ctx, c.backoff(attempt, 0)); serr != nil {
					return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Err: serr}
				}
				continue
			}
			return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Retryable: retryableForContext(ctx, lastRetryable), Err: sanitizeNetworkError(err, req.redactValues())}
		}
		c.logRequest(ctx, req, httpReq, resp.StatusCode, true, duration, req.redactValues())
		if req.Decision != nil && req.Decision.Missing == ReportNotFound && resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			if cause := ctx.Err(); cause != nil {
				failure := decisionFailure(req, 0)
				failure.Err = cause
				return 0, "", nil, sentToken, failure
			}
			if !decisionIdentity(req.Decision, resp.Request, body) || !decisionResponseSources(req.Decision, resp.Request, body) || hasJSONDecision(req.Decision) && (resp.Request == nil || resp.Request.Context().Value(decisionAttemptKey{}) != attemptID) || !decisionCredential(resp.Request, credential) {
				return 0, "", nil, sentToken, decisionFailure(req, 0)
			}
			return resp.StatusCode, "", nil, sentToken, nil
		}

		respBody, readErr := readBody(resp.Body, req.MaxBody)
		closeErr := resp.Body.Close()
		if req.Decision != nil && readErr != nil {
			cause := ctx.Err()
			if cause == nil && errors.Is(readErr, context.Canceled) {
				cause = context.Canceled
			}
			if cause == nil && errors.Is(readErr, context.DeadlineExceeded) {
				cause = context.DeadlineExceeded
			}
			if cause != nil {
				failure := decisionFailure(req, 0)
				failure.Err = cause
				return 0, "", nil, sentToken, failure
			}
		}
		if req.Decision != nil && (!decisionIdentity(req.Decision, resp.Request, body) || !decisionResponseSources(req.Decision, resp.Request, body) || (hasJSONDecision(req.Decision) && (resp.Request == nil || resp.Request.Context().Value(decisionAttemptKey{}) != attemptID)) || !decisionCredential(resp.Request, credential) || resp.StatusCode >= 300 && resp.StatusCode < 400 || readErr != nil || closeErr != nil) {
			return 0, "", nil, sentToken, decisionFailure(req, 0)
		}
		if req.Decision != nil && req.decisionProbe == nil && c.decisionRoutes[req.Decision.Route].Absence != nil && (resp.Header.Get("Content-Encoding") != "" || !utf8.Valid(respBody)) {
			return 0, "", nil, sentToken, decisionFailure(req, 0)
		}
		if req.Decision != nil && !containsStatus(req.OK, resp.StatusCode) {
			if err := decisionScreen(ctx, req, respBody); err != nil {
				return 0, "", nil, sentToken, err
			}
		}
		if err := guardDiscoveryResponse(req, httpReq, resp.StatusCode, respBody); err != nil {
			return resp.StatusCode, "", nil, sentToken, err
		}
		if errors.Is(readErr, ErrBodyTooLarge) {
			if ctx.Err() != nil {
				failure := bodyFailure(req, resp.StatusCode, ctx.Err())
				return failure.StatusCode, "", nil, sentToken, failure
			}
			return resp.StatusCode, "", nil, sentToken, ErrBodyTooLarge
		}
		if readErr != nil {
			failure := bodyFailure(req, resp.StatusCode, readErr)
			return failure.StatusCode, "", nil, sentToken, failure
		}
		if closeErr != nil {
			failure := bodyFailure(req, resp.StatusCode, closeErr)
			return failure.StatusCode, "", nil, sentToken, failure
		}
		// A non-idempotent request retries only on 429: the server has not
		// acted on it, unlike a 502/503/504 that may have reached a handler.
		// maxAttempts already forces this to never fire for Once.
		retryStatus := resp.StatusCode == http.StatusTooManyRequests ||
			(req.idempotent() && retryableStatus(resp.StatusCode))
		if retryStatus && attempt < maxAttempts {
			if serr := sleepContext(ctx, c.backoff(attempt, retryAfterHint(resp.Header))); serr != nil {
				return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Err: serr}
			}
			continue
		}
		if req.discoveryErrorStatus && !containsStatus(req.OK, resp.StatusCode) {
			respBody = nil
		}
		if req.decisionPublication != nil {
			req.decisionPublication.capture(credential, respBody)
		}
		c.captureResponse(ctx, req, resp.StatusCode, respBody)
		return resp.StatusCode, resp.Header.Get("Content-Type"), respBody, sentToken, nil
	}

	return 0, "", nil, sentToken, &APIError{Operation: req.Operation, Retryable: retryableForContext(ctx, lastRetryable), Err: sanitizeNetworkError(lastErr, req.redactValues())}
}

// retryableForContext reports retryable, unless ctx is already done: a
// canceled or expired context is why the request failed, not a transient
// server or network condition, so it is never worth a caller retrying.
func retryableForContext(ctx context.Context, retryable bool) bool {
	if ctx.Err() != nil {
		return false
	}
	return retryable
}

// isDialError reports whether err is a failed dial, found by unwrapping
// through the *url.Error that http.Client.Do returns. The server cannot
// have received a request that never established a connection, so a dial
// failure is safe to retry even for a non-idempotent request.
func isDialError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

func (c *Client) captureResponse(ctx context.Context, req Request, statusCode int, body []byte) {
	if c.capture == nil || req.Sensitive {
		return
	}
	if scope := CredentialScopeOf(ctx); scope != nil && !scope.captureAllowed() {
		return
	}
	bodyCopy := req.redactBody(body)
	c.capture(Capture{
		Operation:  req.Operation,
		Method:     req.Method,
		URL:        req.URL,
		StatusCode: statusCode,
		Body:       bodyCopy,
	})
}

func (c *Client) logRequest(ctx context.Context, req Request, httpReq *http.Request, status int, hasStatus bool, duration time.Duration, values []string) {
	if c.logger == nil {
		return
	}
	attrs := []any{"method", httpReq.Method}
	if req.Decision != nil {
		attrs = append(attrs, "operation", req.Operation, "route", req.Decision.Route)
	} else {
		attrs = append(attrs, "path", redact(httpReq.URL.Path, values))
	}
	if hasStatus {
		attrs = append(attrs, "status", status)
	}
	attrs = append(attrs, "duration", duration)
	c.logger.DebugContext(ctx, "request", attrs...)
}

// EnsureToken fetches and caches a token if the current one is missing or
// near expiry, failing with the no-token APIError (ErrAuth at the core
// layer) if the token source cannot produce a usable one. Safe for
// concurrent use.
func (c *Client) EnsureToken(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.tokenSource == nil {
		return nil
	}
	if !c.currentToken().NeedsRefresh() {
		return nil
	}
	return c.refreshToken(ctx)
}

// fetchToken calls tokenSource.Token and treats a returned empty AccessToken
// (nil error) as a failure, the same as a real error: neither refreshToken
// nor invalidateAndRefresh may swap the client's live token for one do could
// not safely send.
func (c *Client) fetchToken(ctx context.Context) (Token, error) {
	token, err := c.tokenSource.Token(ctx)
	if err != nil {
		return Token{}, err
	}
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	if token.AccessToken == "" {
		return Token{}, &APIError{StatusCode: http.StatusUnauthorized, Err: errNoToken}
	}
	return token, nil
}

// invalidateOnce drops sent from every cache the token source holds, the
// same as invalidateAndRefresh's own invalidation step, but never fetches a
// replacement: a Once request that hits a 401 is never resent, so there is
// nothing to fetch a replacement token for. It also marks the token in this
// Client's own in-memory cache as needing refresh, so a later call, on this
// Client, never resends the same rejected token; that later call fetches a
// fresh one through the ordinary EnsureToken path instead. It never clears
// AccessToken itself, only ExpiresAt, the same window invalidateAndRefresh
// avoids: a concurrent request on this shared Client that already passed
// EnsureToken must still see a token to send, never an empty string that
// makes it fail with a synthetic 401 of its own, unrelated to the real one
// this call saw. Invalidation runs only while sent is still the Client's
// current token, the same guard invalidateAndRefresh uses, so a token
// another goroutine already replaced is left alone.
func (c *Client) invalidateOnce(sent string) {
	_ = c.invalidateOnceContext(context.Background(), sent)
}
