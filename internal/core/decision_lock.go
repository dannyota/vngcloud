package core

import (
	"context"

	"danny.vn/vngcloud/internal/transport"
)

// CheckLockCredential refuses unless the bearer that would be sent now is the one the lock was bound with.
func (c *Client) CheckLockCredential(ctx context.Context, operation string, lock *transport.TargetLock) error {
	if c.err != nil {
		return c.err
	}
	return wrapTransportErr(c.transport.CheckLockCredential(ctx, operation, lock))
}
