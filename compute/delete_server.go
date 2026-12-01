package compute

import (
	"context"
	"net/http"
	"strconv"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/volume"
)

func deleteServerBodySelector(deleteVolumes bool) transport.SlotValue {
	return transport.SlotValue{Slot: transport.RequestSlot{Kind: transport.JSONValue}, Value: `{"deleteAllVolume":` + strconv.FormatBool(deleteVolumes) + `}`}
}

type deleteServerBody struct {
	DeleteAllVolume bool `json:"deleteAllVolume"`
}

// DeleteServerInput identifies the server to delete. The boot volume is
// always deleted with the server. With DeleteVolumes false, attached data
// volumes stay and keep being billed; with it true, they are deleted with
// the server, data included.
type DeleteServerInput struct {
	// ServerID is required; use ASCII letters, digits, or hyphens.
	ServerID string `vngcloud:"required"`

	// DeleteVolumes also deletes attached data volumes when true.
	DeleteVolumes bool
	// NoWait skips the post-operation wait.
	NoWait bool
}

// DeleteServerOutput names what happened to the server's volumes.
// DeletedVolumeIDs is set only when Input.DeleteVolumes was true and names
// volumes requested for deletion, not confirmed deleted; otherwise KeptVolumeIDs
// names the attached data volumes the API kept, so the caller sees what still
// costs money. The boot volume goes with the server and is never kept, with or
// without NoWait.
type DeleteServerOutput struct {
	DeletedVolumeIDs []string
	KeptVolumeIDs    []string
}

// DeleteServer deletes a server and reports its attached volumes.
func (c *Client) DeleteServer(ctx context.Context, in *DeleteServerInput) (*DeleteServerOutput, error) {
	var responseScope *serverResponseScope

	return core.Scoped(ctx, "compute.DeleteServer", core.WriteScope, func(ctx context.Context) (*DeleteServerOutput, error) {
		ctx, responseScope = serverOperationContext(ctx)

		const op = "compute.DeleteServer"
		if err := core.CheckRequired(op, in); err != nil {
			return nil, err
		}
		if err := core.CheckPathID(op, "ServerID", in.ServerID); err != nil {
			return nil, err
		}

		projectID, err := c.c.RequireProjectID(ctx)
		if err != nil {
			return nil, err
		}
		server, evidence, read, err := c.readServerDeleteDecision(ctx, op, projectID, in.ServerID, nil)
		if proof := evidence.Absence(); proof != nil {
			return nil, core.DecisionNotFound(ctx, op, read, proof)
		}
		if err != nil {
			return nil, err
		}
		volumesBefore, err := c.volume.ListVolumesByServer(ctx, &volume.ListVolumesByServerInput{ServerID: in.ServerID})
		if err != nil {
			return nil, err
		}
		volumeIDs := make([]string, 0, len(volumesBefore.Items))
		for _, v := range volumesBefore.Items {
			if !in.DeleteVolumes && v.UUID == server.Data.BootVolumeID {
				continue
			}
			volumeIDs = append(volumeIDs, v.UUID)
		}

		url := c.computeURL("v2", []string{projectID, "servers", in.ServerID}, nil)
		write := transport.DecisionRequest{Route: core.DecisionServerDelete, Method: http.MethodDelete, URL: url, Target: read.Target, Schema: jsonresponse.ExactSchema{Open: true}, Selectors: []transport.SlotValue{deleteServerBodySelector(in.DeleteVolumes)}}
		lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{evidence}, write)
		if err != nil {
			return nil, err
		}
		write.Guard = lock
		_, err = c.c.DoDecisionJSON(ctx, transport.Request{Operation: op, Method: http.MethodDelete, URL: url, Body: deleteServerBody{DeleteAllVolume: in.DeleteVolumes}, OK: []int{http.StatusAccepted}, Decision: &write}, nil)
		if err != nil {
			return nil, err
		}

		if in.NoWait {
			if in.DeleteVolumes {
				return &DeleteServerOutput{DeletedVolumeIDs: volumeIDs}, nil
			}
			return &DeleteServerOutput{KeptVolumeIDs: volumeIDs}, nil
		}
		if err := c.waitServerDeleted(ctx, op, projectID, in.ServerID, lock); err != nil {
			if in.DeleteVolumes {
				return &DeleteServerOutput{DeletedVolumeIDs: volumeIDs}, err
			}
			return &DeleteServerOutput{KeptVolumeIDs: volumeIDs}, err
		}

		if in.DeleteVolumes {
			return &DeleteServerOutput{DeletedVolumeIDs: volumeIDs}, nil
		}
		kept := make([]string, 0, len(volumeIDs))
		for _, id := range volumeIDs {
			if !c.volumeAbsentDecision(ctx, projectID, id) {
				kept = append(kept, id)
			}
		}
		return &DeleteServerOutput{KeptVolumeIDs: kept}, nil
	}, serverFinalizer[DeleteServerOutput](&responseScope, "compute.DeleteServer"))
}
