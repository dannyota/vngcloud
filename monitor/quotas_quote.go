package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

// ErrUnpriced refuses a zero quote for a package with a positive list price.
var ErrUnpriced = vngcloud.ErrUnpriced

// CreateNotificationQuotaInput requires Kind.
type CreateNotificationQuotaInput struct {
	// Kind must be Email or SMS, ignoring case.
	Kind string `vngcloud:"required"`
	// PackageID selects a package when supplied.
	PackageID string
	// MaxPrice bounds the create quote; QuoteCreateNotificationQuota ignores it.
	MaxPrice float64
	// NoWait skips the post-order wait. QuoteCreateNotificationQuota ignores it.
	NoWait bool
}

// QuotaQuote holds the quoted quota order and its pricing.
type QuotaQuote struct {
	PackageID       string
	Quantity        int
	MonthPeriod     int
	ResourceID      string
	ExpectedEndTime *time.Time
	OptimumPrice    float64
	ListPrice       float64
	GuardPrice      float64
	Currency        string
}

// QuoteCreateNotificationQuotaOutput holds the result of
// QuoteCreateNotificationQuota.
type QuoteCreateNotificationQuotaOutput = QuotaQuote

// Terms contain copied values only, so later input or catalog changes cannot
// alter the one-month resource described by either body.
type notificationCreateTerms struct {
	kind        string
	packageID   string
	monthPeriod int
	listPrice   float64
}

type notificationCreateQuoteBody struct {
	RedirectURL string `json:"redirectUrl"`
	PackageID   string `json:"packageId"`
	Quantity    int    `json:"quantity"`
}

type notificationCreateOrderBody struct {
	MonthPeriod int    `json:"monthPeriod"`
	PackageID   string `json:"packageId"`
	RedirectURL string `json:"redirectUrl"`
	Pay         bool   `json:"pay"`
}

func (t notificationCreateTerms) quoteBody() notificationCreateQuoteBody {
	return notificationCreateQuoteBody{PackageID: t.packageID, Quantity: 1}
}

func (t notificationCreateTerms) orderBody() notificationCreateOrderBody {
	return notificationCreateOrderBody{MonthPeriod: t.monthPeriod, PackageID: t.packageID, RedirectURL: "https://vmonitor.console.vngcloud.vn/quota-usages/notification", Pay: true}
}

func (c *Client) prepareNotificationCreate(ctx context.Context, op string, in *CreateNotificationQuotaInput, credentials *monitorReadCredentials) (notificationCreateTerms, error) {
	var terms notificationCreateTerms
	if err := core.CheckRequired(op, in); err != nil {
		return terms, err
	}
	kind, err := notificationKind(op, in.Kind)
	if err != nil {
		return terms, err
	}
	// Freeze caller values before the first request.
	packageID := in.PackageID
	_, err = c.readNotificationQuota(ctx, op, kind, credentials)
	if err == nil {
		return terms, fmt.Errorf("%s: a notification quota already exists: %w", op, core.ErrInvalidInput)
	}
	var absent *notificationQuotaAbsent
	if !errors.As(err, &absent) {
		return terms, err
	}
	if err := ctx.Err(); err != nil {
		return terms, err
	}
	packages, err := c.listNotificationPackages(ctx, op, &ListNotificationPackagesInput{Kind: kind}, credentials)
	if err != nil {
		var api *core.APIError
		if errors.As(err, &api) {
			safe := *api
			safe.Operation = op
			return terms, &safe
		}
		return terms, err
	}
	var selected *NotificationPackage
	seen := make(map[string]bool, len(packages.Items))
	for i := range packages.Items {
		p := &packages.Items[i]
		if seen[p.ID] {
			return terms, fmt.Errorf("%s: duplicate package IDs: %w", op, core.ErrInvalidInput)
		}
		seen[p.ID] = true
		if (packageID != "" && p.ID == packageID) || (packageID == "" && p.Price != nil && *p.Price == 0) {
			if selected != nil {
				return terms, fmt.Errorf("%s: ambiguous free package selection: %w", op, core.ErrInvalidInput)
			}
			selected = p
		}
	}
	if selected == nil {
		return terms, fmt.Errorf("%s: no matching package: %w", op, core.ErrInvalidInput)
	}
	if selected.Price == nil || strings.Contains(selected.ID, "[redacted]") {
		return terms, quotaResponseError(op)
	}
	return notificationCreateTerms{kind: kind, packageID: selected.ID, monthPeriod: 1, listPrice: *selected.Price}, nil
}

// QuoteCreateNotificationQuota estimates an Email or SMS quota order for one month.
// MaxPrice and NoWait do not affect the estimate or authorize an order.
func (c *Client) QuoteCreateNotificationQuota(ctx context.Context, in *CreateNotificationQuotaInput) (finalOut *QuoteCreateNotificationQuotaOutput, finalErr error) {
	return core.Scoped(ctx, "monitor.QuoteCreateNotificationQuota", core.ReadScope, func(ctx context.Context) (finalOut *QuoteCreateNotificationQuotaOutput, finalErr error) {
		const op = "monitor.QuoteCreateNotificationQuota"
		var credentials monitorReadCredentials
		terms, err := c.prepareNotificationCreate(ctx, op, in, &credentials)
		if err != nil {
			return nil, err
		}
		return c.quoteNotificationCreate(ctx, op, terms, &credentials)

	})
}

func (c *Client) quoteNotificationCreate(ctx context.Context, op string, terms notificationCreateTerms, credentials *monitorReadCredentials) (*QuotaQuote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, _, err := c.quotaRequest(ctx, transport.Request{Operation: op, Method: http.MethodPost, URL: c.billingRoute("v2", []string{terms.kind, "prices", "created-price"}), Body: terms.quoteBody(), Idempotent: true, SideEffectFree: true, OK: []int{http.StatusOK}}, credentials)
	if err != nil {
		return nil, err
	}
	price, err := decodeQuotaPrice(op, raw)
	if err != nil {
		return nil, err
	}
	if terms.listPrice > 0 && price == 0 {
		return nil, fmt.Errorf("%s: %w", op, ErrUnpriced)
	}
	packageID, _ := c.c.RedactError(terms.packageID, "", (*credentials)...)
	return &QuotaQuote{PackageID: packageID, Quantity: 1, MonthPeriod: terms.monthPeriod, OptimumPrice: price, ListPrice: terms.listPrice, GuardPrice: math.Max(price, terms.listPrice), Currency: "VND"}, nil
}

func decodeQuotaPrice(op string, raw json.RawMessage) (float64, error) {
	o := quotaObjectOf(raw)
	var price float64
	o.decode("optimumPrice", &price, false)
	if price == 0 {
		value := strings.TrimSpace(string(o.fields["optimumPrice"]))
		if i := strings.IndexAny(value, "eE"); i >= 0 {
			value = value[:i]
		}
		if strings.Trim(value, "-0.") != "" {
			o.invalid = true
		}
	}
	if o.invalid || price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return 0, quotaResponseError(op)
	}
	return price, nil
}

func checkNotificationPrice(op string, list, quote, maxPrice float64) error {
	if maxPrice < 0 || math.IsNaN(maxPrice) || math.IsInf(maxPrice, 0) {
		return fmt.Errorf("%s: MaxPrice must be finite and nonnegative: %w", op, core.ErrInvalidInput)
	}
	if list < 0 || quote < 0 || math.IsNaN(list) || math.IsNaN(quote) || math.IsInf(list, 0) || math.IsInf(quote, 0) {
		return quotaResponseError(op)
	}
	if list > 0 && quote == 0 {
		return fmt.Errorf("%s: %w", op, ErrUnpriced)
	}
	if math.Max(list, quote) > maxPrice {
		return fmt.Errorf("%s: %w", op, ErrPriceAboveMax)
	}
	return nil
}
