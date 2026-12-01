package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

// DecisionProject contains a verified project and its request-value sources.
type DecisionProject struct {
	Value                  Project
	IDSource, UserIDSource transport.Source
	IDInput, UserIDInput   transport.SourceInput
}

type decisionProjectEntry struct {
	value      Project
	configured bool
	principal  transport.Principal
	scope      transport.ProjectScope
	row        int
}

// RequireDecisionProject resolves a project under decision identity continuity.
func (c *Client) RequireDecisionProject(ctx context.Context, requireUserID bool, beforeProbe func(context.Context) error) (DecisionProject, error) {
	if c.err != nil {
		return DecisionProject{}, c.err
	}
	scope := transport.CredentialScopeOf(ctx)
	if scope == nil {
		return DecisionProject{}, &APIError{Operation: "project.ListProjects", Code: "InvalidResponse", Message: "decision scope required"}
	}
	if err := c.projectMu.LockContext(ctx); err != nil {
		return DecisionProject{}, err
	}
	previous := c.decisionProject
	configured := c.configuredProjectID
	region := c.region
	c.projectMu.Unlock()
	invalidate := false
	defer func() {
		if !invalidate || previous == nil {
			return
		}
		c.projectMu.Lock()
		scope.WithFinalSnapshot(func(_ []string, _ []string, _ bool, snapshotErr error) {
			if ctx.Err() != nil || snapshotErr != nil {
				return
			}
			if c.decisionProject == previous {
				c.decisionProject = nil
				if !previous.configured && c.projectID == previous.value.ID {
					c.projectID = c.configuredProjectID
				}
				if c.projectUserID == previous.value.UserID {
					c.projectUserID = 0
				}
			}
		})
		c.projectMu.Unlock()
	}()
	target := transport.DecisionTarget{Product: routes.ProductVServer, Region: region, Project: transport.ProjectScope{Product: routes.ProductVServer, Region: region, ID: configured}}
	url := c.RouteURL(routes.Route{Product: routes.ProductVServer, Version: "v1", Parts: []string{"projects"}})
	descriptor := transport.DecisionRequest{Route: DecisionProjects, Method: http.MethodGet, URL: url, Target: target, BeforeProbe: beforeProbe}
	identity, evidence, err := c.transport.ResolveDecisionIdentity(ctx, transport.Request{Method: http.MethodGet, URL: url, Decision: &descriptor})
	if err != nil {
		var membership *projectMembershipError
		invalidate = previous != nil && errors.As(err, &membership) && membership.principal == previous.principal && membership.project.Product == previous.scope.Product && membership.project.Region == previous.scope.Region && (membership.project.ID == "" || membership.project.ID == previous.scope.ID)
		return DecisionProject{}, wrapTransportErr(err)
	}
	if requireUserID && identity.ProjectUserID <= 0 {
		invalidate = previous != nil && identity.Principal == previous.principal && identity.Project == previous.scope
		return DecisionProject{}, &APIError{Operation: "project.ListProjects", Code: "InvalidResponse", Message: "invalid project user id"}
	}
	value := Project{ID: identity.Project.ID, Region: identity.Project.Region}
	if identity.ProjectUserID > 0 {
		value.UserID = identity.ProjectUserID
	}
	result := DecisionProject{Value: value}
	if configured == "" {
		field := transport.ReplyField{Pointer: fmt.Sprintf("/projects/%d/projectId", identity.ProjectRow)}
		result.IDSource, err = transport.SelectSource(ctx, evidence, field)
		result.IDInput = transport.SourceInput{Read: evidence.Read(), Receipt: evidence.ID(), Field: field}
		if err != nil {
			return DecisionProject{}, decisionProjectError(err)
		}
	}
	if requireUserID {
		field := transport.ReplyField{Pointer: fmt.Sprintf("/projects/%d/userId", identity.ProjectRow)}
		result.UserIDSource, err = transport.SelectSource(ctx, evidence, field)
		result.UserIDInput = transport.SourceInput{Read: evidence.Read(), Receipt: evidence.ID(), Field: field}
		if err != nil {
			return DecisionProject{}, decisionProjectError(err)
		}
	}
	if err := c.projectMu.LockContext(ctx); err != nil {
		return DecisionProject{}, err
	}
	defer c.projectMu.Unlock()
	sources := make([]transport.Source, 0, 2)
	if configured == "" {
		sources = append(sources, result.IDSource)
	}
	if requireUserID {
		sources = append(sources, result.UserIDSource)
	}
	err = scope.CommitDecisionProject(ctx, identity, sources, func(values []string) error {
		if scopedValueReflects(reflect.ValueOf(value), values, true) {
			return &APIError{Operation: "project.ListProjects", Code: "InvalidResponse", Message: "project response withheld"}
		}
		if c.decisionProject == previous {
			c.decisionProject = &decisionProjectEntry{value: value, configured: configured != "", principal: identity.Principal, scope: identity.Project, row: identity.ProjectRow}
			c.projectID = value.ID
			c.projectUserID = value.UserID
		}
		return nil
	})
	if err != nil {
		return DecisionProject{}, decisionProjectError(err)
	}
	return result, nil
}

func decisionProjectError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var api *APIError
	if errors.As(err, &api) {
		return err
	}
	return &APIError{Operation: "project.ListProjects", Code: "InvalidResponse", Message: "project evidence unavailable", Err: err}
}
