package core

import (
	"context"
	"strings"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

type projectMembershipError struct {
	principal transport.Principal
	project   transport.ProjectScope
}

func (*projectMembershipError) Error() string { return "project membership unavailable" }
func (*projectMembershipError) Unwrap() error {
	return &transport.APIError{Code: "InvalidResponse", Message: "project membership unavailable"}
}

func verifyDecisionIdentity(ctx context.Context, probe *transport.IdentityProbe, principal transport.Principal, project transport.ProjectScope) (transport.VerifiedIdentity, transport.DecisionEvidence, error) {
	if principal == (transport.Principal{}) {
		var caller struct {
			UserID    string `json:"userId"`
			AccountID int64  `json:"accountId"`
			UserType  string `json:"userType"`
		}
		evidence, err := probe.Read(ctx, transport.CallerProbe, &caller)
		if err != nil {
			return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, err
		}
		return transport.VerifiedIdentity{Principal: transport.Principal{Authority: strings.TrimPrefix(strings.TrimSuffix(endpoints.DefaultDashboard, "/"), "https://"), UserID: caller.UserID, AccountID: caller.AccountID, UserType: caller.UserType}}, evidence, nil
	}
	if project.Product != routes.ProductVServer || project.Region == "" {
		return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, &transport.APIError{Code: "InvalidResponse", Message: "invalid project scope"}
	}
	var response struct {
		Projects []Project `json:"projects"`
	}
	evidence, err := probe.Read(ctx, transport.ProjectProbe, &response)
	if err != nil {
		return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, err
	}
	seen := make(map[string]bool, len(response.Projects))
	matched := -1
	for i, item := range response.Projects {
		if strings.TrimSpace(item.ID) == "" || seen[item.ID] {
			return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, &projectMembershipError{principal: principal, project: project}
		}
		seen[item.ID] = true
		if item.Region != "" && item.Region != project.Region {
			continue
		}
		if project.ID != "" && project.ID != item.ID {
			continue
		}
		if matched != -1 {
			return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, &projectMembershipError{principal: principal, project: project}
		}
		matched = i
	}
	if matched == -1 {
		return transport.VerifiedIdentity{}, transport.DecisionEvidence{}, &projectMembershipError{principal: principal, project: project}
	}
	selected := response.Projects[matched]
	project.ID = selected.ID
	return transport.VerifiedIdentity{Principal: principal, Project: project, ProjectUserID: selected.UserID, ProjectRow: matched}, evidence, nil
}
