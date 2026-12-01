package database

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const deleteOp = "database.DeleteDatabaseInstance"

type deleteBody struct {
	DatabaseInstances []deleteDetail `json:"databaseInstances"`
	Action            string         `json:"action"`
	ResType           string         `json:"resType"`
}

type deleteDetail struct {
	InstancesID string       `json:"instancesId"`
	Config      deleteConfig `json:"config"`
}

type deleteConfig struct {
	CreateFinalBackup bool `json:"createFinalBackup"`
	DeleteAllBackup   bool `json:"deleteAllBackup"`
}

func guardError(err error) error {
	if !core.IsNotFound(err) {
		return err
	}
	return &core.APIError{Operation: deleteOp, Code: "InvalidResponse", Message: "invalid decision response; body withheld"}
}

func refuse(why string) error { return fmt.Errorf("%w: %s", ErrDeleteRefused, why) }

func (c *Client) deletePreflight(ctx context.Context, id string) (transport.DecisionEvidence, error) {
	got, evidence, err := c.instanceDecisionRead(ctx, deleteOp, id, transport.FailClosed, nil)
	if err != nil {
		return evidence, err
	}
	inst := got.Instance
	switch {
	case !strings.EqualFold(inst.DatastoreType, engineType):
		return evidence, refuse("the instance is not MySQL")
	case !strings.EqualFold(inst.Status, "ACTIVE"):
		return evidence, refuse("the instance is not in the stable ACTIVE state")
	case inst.Owner != nil && !*inst.Owner:
		return evidence, refuse("the instance is shared, not owned by this account")
	case inst.Deleted != nil && *inst.Deleted:
		return evidence, refuse("the instance is already marked deleted")
	case len(inst.Replicas) > 0 || inst.ReplicaSourceID != "":
		return evidence, refuse("the instance has replication")
	}
	projectID, err := c.c.RequireProjectID(ctx)
	if err != nil {
		return evidence, guardError(err)
	}
	if inst.ProjectID != "" && inst.ProjectID != projectID {
		return evidence, refuse("the instance is not in the selected project")
	}
	if err := c.proveInProject(ctx, id, projectID); err != nil {
		return evidence, guardError(err)
	}
	zones, err := c.ListDatabaseZones(ctx, nil)
	if err != nil {
		return evidence, guardError(err)
	}
	if inst.ZoneID == "" || !hasMatch(zones.Items, func(z Zone) bool { return z.UUID == inst.ZoneID || z.Name == inst.ZoneID }) {
		return evidence, refuse("the instance zone is not a database zone of this region")
	}
	var backups []struct {
		ID string `json:"id"`
	}
	if err := c.read(ctx, deleteOp, []string{"backups", "insId", id}, nil, &backups); err != nil {
		return evidence, guardError(err)
	}
	if len(backups) > 0 {
		return evidence, refuse("the instance has backups")
	}
	return evidence, nil
}

// DeleteDatabaseInstance deletes one backup-free, replica-free MySQL instance
// after an exact-ID preflight, sending the delete once and waiting for
// confirmed absence. Deleted is true only after that confirmation.
func (c *Client) DeleteDatabaseInstance(ctx context.Context, in *DeleteDatabaseInstanceInput) (settlementResult *DeleteDatabaseInstanceOutput, settlementErr error) {
	defer func() { settlementErr = settlementContext("database.DeleteDatabaseInstance", settlementErr) }()
	if in == nil {
		return nil, fmt.Errorf("%w: %s: input is required", core.ErrInvalidInput, deleteOp)
	}
	if err := core.CheckRequired(deleteOp, in); err != nil {
		return nil, err
	}
	if !validID(in.ID) {
		return nil, fmt.Errorf("%w: %s: ID must contain only letters, digits, hyphens, and underscores", core.ErrInvalidInput, deleteOp)
	}
	if err := c.writeProvenance(); err != nil {
		return nil, err
	}
	return core.Scoped(ctx, deleteOp, core.WriteScope, func(ctx context.Context) (*DeleteDatabaseInstanceOutput, error) {
		return c.deleteInstance(ctx, in)
	})
}

func (c *Client) deleteInstance(ctx context.Context, in *DeleteDatabaseInstanceInput) (*DeleteDatabaseInstanceOutput, error) {
	evidence, err := c.deletePreflight(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	out := &DeleteDatabaseInstanceOutput{ID: in.ID}
	body := deleteBody{DatabaseInstances: []deleteDetail{{InstancesID: in.ID}}, Action: "delete", ResType: "dbaas"}
	write := c.deleteWrite(in.ID)
	url := write.URL
	lock, err := transport.BindTarget(ctx, []transport.DecisionEvidence{evidence}, write)
	if err != nil {
		return nil, &core.APIError{Operation: deleteOp, Code: "InvalidResponse", Message: "invalid decision target; request withheld", Err: err}
	}
	write.Guard = lock
	var reply deleteReplyBody
	notSent := false
	_, err = c.c.DoDecisionJSON(ctx, transport.Request{
		Operation: deleteOp, Method: http.MethodPost, URL: url, Body: body,
		OK: okStatuses2xx(), AllowEmptyBody: true, Once: true, NoRedirect: true, NoCookies: true, Sensitive: true, KeepObservedStatus: true,
		MaxBody: 1 << 20, NotSent: &notSent, Decision: &write,
	}, &reply)
	if err != nil {
		if definitiveWriteError(err, notSent, 0) {
			var api *core.APIError
			if errors.As(err, &api) && api.Code == "InvalidResponse" && api.StatusCode == 0 {
				return nil, err
			}
			return nil, writeError(deleteOp, err, nil)
		}
		return out, fmt.Errorf("%w: delete request unconfirmed", ErrNotSettled)
	}
	for _, row := range reply.Data {
		if row.Success != nil && !*row.Success {
			return nil, &core.APIError{Operation: deleteOp, StatusCode: 200, Code: "DeleteRejected", Message: "delete not accepted"}
		}
	}
	err = c.poll(ctx, func(ctx context.Context) (bool, error) {
		got, _, err := c.instanceDecisionRead(ctx, deleteOp, in.ID, transport.FailClosed, lock)
		if core.IsNotFound(err) {
			out.Deleted = true
			return true, nil
		}
		if err != nil {
			return true, fmt.Errorf("%w: delete confirmation interrupted", ErrNotSettled)
		}
		switch strings.ToUpper(got.Instance.Status) {
		case "DELETED":
			out.Deleted = true
			return true, nil
		case "ACTIVE", "DELETING":
			return false, nil
		}
		return true, fmt.Errorf("%w: delete status unrecognized", ErrNotSettled)
	})
	return out, settleWait(err, "delete")
}

func (c *Client) deleteWrite(id string) transport.DecisionRequest {
	slot := func(pointer string) transport.RequestSlot {
		return transport.RequestSlot{Kind: transport.JSONValue, Name: pointer}
	}
	return transport.DecisionRequest{
		Route:  core.DecisionDatabaseInstanceDelete,
		Method: http.MethodPost,
		URL:    c.c.RouteURL(routes.Route{Product: routes.ProductDatabase, Version: "vdb-relational/v1", Parts: []string{"database-instances", id, "delete"}}),
		Target: transport.DecisionTarget{Product: routes.ProductDatabase, Action: deleteOp, ResourceID: id, Region: c.c.Region()},
		Schema: deleteReplySchema,
		Selectors: []transport.SlotValue{
			{Slot: slot("/action"), Value: `"delete"`},
			{Slot: slot("/resType"), Value: `"dbaas"`},
			{Slot: slot("/databaseInstances/0/instancesId"), Value: strconv.Quote(id)},
			{Slot: slot("/databaseInstances/0/config/createFinalBackup"), Value: "false"},
			{Slot: slot("/databaseInstances/0/config/deleteAllBackup"), Value: "false"},
			{Slot: slot("/databaseInstances/1"), Absent: true},
		},
	}
}

type deleteReplyBody struct {
	Data []struct {
		Success *bool `json:"success"`
	} `json:"data"`
}

var deleteReplySchema = jsonresponse.ExactSchema{Open: true, Fields: map[string]jsonresponse.ExactSchema{"data": {Open: true}}}

func okStatuses2xx() []int {
	codes := make([]int, 100)
	for i := range codes {
		codes[i] = 200 + i
	}
	return codes
}

const maxListPages = 50

func (c *Client) proveInProject(ctx context.Context, id, projectID string) error {
	var totalPages, totalElements int32
	rows, matches := 0, 0
	for page := int32(1); ; page++ {
		if page > maxListPages {
			return refuse("the instance list has too many pages to verify the project")
		}
		got, err := c.ListDatabaseInstances(ctx, &ListDatabaseInstancesInput{PageNumber: page})
		if err != nil {
			return err
		}
		if got.ProjectID != projectID {
			return refuse("the instance list is not for the selected project")
		}
		p := got.Page
		if p.Size < 1 || (len(got.Items) > 0 && (p.TotalPages < 1 || p.TotalElements < 1)) {
			return refuse("the instance list paging metadata is incomplete")
		}
		if p.Number != page || p.TotalPages < 0 || p.TotalElements < 0 || (page > 1 && (p.TotalPages != totalPages || p.TotalElements != totalElements)) {
			return refuse("the instance list pages are inconsistent")
		}
		totalPages, totalElements = p.TotalPages, p.TotalElements
		rows += len(got.Items)
		for _, item := range got.Items {
			if item.ID == id {
				if item.ProjectID != "" && item.ProjectID != projectID {
					return refuse("the listed instance belongs to another project")
				}
				matches++
			}
		}
		if page >= totalPages {
			break
		}
	}
	if rows != int(totalElements) {
		return refuse("the instance list is incomplete")
	}
	if matches != 1 {
		return refuse("the instance is not listed exactly once in the selected project")
	}
	return nil
}
