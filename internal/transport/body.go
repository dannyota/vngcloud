package transport

import (
	"context"
	"encoding/json"
	"errors"

	"danny.vn/vngcloud/internal/jsonresponse"
)

func decodeSuccessBody(ctx context.Context, req Request, statusCode int, body []byte, out any) (int, error) {
	if req.AllowEmptyBody && len(body) == 0 {
		if req.BodyWasEmpty != nil {
			*req.BodyWasEmpty = true
		}
		return statusCode, nil
	}
	if req.Decision != nil {
		credentials, err := Credentials(ctx)
		if err != nil {
			return 0, decisionFailure(req, 0)
		}
		if err := jsonresponse.DecodeExactScreened(body, out, req.Decision.Schema, credentials); err != nil {
			return statusCode, decisionFailure(req, statusCode)
		}
		return statusCode, nil
	}
	if out != nil && (len(body) > 0 || req.StrictJSON) {
		var err error
		if req.StrictJSON {
			err = jsonresponse.ValidateStrict(body, out)
		}
		if err == nil {
			err = json.Unmarshal(body, out)
		}
		if err != nil {
			if req.discovery {
				return statusCode, &APIError{Operation: req.Operation, StatusCode: statusCode, Code: "InvalidResponse", Message: "response failed to decode; body withheld"}
			}
			if req.Sensitive {
				failure := &APIError{Operation: req.Operation, Message: "response failed to decode; body withheld"}
				// Ordinary decoding keeps safe syntax identity and offset.
				// Strict validation retains its opaque failure contract.
				var syntax *json.SyntaxError
				if !req.StrictJSON && errors.As(err, &syntax) {
					failure.Err = sanitizeDecodeError(err)
				}
				return statusCode, failure
			}
			return statusCode, &APIError{Operation: req.Operation, Err: sanitizeDecodeError(err)}
		}
	}
	return statusCode, nil
}

func jsonBody(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func containsStatus(statuses []int, status int) bool {
	for _, candidate := range statuses {
		if candidate == status {
			return true
		}
	}
	return false
}

func bodyFailure(req Request, status int, cause error) *APIError {
	err := &APIError{Operation: req.Operation, Err: sanitizeNetworkError(cause, req.redactValues())}
	if req.KeepObservedStatus {
		err.StatusCode = status
		err.KeptObservedStatus = true
	}
	return err
}
