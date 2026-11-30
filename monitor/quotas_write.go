package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

// CreateNotificationQuotaOutput contains no checkout URL. Quota is present
// only after a read confirms settlement; NoWait leaves it nil.
type CreateNotificationQuotaOutput struct {
	Quota          *Quota
	OrderID        string
	PaymentPending bool
}

// The semaphore is initialized lazily so a Client's zero state stays usable.
type quotaWriteLock struct {
	once  sync.Once
	token chan struct{}
	// Membership has a short lock so canceled callers can retain send evidence.
	attemptMu         sync.Mutex
	syntheticEvidence *quotaAttemptEvidence
}

type quotaAttemptEvidence struct {
	sentAt    time.Time
	hasSentAt bool
	key       quotaAttemptKey
	sent      string
	status    int
	blocked   bool
	scope     *transport.CredentialScope
}

func (l *quotaWriteLock) acquire(ctx context.Context) error {
	l.once.Do(func() { l.token = make(chan struct{}, 1) })
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			l.release()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *quotaWriteLock) release() { <-l.token }

// Keys describe the side effect, not the price estimate or caller wait policy.
// Additional baseline fields let extension and lifecycle writes share the ledger.
type quotaAttemptKey struct {
	operation       string
	classID         string
	action          string
	kind            string
	packageID       string
	monthPeriod     int
	quotaID         string
	expectedEndTime time.Time
	status          string
	autoRenew       bool
	autoRenewPeriod int
	poc             bool
	quantity        int
	enabled         bool
	purge           bool
}

func (key quotaAttemptKey) matches(other quotaAttemptKey) bool {
	expiryMatches := key.expectedEndTime.Equal(other.expectedEndTime)
	key.expectedEndTime = time.Time{}
	other.expectedEndTime = time.Time{}
	return expiryMatches && key == other
}

type quotaWriteResult struct {
	sent           string
	sentAt         *time.Time
	status         int
	quota          *Quota
	orderID        string
	paymentPending bool
	stage          string
	changed        bool
	purged         bool
}

type quotaAttemptResolution struct {
	confirmed bool
	rejected  error
	quota     *Quota
}

type quotaAttempt struct {
	key         quotaAttemptKey
	result      quotaWriteResult
	credentials *monitorReadCredentials
	scope       *transport.CredentialScope
	bound       time.Duration
	blocked     bool
	completed   bool
	// A read failure is inconclusive. Only an evidenced rejection may set rejected.
	reconcile func(context.Context) (quotaAttemptResolution, error)
}

func (c *Client) quotaCredentialScope(ctx context.Context, kind string) (context.Context, *transport.CredentialScope) {
	attempt := c.quotaAttempts[kind]
	if attempt != nil && attempt.scope != nil {
		ctx = transport.ContextWithCredentialScope(ctx, attempt.scope)
	}
	ctx, scope := transport.WithCredentialScope(ctx)
	if attempt != nil {
		if attempt.blocked {
			scope.RestoreBlockedMutation()
		} else {
			scope.RestoreMutationEvidence()
		}
	}
	return ctx, scope
}

func quotaScopeExhausted(scope *transport.CredentialScope) bool {
	_, err := scope.Observe("")
	return errors.Is(err, transport.ErrCredentialLimit)
}

func quotaBlockedError(op string) error {
	return quotaPending(op, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: transport.ErrCredentialLimit})
}

func (c *Client) blockQuotaAttemptLocked(kind string) {
	a := c.quotaAttempts[kind]
	if a == nil {
		return
	}
	result := quotaWriteResult{sent: a.result.sent, status: a.result.status, sentAt: a.result.sentAt}
	*a = quotaAttempt{blocked: true, result: result}
	if kind == "synthetic" {
		evidence := &quotaAttemptEvidence{sent: result.sent, status: result.status, blocked: true}
		if result.sentAt != nil {
			evidence.sentAt, evidence.hasSentAt = *result.sentAt, true
		}
		c.quotaMu.syntheticEvidence = evidence
	}
}

type pendingQuotaError struct {
	op    string
	cause error
}

func (e *pendingQuotaError) Error() string {
	return e.op + ": quota attempt remains unresolved; reconcile reads and inspect billing before another write"
}

func (e *pendingQuotaError) Unwrap() error { return e.cause }

func quotaPending(op string, cause error) error {
	var api *core.APIError
	if errors.As(cause, &api) && api.Operation != op {
		safe := *api
		safe.Operation = op
		safe.Err = cause
		cause = &safe
	}
	return &pendingQuotaError{op: op, cause: cause}
}

// reconcileQuotaAttempt runs under quotaMu, before preparation of any new write.
// A changed request can resolve the ledger but cannot claim the prior result.
func (c *Client) reconcileQuotaAttempt(ctx context.Context, key quotaAttemptKey) (*quotaWriteResult, error, bool) {
	attempt := c.quotaAttempts[key.kind]
	if attempt == nil {
		return nil, nil, false
	}
	var resolution quotaAttemptResolution
	var err error
	if attempt.bound > 0 {
		resolution, err = c.waitQuotaAttempt(ctx, key.operation, attempt.reconcile, attempt.bound)
	} else {
		resolution, err = attempt.reconcile(ctx)
	}
	if attempt.scope != nil && quotaScopeExhausted(attempt.scope) {
		return &attempt.result, errors.Join(err, quotaBlockedError(key.operation)), true
	}
	if err != nil {
		return &attempt.result, quotaPending(key.operation, err), true
	}
	if resolution.rejected != nil {
		c.completeQuotaAttempt(key.kind)
		return nil, resolution.rejected, true
	}
	if !resolution.confirmed {
		return &attempt.result, quotaPending(key.operation, nil), true
	}
	c.completeQuotaAttempt(key.kind)
	if !key.matches(attempt.key) {
		return nil, fmt.Errorf("%s: prior %s attempt confirmed a changed quota state; reread before another write: %w", key.operation, attempt.key.operation, core.ErrInvalidInput), true
	}
	result := attempt.result
	result.quota = resolution.quota
	if result.stage != "" {
		result.stage = "settled"
		result.changed = attempt.key.operation != "monitor.DeleteNotificationQuota"
	}
	result.paymentPending = false
	return &result, nil, true
}

func (c *Client) recordQuotaAttempt(attempt *quotaAttempt) {
	c.quotaMu.attemptMu.Lock()
	defer c.quotaMu.attemptMu.Unlock()
	if c.quotaAttempts == nil {
		c.quotaAttempts = make(map[string]*quotaAttempt)
	}
	c.quotaAttempts[attempt.key.kind] = attempt
	if attempt.key.kind == "synthetic" {
		evidence := &quotaAttemptEvidence{key: attempt.key, sent: attempt.result.sent, status: attempt.result.status, scope: attempt.scope}
		if attempt.result.sentAt != nil {
			evidence.sentAt = *attempt.result.sentAt
			evidence.hasSentAt = true
		}
		c.quotaMu.syntheticEvidence = evidence
	}
}

func createQuotaOutput(result *quotaWriteResult) *CreateNotificationQuotaOutput {
	if result == nil {
		return nil
	}
	out := &CreateNotificationQuotaOutput{OrderID: result.orderID, PaymentPending: result.paymentPending}
	if result.quota != nil {
		q := *result.quota
		out.Quota = &q
	}
	return out
}

// sendQuotaMutation uses transport send evidence and known 4xx refusals.
func (c *Client) sendQuotaMutation(ctx context.Context, req transport.Request, credentials *monitorReadCredentials) ([]byte, bool, error) {
	req.Once = true
	raw, status, err, notSent := c.quotaRequestOutcome(ctx, req, credentials)
	if err == nil {
		return raw, false, nil
	}
	if notSent {
		return nil, true, err
	}
	var api *core.APIError
	definite := status >= 400 && status < 500
	if errors.As(err, &api) {
		safe := *api
		safe.Err = monitorReadCause(api.Err)
		err = &safe
	} else {
		err = monitorReadError(req.Operation, status, "RequestFailed", "quota request failed", err)
	}
	return nil, definite, err
}

func (c *Client) requireNotificationAbsent(ctx context.Context, op, kind string, credentials *monitorReadCredentials) error {
	_, err := c.readNotificationQuota(ctx, op, kind, credentials)
	var absent *notificationQuotaAbsent
	if errors.As(err, &absent) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: a notification quota already exists: %w", op, core.ErrInvalidInput)
}

func decodeQuotaOrder(op string, raw []byte, redirect string) (quotaWriteResult, error) {
	obj := quotaObjectOf(raw)
	orderID := obj.text("orderId", true)
	payment := obj.text("paymentUrl", true)
	if obj.invalid {
		return quotaWriteResult{}, quotaResponseError(op)
	}
	return quotaWriteResult{orderID: orderID, paymentPending: payment != "" && payment != redirect}, nil
}

// CreateNotificationQuota orders one month of Email or SMS capacity. MaxPrice defaults
// to zero and guards the higher of list and quote prices. Each mutation is sent
// once. An unresolved result, including NoWait, blocks further writes on this
// kind until a read confirms it. Clients and processes do not share this ledger.
func (c *Client) CreateNotificationQuota(ctx context.Context, in *CreateNotificationQuotaInput) (out *CreateNotificationQuotaOutput, err error) {
	const op = "monitor.CreateNotificationQuota"
	finalized := false
	defer func() {
		if !finalized {
			c.finalizeQuota(nil, "", op, &err, quotaWriteResult{}, nil)
		}
	}()
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	input := *in
	kind, err := notificationKind(op, input.Kind)
	if err != nil {
		return nil, err
	}
	if err := checkNotificationPrice(op, 0, 0, input.MaxPrice); err != nil {
		return nil, err
	}
	if err := c.quotaMu.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.quotaMu.release()
	ctx, scope := c.quotaCredentialScope(ctx, kind)
	credentials := new(monitorReadCredentials)
	if attempt := c.quotaAttempts[kind]; attempt != nil && attempt.credentials != nil {
		credentials = attempt.credentials
	}
	defer func() {
		c.finalizeQuota(scope, kind, op, &err, quotaWriteResult{sent: "unknown"}, func(exhausted bool, values []string) {
			if exhausted {
				out = nil
			}
			if out != nil {
				c.scrubQuotaWriteResult(&quotaWriteResult{quota: out.Quota}, values)
				out.OrderID, _ = c.c.RedactError(out.OrderID, "", values...)
			}
			if attempt := c.quotaAttempts[kind]; attempt != nil {
				c.scrubQuotaWriteResult(&attempt.result, values)
			}
		})
		finalized = true
	}()
	if attempt := c.quotaAttempts[kind]; attempt != nil && (attempt.blocked || quotaScopeExhausted(scope)) {
		return &CreateNotificationQuotaOutput{}, quotaBlockedError(op)
	}
	key := quotaAttemptKey{operation: op, kind: kind, packageID: input.PackageID, monthPeriod: 1}
	// An omitted package means the original resolved default while reconciling,
	// rather than permission to resolve a different catalog default and reorder.
	if attempt := c.quotaAttempts[kind]; attempt != nil && input.PackageID == "" {
		key.packageID = attempt.key.packageID
	}
	if result, err, handled := c.reconcileQuotaAttempt(ctx, key); handled {
		if quotaScopeExhausted(scope) {
			return createQuotaOutput(result), err
		}
		if err != nil && errors.Is(err, core.ErrInvalidInput) {
			return nil, err
		}
		// A different operation must not expose its result as a create result.
		if attempt := c.quotaAttempts[kind]; attempt != nil && !attempt.completed && !key.matches(attempt.key) {
			return nil, err
		}
		return createQuotaOutput(result), err
	}
	terms, err := c.prepareNotificationCreate(ctx, op, &input, credentials)
	if err != nil {
		return nil, err
	}
	quote, err := c.quoteNotificationCreate(ctx, op, terms, credentials)
	if err != nil {
		return nil, err
	}
	if err := checkNotificationPrice(op, terms.listPrice, quote.OptimumPrice, input.MaxPrice); err != nil {
		return nil, err
	}
	if err := c.requireNotificationAbsent(ctx, op, kind, credentials); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	safePackageID, _ := c.c.RedactError(terms.packageID, "", (*credentials)...)
	if safePackageID != terms.packageID {
		return nil, quotaResponseError(op)
	}
	key.packageID = terms.packageID
	attempt := &quotaAttempt{key: key, credentials: credentials, scope: scope, reconcile: c.notificationCreateReconciler(op, terms, credentials)}
	body := terms.orderBody()
	raw, definite, sendErr := c.sendQuotaMutation(ctx, transport.Request{Operation: op, Method: http.MethodPost, URL: c.billingRoute("v1", []string{kind, "quota"}), Body: body, OK: []int{http.StatusOK}}, credentials)
	if definite {
		return nil, sendErr
	}
	c.recordQuotaAttempt(attempt)
	if sendErr != nil {
		return createQuotaOutput(&attempt.result), quotaPending(op, sendErr)
	}
	result, err := decodeQuotaOrder(op, raw, body.RedirectURL)
	if err != nil {
		return createQuotaOutput(&attempt.result), quotaPending(op, err)
	}
	attempt.result = result
	if result.paymentPending {
		return createQuotaOutput(&result), quotaPending(op, nil)
	}
	if input.NoWait {
		return createQuotaOutput(&result), nil
	}
	resolution, err := c.waitQuotaAttempt(ctx, op, attempt.reconcile, quotaSettlementBound)
	if err != nil {
		return createQuotaOutput(&result), err
	}
	c.completeQuotaAttempt(kind)
	result.quota = resolution.quota
	return createQuotaOutput(&result), nil
}

func (c *Client) scrubQuotaWriteResult(result *quotaWriteResult, credentials monitorReadCredentials) {
	result.orderID, _ = c.c.RedactError(result.orderID, "", credentials...)
	if q := result.quota; q != nil {
		for _, field := range []*string{&q.ID, &q.Name, &q.Type, &q.Status, &q.PackageID} {
			*field, _ = c.c.RedactError(*field, "", credentials...)
		}
	}
}

// Callers hold quotaMu; the short lock also protects early-error readers.
func (c *Client) completeQuotaAttempt(kind string) {
	c.quotaMu.attemptMu.Lock()
	defer c.quotaMu.attemptMu.Unlock()
	if a := c.quotaAttempts[kind]; a != nil {
		a.completed = true
	}
}
