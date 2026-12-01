package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// NotificationKindEmail selects email notification quota.
	NotificationKindEmail = "Email"
	// NotificationKindSMS selects SMS notification quota.
	NotificationKindSMS = "SMS"
	// QuotaStatusActive identifies an active quota.
	QuotaStatusActive = "ACTIVE"
	// QuotaStatusInTrash identifies a quota in trash.
	QuotaStatusInTrash = "IN-TRASH"
	quotaMaxBody       = 1 << 20
)

type syntheticPackage struct {
	ID       string
	Name     string
	Price    *float64
	TierID   int
	API      int
	Location int
}

func quotaResponseError(op string) error {
	return &core.APIError{Operation: op, StatusCode: http.StatusOK, Code: "InvalidResponse", Message: "quota response had invalid structure"}
}

type monitorReadCredentials []string

// quotaRead suppresses routine captures and retains only fixed error metadata.
func (c *Client) quotaRead(ctx context.Context, op string, parts ...string) (json.RawMessage, error) {
	var credentials monitorReadCredentials
	return c.quotaReadCredentials(ctx, op, "v1", &credentials, parts...)
}

func (c *Client) quotaReadCredentials(ctx context.Context, op, version string, credentials *monitorReadCredentials, parts ...string) (json.RawMessage, error) {
	raw, _, err := c.quotaRequest(ctx, transport.Request{
		Operation: op, Method: http.MethodGet, URL: c.billingRoute(version, parts), OK: []int{http.StatusOK},
	}, credentials)
	return raw, err
}

func (c *Client) quotaRequest(ctx context.Context, req transport.Request, credentials *monitorReadCredentials) (json.RawMessage, int, error) {
	raw, status, err, _ := c.quotaRequestOutcome(ctx, req, credentials)
	return raw, status, err
}

func monitorCredentialContext(ctx context.Context, credentials *monitorReadCredentials) (context.Context, *transport.CredentialScope, error) {
	scope := transport.CredentialScopeOf(ctx)
	if scope == nil {
		return ctx, nil, errors.New("credential scope missing")
	}
	for _, value := range *credentials {
		if _, err := scope.Observe(value); err != nil {
			return ctx, scope, err
		}
	}
	return ctx, scope, nil
}

func quotaTransportError(op string, status int, err error) error {
	if limit := core.CredentialLimitError(op, err); limit != nil {
		return limit
	}
	if monitorReadSDKError(err) {
		return err
	}
	if errors.Is(err, transport.ErrBodyTooLarge) {
		return monitorReadError(op, status, "ResponseTooLarge", "quota response exceeded size limit", err)
	}
	var api *core.APIError
	if errors.As(err, &api) {
		safe := *api
		safe.Operation = op
		if safe.StatusCode == 0 && status > 0 {
			safe.StatusCode = status
		}
		safe.Code = core.ResolvedCode(safe.StatusCode, "")
		if safe.Code == "" {
			safe.Code = "InvalidResponse"
		}
		safe.Message = "quota response withheld"
		safe.Err = monitorReadError(op, safe.StatusCode, safe.Code, safe.Message, api.Err).Err
		return &safe
	}
	return monitorReadError(op, status, "InvalidResponse", "quota request failed; cause withheld", err)
}

func (c *Client) quotaRequestOutcome(ctx context.Context, req transport.Request, credentials *monitorReadCredentials) (json.RawMessage, int, error, bool) {
	op := req.Operation
	ctx, scope, scopeErr := monitorCredentialContext(ctx, credentials)
	if scopeErr != nil {
		return nil, 0, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: scopeErr}, true
	}
	var raw json.RawMessage
	var sent []string
	notSent := true
	req.NotSent = &notSent
	req.Sensitive = true
	req.MaxBody = quotaMaxBody
	req.WithholdMessage = "quota response withheld"
	req.SentCredentials = &sent
	req.Redact = append(req.Redact, (*credentials)...)
	status, err := c.c.DoJSONStatus(ctx, req, &raw)
	values, scopeErr := scope.Observe("")
	*credentials = append((*credentials)[:0], values...)
	if scopeErr != nil {
		return nil, status, &core.APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: scopeErr}, notSent
	}

	if err != nil {
		return nil, status, quotaTransportError(op, status, err), notSent
	}
	if req.Once && len(bytes.TrimSpace(raw)) == 0 && (status == http.StatusOK || status == http.StatusNoContent) {
		return nil, status, nil, false
	}
	// Scrub retained strings, including description keys, before projection.
	if jsonresponse.Validate(raw) != nil {
		return nil, status, monitorReadError(op, status, "InvalidResponse", "quota response had invalid structure", nil), notSent
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil, status, monitorReadError(op, status, "InvalidResponse", "quota response had invalid structure", nil), notSent
	}
	value = c.scrubQuotaStrings(value, *credentials)
	raw, err = json.Marshal(value)
	if err != nil {
		return nil, status, monitorReadError(op, status, "InvalidResponse", "quota response had invalid structure", nil), notSent
	}
	return raw, status, nil, false
}

// Core login errors already withhold peer data. Match only direct SDK errors
// so a provider or transport wrapper cannot carry unsafe text through this gate.
func monitorReadSDKError(err error) bool {
	switch err.(type) { //nolint:errorlint // Wrapped errors may carry unsafe text and must be sanitized.
	case *core.LoginError, *core.ServiceAccountLoginError:
		return true
	}
	for _, sentinel := range []error{core.ErrTokenCache, core.ErrAuth, core.ErrInvalidConfig, context.Canceled, context.DeadlineExceeded} {
		if err == sentinel { //nolint:errorlint // Only bare safe sentinels may bypass cause withholding.
			return true
		}
	}
	return false
}

// Retain only fixed sentinels, as storage.objectAPIError does for withheld reads.
func monitorReadCause(cause error) error {
	causes := []error{errors.New("monitor: request cause withheld")}
	for _, sentinel := range []error{
		context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF,
		io.ErrClosedPipe, net.ErrClosed, syscall.ECONNREFUSED, syscall.ECONNRESET,
		transport.ErrBodyTooLarge, transport.ErrCredentialLimit, core.ErrAuth, core.ErrPermission,
		core.ErrNotFound, core.ErrRateLimited, core.ErrInvalidConfig, core.ErrInvalidInput, transport.ErrDecisionRevoked,
	} {
		if errors.Is(cause, sentinel) {
			causes = append(causes, sentinel)
		}
	}
	return errors.Join(causes...)
}

func monitorReadError(op string, status int, code, message string, cause error) *core.APIError {
	if limit := core.CredentialLimitError(op, cause); limit != nil {
		return limit
	}
	if sentinel := map[int]error{401: core.ErrAuth, 403: core.ErrPermission, 404: core.ErrNotFound, 429: core.ErrRateLimited}[status]; sentinel != nil {
		cause = errors.Join(cause, sentinel)
	}
	if classified := core.ResolvedCode(status, ""); classified != "" {
		code = classified
	}
	return &core.APIError{Operation: op, StatusCode: status, Code: code, Message: message, Err: monitorReadCause(cause)}
}

func (c *Client) scrubQuotaStrings(value any, credentials []string) any {
	switch v := value.(type) {
	case string:
		safe, _ := c.c.RedactError(v, "", credentials...)
		return safe
	case []any:
		for i := range v {
			v[i] = c.scrubQuotaStrings(v[i], credentials)
		}
	case map[string]any:
		safe := make(map[string]any, len(v))
		for k, item := range v {
			key, _ := c.c.RedactError(k, "", credentials...)
			safe[key] = c.scrubQuotaStrings(item, credentials)
		}
		return safe
	}
	return value
}

type quotaObject struct {
	fields  map[string]json.RawMessage
	invalid bool
}

func quotaObjectOf(raw json.RawMessage) *quotaObject {
	o := &quotaObject{}
	o.invalid = json.Unmarshal(raw, &o.fields) != nil || o.fields == nil
	return o
}

func (o *quotaObject) decode(key string, out any, nullable bool) {
	raw, ok := o.fields[key]
	if !ok {
		o.invalid = true
		return
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if !nullable {
			o.invalid = true
		}
		return
	}
	if json.Unmarshal(raw, out) != nil {
		o.invalid = true
	}
}

func (o *quotaObject) text(key string, nullable bool) string {
	var v string
	o.decode(key, &v, nullable)
	return v
}

// Integral decimals are accepted without converting through float64.
func (o *quotaObject) integer(key string, nullable bool) int {
	raw, ok := o.fields[key]
	if !ok {
		o.invalid = true
		return 0
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if !nullable {
			o.invalid = true
		}
		return 0
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil || len(raw) > 128 || bytes.TrimSpace(raw)[0] == '"' {
		o.invalid = true
		return 0
	}
	// Bound exponent expansion before big.Rat allocates its integer.
	if i := strings.IndexAny(n.String(), "eE"); i >= 0 {
		exponent, err := strconv.Atoi(n.String()[i+1:])
		if err != nil || exponent < -1024 || exponent > 1024 {
			o.invalid = true
			return 0
		}
	}
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		o.invalid = true
		return 0
	}
	v := r.Num().Int64()
	if int64(int(v)) != v {
		o.invalid = true
		return 0
	}
	return int(v)
}

func (o *quotaObject) flag(key string) bool {
	v := o.integer(key, false)
	if v != 0 && v != 1 {
		o.invalid = true
	}
	return v == 1
}

func (o *quotaObject) timestamp(key string) time.Time {
	value := o.text(key, false)
	v, err := time.Parse(time.RFC3339, value)
	if err != nil {
		o.invalid = true
	}
	return v
}

func (o *quotaObject) price() *float64 {
	var v *float64
	// Only price permits both absence and null.
	if _, ok := o.fields["price"]; !ok {
		return nil
	}
	o.decode("price", &v, true)
	if v != nil && *v == 0 {
		raw := strings.TrimSpace(string(o.fields["price"]))
		if i := strings.IndexAny(raw, "eE"); i >= 0 {
			raw = raw[:i]
		}
		if strings.Trim(raw, "-0.") != "" {
			o.invalid = true
		}
	}
	if v != nil && (*v < 0 || math.IsNaN(*v) || math.IsInf(*v, 0)) {
		o.invalid = true
	}
	return v
}

func (o *quotaObject) counts(nullable bool) UsageCounts {
	return UsageCounts{
		API: o.integer("api", false), Location: o.integer("location", false),
		Email: o.integer("email", false), SMS: o.integer("sms", false),
		Slack: o.integer("slack", nullable), Webhook: o.integer("webhook", nullable),
		Telegram: o.integer("telegram", nullable), Teams: o.integer("teams", nullable),
	}
}

func quotaArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || items == nil {
		return nil, false
	}
	return items, true
}

// GetQuotaUsage reads quota usage.
func (c *Client) GetQuotaUsage(ctx context.Context, in *GetQuotaUsageInput) (finalOut *GetQuotaUsageOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.GetQuotaUsage", core.ReadScope, func(ctx context.Context) (finalOut *GetQuotaUsageOutput, finalErr error) {
		const op = "monitor.GetQuotaUsage"
		raw, err := c.quotaRead(ctx, op, "quotas", "usages")
		if err != nil {
			return nil, err
		}
		o := quotaObjectOf(raw)
		u := QuotaUsage{
			FreeEmailQuota: o.integer("freeEmailQuota", false), FreeSMSQuota: o.integer("freeSmsQuota", false),
			LogSeverity: o.text("logSeverity", true), MetricSeverity: o.text("metricSeverity", true),
			SyntheticSeverity: o.text("syntheticSeverity", true), EmailSeverity: o.text("emailSeverity", true),
			SMSSeverity: o.text("smsSeverity", true), NotificationSeverity: o.text("notificationSeverity", true),
		}
		for _, kind := range []string{"log", "metric", "sms", "synthetic", "email"} {
			items, ok := quotaArray(o.fields[kind+"Usages"])
			if !ok {
				return nil, quotaResponseError(op)
			}
			switch kind {
			case "synthetic":
				u.SyntheticUsages = make([]UsageCounts, 0, len(items))
				for _, item := range items {
					obj := quotaObjectOf(item)
					counts := obj.counts(false)
					if obj.invalid {
						return nil, quotaResponseError(op)
					}
					u.SyntheticUsages = append(u.SyntheticUsages, counts)
				}
			case "email":
				u.EmailUsages = make([]NotificationUsage, 0, len(items))
				for _, item := range items {
					obj := quotaObjectOf(item)
					amount := obj.integer("amount", false)
					if obj.invalid {
						return nil, quotaResponseError(op)
					}
					u.EmailUsages = append(u.EmailUsages, NotificationUsage{Amount: amount})
				}
			default:
				if len(items) > 0 {
					u.UnmodeledKinds = append(u.UnmodeledKinds, kind)
				}
			}
		}
		if o.invalid {
			return nil, quotaResponseError(op)
		}
		return &GetQuotaUsageOutput{Usage: u}, nil

	})
}

// ListNotificationPackages reads notification packages.
func (c *Client) ListNotificationPackages(ctx context.Context, in *ListNotificationPackagesInput) (finalOut *ListNotificationPackagesOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.ListNotificationPackages", core.ReadScope, func(ctx context.Context) (finalOut *ListNotificationPackagesOutput, finalErr error) {
		var credentials monitorReadCredentials
		return c.listNotificationPackages(ctx, "monitor.ListNotificationPackages", in, &credentials)

	})
}

func (c *Client) listNotificationPackages(ctx context.Context, op string, in *ListNotificationPackagesInput, credentials *monitorReadCredentials) (*ListNotificationPackagesOutput, error) {
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	var kind string
	switch {
	case strings.EqualFold(in.Kind, NotificationKindEmail):
		kind = "email"
	case strings.EqualFold(in.Kind, NotificationKindSMS):
		kind = "sms"
	default:
		return nil, fmt.Errorf("%s: Kind must be Email or SMS: %w", op, core.ErrInvalidInput)
	}
	raw, err := c.quotaReadCredentials(ctx, op, "v1", credentials, kind, "packages")
	if err != nil {
		return nil, err
	}
	items, ok := quotaArray(raw)
	if !ok {
		return nil, quotaResponseError(op)
	}
	out := &ListNotificationPackagesOutput{Items: make([]NotificationPackage, 0, len(items))}
	for _, item := range items {
		o := quotaObjectOf(item)
		p := NotificationPackage{ID: o.text("id", false), Name: o.text("name", false), Price: o.price(), Amount: o.integer("amount", false)}
		if o.invalid || p.ID == "" {
			return nil, quotaResponseError(op)
		}
		out.Items = append(out.Items, p)
	}
	return out, nil
}

// GetSyntheticQuota reads synthetic quota.
func (c *Client) GetSyntheticQuota(ctx context.Context, in *GetSyntheticQuotaInput) (finalOut *GetSyntheticQuotaOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.GetSyntheticQuota", core.ReadScope, func(ctx context.Context) (finalOut *GetSyntheticQuotaOutput, finalErr error) {
		const op = "monitor.GetSyntheticQuota"
		var credentials monitorReadCredentials
		return c.readSyntheticQuota(ctx, op, &credentials)

	})
}

// GetSyntheticQuotaUsage reads synthetic quota usage.
func (c *Client) GetSyntheticQuotaUsage(ctx context.Context, in *GetSyntheticQuotaUsageInput) (finalOut *GetSyntheticQuotaUsageOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.GetSyntheticQuotaUsage", core.ReadScope, func(ctx context.Context) (finalOut *GetSyntheticQuotaUsageOutput, finalErr error) {
		const op = "monitor.GetSyntheticQuotaUsage"
		raw, err := c.quotaRead(ctx, op, "synthetic", "quota", "usages")
		if err != nil {
			return nil, err
		}
		o := quotaObjectOf(raw)
		usage := quotaObjectOf(o.fields["usage"])
		counts := usage.counts(false)
		u := QuotaUsageDetail{Counts: counts}
		description := quotaObjectOf(o.fields["description"])
		u.Descriptions = make(map[string]UsageDescription, len(description.fields))
		for key, item := range description.fields {
			d := quotaObjectOf(item)
			u.Descriptions[key] = UsageDescription{Name: d.text("name", false), Specs: d.text("specs", false), Unit: d.text("unit", false)}
			if d.invalid {
				return nil, quotaResponseError(op)
			}
		}
		if o.invalid || usage.invalid || description.invalid {
			return nil, quotaResponseError(op)
		}
		return &GetSyntheticQuotaUsageOutput{Usage: u}, nil

	})
}

func (c *Client) listSyntheticPackages(ctx context.Context, op string) ([]syntheticPackage, error) {
	raw, err := c.quotaRead(ctx, op, "synthetic", "packages")
	if err != nil {
		return nil, err
	}
	items, ok := quotaArray(raw)
	if !ok {
		return nil, quotaResponseError(op)
	}
	out := make([]syntheticPackage, 0, len(items))
	for _, item := range items {
		o := quotaObjectOf(item)
		p := syntheticPackage{ID: o.text("id", false), Name: o.text("name", false), Price: o.price(), TierID: o.integer("tierId", false), API: o.integer("api", false), Location: o.integer("location", false)}
		if o.invalid || p.ID == "" {
			return nil, quotaResponseError(op)
		}
		out = append(out, p)
	}
	return out, nil
}

func decodeQuota(op string, raw json.RawMessage) (Quota, error) {
	o := quotaObjectOf(raw)
	q := Quota{
		ID: o.text("id", false), Name: o.text("name", false), Type: o.text("type", false), Status: o.text("status", false), PackageID: o.text("packageId", false),
		StartTime: o.timestamp("startTime"), EndTime: o.timestamp("endTime"), CreatedAt: o.timestamp("createdAt"), UpdatedAt: o.updatedTimestamp(),
		AutoRenew: o.flag("autoRenew"), POC: o.flag("poc"), AutoRenewPeriod: o.integer("autoRenewPeriod", false),
	}
	o.decode("system", &q.System, false)
	if o.invalid || q.PackageID == "" || core.CheckPathID(op, "quota ID", q.ID) != nil {
		return Quota{}, quotaResponseError(op)
	}
	return q, nil
}

// Only the evidenced quota route's exact absence envelope permits creation.
type notificationQuotaAbsent struct{ err error }

func (e *notificationQuotaAbsent) Error() string { return e.err.Error() }
func (e *notificationQuotaAbsent) Unwrap() error { return e.err }

func notificationKind(op, kind string) (string, error) {
	if strings.EqualFold(kind, NotificationKindEmail) {
		return "email", nil
	}
	if strings.EqualFold(kind, NotificationKindSMS) {
		return "sms", nil
	}
	return "", fmt.Errorf("%s: Kind must be Email or SMS: %w", op, core.ErrInvalidInput)
}

func (o *quotaObject) updatedTimestamp() time.Time {
	if bytes.Equal(bytes.TrimSpace(o.fields["updatedAt"]), []byte("null")) {
		return time.Time{}
	}
	return o.timestamp("updatedAt")
}

// GetNotificationQuota reads notification quota.
func (c *Client) GetNotificationQuota(ctx context.Context, in *GetNotificationQuotaInput) (finalOut *GetNotificationQuotaOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.GetNotificationQuota", core.ReadScope, func(ctx context.Context) (finalOut *GetNotificationQuotaOutput, finalErr error) {
		const op = "monitor.GetNotificationQuota"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		kind, err := notificationKind(op, in.Kind)
		if err != nil {
			return nil, err
		}
		var credentials monitorReadCredentials
		q, err := c.readNotificationQuota(ctx, op, kind, &credentials)
		if err != nil {
			return nil, err
		}
		return &GetNotificationQuotaOutput{Quota: q}, nil

	})
}

func (c *Client) readNotificationQuota(ctx context.Context, op, kind string, credentials *monitorReadCredentials) (Quota, error) {
	raw, status, err := c.quotaRequest(ctx, transport.Request{
		Operation: op, Method: http.MethodGet, URL: c.billingRoute("v1", []string{kind, "quota"}), OK: []int{http.StatusOK, http.StatusNotFound},
	}, credentials)
	if err != nil {
		return Quota{}, err
	}
	if status == http.StatusNotFound {
		safe := monitorReadError(op, status, "NotFound", "quota response withheld", nil)
		obj := quotaObjectOf(raw)
		if !obj.invalid && len(obj.fields) == 1 && obj.text("message", false) == "Not found "+kind+" quota" {
			return Quota{}, &notificationQuotaAbsent{err: safe}
		}
		return Quota{}, safe
	}
	return decodeQuota(op, raw)
}

// GetNotificationQuotaUsage reads notification quota usage.
func (c *Client) GetNotificationQuotaUsage(ctx context.Context, in *GetNotificationQuotaUsageInput) (finalOut *GetNotificationQuotaUsageOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.GetNotificationQuotaUsage", core.ReadScope, func(ctx context.Context) (finalOut *GetNotificationQuotaUsageOutput, finalErr error) {
		const op = "monitor.GetNotificationQuotaUsage"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		kind, err := notificationKind(op, in.Kind)
		if err != nil {
			return nil, err
		}
		if kind == "sms" {
			return nil, fmt.Errorf("%s: SMS usage read is unsupported: %w", op, core.ErrInvalidInput)
		}
		raw, err := c.quotaRead(ctx, op, kind, "quota", "usages")
		if err != nil {
			return nil, err
		}
		obj := quotaObjectOf(raw)
		usage := quotaObjectOf(obj.fields["usage"])
		description := quotaObjectOf(obj.fields["description"])
		out := QuotaUsageDetail{Amount: usage.integer("amount", false), Descriptions: make(map[string]UsageDescription, len(description.fields))}
		for key, item := range description.fields {
			d := quotaObjectOf(item)
			out.Descriptions[key] = UsageDescription{Name: d.text("name", false), Specs: d.text("specs", false), Unit: d.text("unit", false)}
			if d.invalid {
				return nil, quotaResponseError(op)
			}
		}
		if obj.invalid || usage.invalid || description.invalid {
			return nil, quotaResponseError(op)
		}
		return &GetNotificationQuotaUsageOutput{Usage: out}, nil

	})
}
