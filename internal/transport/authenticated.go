package transport

import (
	"context"
	"errors"
	"net/http"
)

func (c *Client) doAuthenticated(ctx context.Context, req Request, client *http.Client) (status int, contentTypeResult string, bodyResult []byte, resultErr error) {
	finish := req.beginNotSent()
	defer func() { finish(resultErr) }()
	if err := c.checkDecisionRoute(req, nil); err != nil {
		return 0, "", nil, err
	}
	if err := c.precheckDecision(ctx, req); err != nil {
		return 0, "", nil, err
	}
	if err := req.checkAPIKey(); err != nil {
		return 0, "", nil, err
	}
	if req.usesToken() {
		if err := c.EnsureToken(ctx); err != nil {
			return 0, "", nil, err
		}
		if c.tokenSource != nil && c.currentToken().AccessToken == "" {
			return 0, "", nil, &APIError{Operation: req.Operation, StatusCode: http.StatusUnauthorized, Err: errNoToken}
		}
	}

	var decisionRecovered bool
	if req.Decision != nil {
		req.decisionRecovery = &decisionRecovered
		req.mutationUndo = &mutationUndo{}
		if err := c.prepareDecisionDispatch(ctx, &req); err != nil {
			return 0, "", nil, err
		}
	}
	statusCode, contentType, body, sent, err := c.send(ctx, req, client)
	if err != nil {
		if statusCode == http.StatusUnauthorized && req.usesToken() && c.tokenSource != nil {
			if invalidateErr := c.invalidateOnceContext(ctx, sent); invalidateErr != nil {
				if req.KeepObservedStatus {
					return statusCode, "", nil, bodyFailure(req, statusCode, invalidateErr)
				}
				return 0, "", nil, invalidateErr
			}
		}
		return statusCode, "", nil, err
	}
	if statusCode == http.StatusUnauthorized && req.usesToken() && c.tokenSource != nil {
		if req.Once || decisionRecovered {
			if err := c.invalidateOnceContext(ctx, sent); err != nil {
				if req.KeepObservedStatus {
					return statusCode, "", nil, bodyFailure(req, statusCode, err)
				}
				return 0, "", nil, err
			}
			return statusCode, contentType, body, nil
		}
		if err := c.invalidateAndRefresh(ctx, sent); err != nil {
			return 0, "", nil, err
		}
		decisionRecovered = true
		if err := c.prepareDecisionDispatch(ctx, &req); err != nil {
			return 0, "", nil, c.refusedAfterUnauthorized(ctx, req, err)
		}
		statusCode, contentType, body, sent, err = c.send(ctx, req, client)
		if err != nil {
			if statusCode == http.StatusUnauthorized {
				if invalidateErr := c.invalidateOnceContext(ctx, sent); invalidateErr != nil {
					if req.KeepObservedStatus {
						return statusCode, "", nil, bodyFailure(req, statusCode, invalidateErr)
					}
					return 0, "", nil, invalidateErr
				}
			}
			return statusCode, "", nil, err
		}
	}
	return statusCode, contentType, body, nil
}

func (c *Client) refusedAfterUnauthorized(ctx context.Context, req Request, err error) error {
	if !req.mutationUndo.restore(CredentialScopeOf(ctx)) || !errors.Is(err, ErrDecisionRevoked) {
		return err
	}
	return &APIError{Operation: req.Operation, StatusCode: http.StatusUnauthorized, Code: "Unauthorized", Message: unauthorizedRefusalMessage, Err: ErrDecisionRevoked}
}

func unauthorizedRefusal(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == http.StatusUnauthorized && api.Message == unauthorizedRefusalMessage && errors.Is(err, ErrDecisionRevoked)
}

const unauthorizedRefusalMessage = "request refused and the credential changed; response withheld"
