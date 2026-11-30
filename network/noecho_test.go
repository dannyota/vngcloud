package network

import (
	"context"
	"errors"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	const canary = "98765"
	rule := func(in CreateSecurityGroupRuleInput) error {
		_, _, err := checkSecurityGroupRuleShape("test", &in)
		return err
	}
	base := CreateSecurityGroupRuleInput{Direction: "ingress", RemoteIPPrefix: "10.0.0.0/8"}
	tests := []struct {
		name  string
		leak  string
		check func() error
	}{
		{"remove-priority", "98765", func() error {
			_, e := (*Client)(nil).RemoveNetworkACLRule(context.Background(), &RemoveNetworkACLRuleInput{NetworkACLID: "acl", Direction: "inbound", Priority: -98765})
			return e
		}},
		{"sg-protocol", "tCp", func() error { v := base; v.Protocol = "tCp"; return rule(v) }},
		{"priority", canary, func() error { return checkACLRulePriority("test", 98765) }},
		{"protocol", canary, func() error { _, e := checkACLRuleProtocol("test", canary); return e }},
		{"cidr", canary, func() error { return checkACLRuleCIDR("test", canary) }},
		{"cidr-host", "10.0.0.1/8", func() error { return checkACLRuleCIDR("test", "10.0.0.1/8") }},
		{"port-min", canary, func() error { _, e := checkACLRulePorts("test", "tcp", 98765, 0); return e }},
		{"port-order", "12345", func() error { _, e := checkACLRulePorts("test", "tcp", 12345, 1); return e }},
		{"port-any", "12345", func() error { _, e := checkACLRulePorts("test", "ANY", 12345, 12345); return e }},
		{"port-icmp", "12345", func() error { _, e := checkACLRulePorts("test", "icmp", 12345, 12345); return e }},
		{"port-max", canary, func() error { _, e := checkACLRulePorts("test", "tcp", 0, 98765); return e }},
		{"sg-direction", canary, func() error { v := base; v.Direction = canary; return rule(v) }},
		{"sg-prefix", canary, func() error { v := base; v.RemoteIPPrefix = canary; return rule(v) }},
		{"sg-ether", canary, func() error { v := base; v.EtherType = canary; return rule(v) }},
		{"sg-min", canary, func() error { v := base; v.PortRangeMin = 98765; return rule(v) }},
		{"sg-max", canary, func() error { v := base; v.PortRangeMax = 98765; return rule(v) }},
		{"sg-order", "12345", func() error { v := base; v.PortRangeMin = 12345; v.PortRangeMax = 1; return rule(v) }},
		{"ipv4-host", "10.0.0.1/8", func() error { return checkIPv4NoHostBits("test", "10.0.0.1/8") }},
		{"ipv4-family", "2001:db8::/32", func() error { return checkIPv4NoHostBits("test", "2001:db8::/32") }},
		{"route-cidr", canary, func() error { return checkRouteDestinationCIDR("test", canary) }},
		{"route-host", "10.0.0.1/8", func() error { return checkRouteDestinationCIDR("test", "10.0.0.1/8") }},
		{"route-target", canary, func() error { return checkRouteTarget("test", canary) }},
		{"route-zone", "fe80::1%canary", func() error { return checkRouteTarget("test", "fe80::1%canary") }},
		{"ip-address", canary, func() error { return checkIPv4Address("test", "Address", canary) }},
		{"ipv4", canary, func() error { return checkIPv4NoHostBits("test", canary) }},
		{"dns", canary, func() error {
			_, e := (*Client)(nil).CreateDHCPOptions(context.Background(), &CreateDHCPOptionsInput{Name: "test", DNSServers: []string{canary}})
			return e
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check()
			if !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), tc.leak) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
