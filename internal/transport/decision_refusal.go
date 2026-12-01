package transport

import (
	"context"
	"net/http"
)

// RefusalClass names a route-owned class of definite provider refusal.
type RefusalClass uint8

const (
	// NoRefusal indicates the response is not a classified refusal.
	NoRefusal RefusalClass = iota
	// InUse identifies a refusal because the target is still in use.
	InUse
	// Busy identifies a refusal because the target is busy with an earlier change.
	Busy
	// Conflict identifies a refusal because the request conflicts with current state.
	Conflict
)

// RefusalRule describes route-specific evidence of a definite provider refusal.
type RefusalRule struct {
	Name  string
	Match func(status int, contentType string, body []byte, target DecisionTarget) RefusalClass
}

// DecisionRefusal reports a provider refusal that a route rule classified.
type DecisionRefusal struct {
	Operation  string
	StatusCode int
	Class      RefusalClass
}

// Error returns fixed text that carries no provider message.
func (*DecisionRefusal) Error() string { return "decision request refused" }

func (c *Client) decisionStatusFailure(ctx context.Context, req Request, status int, contentType string, body []byte) error {
	refusal, err := c.classifyDecisionRefusal(ctx, req, status, contentType, body)
	if err != nil {
		return err
	}
	if refusal != nil {
		return refusal
	}
	return decisionStatusError(req, status)
}

func (c *Client) classifyDecisionRefusal(ctx context.Context, req Request, status int, contentType string, body []byte) (*DecisionRefusal, error) {
	if req.Decision == nil || req.decisionProbe != nil || status < http.StatusBadRequest || status >= http.StatusInternalServerError {
		return nil, nil
	}
	rule := c.decisionRoutes[req.Decision.Route].Refusal
	if rule == nil {
		return nil, nil
	}
	if err := decisionScreen(ctx, req, body); err != nil {
		return nil, err
	}
	credentials, err := Credentials(ctx)
	if err != nil {
		return nil, err
	}
	values := make(map[string]bool, len(credentials))
	for _, value := range credentials {
		if value != "" {
			values[value] = true
		}
	}
	if unsafeAbsenceBody(body, values) {
		return nil, decisionFailure(req, 0)
	}
	switch class := rule.Match(status, contentType, body, req.Decision.Target); class {
	case NoRefusal:
		return nil, nil
	case InUse, Busy, Conflict:
		return &DecisionRefusal{Operation: req.Operation, StatusCode: status, Class: class}, nil
	default:
		return nil, decisionFailure(req, 0)
	}
}
