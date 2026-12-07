//go:build linux

package network

import (
	"strings"
	"testing"
)

// The veth names used by setup and by isolation rules must be identical, and
// must fit the kernel's 15-byte interface-name limit.
func TestVethNamesAgreeAcrossSetupAndIsolation(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	short, err := safeNetworkShortID(id)
	if err != nil {
		t.Fatal(err)
	}
	setupName := "ve" + networkShortID(id)
	isolationName := "ve" + short
	if setupName != isolationName {
		t.Fatalf("setup interface %q != isolation interface %q", setupName, isolationName)
	}
	for _, name := range []string{"ve" + networkShortID(id), "vc" + networkShortID(id)} {
		if len(name) > 15 {
			t.Fatalf("interface name %q exceeds IFNAMSIZ", name)
		}
	}
	if strings.ContainsAny(setupName, " /\n") {
		t.Fatalf("unsafe interface name %q", setupName)
	}
}
