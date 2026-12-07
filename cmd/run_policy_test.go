//go:build linux

package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadNetworkPolicyFileRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"ingres":[{"action":"allow"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNetworkPolicyFile(path); err == nil {
		t.Fatal("misspelled policy key was accepted")
	}
}

func TestLoadNetworkPolicyFileAcceptsValidPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"egress":[{"action":"allow","protocol":"udp","port":53,"destination":"10.0.0.53"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := loadNetworkPolicyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(policy.Egress) != 1 || policy.Egress[0].Port != 53 {
		t.Fatalf("unexpected policy %+v", policy)
	}
	if none, err := loadNetworkPolicyFile(""); err != nil || none != nil {
		t.Fatalf("empty path should mean no policy: %v %v", none, err)
	}
}
