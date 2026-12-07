//go:build linux

package cmd

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cardinal/internal/state"
)

var errBackupUnverified = errors.New("backup has no authentication sidecar")

func backupMACPath(archivePath string) string { return archivePath + ".hmac" }

func backupMACKeyPath() string { return filepath.Join(state.DataDir(), ".backup-hmac-key") }

// loadBackupMACKey returns the local backup authentication key. The key is
// separate from the optional encryption key so unencrypted backups are also
// authenticated and so changing an encryption password does not invalidate
// every restore. Override with CARDINAL_BACKUP_HMAC_KEY for external key
// management (64 hexadecimal characters).
func loadBackupMACKey(create bool) ([]byte, error) {
	if value := strings.TrimSpace(os.Getenv("CARDINAL_BACKUP_HMAC_KEY")); value != "" {
		key, err := hex.DecodeString(value)
		if err != nil || len(key) != sha256.Size {
			return nil, fmt.Errorf("CARDINAL_BACKUP_HMAC_KEY must contain 64 hexadecimal characters")
		}
		return key, nil
	}
	path := backupMACKeyPath()
	data, err := os.ReadFile(path)
	if err == nil {
		key, decodeErr := hex.DecodeString(strings.TrimSpace(string(data)))
		if decodeErr != nil || len(key) != sha256.Size {
			return nil, fmt.Errorf("invalid backup authentication key %s", path)
		}
		return key, nil
	}
	if !create || !os.IsNotExist(err) {
		return nil, err
	}
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, writeErr := io.WriteString(f, hex.EncodeToString(key)+"\n")
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			return nil, errors.Join(writeErr, syncErr, closeErr)
		}
		return key, nil
	}
	if !os.IsExist(err) {
		return nil, err
	}
	// Another backup writer created the key first; use that key.
	return loadBackupMACKey(false)
}

func writeBackupMAC(archivePath string) error {
	key, err := loadBackupMACKey(true)
	if err != nil {
		return fmt.Errorf("load backup authentication key: %w", err)
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	mac := hmac.New(sha256.New, key)
	if _, err := io.Copy(mac, f); err != nil {
		return err
	}
	path := backupMACPath(archivePath)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cardinal-hmac-")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	remove := true
	defer func() {
		if remove {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := fmt.Fprintf(tmp, "%s\n", hex.EncodeToString(mac.Sum(nil))); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	remove = false
	return nil
}

func verifyBackupMAC(archivePath string) error {
	data, err := os.ReadFile(backupMACPath(archivePath))
	if err != nil {
		if os.IsNotExist(err) {
			return errBackupUnverified
		}
		return err
	}
	key, err := loadBackupMACKey(false)
	if err != nil {
		return fmt.Errorf("load backup authentication key: %w", err)
	}
	expected, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(expected) != sha256.Size {
		return fmt.Errorf("invalid backup authentication sidecar")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	mac := hmac.New(sha256.New, key)
	if _, err := io.Copy(mac, f); err != nil {
		return err
	}
	if !hmac.Equal(expected, mac.Sum(nil)) {
		return fmt.Errorf("backup authentication failed: archive or key does not match")
	}
	return nil
}
