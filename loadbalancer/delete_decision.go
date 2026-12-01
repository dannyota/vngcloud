package loadbalancer

import (
	"context"
	"errors"
	"fmt"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

func lbReadyForWrite(status string) bool { return status == lbStatusCreated || status == lbStatusError }

func (d *decisionTarget) waitReady(ctx context.Context) ([]transport.DecisionEvidence, error) {
	var receipts []transport.DecisionEvidence
	err := poll(ctx, d.c.now, d.c.sleep, 0, preWritePollInterval, preWriteBound,
		func(ctx context.Context) (bool, error) {
			lbStatus, lbEvidence, err := d.loadBalancer(ctx)
			if err != nil {
				return true, err
			}
			if !lbReadyForWrite(lbStatus) {
				return false, nil
			}
			status, evidence, err := d.child(ctx)
			if err != nil {
				return true, err
			}
			if isChildBusy(status) {
				return false, nil
			}
			receipts = []transport.DecisionEvidence{lbEvidence, evidence}
			return true, nil
		},
		func() error {
			return fmt.Errorf("%w: %s: load balancer %s or %s %s is not ready within %s; nothing sent",
				ErrBusy, d.op, d.lbID, d.kind, d.id, preWriteBound)
		},
	)
	return receipts, err
}

func (d *decisionTarget) deleteURL() string {
	if d.kind == "" {
		return d.c.lbURL([]string{d.project, "loadBalancers", d.lbID}, nil)
	}
	return d.c.lbURL([]string{d.project, "loadBalancers", d.lbID, d.kind + "s", d.id}, nil)
}

func (c *Client) deleteChild(ctx context.Context, op, lbID, kind, id string, noWait bool, guard func(context.Context, *decisionTarget) ([]transport.DecisionEvidence, error)) (accepted bool, err error) {
	project, err := c.decisionProjectID(ctx)
	if err != nil {
		return false, err
	}
	d := c.newDecisionTarget(op, project, lbID, kind, id)
	route := core.DecisionListenerDelete
	if kind == "pool" {
		route = core.DecisionPoolDelete
	}
	prepare := func(original *transport.TargetLock) (transport.DecisionRequest, error) {
		d.lock = nil
		receipts, err := d.waitReady(ctx)
		if err != nil {
			return transport.DecisionRequest{}, err
		}
		if guard != nil {
			extra, err := guard(ctx, d)
			if err != nil {
				return transport.DecisionRequest{}, err
			}
			receipts = append(receipts, extra...)
		}
		if original != nil {
			if err := c.c.CheckLockCredential(ctx, op, original); err != nil {
				return transport.DecisionRequest{}, err
			}
		}
		return d.bind(ctx, route, d.deleteURL(), receipts)
	}
	write, err := prepare(nil)
	if err != nil {
		return false, err
	}
	if err = d.send(ctx, write); refusedAs(err, transport.Busy) {
		original := d.lock
		if err = c.c.CheckLockCredential(ctx, op, original); err != nil {
			return false, err
		}
		again, err := prepare(original)
		if err != nil {
			return false, err
		}
		if err := d.send(ctx, again); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	if noWait {
		return true, nil
	}
	return true, d.waitChildDeleted(ctx)
}

func refusedAs(err error, class transport.RefusalClass) bool {
	var refusal *transport.DecisionRefusal
	return errors.As(err, &refusal) && refusal.Class == class
}

func (d *decisionTarget) waitChildDeleted(ctx context.Context) error {
	err := poll(ctx, d.c.now, d.c.sleep, 0, childPollInterval, childBound,
		func(ctx context.Context) (bool, error) {
			rows, _, err := d.list(ctx, d.listRoute, d.kind+"s")
			if err != nil {
				return true, err
			}
			listed := false
			for _, row := range rows {
				listed = listed || row.UUID == d.id
			}
			if listed {
				status, _, err := d.child(ctx)
				if err != nil {
					return true, err
				}
				if status == lbStatusError {
					return true, fmt.Errorf("%w: %s: %s %s is ERROR", ErrFailed, d.op, d.kind, d.id)
				}
				return false, nil
			}
			status, _, err := d.loadBalancer(ctx)
			if core.IsNotFound(err) {
				return true, fmt.Errorf("%w: %s: load balancer %s is gone, so %s %s cannot be confirmed; delete was sent and a rerun is safe", ErrNotSettled, d.op, d.lbID, d.kind, d.id)
			}
			if err != nil {
				return true, err
			}
			switch status {
			case lbStatusError:
				return true, fmt.Errorf("%w: %s: load balancer %s is ERROR", ErrFailed, d.op, d.lbID)
			case lbStatusCreated:
				return true, nil
			default:
				return false, nil
			}
		},
		func() error {
			return fmt.Errorf("%w: %s: %s %s did not settle within %s; delete was sent and a rerun is safe",
				ErrNotSettled, d.op, d.kind, d.id, childBound)
		},
	)
	return wrapNotSettled(d.op, d.kind+" "+d.id, err)
}

func (d *decisionTarget) waitLoadBalancerDeleted(ctx context.Context, wasError bool) error {
	err := poll(ctx, d.c.now, d.c.sleep, 0, lbDeletePollInterval, lbDeleteBound,
		func(ctx context.Context) (bool, error) {
			status, _, err := d.loadBalancer(ctx)
			if err != nil {
				if core.IsNotFound(err) {
					return true, nil
				}
				return true, err
			}
			if status == lbStatusError && !wasError {
				return true, fmt.Errorf("%w: %s: load balancer %s is ERROR", ErrFailed, d.op, d.lbID)
			}
			return false, nil
		},
		func() error {
			return fmt.Errorf("%w: %s: load balancer %s did not reach 404 within %s; delete was sent and a rerun is safe",
				ErrNotSettled, d.op, d.lbID, lbDeleteBound)
		},
	)
	return wrapNotSettled(d.op, "load balancer "+d.lbID, err)
}
