package core

import (
	"net/http"
	"slices"
	"testing"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/transport"
)

func TestKnownRegionsAreValid(t *testing.T) {
	regions := endpoints.KnownRegions()
	if len(regions) < 2 || !slices.IsSorted(regions) {
		t.Fatalf("regions = %v", regions)
	}
	for _, region := range regions {
		if !endpoints.ValidRegion(region) {
			t.Errorf("%q is not a valid region", region)
		}
	}
}

func TestDecisionRouteTableIsValidForEveryRegion(t *testing.T) {
	regions := append(endpoints.KnownRegions(), "Invalid_Region")
	for _, region := range regions {
		t.Run(region, func(t *testing.T) {
			table := decisionRoutes(region)
			if len(table) == 0 {
				t.Fatal("empty table")
			}
			transport.New(transport.Config{DecisionRoutes: table})
			for id, row := range table {
				t.Run(string(id), func(t *testing.T) {
					if id == "" || row.Match == nil {
						t.Fatal("row has no ID or matcher")
					}
					if row.Match(transport.DecisionTarget{}, nil) || row.Match(transport.DecisionTarget{}, &http.Request{}) {
						t.Fatal("matcher accepts an empty request")
					}
					if row.Policy != transport.VerifyPrincipal && row.Policy != transport.SameCredential {
						t.Fatalf("policy %d needs no identity probe, but the row has probes %v", row.Policy, row.Probes)
					}
					if !slices.Contains(row.Probes, transport.CallerProbe) || len(row.Probes) > 2 || len(row.Probes) == 2 && !slices.Contains(row.Probes, transport.ProjectProbe) {
						t.Fatalf("probes %v", row.Probes)
					}
					if slices.Contains(row.Probes, transport.ProjectProbe) && row.ProjectNamespace == "" {
						t.Fatal("a project probe needs a project namespace")
					}
					for _, status := range append(slices.Clone(row.EmptySuccess), row.OpaqueSuccess...) {
						if status < 200 || status > 299 {
							t.Fatalf("success status %d", status)
						}
					}
					for _, status := range row.EmptySuccess {
						if slices.Contains(row.OpaqueSuccess, status) {
							t.Fatalf("status %d is both empty and opaque", status)
						}
					}
					if row.Absence != nil && (row.Absence.Name == "" || row.Absence.Match == nil) {
						t.Fatal("incomplete absence rule")
					}
					if row.Refusal != nil && (row.Refusal.Name == "" || row.Refusal.Match == nil) {
						t.Fatal("incomplete refusal rule")
					}
					if row.Create != nil && len(row.Create.Baseline) == 0 {
						t.Fatal("create rule without a baseline")
					}
					if row.MaxPages < 0 || row.MaxRows < 0 {
						t.Fatal("negative page or row limit")
					}
				})
			}
		})
	}
}
