//go:build linux

package cmd

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func writeTestBackupArchive(t *testing.T, entries []struct{ name, body string }) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0600, Size: int64(len(entry.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackupExtractionLimits(t *testing.T) {
	archive := writeTestBackupArchive(t, []struct{ name, body string }{
		{"container.json", `{"id":"test"}`},
		{"data/file", "1234567890"},
	})
	if _, err := extractBackupToStageWithLimits(t.TempDir(), archive, 5, 10); err == nil {
		t.Fatal("extraction exceeded the byte limit without an error")
	}
	if _, err := extractBackupToStageWithLimits(t.TempDir(), archive, 1<<20, 1); err == nil {
		t.Fatal("extraction exceeded the entry limit without an error")
	}
	if _, err := extractBackupToStageWithLimits(t.TempDir(), archive, 1<<20, 10); err != nil {
		t.Fatalf("bounded extraction failed: %v", err)
	}
}
