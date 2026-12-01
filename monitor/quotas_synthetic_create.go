package monitor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

// CreateSyntheticQuotaInput requires ClassID, PackageID and Quantity.
type CreateSyntheticQuotaInput struct {
	// ClassID is required; use ASCII letters, digits, or hyphens.
	ClassID string `vngcloud:"required"`
	// PackageID must identify a package in the selected class.
	PackageID string `vngcloud:"required"`
	// Quantity must be positive and fit the selected package option.
	Quantity int `vngcloud:"required"`
	// MaxPrice bounds the create quote; QuoteCreateSyntheticQuota ignores it.
	MaxPrice float64
	// NoWait skips the post-order wait. QuoteCreateSyntheticQuota ignores it.
	NoWait bool
}

// QuoteCreateSyntheticQuotaOutput holds the result of
// QuoteCreateSyntheticQuota.
type QuoteCreateSyntheticQuotaOutput = QuotaQuote

// CreateSyntheticQuotaOutput holds the result of CreateSyntheticQuota.
type CreateSyntheticQuotaOutput struct {
	QuotaMutationOutcome
	Quota          *Quota
	Created        bool
	OrderID        string
	PaymentPending bool
	SentAt         *time.Time
}

type syntheticCreateTerms struct {
	class     SyntheticQuotaClass
	pkg       SyntheticClassPackage
	option    SyntheticClassOption
	periods   []int
	maximum   int
	payment   string
	quantity  int
	listPrice float64
}

type syntheticCreateQuoteBody struct {
	RedirectURL string   `json:"redirectUrl"`
	PackageID   string   `json:"packageId"`
	Quantity    int      `json:"quantity"`
	BuyWith     struct{} `json:"buyWith"`
}
type syntheticCreateOrderBody struct {
	syntheticCreateQuoteBody
	MonthPeriod int  `json:"monthPeriod"`
	Pay         bool `json:"pay"`
}

func (t syntheticCreateTerms) quoteBody() syntheticCreateQuoteBody {
	return syntheticCreateQuoteBody{PackageID: t.pkg.ID, Quantity: t.quantity}
}
func (t syntheticCreateTerms) orderBody() syntheticCreateOrderBody {
	body := t.quoteBody()
	body.RedirectURL = syntheticQuotaRedirect
	return syntheticCreateOrderBody{syntheticCreateQuoteBody: body, MonthPeriod: 1, Pay: true}
}
func validateSyntheticCreate(op string, in *CreateSyntheticQuotaInput, write bool) error {
	if err := core.CheckRequired(op, in); err != nil {
		return err
	}
	if err := core.CheckPathID(op, "ClassID", in.ClassID); err != nil {
		return err
	}
	if in.Quantity <= 0 {
		return fmt.Errorf("%s: Quantity must be positive: %w", op, core.ErrInvalidInput)
	}
	if write {
		return checkNotificationPrice(op, 0, 0, in.MaxPrice)
	}
	return nil
}

// readSyntheticQuotaPresence recognizes absence only on the quota route and
// only from the captured body. A detail or proxy 404 cannot authorize a write.
func (c *Client) readSyntheticQuotaPresence(ctx context.Context, op string, credentials *monitorReadCredentials) (*Quota, bool, error) {
	raw, status, err := c.quotaRequest(ctx, transport.Request{Operation: op, Method: http.MethodGet, URL: c.billingRoute("v1", []string{"synthetic", "quota"}), OK: []int{200, 404}, NoRedirect: true}, credentials)
	if err != nil {
		return nil, false, err
	}
	if status == 404 {
		obj := quotaObjectOf(raw)
		message := obj.text("message", false)
		if !obj.invalid && len(obj.fields) == 1 && message == "Not found synthetic quota" {
			return nil, true, nil
		}
		return nil, false, monitorReadError(op, 0, "InvalidResponse", "quota response withheld", nil)
	}
	q, err := decodeQuota(op, raw)
	if err == nil {
		err = syntheticQuotaTimes(op, q)
	}
	return &q, false, err
}
func (c *Client) requireSyntheticAbsent(ctx context.Context, op string, credentials *monitorReadCredentials) error {
	_, absent, err := c.readSyntheticQuotaPresence(ctx, op, credentials)
	if err != nil {
		return err
	}
	if !absent {
		return fmt.Errorf("%s: synthetic quota already exists: %w", op, core.ErrInvalidInput)
	}
	return nil
}
func (c *Client) prepareSyntheticCreate(ctx context.Context, op string, in CreateSyntheticQuotaInput, credentials *monitorReadCredentials) (syntheticCreateTerms, error) {
	var t syntheticCreateTerms
	if err := c.requireSyntheticAbsent(ctx, op, credentials); err != nil {
		return t, err
	}
	return c.resolveSyntheticTerms(ctx, op, in.ClassID, in.PackageID, in.Quantity, credentials)
}

func (c *Client) syntheticDecisionIDsSafe(credentials *monitorReadCredentials, ids ...string) bool {
	for _, id := range ids {
		safe, _ := c.c.RedactError(id, "", (*credentials)...)
		if id == "" || safe != id || strings.Contains(id, "[redacted]") {
			return false
		}
	}
	return true
}

func (c *Client) syntheticCatalogIDsSafe(credentials *monitorReadCredentials, classes []SyntheticQuotaClass, classID, packageID string) bool {
	if !c.syntheticDecisionIDsSafe(credentials, classID, packageID) {
		return false
	}
	for _, class := range classes {
		if !c.syntheticDecisionIDsSafe(credentials, class.ID) {
			return false
		}
		for _, option := range class.Options {
			if !c.syntheticDecisionIDsSafe(credentials, option.PackageID) {
				return false
			}
		}
		for _, pkg := range class.Packages {
			if !c.syntheticDecisionIDsSafe(credentials, pkg.ID) {
				return false
			}
		}
	}
	return true
}

func (c *Client) resolveSyntheticTerms(ctx context.Context, op, classID, packageID string, quantity int, credentials *monitorReadCredentials) (syntheticCreateTerms, error) {
	var t syntheticCreateTerms
	reader := quotaCompositeReader{client: c, credentials: credentials}
	raw, err := reader.read(ctx, op, "v2", "synthetic", "quota-class")
	if err != nil {
		return t, err
	}
	classes, err := decodeSyntheticClasses(op, raw)
	if err != nil {
		return t, err
	}
	if len(classes) > 64 {
		return t, quotaResponseError(op)
	}
	slices.SortFunc(classes, compareSyntheticClasses)
	for _, class := range classes {
		if core.CheckPathID(op, "ClassID", class.ID) != nil {
			return t, quotaResponseError(op)
		}
	}
	for i := range classes {
		if !c.syntheticDecisionIDsSafe(credentials, classes[i].ID) {
			return t, quotaResponseError(op)
		}
		raw, err = reader.read(ctx, op, "v2", "synthetic", "quota-class", classes[i].ID, "packages")
		if err != nil {
			return t, err
		}
		classes[i].Packages, err = decodeSyntheticClassPackages(op, raw)
		if err != nil {
			return t, err
		}
		if classes[i].ID == classID {
			t.class = classes[i]
		}
	}
	if !c.syntheticCatalogIDsSafe(credentials, classes, classID, packageID) {
		return t, quotaResponseError(op)
	}
	if t.class.ID == "" || t.class.Status != QuotaStatusActive {
		return t, lifecycleUnsupported(op, "selected synthetic class")
	}
	for _, pkg := range t.class.Packages {
		if pkg.ID == packageID {
			t.pkg = pkg
		}
	}
	if t.pkg.ID == "" {
		return t, lifecycleUnsupported(op, "selected synthetic package")
	}
	matches := 0
	for _, option := range t.class.Options {
		if option.PackageID == t.pkg.ID && option.Location == t.pkg.Location {
			t.option = option
			matches++
		}
	}
	if t.pkg.Price == nil {
		return t, quotaResponseError(op)
	}
	if matches != 1 || t.pkg.API != 1 || !indexSyntheticOffers(classes)[packageID].matches(classID, quantity, t.pkg.Location) {
		return t, lifecycleUnsupported(op, "synthetic quantity or package option")
	}
	t.quantity = quantity
	t.listPrice = *t.pkg.Price * float64(quantity)
	if math.IsNaN(t.listPrice) || math.IsInf(t.listPrice, 0) {
		return t, quotaResponseError(op)
	}
	raw, err = reader.read(ctx, op, "v1", "settings")
	if err != nil {
		return t, err
	}
	o := quotaObjectOf(raw)
	periods, ok := quotaArray(o.fields["monthPeriods"])
	if !ok {
		return t, quotaResponseError(op)
	}
	for _, period := range periods {
		item := quotaObjectOf(quotaPeriodJSON(period))
		value := item.integer("period", false)
		if item.invalid {
			return t, quotaResponseError(op)
		}
		t.periods = append(t.periods, value)
	}
	t.maximum = o.integer("maxMonthPeriodForFreeQuota", false)
	t.payment = o.text("paymentMethod", false)
	seen := map[int]bool{}
	for _, p := range t.periods {
		if p <= 0 || seen[p] {
			o.invalid = true
		}
		seen[p] = true
	}
	if o.invalid || len(t.periods) == 0 || t.maximum < 1 {
		return t, quotaResponseError(op)
	}
	slices.Sort(t.periods)
	if !slices.Contains(t.periods, 1) || len(catalogPeriods(t.periods, t.maximum, true)) != 1 {
		return t, lifecycleUnsupported(op, "synthetic month period")
	}
	if !c.syntheticCatalogIDsSafe(credentials, classes, classID, packageID) {
		return t, quotaResponseError(op)
	}
	return t, nil
}
func (c *Client) quoteSyntheticCreate(ctx context.Context, op string, t syntheticCreateTerms, credentials *monitorReadCredentials) (*QuotaQuote, error) {
	raw, _, err := c.quotaRequest(ctx, transport.Request{Operation: op, Method: http.MethodPost, URL: c.billingRoute("v2", []string{"synthetic", "prices", "created-price"}), Body: t.quoteBody(), Idempotent: true, SideEffectFree: true, OK: []int{200}, NoRedirect: true}, credentials)
	if err != nil {
		return nil, err
	}
	price, err := decodeQuotaPrice(op, raw)
	if err != nil {
		return nil, err
	}
	if t.listPrice > 0 && price == 0 {
		return nil, fmt.Errorf("%s: %w", op, ErrUnpriced)
	}
	return &QuotaQuote{PackageID: t.pkg.ID, Quantity: t.quantity, MonthPeriod: 1, ListPrice: t.listPrice, OptimumPrice: price, GuardPrice: math.Max(t.listPrice, price), Currency: "VND"}, nil
}

// QuoteCreateSyntheticQuota estimates a free offer from the account's catalog.
// Only Basic with 10 API tests and one location is live-verified.
// MaxPrice and NoWait are ignored. The quote never sends an order.
func (c *Client) QuoteCreateSyntheticQuota(ctx context.Context, in *CreateSyntheticQuotaInput) (finalOut *QuoteCreateSyntheticQuotaOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.QuoteCreateSyntheticQuota", core.ReadScope, func(ctx context.Context) (finalOut *QuoteCreateSyntheticQuotaOutput, finalErr error) {
		const op = "monitor.QuoteCreateSyntheticQuota"
		if err := validateSyntheticCreate(op, in, false); err != nil {
			return nil, err
		}
		input := *in
		var credentials monitorReadCredentials
		terms, err := c.prepareSyntheticCreate(ctx, op, input, &credentials)
		if err != nil {
			return nil, err
		}
		out, err := c.quoteSyntheticCreate(ctx, op, terms, &credentials)
		if err != nil {
			return nil, err
		}
		if out.GuardPrice != 0 {
			return nil, lifecycleUnsupported(op, "paid synthetic quota")
		}
		out.PackageID, _ = c.c.RedactError(out.PackageID, "", credentials...)
		return out, nil

	})
}

func (c *Client) syntheticCreateReconciler(op string, t syntheticCreateTerms, sentAt time.Time, credentials *monitorReadCredentials) func(context.Context) (quotaAttemptResolution, error) {
	return func(ctx context.Context) (quotaAttemptResolution, error) {
		q, absent, err := c.readSyntheticQuotaPresence(ctx, op, credentials)
		if err != nil || absent {
			return quotaAttemptResolution{}, err
		}
		if q.Status != QuotaStatusActive || q.PackageID != t.pkg.ID || q.StartTime.Before(sentAt) || !q.EndTime.After(q.StartTime) {
			return quotaAttemptResolution{}, nil
		}
		detail, err := c.readSyntheticDetail(ctx, op, *q, credentials, false)
		if err != nil {
			return quotaAttemptResolution{}, err
		}
		if detail.classID != t.class.ID || detail.API != t.quantity || detail.Location != t.option.Location || detail.Price == nil || *detail.Price != 0 {
			return quotaAttemptResolution{}, nil
		}
		return quotaAttemptResolution{confirmed: true, quota: q}, nil
	}
}
func syntheticCreateRetained(a *quotaAttempt) *CreateSyntheticQuotaOutput {
	sent := a.result.sent
	if sent == "" {
		sent = "unknown"
	}
	return &CreateSyntheticQuotaOutput{QuotaMutationOutcome: QuotaMutationOutcome{Sent: sent, Stage: "unconfirmed"}, OrderID: a.result.orderID, PaymentPending: a.result.paymentPending, SentAt: copyQuotaTime(a.result.sentAt)}
}

// CreateSyntheticQuota orders a free offer from the account's catalog once.
// Only Basic with 10 API tests and one location is live-verified. A matching
// read-back confirms creation. Concurrent matching creates cannot be
// distinguished without a provider idempotency key or order-to-quota identity.
func (c *Client) CreateSyntheticQuota(ctx context.Context, in *CreateSyntheticQuotaInput) (out *CreateSyntheticQuotaOutput, err error) {
	const op = "monitor.CreateSyntheticQuota"
	out = &CreateSyntheticQuotaOutput{QuotaMutationOutcome: QuotaMutationOutcome{Sent: "no", Stage: "preflight"}}
	status := 0
	finalized := false
	requestNotSent := false
	finishOutput := func() {
		if out.Sent == "no" && (requestNotSent || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			err = syntheticNotSentError(err)
		}
		out.Error = quotaOutcomeError(op, err, status)
	}
	defer func() {
		if !finalized {
			c.finalizeQuota(nil, "synthetic", op, &err, quotaWriteResult{}, func(bool, []string) { finishOutput() }, func(a *quotaAttemptEvidence, blocked bool) {
				if err == nil || out.Sent != "no" || a == nil {
					return
				}
				sent := a.sent
				if sent == "" {
					sent = "unknown"
				}
				out = &CreateSyntheticQuotaOutput{QuotaMutationOutcome: QuotaMutationOutcome{Sent: sent, Stage: "unconfirmed"}}
				if a.hasSentAt {
					out.SentAt = copyQuotaTime(&a.sentAt)
				}
				status = a.status
				if blocked {
					err = errors.Join(err, quotaBlockedError(op))
				}
				err = quotaPending(op, err)
			})
		}
		if errors.Is(err, transport.ErrCredentialLimit) {
			out = nil
		}
	}()
	if err = validateSyntheticCreate(op, in, true); err != nil {
		return out, err
	}
	input := *in
	if err = c.syntheticWriteProfile(op); err != nil {
		return out, err
	}
	if err = c.quotaMu.acquire(ctx); err != nil {
		return out, err
	}
	defer c.quotaMu.release()
	ctx, scope := c.quotaCredentialScope(ctx, "synthetic")
	credentials := new(monitorReadCredentials)
	var evidence quotaWriteResult
	defer func() {
		c.finalizeQuota(scope, "synthetic", op, &err, evidence, func(exhausted bool, values []string) {
			if exhausted {
				out = nil
				return
			}
			scrub := quotaWriteResult{quota: out.Quota, orderID: out.OrderID}
			c.scrubQuotaWriteResult(&scrub, values)
			out.OrderID = scrub.orderID
			if a := c.quotaAttempts["synthetic"]; a != nil {
				c.scrubQuotaWriteResult(&a.result, values)
			}
			finishOutput()
		})
		finalized = true
	}()
	if a := c.quotaAttempts["synthetic"]; a != nil {
		if a.blocked || quotaScopeExhausted(scope) {
			return syntheticCreateRetained(a), quotaBlockedError(op)
		}
		out = syntheticCreateRetained(a)
		status = a.result.status
		resolution, e := c.waitQuotaAttempt(ctx, op, a.reconcile, a.bound)
		if quotaScopeExhausted(scope) {
			return out, errors.Join(e, quotaBlockedError(op))
		}
		if e != nil {
			return out, quotaPending(op, e)
		}
		c.completeQuotaAttempt("synthetic")
		if a.key.operation != op || a.key.classID != input.ClassID || a.key.packageID != input.PackageID || a.key.quantity != input.Quantity {
			out = &CreateSyntheticQuotaOutput{QuotaMutationOutcome: QuotaMutationOutcome{Sent: "no", Stage: "preflight"}}
			status = 0
			return out, fmt.Errorf("%s: prior attempt changed intent: %w", op, core.ErrInvalidInput)
		}
		out.Quota = copyLifecycleQuota(resolution.quota)
		out.Created = true
		out.PaymentPending = false
		out.Stage = "confirmed"
		return out, nil
	}
	terms, err := c.prepareSyntheticCreate(ctx, op, input, credentials)
	if err != nil {
		return out, err
	}
	quote, err := c.quoteSyntheticCreate(ctx, op, terms, credentials)
	if err != nil {
		return out, err
	}
	if err = checkNotificationPrice(op, quote.ListPrice, quote.OptimumPrice, input.MaxPrice); err != nil {
		return out, err
	}
	if quote.GuardPrice != 0 {
		return out, lifecycleUnsupported(op, "paid synthetic quota")
	}
	fresh, err := c.resolveSyntheticTerms(ctx, op, input.ClassID, input.PackageID, input.Quantity, credentials)
	if err != nil {
		if errors.Is(err, core.ErrInvalidInput) {
			return out, fmt.Errorf("%s: final create terms changed: %w", op, ErrQuotaChanged)
		}
		return out, err
	}
	if !reflect.DeepEqual(terms, fresh) {
		return out, fmt.Errorf("%s: final create terms changed: %w", op, ErrQuotaChanged)
	}
	if err = c.requireSyntheticAbsent(ctx, op, credentials); err != nil {
		if errors.Is(err, core.ErrInvalidInput) {
			return out, fmt.Errorf("%s: final quota changed: %w", op, ErrQuotaChanged)
		}
		return out, err
	}
	if !c.syntheticDecisionIDsSafe(credentials, terms.class.ID, terms.pkg.ID, terms.option.PackageID) {
		return out, quotaResponseError(op)
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	sentAt := c.now().UTC()
	if _, e := sentAt.MarshalJSON(); e != nil {
		return out, quotaResponseError(op)
	}
	out.SentAt = &sentAt
	raw, status, sendErr, notSent := c.quotaRequestOutcome(ctx, transport.Request{Operation: op, Method: http.MethodPost, URL: c.billingRoute("v2", []string{"synthetic", "quota"}), Body: terms.orderBody(), OK: []int{200}, Once: true, KeepObservedStatus: true}, credentials)
	evidence = quotaWriteResult{sent: "unknown", status: status, sentAt: copyQuotaTime(&sentAt)}
	if status > 0 {
		evidence.sent = "yes"
	}
	if notSent {
		requestNotSent = true
		return out, sendErr
	}
	out.Sent = "unknown"
	if status > 0 {
		out.Sent = "yes"
	}
	if sendErr != nil && status >= 400 && status < 500 {
		out.Stage = "refused"
		return out, sendErr
	}
	out.Stage = "unconfirmed"
	a := &quotaAttempt{key: quotaAttemptKey{operation: op, kind: "synthetic", classID: input.ClassID, packageID: input.PackageID, quantity: input.Quantity, monthPeriod: 1}, credentials: credentials, scope: scope, bound: quotaSettlementBound, reconcile: c.syntheticCreateReconciler(op, terms, sentAt, credentials), result: quotaWriteResult{sent: out.Sent, status: status, sentAt: copyQuotaTime(&sentAt)}}
	c.recordQuotaAttempt(a)
	if sendErr != nil {
		return out, quotaPending(op, sendErr)
	}
	decoded, err := decodeSyntheticMutation(op, raw)
	if err != nil {
		return out, quotaPending(op, err)
	}
	out.OrderID = decoded.orderID
	out.PaymentPending = decoded.paymentPending
	a.result.orderID = out.OrderID
	a.result.paymentPending = out.PaymentPending
	if out.PaymentPending {
		return out, quotaPending(op, nil)
	}
	if input.NoWait {
		out.Stage = "accepted"
		return out, nil
	}
	resolution, err := c.waitQuotaAttempt(ctx, op, a.reconcile, quotaSettlementBound)
	if err != nil {
		return out, err
	}
	c.completeQuotaAttempt("synthetic")
	out.Quota = copyLifecycleQuota(resolution.quota)
	out.Created = true
	out.Stage = "confirmed"
	return out, nil
}

func copyQuotaTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
