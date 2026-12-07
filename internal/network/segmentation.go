package network

import (
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strings"
)

// NetworkPolicy represents a network segmentation policy.
type NetworkPolicy struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Ingress     []NetworkRule     `json:"ingress,omitempty"`
	Egress      []NetworkRule     `json:"egress,omitempty"`
}

// NetworkRule represents a single network rule.
type NetworkRule struct {
	Protocol    string `json:"protocol,omitempty"`
	Port        int    `json:"port,omitempty"`
	Source      string `json:"source,omitempty"` // CIDR or container name
	Destination string `json:"destination,omitempty"`
	Action      string `json:"action"` // allow, deny
}

// IsolateContainer isolates a container on the built-in bridge.
func IsolateContainer(containerID string) error {
	return IsolateContainerOnBridge(containerID, BridgeName)
}

// IsolateContainerOnBridge isolates a container from peers on its bridge.
func IsolateContainerOnBridge(containerID, bridge string) error {
	return applyContainerIsolation(containerID, bridge, true)
}

// UnisolateContainer removes isolation from the built-in bridge.
func UnisolateContainer(containerID string) error {
	return UnisolateContainerOnBridge(containerID, BridgeName)
}

// UnisolateContainerOnBridge removes isolation from the selected bridge.
func UnisolateContainerOnBridge(containerID, bridge string) error {
	return applyContainerIsolation(containerID, bridge, false)
}

func safeNetworkShortID(containerID string) (string, error) {
	if !regexp.MustCompile(`^[a-fA-F0-9]{12,64}$`).MatchString(containerID) {
		return "", fmt.Errorf("invalid container ID %q", containerID)
	}
	return networkShortID(containerID), nil
}

func applyContainerIsolation(containerID, bridge string, isolate bool) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`).MatchString(bridge) {
		return fmt.Errorf("invalid bridge name %q", bridge)
	}
	short, err := safeNetworkShortID(containerID)
	if err != nil {
		return err
	}
	iface := fmt.Sprintf("ve%s", short)
	for _, rule := range [][]string{
		{"FORWARD", "-i", iface, "-o", bridge, "-j", "DROP"},
		{"FORWARD", "-i", bridge, "-o", iface, "-j", "DROP"},
	} {
		check := append([]string{"-C"}, rule...)
		if isolate {
			if err := exec.Command("iptables", check...).Run(); err == nil {
				continue
			}
			if err := exec.Command("iptables", append([]string{"-A"}, rule...)...).Run(); err != nil {
				return fmt.Errorf("add isolation rule: %w", err)
			}
		} else if err := exec.Command("iptables", append([]string{"-D"}, rule...)...).Run(); err != nil {
			// Already absent is the desired state.
			if err := exec.Command("iptables", append([]string{"-C"}, rule...)...).Run(); err == nil {
				return fmt.Errorf("remove isolation rule: %w", err)
			}
		}
	}
	return nil
}

// AllowContainerCommunication inserts explicit exceptions before the default
// inter-container isolation policy. The interface names are never shell input.
func AllowContainerCommunication(containerID1, containerID2 string) error {
	return setCommunication(containerID1, containerID2, "ACCEPT")
}

// DenyContainerCommunication installs explicit deny rules ahead of the policy
// chain, so a later broad allow cannot override this decision.
func DenyContainerCommunication(containerID1, containerID2 string) error {
	return setCommunication(containerID1, containerID2, "DROP")
}

func setCommunication(containerID1, containerID2, target string) error {
	short1, err := safeNetworkShortID(containerID1)
	if err != nil {
		return err
	}
	short2, err := safeNetworkShortID(containerID2)
	if err != nil {
		return err
	}
	iface1 := fmt.Sprintf("ve%s", short1)
	iface2 := fmt.Sprintf("ve%s", short2)
	for _, rule := range [][]string{
		{"FORWARD", "-i", iface1, "-o", iface2, "-j", target},
		{"FORWARD", "-i", iface2, "-o", iface1, "-j", target},
	} {
		check := append([]string{"-C"}, rule...)
		if exec.Command("iptables", check...).Run() == nil {
			continue
		}
		if err := exec.Command("iptables", append([]string{"-I"}, rule...)...).Run(); err != nil {
			return fmt.Errorf("set communication rule: %w", err)
		}
	}
	return nil
}

// containerPolicyChain names the per-container chain. The name is derived from
// the validated short ID, so it is never shell input and stays under the
// 28-character iptables chain limit.
func containerPolicyChain(short string) string {
	return "CARDINAL-C-" + strings.ToUpper(short)
}

func iptablesOK(args ...string) bool {
	return exec.Command("iptables", args...).Run() == nil
}

func chainExists(chain string) bool {
	return iptablesOK("-S", chain)
}

// ApplyContainerPolicy installs a policy scoped to one container's veth
// interface. Traffic from or to other containers never enters this chain, so
// one container's policy cannot break forwarding for the rest of the host.
// The chain ends in a default DROP; established return traffic is accepted.
// Any previous policy for the container is replaced. On any failure the
// partial policy is removed and the error is returned (fail closed).
func ApplyContainerPolicy(containerID string, policy *NetworkPolicy) error {
	if err := ValidateContainerPolicy(policy); err != nil {
		return err
	}
	short, err := safeNetworkShortID(containerID)
	if err != nil {
		return err
	}
	iface := "ve" + short
	chain := containerPolicyChain(short)

	if err := DetachContainerPolicy(containerID); err != nil {
		return fmt.Errorf("clear previous container policy: %w", err)
	}
	if err := exec.Command("iptables", "-N", chain).Run(); err != nil {
		return fmt.Errorf("create chain %s: %w", chain, err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = DetachContainerPolicy(containerID)
		}
	}()

	steps := [][]string{
		{"-A", chain, "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"},
	}
	for _, rule := range policy.Ingress {
		spec, _ := ruleSpec(rule)
		steps = append(steps, append([]string{"-A", chain, "-o", iface}, spec...))
	}
	for _, rule := range policy.Egress {
		spec, _ := ruleSpec(rule)
		steps = append(steps, append([]string{"-A", chain, "-i", iface}, spec...))
	}
	steps = append(steps, []string{"-A", chain, "-j", "DROP"})
	for _, step := range steps {
		if err := exec.Command("iptables", step...).Run(); err != nil {
			return fmt.Errorf("install container policy rule: %w", err)
		}
	}
	for _, direction := range []string{"-i", "-o"} {
		attach := []string{"FORWARD", direction, iface, "-j", chain}
		if err := exec.Command("iptables", append([]string{"-I"}, attach...)...).Run(); err != nil {
			return fmt.Errorf("attach container policy: %w", err)
		}
		if !iptablesOK(append([]string{"-C"}, attach...)...) {
			return fmt.Errorf("verify container policy attachment on %s", iface)
		}
	}
	ok = true
	return nil
}

// DetachContainerPolicy removes a container's FORWARD attachments and its
// chain. It is idempotent and is also used before applying a replacement.
func DetachContainerPolicy(containerID string) error {
	short, err := safeNetworkShortID(containerID)
	if err != nil {
		return err
	}
	iface := "ve" + short
	chain := containerPolicyChain(short)
	for _, direction := range []string{"-i", "-o"} {
		attach := []string{"FORWARD", direction, iface, "-j", chain}
		for i := 0; i < 16 && iptablesOK(append([]string{"-C"}, attach...)...); i++ {
			if err := exec.Command("iptables", append([]string{"-D"}, attach...)...).Run(); err != nil {
				return fmt.Errorf("detach container policy: %w", err)
			}
		}
	}
	if !chainExists(chain) {
		return nil
	}
	if err := exec.Command("iptables", "-F", chain).Run(); err != nil {
		return fmt.Errorf("flush %s: %w", chain, err)
	}
	if err := exec.Command("iptables", "-X", chain).Run(); err != nil {
		return fmt.Errorf("delete %s: %w", chain, err)
	}
	return nil
}

// GetContainerFirewallRules returns the current firewall rules for a container.
func GetContainerFirewallRules(containerID string) ([]string, error) {
	short, err := safeNetworkShortID(containerID)
	if err != nil {
		return nil, err
	}
	iface := fmt.Sprintf("ve%s", short)

	out, err := exec.Command("iptables", "-L", "FORWARD", "-n", "-v", "--line-numbers").Output()
	if err != nil {
		return nil, err
	}

	var rules []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, iface) {
			rules = append(rules, line)
		}
	}

	return rules, nil
}

// flushChain flushes all rules from a chain.
func flushChain(name string) error {
	return exec.Command("iptables", "-F", name).Run()
}

// applyRule applies a single network rule.
var policyNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,27}$`)
var policyProtocols = map[string]bool{"tcp": true, "udp": true, "sctp": true, "dccp": true, "icmp": true, "all": true}

func validateRuleAddress(value, field string) error {
	if value == "" {
		return nil
	}
	if net.ParseIP(value) != nil {
		return nil
	}
	if _, _, err := net.ParseCIDR(value); err != nil {
		return fmt.Errorf("invalid %s address %q", field, value)
	}
	return nil
}

// ruleSpec validates a rule and returns its iptables match and target
// arguments. Validation runs before any firewall mutation, so a malformed
// rule can never leave a partially applied policy behind.
func ruleSpec(rule NetworkRule) ([]string, error) {
	if err := validateRuleAddress(rule.Source, "source"); err != nil {
		return nil, err
	}
	if err := validateRuleAddress(rule.Destination, "destination"); err != nil {
		return nil, err
	}
	protocol := rule.Protocol
	if protocol == "" {
		protocol = "all"
	}
	if !policyProtocols[protocol] {
		return nil, fmt.Errorf("unsupported protocol %q", rule.Protocol)
	}
	if rule.Port != 0 && (rule.Port < 1 || rule.Port > 65535 || protocol == "icmp" || protocol == "all") {
		return nil, fmt.Errorf("invalid port %d for protocol %q", rule.Port, protocol)
	}
	args := []string{"-p", protocol}
	if rule.Port > 0 {
		args = append(args, "--dport", fmt.Sprintf("%d", rule.Port))
	}
	if rule.Source != "" {
		args = append(args, "-s", rule.Source)
	}
	if rule.Destination != "" {
		args = append(args, "-d", rule.Destination)
	}
	switch rule.Action {
	case "allow":
		args = append(args, "-j", "ACCEPT")
	case "deny", "drop":
		args = append(args, "-j", "DROP")
	default:
		return nil, fmt.Errorf("invalid network rule action %q", rule.Action)
	}
	return args, nil
}

// ValidateContainerPolicy checks every rule of a per-container policy without
// touching the firewall.
func ValidateContainerPolicy(policy *NetworkPolicy) error {
	if policy == nil {
		return fmt.Errorf("policy is nil")
	}
	for _, rule := range policy.Ingress {
		if _, err := ruleSpec(rule); err != nil {
			return fmt.Errorf("ingress rule: %w", err)
		}
	}
	for _, rule := range policy.Egress {
		if _, err := ruleSpec(rule); err != nil {
			return fmt.Errorf("egress rule: %w", err)
		}
	}
	return nil
}

// ListContainerPolicies returns all network policies applied to a container.
func ListContainerPolicies(containerID string) ([]string, error) {
	// Get all iptables rules and filter for this container
	out, err := exec.Command("iptables-save").Output()
	if err != nil {
		return nil, err
	}

	short, err := safeNetworkShortID(containerID)
	if err != nil {
		return nil, err
	}
	var policies []string

	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, short) {
			policies = append(policies, line)
		}
	}

	return policies, nil
}
