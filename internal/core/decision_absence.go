package core

import (
	"context"

	"danny.vn/vngcloud/internal/transport"
)

// DecisionNotFound converts matching absence proof into a not-found error.
func DecisionNotFound(ctx context.Context, operation string, request transport.DecisionRequest, proof *transport.AbsenceProof) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := transport.Credentials(ctx); err != nil {
		return &APIError{Operation: operation, Code: "InvalidResponse", Message: "credential observation failed; response withheld", Err: err}
	}
	if !proof.Matches(ctx, request, transport.Absent) {
		return &APIError{Operation: operation, Code: "InvalidResponse", Message: "invalid decision response; body withheld"}
	}
	return &APIError{Operation: operation, Code: "NotFound", StatusCode: 404, Message: "resource not found", Err: ErrNotFound}
}
