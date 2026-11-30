package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

// Project holds project data from the API. See docs/design/cli-reads.md.
type Project struct {
	ID        string `json:"projectId"`
	Name      string `json:"name,omitempty"`
	Region    string `json:"region,omitempty"`
	Status    string `json:"status,omitempty"`
	IsDefault bool   `json:"isDefault,omitempty"`
	UserID    int    `json:"userId,omitempty"`
}

// ListProjectsOptions selects the region used to filter projects.
type ListProjectsOptions struct {
	// Region overrides the configured region when nonempty.
	Region string
}

type listProjectsResponse struct {
	Projects []Project `json:"projects"`
}

// ListProjects reads projects.
func (c *Client) ListProjects(ctx context.Context, opts *ListProjectsOptions) ([]Project, error) {
	if c.err != nil {
		return nil, c.err
	}
	region := c.region
	if opts != nil && opts.Region != "" {
		region = opts.Region
	}

	var raw json.RawMessage
	status, err := c.transport.DoProjectDiscoveryJSONStatus(ctx, transport.Request{
		Operation: "project.ListProjects",
		Method:    "GET",
		URL: c.RouteURL(routes.Route{
			Product: routes.ProductVServer,
			Version: "v1",
			Parts:   []string{"projects"},
		}),
		OK: []int{200},
	}, &raw, nil)
	if err != nil {
		return nil, wrapTransportErr(err)
	}

	items, err := decodeDiscoveryProjects("project.ListProjects", status, raw)
	if err != nil {
		return nil, err
	}
	projects := make([]Project, 0, len(items))
	for _, project := range items {
		if project.Region == "" {
			project.Region = region
		}
		if region == "" || project.Region == "" || project.Region == region {
			projects = append(projects, project)
		}
	}
	return projects, nil
}

// discoverProjectLocked requires c.projectMu to be held; ListProjects itself
// does not touch the guarded fields.
func (c *Client) discoverProjectLocked(ctx context.Context) error {
	projects, err := c.ListProjects(ctx, nil)
	if err != nil {
		return err
	}
	if c.projectTestHook != nil {
		c.projectTestHook()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch len(projects) {
	case 0:
		return fmt.Errorf("%w: %s", ErrProjectNotFound, c.region)
	case 1:
		return c.cacheProject(ctx, projects[0], true)
	default:
		return fmt.Errorf("%w: %s", ErrProjectAmbiguous, c.region)
	}
}

// IsProjectNotFound reports whether project discovery found no project.
func IsProjectNotFound(err error) bool {
	return errors.Is(err, ErrProjectNotFound)
}

// IsProjectAmbiguous reports whether project discovery found multiple projects.
func IsProjectAmbiguous(err error) bool {
	return errors.Is(err, ErrProjectAmbiguous)
}

func (c *Client) cacheProject(ctx context.Context, project Project, setID bool) error {
	store := func() {
		if setID {
			c.projectID = project.ID
		}
		c.projectUserID = project.UserID
	}
	scope := transport.CredentialScopeOf(ctx)
	if scope == nil {
		store()
		return nil
	}
	var result error
	scope.WithFinalSnapshot(func(values, _ []string, _ bool, err error) {
		if err != nil {
			result = err
			return
		}
		if scopedValueReflects(reflect.ValueOf(project), values, true) {
			result = &APIError{Operation: "project.ListProjects", Code: "InvalidResponse", Message: "response withheld because credential safety could not be confirmed"}
			return
		}
		store()
	})
	return result
}
