package monitor

import (
	"context"
	"errors"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func quotaPublicOutput[T any](out *T, err error) (*T, error) {
	if errors.Is(err, transport.ErrCredentialLimit) {
		return nil, err
	}
	return out, err
}

func quotaFinalizeSnapshot(scope *transport.CredentialScope, op string, resultErr *error, output func([]string, bool, bool)) {
	if scope == nil {
		output(nil, false, false)
		return
	}
	var redactions []string
	scope.WithFinalSnapshot(func(values, extra []string, sent bool, scopeErr error) {
		redactions = append(redactions, values...)
		redactions = append(redactions, extra...)
		if !core.FinalizeSnapshot(op, scopeErr, sent, resultErr, func() {
			if sent {
				*resultErr = quotaPending(op, *resultErr)
			}
			output(values, sent, true)
		}) {
			output(values, sent, false)
		}
	})
	*resultErr = core.SanitizeCredentialError(*resultErr, redactions)
}

func (c *Client) finalizeQuota(scope *transport.CredentialScope, kind, op string, resultErr *error, evidence quotaWriteResult, output func(bool, []string), early ...func(*quotaAttemptEvidence, bool)) {
	classify := func() {
		var pending *pendingQuotaError
		if errors.As(*resultErr, &pending) && !errors.Is(*resultErr, core.ErrNotSettled) {
			*resultErr = errors.Join(core.ErrNotSettled, *resultErr)
		}
	}
	if scope == nil {
		if len(early) == 0 {
			classify()
			if output != nil {
				output(false, nil)
			}
			return
		}
		c.quotaMu.attemptMu.Lock()
		defer c.quotaMu.attemptMu.Unlock()
		a := c.quotaMu.syntheticEvidence
		var earlyScope *transport.CredentialScope
		if a != nil {
			earlyScope = a.scope
			if a.blocked {
				_, earlyScope = transport.WithCredentialScope(context.Background())
				earlyScope.RestoreBlockedMutation()
			}
		}
		quotaFinalizeSnapshot(earlyScope, op, resultErr, func(values []string, _ bool, exhausted bool) {
			blocked := a != nil && (a.blocked || exhausted)
			early[0](a, blocked)
			classify()
			if output != nil {
				output(blocked, values)
			}
		})
		return
	}
	c.quotaMu.attemptMu.Lock()
	defer c.quotaMu.attemptMu.Unlock()
	a := c.quotaAttempts[kind]
	if a != nil && a.blocked {
		scope.RestoreBlockedMutation()
	}
	quotaFinalizeSnapshot(scope, op, resultErr, func(values []string, mutationSent, exhausted bool) {
		if exhausted {
			if mutationSent {
				if a == nil {
					if c.quotaAttempts == nil {
						c.quotaAttempts = make(map[string]*quotaAttempt)
					}
					c.quotaAttempts[kind] = &quotaAttempt{result: evidence}
				}
				c.blockQuotaAttemptLocked(kind)
			}
		} else if a != nil && a.completed {
			delete(c.quotaAttempts, kind)
			if kind == "synthetic" {
				c.quotaMu.syntheticEvidence = nil
			}
		}
		classify()
		output(exhausted, values)
	})
}
