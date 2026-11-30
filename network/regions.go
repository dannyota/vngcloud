package network

import (
	"context"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

// ListVNetworkRegions reads v network regions.
func (c *Client) ListVNetworkRegions(ctx context.Context, _ *ListVNetworkRegionsInput) (*ListVNetworkRegionsOutput, error) {
	return core.Scoped(ctx, "network.ListVNetworkRegions", core.ReadScope, func(ctx context.Context) (*ListVNetworkRegionsOutput, error) {
		bases := uniqueNonEmptyStrings([]string{
			vnetEndpoints{c: c}.Endpoint(routes.ProductVNet),
		})
		if len(bases) == 0 {
			// An invalid Config resolves no endpoint at all; try one empty base so
			// the DoJSON call below surfaces ErrInvalidConfig instead of the loop
			// silently returning (nil, nil).
			bases = []string{""}
		}
		var lastErr error
		for _, base := range bases {
			regions, err := c.listVNetworkRegions(ctx, base)
			if err == nil {
				return &ListVNetworkRegionsOutput{Items: regions}, nil
			}
			lastErr = err
		}
		return nil, lastErr

	})
}

func (c *Client) listVNetworkRegions(ctx context.Context, baseURL string) ([]VNetworkRegion, error) {
	var resp struct {
		Data []VNetworkRegion `json:"data"`
	}
	if err := c.readNetworkEvidence(ctx, transport.Request{
		Operation: "network.ListVNetworkRegions",
		Method:    "GET",
		URL: routes.URL(fixedVNetEndpoint{base: baseURL, next: vnetEndpoints{c: c}}, routes.Route{
			Product: routes.ProductVNet, Version: "vnetwork/v1", Parts: []string{"regions"},
		}),
		OK: []int{200},
	}, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// fixedVNetEndpoint pins the vNetwork base URL for a single request without
// mutating shared Client state.
type fixedVNetEndpoint struct {
	base string
	next routes.Endpoints
}

func (f fixedVNetEndpoint) Endpoint(product routes.Product) string {
	if product == routes.ProductVNet {
		return f.base
	}
	return f.next.Endpoint(product)
}

type vnetEndpoints struct{ c *Client }

func (e vnetEndpoints) Endpoint(product routes.Product) string {
	if product == routes.ProductVNet && !e.c.c.VNetworkOverride() {
		return endpoints.VNetworkRegionalGateway(e.c.c.Region())
	}
	return e.c.c.Endpoint(product)
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
