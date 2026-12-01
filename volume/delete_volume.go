package volume

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
)

// DeleteVolumeInput identifies the volume to delete. Delete destroys the
// volume's data; there is no undo.
type DeleteVolumeInput struct {
	// VolumeID is required; use ASCII letters, digits, or hyphens.
	VolumeID string `vngcloud:"required"`

	// NoWait skips the post-operation wait.
	NoWait bool
}

// DeleteVolumeOutput carries no result fields.
type DeleteVolumeOutput struct{}

// DeleteVolume deletes an unattached volume after verifying its state.
func (c *Client) DeleteVolume(ctx context.Context, in *DeleteVolumeInput) (*DeleteVolumeOutput, error) {
	const op = "volume.DeleteVolume"
	if err := core.CheckRequired(op, in); err != nil {
		return nil, err
	}
	if err := core.CheckPathID(op, "VolumeID", in.VolumeID); err != nil {
		return nil, err
	}

	return core.Scoped(ctx, op, core.WriteScope, func(ctx context.Context) (*DeleteVolumeOutput, error) {
		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		current, evidence, read, err := c.readVolumeDecision(ctx, op, in.VolumeID, projectID, nil)
		if proof := evidence.Absence(); proof != nil {
			return nil, core.DecisionNotFound(ctx, op, read, proof)
		}
		if err != nil {
			return nil, err
		}
		volume := Volume{Status: current.Data.Status}
		if volume.IsInUse() || current.Data.ServerID != nil && *current.Data.ServerID != "" || current.Data.ServerIDList != nil && len(*current.Data.ServerIDList) > 0 {
			return nil, fmt.Errorf("%w: %s: volume %s is attached to a server; detach it first", ErrVolumeInUse, op, in.VolumeID)
		}
		if current.Data.ServerID == nil {
			if _, err := transport.SelectSource(ctx, evidence, transport.ReplyField{Pointer: "/data/serverId"}); err != nil {
				return nil, invalidVolumeResponse(op)
			}
		}
		if current.Data.ServerIDList == nil || len(*current.Data.ServerIDList) != 0 || len(current.Data.ServerNameList) != 0 || (!volume.IsAvailable() && !isVolumeError(volume.Status)) {
			return nil, invalidVolumeResponse(op)
		}
		url := c.volumeURL("v2", []string{projectID, "volumes", in.VolumeID}, nil)
		write := transport.DecisionRequest{Route: core.DecisionVolumeDelete, Method: http.MethodDelete, URL: url, Target: read.Target, Schema: jsonresponse.ExactSchema{Open: true}}
		lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{evidence}, write)
		if err != nil {
			return nil, err
		}
		write.Guard = lock
		_, err = c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodDelete, URL: url, OK: []int{http.StatusAccepted}, Decision: &write}, nil)
		if err != nil {
			return nil, err
		}
		if in.NoWait {
			return &DeleteVolumeOutput{}, nil
		}
		if err := c.waitVolumeDeleted(ctx, op, projectID, in.VolumeID, lock); err != nil {
			return &DeleteVolumeOutput{}, err
		}
		return &DeleteVolumeOutput{}, nil
	})
}

func (c *Client) waitVolumeDeleted(ctx context.Context, op, projectID, volumeID string, lock *transport.TargetLock) error {
	err := poll(ctx, c.now, c.sleep,
		func(ctx context.Context) (bool, error) {
			out, evidence, descriptor, err := c.readVolumeDecision(ctx, op, volumeID, projectID, lock)
			if proof := evidence.Absence(); proof != nil && proof.Matches(ctx, descriptor, transport.Absent) {
				return true, nil
			}
			if err != nil {
				return true, err
			}
			switch {
			case isVolumeDeleted(out.Data.Status):
				return true, nil
			case isVolumeError(out.Data.Status):
				return true, fmt.Errorf("%w: %s: volume %s is ERROR", ErrFailed, op, volumeID)
			default:
				return false, nil
			}
		},
		func() error {
			return fmt.Errorf("%w: %s: volume %s did not reach 404 or DELETED within %s; delete was sent and a rerun is safe",
				ErrNotSettled, op, volumeID, volumeWaitBound)
		},
	)
	if err != nil && !errors.Is(err, ErrFailed) && !errors.Is(err, ErrNotSettled) {
		err = fmt.Errorf("%w: %s: volume %s: %w", ErrNotSettled, op, volumeID, err)
	}
	return err
}
