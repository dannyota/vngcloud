package loadbalancer

import (
	"context"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

// lbDeletePollInterval and lbDeleteBound time DeleteLoadBalancer's
// post-delete wait, per the design's wait table.
const (
	lbDeletePollInterval = 10 * time.Second
	lbDeleteBound        = 15 * time.Minute
)

// DeleteLoadBalancerInput identifies the load balancer to delete.
type DeleteLoadBalancerInput struct {
	// LoadBalancerID is required; use ASCII letters, digits, or hyphens.
	LoadBalancerID string `vngcloud:"required"`

	// NoWait skips the post-operation wait.
	NoWait bool
}

// DeleteLoadBalancerOutput carries no result fields.
type DeleteLoadBalancerOutput struct{}

// DeleteLoadBalancer deletes a load balancer. It reads the load balancer
// first: a 404 there is returned as core.ErrNotFound, and a load balancer
// already lbStatusDeleting is waited on below without a second DELETE, since
// an earlier call already sent it. What the server does with the load
// balancer's listeners and pools, if any exist, is not decided by this SDK;
// the server's own behavior applies.
//
// The DELETE keeps the transport's normal retries (DELETE is idempotent); a
// retry that finds the load balancer already gone returns core.ErrNotFound.
//
// Without NoWait, DeleteLoadBalancer then waits up to 15 minutes, polling
// every 10 seconds, for a 404 whose JSON message names the load balancer;
// any other 404 ends the wait as ErrNotSettled. If a read shows
// lbStatusError instead, the returned error wraps ErrFailed; if the bound
// runs out, or a read or a sleep fails, such as from a canceled ctx, it
// wraps ErrNotSettled, whose message says a rerun is safe: DeleteLoadBalancer
// always reads first. A load balancer that was already ERROR when the call
// began is not failed by that status: it is deleted like any other and the
// wait ends at 404.
func (c *Client) DeleteLoadBalancer(ctx context.Context, in *DeleteLoadBalancerInput) (*DeleteLoadBalancerOutput, error) {
	const op = "loadbalancer.DeleteLoadBalancer"
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	if err := core.CheckPathID(op, "LoadBalancerID", in.LoadBalancerID); err != nil {
		return nil, err
	}
	return core.Scoped(ctx, op, core.WriteScope, func(ctx context.Context) (*DeleteLoadBalancerOutput, error) {
		return c.deleteLoadBalancer(ctx, op, in)
	})
}

func (c *Client) deleteLoadBalancer(ctx context.Context, op string, in *DeleteLoadBalancerInput) (*DeleteLoadBalancerOutput, error) {
	unlock, err := c.lockLoadBalancer(ctx, in.LoadBalancerID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	project, err := c.decisionProjectID(ctx)
	if err != nil {
		return nil, err
	}
	d := c.newDecisionTarget(op, project, in.LoadBalancerID, "", "")
	status, evidence, err := d.loadBalancer(ctx)
	if err != nil {
		return nil, err
	}
	if status != lbStatusDeleting {
		write, err := d.bind(ctx, core.DecisionLoadBalancerDelete, d.deleteURL(), []transport.DecisionEvidence{evidence})
		if err != nil {
			return nil, err
		}
		if err := d.send(ctx, write); err != nil {
			return nil, err
		}
	}
	if in.NoWait {
		return &DeleteLoadBalancerOutput{}, nil
	}
	if err := d.waitLoadBalancerDeleted(ctx, status == lbStatusError); err != nil {
		return &DeleteLoadBalancerOutput{}, err
	}
	return &DeleteLoadBalancerOutput{}, nil
}
