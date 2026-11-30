package volume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/quoteinput"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/pricing"
)

// CreateVolumeInput creates a volume. QuoteCreateVolume takes the same
// Input and prices it, per the SDK's paid-write convention that a quote is
// built from the create's own code. A quote requires only ZoneID, Size, and
// VolumeTypeID, and sends EncryptionTypeID when set: Name and AutoRenew do
// not change the price and never reach the billing gateway.
type CreateVolumeInput struct {
	// Name must not match an existing volume's name exactly.
	Name string `vngcloud:"required"`
	// ZoneID is required.
	ZoneID string `vngcloud:"required"`
	// Size must be positive for a create or quote.
	Size int `vngcloud:"required"`
	// VolumeTypeID is required; use ASCII letters, digits, or hyphens.
	VolumeTypeID string `vngcloud:"required"`

	// EncryptionTypeID, optional, is an ID from ListEncryptionTypes. It is
	// sent as encryptionType on the create and on the quote, which prices
	// it. Empty sends no encryption key.
	EncryptionTypeID string

	// AutoRenew is sent as isEnableAutoRenew; false by default, so nothing
	// renews from credit without a command.
	AutoRenew bool

	// MaxPrice is VND a month; a paid CreateVolume refuses to order above
	// it. QuoteCreateVolume ignores it.
	MaxPrice float64
	// NoWait skips CreateVolume's post-create wait. QuoteCreateVolume
	// ignores it.
	NoWait bool
}

// createVolumeBody is CreateVolume's request body, built by
// buildCreateVolumeBody.
type createVolumeBody struct {
	Name              string `json:"name"`
	Size              int    `json:"size"`
	VolumeTypeID      string `json:"volumeTypeId"`
	ZoneID            string `json:"zoneId"`
	EncryptionType    string `json:"encryptionType,omitempty"`
	IsEnableAutoRenew bool   `json:"isEnableAutoRenew"`
}

// checkVolumeShape checks the shape of the fields of in that are set, under
// op's name. A zero Size passes here; the quote and the create each require
// their own set first.
func checkVolumeShape(op string, in *CreateVolumeInput) error {
	if in.Size < 0 {
		return core.InvalidInput(op, "Size", "greater than 0")
	}
	if in.VolumeTypeID != "" {
		if err := core.CheckPathID(op, "VolumeTypeID", in.VolumeTypeID); err != nil {
			return err
		}
	}
	if in.EncryptionTypeID != "" {
		return core.CheckTypeID(op, "EncryptionTypeID", in.EncryptionTypeID)
	}
	return nil
}

func buildVolumeQuoteInfo(op string, in *CreateVolumeInput) (map[string]any, error) {
	if err := core.CheckRequiredFields(op, in, "ZoneID", "Size", "VolumeTypeID"); err != nil {
		return nil, err
	}
	if err := checkVolumeShape(op, in); err != nil {
		return nil, err
	}
	return quoteinput.VolumeInfo(quoteinput.Volume{
		Size:             in.Size,
		VolumeTypeID:     in.VolumeTypeID,
		ZoneID:           in.ZoneID,
		EncryptionTypeID: in.EncryptionTypeID,
	})
}

// buildCreateVolumeBody validates in and builds the body CreateVolume sends.
// It requires every field tagged vngcloud:"required".
func buildCreateVolumeBody(op string, in *CreateVolumeInput) (createVolumeBody, error) {
	if err := core.CheckRequired(op, in); err != nil {
		return createVolumeBody{}, err
	}
	if err := checkVolumeShape(op, in); err != nil {
		return createVolumeBody{}, err
	}
	return createVolumeBody{
		Name:              in.Name,
		Size:              in.Size,
		VolumeTypeID:      in.VolumeTypeID,
		ZoneID:            in.ZoneID,
		EncryptionType:    in.EncryptionTypeID,
		IsEnableAutoRenew: in.AutoRenew,
	}, nil
}

// QuoteCreateVolume prices the volume Input would create, without ordering
// it. It requires and sends only the fields that change the price (see
// CreateVolumeInput). It ignores Input.MaxPrice and Input.NoWait, which
// govern only an actual create.
func (c *Client) QuoteCreateVolume(ctx context.Context, in *CreateVolumeInput) (*pricing.GetQuoteOutput, error) {
	return core.Scoped(ctx, "volume.QuoteCreateVolume", core.ReadScope, func(ctx context.Context) (*pricing.GetQuoteOutput, error) {
		const op = "volume.QuoteCreateVolume"
		info, err := buildVolumeQuoteInfo(op, in)
		if err != nil {
			return nil, err
		}
		return c.pricing.GetQuote(ctx, &pricing.GetQuoteInput{
			ResourceType: pricing.ResourceVolume,
			Action:       pricing.ActionCreate,
			ResourceInfo: info,
		})
	})
}

// CreateVolumeOutput is CreateVolume's result. Volume is filled from
// CreateVolume's own post-create wait unless NoWait is set, in which case it
// holds only the UUID and Name the caller gave, since the create response's
// other fields are not confirmed live. MonthlyPrice is the quote's own
// OptimumPrice, the price actually checked against Input.MaxPrice, which can
// differ from what the order itself later bills.
type CreateVolumeOutput struct {
	Volume       Volume
	MonthlyPrice float64
}

// createVolumeResponse decodes CreateVolume's response. Its only confirmed
// field is data.uuid; every other field is unverified, so this never
// decodes into the bare Volume model.
type createVolumeResponse struct {
	Data struct {
		UUID string `json:"uuid"`
	} `json:"data"`
}

// CreateVolume orders a volume. Before any request, it rejects a NaN,
// +Inf, -Inf, or negative Input.MaxPrice with core.ErrInvalidInput: the
// price guard below (quote.OptimumPrice > Input.MaxPrice) cannot compare
// any of those safely. It then lists volumes by Input.Name and refuses,
// also with core.ErrInvalidInput and before any pricing or order request,
// when one already exists with that exact name, since a rerun after an
// unclear failure must never risk ordering a second volume under the same
// name.
//
// CreateVolume builds the order body from Input with buildCreateVolumeBody
// and its price guard's quote body with buildVolumeQuoteInfo (ADR 0002
// rule 8), the same builder QuoteCreateVolume uses, so the guard prices the
// request the quote command prints. It refuses with vngcloud.ErrPriceAboveMax, ordering
// nothing, when the quote's OptimumPrice exceeds Input.MaxPrice (default
// 0). A quote response missing optimumPrice is itself an error from
// pricing.GetQuote, never a silent price of 0.
//
// The order is sent with transport.Request.Once (ADR 0003) and is never
// retried after a failure that may have already reached the server: Once
// also stops a 401 from being retried with a refreshed token and stops
// net/http from replaying a 307 or 308 redirect's method and body at the
// Location it names, either of which would otherwise resend this create.
// After any error that is not a 4xx *core.APIError, the volume may exist,
// and the caller lists volumes by Name and matches it exactly before
// ordering again.
//
// Without NoWait, CreateVolume waits up to 5 minutes, polling GetVolume
// every 2 seconds, for the new volume to reach AVAILABLE. A 404 during that
// wait keeps polling, since a volume just created may not be readable at
// once. If the volume reaches ERROR instead, or the bound runs out, or a
// read or a sleep in that wait fails, such as from a canceled ctx, the
// returned error wraps ErrFailed or ErrNotSettled and Output.Volume still
// holds the last volume a read returned, falling back to one with only the
// new UUID and Input.Name if no read ever succeeded. NoWait skips that wait
// and returns at once with Output.Volume holding only the new UUID and
// Input.Name.
func (c *Client) CreateVolume(ctx context.Context, in *CreateVolumeInput) (*CreateVolumeOutput, error) {
	return core.Scoped(ctx, "volume.CreateVolume", core.WriteScope, func(ctx context.Context) (*CreateVolumeOutput, error) {
		const op = "volume.CreateVolume"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		if err := core.CheckMaxPrice(op, in.MaxPrice); err != nil {
			return nil, err
		}
		body, err := buildCreateVolumeBody(op, in)
		if err != nil {
			return nil, err
		}
		info, err := buildVolumeQuoteInfo(op, in)
		if err != nil {
			return nil, err
		}
		if err := c.refuseIfVolumeNameExists(ctx, op, in.Name); err != nil {
			return nil, err
		}

		quote, err := c.pricing.GetQuote(ctx, &pricing.GetQuoteInput{
			ResourceType: pricing.ResourceVolume,
			Action:       pricing.ActionCreate,
			ResourceInfo: info,
		})
		if err != nil {
			return nil, err
		}
		if err := core.CheckPriceAboveMax(op, quote.OptimumPrice, in.MaxPrice); err != nil {
			return nil, err
		}

		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		var resp createVolumeResponse
		req := transport.Request{
			Operation: op,
			Method:    http.MethodPost,
			URL:       c.volumeURL("v2", []string{projectID, "volumes"}, nil),
			Body:      body,
			OK:        []int{202},
			// Once (ADR 0003): without it, a 401 would be retried once with a
			// refreshed token, and net/http would replay a 307 or 308 redirect's
			// method and body at the Location it names, either sending this
			// create a second time. A create must never be resent.
			Once: true,
		}
		status, err := c.c.DoJSONStatus(ctx, req, &resp)
		if err != nil {
			return nil, wrapAmbiguousVolumeCreateErr(op, err)
		}
		if resp.Data.UUID == "" {
			return nil, &core.APIError{Operation: op, StatusCode: status,
				Message: "create response had no id; the volume may exist, list volumes and match the name exactly before creating it again"}
		}

		fallback := Volume{UUID: resp.Data.UUID, Name: in.Name}
		if in.NoWait {
			return &CreateVolumeOutput{Volume: fallback, MonthlyPrice: quote.OptimumPrice}, nil
		}
		settled, waitErr := c.waitVolumeAvailable(ctx, op, resp.Data.UUID)
		if settled == nil {
			settled = &fallback
		}
		return &CreateVolumeOutput{Volume: *settled, MonthlyPrice: quote.OptimumPrice}, waitErr
	})
}

// wrapAmbiguousVolumeCreateErr wraps err, from the create POST just sent,
// with a hint to list volumes before creating again, unless err is already a
// 4xx *core.APIError: a 4xx means the server rejected the request outright,
// so nothing was created and the exact same call is safe to retry. Any
// other error leaves whether the volume was created unknown.
func wrapAmbiguousVolumeCreateErr(op string, err error) error {
	if err == nil {
		return nil
	}
	var apiErr *core.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
		return err
	}
	return fmt.Errorf("%s: create may have already reached the server; list volumes and match the name exactly before creating it again: %w", op, err)
}

// refuseIfVolumeNameExists refuses to order a volume named name when one
// already exists on the account, before any pricing or order request. It
// sends name as the list's own filter, which lowers how many pages a walk
// needs but is not trusted for the match itself, since that filter's
// matching behavior (exact vs. substring) is unconfirmed; every item is
// still checked for an exact Name match. It fails closed, refusing the
// create, when the filtered list's own page metadata cannot prove the walk
// saw every matching volume.
func (c *Client) refuseIfVolumeNameExists(ctx context.Context, op, name string) error {
	return core.CheckNoDuplicateName(op, "volume", name,
		func(v Volume) string { return v.Name },
		func(page int) (*core.PagedList[Volume], error) {
			projectID, err := c.c.RequireProjectID(ctx)
			if err != nil {
				return nil, err
			}
			q := url.Values{"name": {name}, "page": {strconv.Itoa(page)}, "size": {strconv.Itoa(core.DefaultPageSize)}}
			var raw json.RawMessage
			if err := c.c.DoJSON(ctx, transport.Request{Operation: "volume.ListVolumes", Method: http.MethodGet, URL: c.volumeURL("v2", []string{projectID, "volumes"}, q), OK: []int{http.StatusOK}}, &raw); err != nil {
				return nil, err
			}
			out, err := core.DecodePagedList[Volume](raw)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: incomplete volume inventory", core.ErrInvalidInput, op)
			}
			return out, nil
		}, func(v Volume) string { return v.UUID })
}

// waitVolumeAvailable is CreateVolume's post-create wait unless NoWait is
// set: it reads volumeID with GetVolume until its Status reaches AVAILABLE
// or ERROR; any other status, including a 404 (a volume just created may
// not be readable at once), keeps it polling.
func (c *Client) waitVolumeAvailable(ctx context.Context, op, volumeID string) (*Volume, error) {
	var vol *Volume
	err := poll(ctx, c.now, c.sleep,
		func(ctx context.Context) (bool, error) {
			out, err := c.GetVolume(ctx, &GetVolumeInput{VolumeID: volumeID})
			if err != nil {
				if core.IsNotFound(err) {
					return false, nil
				}
				return true, err
			}
			vol = &out.Volume
			switch {
			case vol.IsAvailable():
				return true, nil
			case isVolumeError(vol.Status):
				return true, fmt.Errorf("%w: %s: volume %s is ERROR", ErrFailed, op, volumeID)
			default:
				return false, nil
			}
		},
		func() error {
			return fmt.Errorf("%w: %s: volume %s did not reach AVAILABLE within %s; the volume exists and this create must not be repeated",
				ErrNotSettled, op, volumeID, volumeWaitBound)
		},
	)
	if err != nil && !errors.Is(err, ErrFailed) && !errors.Is(err, ErrNotSettled) {
		err = fmt.Errorf("%w: %s: volume %s: %w", ErrNotSettled, op, volumeID, err)
	}
	return vol, err
}
