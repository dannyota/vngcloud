package core

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/transport"
)

type credentialOutcomeCause struct {
	safe        error
	original    error
	invalidated bool
}

func (e *credentialOutcomeCause) Error() string { return e.safe.Error() }
func (e *credentialOutcomeCause) Unwrap() error { return e.safe }
func (e *credentialOutcomeCause) Is(target error) bool {
	if e.invalidated {
		switch target {
		case ErrNotSettled, ErrNotFound, ErrPermission, ErrAuth, ErrRateLimited, ErrProjectNotFound, ErrProjectAmbiguous, ErrFailed, ErrHistoryIncomplete, ErrPriceAboveMax, ErrUnpriced:
			return false
		}
	}
	return errors.Is(e.original, target)
}

type scopedSafeError struct {
	message  string
	api      *APIError
	original error
}

func (e *scopedSafeError) Error() string        { return e.message }
func (e *scopedSafeError) Is(target error) bool { return errors.Is(e.original, target) }
func (e *scopedSafeError) As(target any) bool {
	api, ok := target.(**APIError)
	if !ok || e.api == nil {
		return false
	}
	*api = e.api
	return true
}

//nolint:errorlint // Inspect each error node and its own metadata.
func scopedCauseUnsafe(err error, values []string, remaining *int) bool {
	if err == nil {
		return false
	}
	if *remaining == 0 {
		return true
	}
	*remaining--
	if transport.RedactErrorText(err.Error(), values...) != err.Error() {
		return true
	}
	if api, ok := err.(*APIError); ok {
		for _, text := range []string{api.Operation, api.Code, api.Message} {
			if transport.RedactErrorText(text, values...) != text {
				return true
			}
		}
		if api.StatusCode != 0 {
			text := strconv.Itoa(api.StatusCode)
			if transport.RedactErrorText(text, values...) != text {
				return true
			}
		}
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range wrapped.Unwrap() {
			if scopedCauseUnsafe(child, values, remaining) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return scopedCauseUnsafe(wrapped.Unwrap(), values, remaining)
	}
	return false
}

func sanitizeScopedError(err error, values []string) error {
	if err == nil {
		return nil
	}
	message := transport.RedactErrorText(err.Error(), values...)
	remaining := 128
	changed := scopedCauseUnsafe(err, values, &remaining)
	var api *APIError
	var safe *APIError
	if errors.As(err, &api) {
		copy := *api
		copy.Operation = transport.RedactErrorText(copy.Operation, values...)
		copy.Code = transport.RedactErrorText(copy.Code, values...)
		copy.Message = transport.RedactErrorText(copy.Message, values...)
		for _, value := range values {
			if value != "" && copy.StatusCode != 0 && strings.Contains(strconv.Itoa(copy.StatusCode), value) {
				copy.StatusCode = 0
			}
		}
		changed = changed || copy.Operation != api.Operation || copy.Code != api.Code || copy.Message != api.Message || copy.StatusCode != api.StatusCode
		if changed {
			if copy.Err != nil {
				copy.Err = &credentialOutcomeCause{safe: errors.New("request cause withheld"), original: err}
			}
			safe = &copy
		}
	}
	if !changed {
		return err
	}
	return &scopedSafeError{message: message, api: safe, original: err}
}

// CredentialLimitError preserves observer exhaustion ahead of status mapping.
func CredentialLimitError(op string, err error) *APIError {
	if !errors.Is(err, transport.ErrCredentialLimit) {
		return nil
	}
	cause := transport.ErrCredentialLimit
	if errors.Is(err, ErrNotSettled) {
		cause = errors.Join(ErrNotSettled, cause)
	}
	return &APIError{Operation: op, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: &credentialOutcomeCause{safe: cause, original: err}}
}

//nolint:revive // Shared internal finalization primitive.
func FinalizeSnapshot(op string, scopeErr error, sent bool, resultErr *error, clear func()) bool {
	if !errors.Is(scopeErr, transport.ErrCredentialLimit) && !errors.Is(scopeErr, transport.ErrDecisionRevoked) {
		return false
	}
	var cause error
	if errors.Is(scopeErr, transport.ErrCredentialLimit) {
		cause = transport.ErrCredentialLimit
	}
	if errors.Is(scopeErr, transport.ErrDecisionRevoked) {
		cause = errors.Join(cause, transport.ErrDecisionRevoked)
	}
	message := "credential observation failed; response withheld"
	if sent {
		cause = errors.Join(ErrNotSettled, cause)
		message = ErrNotSettled.Error() + ": " + message
	}
	status, code := 0, "InvalidResponse"
	var original *APIError
	if !sent && errors.As(*resultErr, &original) && original.StatusCode == http.StatusUnauthorized && errors.Is(*resultErr, transport.ErrDecisionRevoked) {
		status, code = http.StatusUnauthorized, "Unauthorized"
		message = "request refused and the credential changed; response withheld"
	}
	*resultErr = &APIError{Operation: op, StatusCode: status, Code: code, Message: message, Err: &credentialOutcomeCause{safe: cause, original: *resultErr, invalidated: true}}
	if clear != nil {
		clear()
	}
	return true
}

//nolint:revive // Shared internal error sanitizer.
func SanitizeCredentialError(err error, values []string) error {
	return sanitizeScopedError(err, values)
}

// FinalizeCredentialScope resolves an operation from one synchronized snapshot.
func FinalizeCredentialScope(scope *transport.CredentialScope, op string, resultErr *error, output func([]string, bool, bool)) {
	if scope == nil {
		if output != nil {
			output(nil, false, false)
		}
		return
	}
	var redactionValues []string
	scope.WithFinalSnapshot(func(values, redactions []string, sent bool, scopeErr error) {
		redactionValues = append(redactionValues, values...)
		redactionValues = append(redactionValues, redactions...)
		exhausted := errors.Is(scopeErr, transport.ErrCredentialLimit) || errors.Is(scopeErr, transport.ErrDecisionRevoked)
		if output != nil {
			output(values, sent, exhausted)
		}
		FinalizeSnapshot(op, scopeErr, sent, resultErr, nil)
	})
	*resultErr = sanitizeScopedError(*resultErr, redactionValues)
}
