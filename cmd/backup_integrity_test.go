//go:build linux

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupAuthenticationRoundTripAndTampering(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	t.Setenv("CARDINAL_BACKUP_HMAC_KEY", "")
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(archive, []byte("authentic backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupMAC(archive); !errors.Is(err, errBackupUnverified) {
		t.Fatalf("missing sidecar must fail closed, got %v", err)
	}
	if err := finalizeBackupIntegrity(archive); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupMAC(archive); err != nil {
		t.Fatalf("authentic backup rejected: %v", err)
	}
	info, err := os.Stat(backupMACKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("authentication key is not private: %v", info.Mode())
	}
	if err := os.WriteFile(archive, []byte("modified backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupMAC(archive); err == nil || errors.Is(err, errBackupUnverified) {
		t.Fatalf("modified backup was not rejected by HMAC: %v", err)
	}
}

func TestBackupAuthenticationRejectsWrongKey(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(archive, []byte("backup"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CARDINAL_BACKUP_HMAC_KEY", "0000000000000000000000000000000000000000000000000000000000000000")
	if err := writeBackupMAC(archive); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CARDINAL_BACKUP_HMAC_KEY", "1111111111111111111111111111111111111111111111111111111111111111")
	if err := verifyBackupMAC(archive); err == nil {
		t.Fatal("wrong authentication key was accepted")
	}
}
