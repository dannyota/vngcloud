package core

import (
	"errors"
	"net/http"
	"testing"

	"danny.vn/vngcloud/internal/transport"
)

func TestDecisionRefusalRetainsAPIError(t *testing.T) {
	for _, tc := range []struct {
		status    int
		code      string
		class     transport.RefusalClass
		retryable bool
	}{
		{http.StatusBadRequest, "BadRequest", transport.InUse, false},
		{http.StatusConflict, "Conflict", transport.Busy, false},
		{http.StatusTooManyRequests, "Throttled", transport.Busy, true},
	} {
		refusal := &transport.DecisionRefusal{Operation: "loadbalancer.DeleteListener", StatusCode: tc.status, Class: tc.class}
		err := wrapTransportErr(refusal)
		var api *APIError
		var got *transport.DecisionRefusal
		if !errors.As(err, &api) || !errors.As(err, &got) || got != refusal || api.Operation != refusal.Operation || api.StatusCode != tc.status || ErrorCode(err) != tc.code || IsRetryable(err) != tc.retryable {
			t.Fatalf("status=%d api=%+v refusal=%+v err=%v", tc.status, api, got, err)
		}
	}
}
