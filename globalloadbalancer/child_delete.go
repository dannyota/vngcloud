package globalloadbalancer

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/transport"
)

type deletePlan struct {
	r         *run
	target    deleteTarget
	id        string
	preflight transport.DecisionEvidence
	exact     func(context.Context) (id, status string, err error)
	listed    func(context.Context) (bool, error)
	survivors func(context.Context) error
	settled   func()
}

func (p deletePlan) execute(ctx context.Context) error {
	lock, notSent, err := p.r.c.guardedDelete(ctx, p.r.op, p.target, p.preflight)
	if err != nil {
		if definitiveWriteError(err, notSent) {
			return deleteFailure(p.r.op, err)
		}
		return notSettled("request unconfirmed")
	}
	p.r.lock = lock
	wait, cancel := context.WithTimeout(ctx, deleteWait)
	defer cancel()
	for {
		present, err := p.listed(wait)
		if err != nil {
			return notSettled("delete confirmation interrupted")
		}
		id, status, exactErr := p.exact(wait)
		switch {
		case exactErr != nil && !noInformation(exactErr):
			return notSettled("delete confirmation interrupted")
		case exactErr == nil && id != p.id:
			return notSettled("delete detail ID mismatch")
		case exactErr == nil && !deleteInProgress(status):
			return notSettled("delete status unrecognized")
		case !present && exactErr != nil:
			if p.survivors(wait) != nil {
				return notSettled("delete absence could not be proven")
			}
			p.settled()
			return nil
		}
		if !p.r.pause(wait) {
			return notSettled("delete confirmation interrupted")
		}
	}
}

func (c *Client) deletePrelude(ctx context.Context, r *run, glb string, ids map[string]string) (string, error) {
	for field, value := range ids {
		if err := validID(r.op, field, value); err != nil {
			return "", err
		}
	}
	if err := c.childProvenance(); err != nil {
		return "", err
	}
	r.decisions = true
	parent, err := r.parent(ctx, glb)
	if err != nil {
		return "", err
	}
	return r.region(ctx, parent.Package)
}

func (r *run) inPool(ctx context.Context, glb, poolID string) (wirePool, error) {
	pools, err := r.pools(ctx, glb)
	if err != nil {
		return wirePool{}, err
	}
	if len(pools) == 0 {
		return wirePool{}, fmt.Errorf("%w: the load balancer holds no pool", core.ErrNotFound)
	}
	if len(pools) != 1 || pools[0].ID != poolID {
		return wirePool{}, refuse("the load balancer must hold exactly the expected pool")
	}
	p, err := r.pool(ctx, glb, poolID)
	if err != nil {
		return p, err
	}
	if !checkPool(p, glb, poolID, "") {
		return p, refuse("the pool does not match the supported TCP configuration")
	}
	return p, nil
}

func (r *run) survivors(ctx context.Context, glb, poolID string) error {
	if _, err := r.parent(ctx, glb); err != nil {
		return err
	}
	if poolID == "" {
		return nil
	}
	_, err := r.inPool(ctx, glb, poolID)
	return err
}

// DeleteListener deletes one listener of a pool-backed Layer 4 load balancer
// and confirms its absence. It never deletes the pool. See
// docs/design/glb-pool.md.
func (c *Client) DeleteListener(ctx context.Context, in *DeleteListenerInput) (settlementResult *DeleteListenerOutput, settlementErr error) {
	return core.Scoped(ctx, "globalloadbalancer.DeleteListener", core.WriteScope, func(ctx context.Context) (settlementResult *DeleteListenerOutput, settlementErr error) {
		r := c.newRun("globalloadbalancer.DeleteListener")
		out, err := c.delListener(ctx, r, in)
		return out, settlementContext("globalloadbalancer.DeleteListener", err)
	})
}

func (c *Client) delListener(ctx context.Context, r *run, in *DeleteListenerInput) (*DeleteListenerOutput, error) {
	const op = "globalloadbalancer.DeleteListener"
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	regionID, err := c.deletePrelude(ctx, r, in.LoadBalancerID, map[string]string{"LoadBalancerID": in.LoadBalancerID, "ListenerID": in.ListenerID})
	if err != nil {
		return nil, err
	}
	l, err := r.listener(ctx, in.LoadBalancerID, in.ListenerID)
	if err != nil {
		return nil, err
	}
	all, err := r.listeners(ctx, in.LoadBalancerID)
	if err != nil {
		return nil, err
	}
	if l.ID != in.ListenerID || l.GlobalLoadBalancerID != in.LoadBalancerID || l.Protocol != wireProtocol || !deleteEligible(l.Status) || len(all) != 1 || all[0].ID != in.ListenerID || validID(op, "PoolID", l.GlobalPoolID) != nil {
		return nil, refuse("the listener is not an eligible sole TCP listener")
	}
	pool, err := r.inPool(ctx, in.LoadBalancerID, l.GlobalPoolID)
	if err != nil {
		return nil, err
	}
	if !poolStable(pool) {
		return nil, refuse("the pool is not in a stable state")
	}
	groups, err := r.groups(ctx, in.LoadBalancerID, l.GlobalPoolID)
	if err != nil {
		return nil, err
	}
	if len(groups) != 1 {
		return nil, refuse("the pool must hold exactly one member group")
	}
	groupID := groups[0].ID
	g, err := r.group(ctx, in.LoadBalancerID, l.GlobalPoolID, groupID)
	if err != nil {
		return nil, err
	}
	if !checkGroup(g, in.LoadBalancerID, l.GlobalPoolID, groupID, nil) || g.Region != regionID {
		return nil, refuse("the member group is not the expected private group in the configured region")
	}
	out := &DeleteListenerOutput{LoadBalancerID: in.LoadBalancerID, ListenerID: in.ListenerID}
	preflight, ok := r.receipt(core.DecisionGLBListenerGet, in.ListenerID)
	if !ok {
		return nil, r.invalidResponse()
	}
	plan := deletePlan{r: r, target: deleteTarget{route: core.DecisionGLBListenerDelete, parents: []string{in.LoadBalancerID}, resource: in.ListenerID, url: c.glbChildURL(in.LoadBalancerID, "global-listeners", in.ListenerID)}, preflight: preflight, id: in.ListenerID,
		exact: func(ctx context.Context) (string, string, error) {
			got, err := r.reportListener(ctx, in.LoadBalancerID, in.ListenerID)
			return got.ID, got.Status, err
		},
		listed: func(ctx context.Context) (bool, error) {
			rest, err := r.listeners(ctx, in.LoadBalancerID)
			return slices.ContainsFunc(rest, func(x wireListener) bool { return x.ID == in.ListenerID }), err
		},
		survivors: func(ctx context.Context) error {
			if err := r.survivors(ctx, in.LoadBalancerID, l.GlobalPoolID); err != nil {
				return err
			}
			rest, err := r.groups(ctx, in.LoadBalancerID, l.GlobalPoolID)
			if err != nil || !slices.ContainsFunc(rest, func(x wireGroup) bool { return x.ID == groupID }) {
				return refuse("the member group did not survive")
			}
			return nil
		},
		settled: func() { out.Deleted = true }}
	return finishDelete(out, plan.execute(ctx))
}

// DeletePool deletes one listener-free pool together with its one private
// member group and backend row, never the vServer, and confirms the pool's
// absence. See docs/design/glb-pool.md.
func (c *Client) DeletePool(ctx context.Context, in *DeletePoolInput) (settlementResult *DeletePoolOutput, settlementErr error) {
	return core.Scoped(ctx, "globalloadbalancer.DeletePool", core.WriteScope, func(ctx context.Context) (settlementResult *DeletePoolOutput, settlementErr error) {
		r := c.newRun("globalloadbalancer.DeletePool")
		out, err := c.delPool(ctx, r, in)
		return out, settlementContext("globalloadbalancer.DeletePool", err)
	})
}

func (c *Client) delPool(ctx context.Context, r *run, in *DeletePoolInput) (*DeletePoolOutput, error) {
	const op = "globalloadbalancer.DeletePool"
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	regionID, err := c.deletePrelude(ctx, r, in.LoadBalancerID, map[string]string{"LoadBalancerID": in.LoadBalancerID, "PoolID": in.PoolID})
	if err != nil {
		return nil, err
	}
	p, err := r.inPool(ctx, in.LoadBalancerID, in.PoolID)
	if err != nil {
		return nil, err
	}
	if !poolStable(p) {
		return nil, refuse("the pool is not in a stable state")
	}
	if err := r.requireNoListeners(ctx, in.LoadBalancerID); err != nil {
		return nil, err
	}
	groups, err := r.groups(ctx, in.LoadBalancerID, in.PoolID)
	if err != nil {
		return nil, err
	}
	if len(groups) != 1 {
		return nil, refuse("the pool must hold exactly one member group")
	}
	if err := validID(op, "PoolMemberID", groups[0].ID); err != nil {
		return nil, r.invalidResponse()
	}
	groupID := groups[0].ID
	g, err := r.group(ctx, in.LoadBalancerID, in.PoolID, groupID)
	if err != nil {
		return nil, err
	}
	if !checkGroup(g, in.LoadBalancerID, in.PoolID, groups[0].ID, nil) || g.Region != regionID {
		return nil, refuse("the member group is not the expected private group with one backend")
	}
	if !memberHealth(g.Status) || !memberHealth(g.Members[0].Status) {
		return nil, refuse("the backend row is not settled; wait for a health status")
	}
	out := &DeletePoolOutput{LoadBalancerID: in.LoadBalancerID, PoolID: in.PoolID}
	preflight, ok := r.receipt(core.DecisionGLBPoolGet, in.PoolID)
	if !ok {
		return nil, r.invalidResponse()
	}
	plan := deletePlan{r: r, target: deleteTarget{route: core.DecisionGLBPoolDelete, parents: []string{in.LoadBalancerID}, resource: in.PoolID, url: c.glbChildURL(in.LoadBalancerID, "global-pools", in.PoolID)}, preflight: preflight, id: in.PoolID,
		exact: func(ctx context.Context) (string, string, error) {
			got, err := r.reportPool(ctx, in.LoadBalancerID, in.PoolID)
			return got.ID, got.Status, err
		},
		listed: func(ctx context.Context) (bool, error) {
			rest, err := r.pools(ctx, in.LoadBalancerID)
			return slices.ContainsFunc(rest, func(x wirePool) bool { return x.ID == in.PoolID }), err
		},
		survivors: func(ctx context.Context) error {
			if err := r.survivors(ctx, in.LoadBalancerID, ""); err != nil {
				return err
			}
			rest, err := r.groups(ctx, in.LoadBalancerID, in.PoolID)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(rest, func(x wireGroup) bool { return x.ID == groupID }) {
				return refuse("the member group is still listed")
			}
			return nil
		},
		settled: func() { out.Deleted = true }}
	return finishDelete(out, plan.execute(ctx))
}

func finishDelete[T any](out *T, err error) (*T, error) {
	if err == nil {
		return out, nil
	}
	if unsettled(err) {
		return out, err
	}
	return nil, err
}

func poolStable(p wirePool) bool {
	return deleteEligible(p.Status) && p.Health != nil && deleteEligible(p.Health.Status)
}

func unsettled(err error) bool { return errors.Is(err, ErrNotSettled) }
