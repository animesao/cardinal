//go:build linux

package network

import (
	"reflect"
	"testing"
)

func TestRuleSpecBuildsAllowAndDeny(t *testing.T) {
	spec, err := ruleSpec(NetworkRule{Protocol: "tcp", Port: 443, Destination: "10.1.0.0/16", Action: "allow"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "tcp", "--dport", "443", "-d", "10.1.0.0/16", "-j", "ACCEPT"}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("spec = %v, want %v", spec, want)
	}
	spec, err = ruleSpec(NetworkRule{Action: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(spec, []string{"-p", "all", "-j", "DROP"}) {
		t.Fatalf("deny spec = %v", spec)
	}
}

func TestRuleSpecRejectsMalformedRules(t *testing.T) {
	bad := []NetworkRule{
		{Action: "permit"},
		{Action: "allow", Protocol: "gre"},
		{Action: "allow", Protocol: "tcp", Port: 70000},
		{Action: "allow", Port: 80}, // port without a protocol is invalid
		{Action: "allow", Source: "10.0.0.1; -j ACCEPT"},
		{Action: "allow", Destination: "not-an-address"},
	}
	for _, rule := range bad {
		if _, err := ruleSpec(rule); err == nil {
			t.Errorf("malformed rule accepted: %+v", rule)
		}
	}
}

func TestValidateContainerPolicyFailsBeforeFirewall(t *testing.T) {
	policy := &NetworkPolicy{
		Ingress: []NetworkRule{{Action: "allow", Protocol: "tcp", Port: 80}},
		Egress:  []NetworkRule{{Action: "bogus"}},
	}
	if err := ValidateContainerPolicy(policy); err == nil {
		t.Fatal("policy with an invalid egress rule was accepted")
	}
	if err := ValidateContainerPolicy(nil); err == nil {
		t.Fatal("nil policy was accepted")
	}
	valid := &NetworkPolicy{Egress: []NetworkRule{{Action: "allow", Protocol: "udp", Port: 53, Destination: "10.0.0.53"}}}
	if err := ValidateContainerPolicy(valid); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}

func TestContainerPolicyChainNameFitsIptablesLimit(t *testing.T) {
	chain := containerPolicyChain(networkShortID("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	if len(chain) > 28 {
		t.Fatalf("chain %q exceeds the 28-character iptables limit", chain)
	}
}
