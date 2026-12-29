//go:build linux

package cmd

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"cardinal/internal/container"
	"cardinal/internal/userns"
)

func writeOwnedBackupArchive(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	write := func(h *tar.Header, body []byte) {
		t.Helper()
		if err := tw.WriteHeader(h); err != nil {
			t.Fatalf("write header %s: %v", h.Name, err)
		}
		if len(body) > 0 {
			if _, err := tw.Write(body); err != nil {
				t.Fatalf("write body %s: %v", h.Name, err)
			}
		}
	}
	write(&tar.Header{Name: "container.json", Mode: 0600, Size: 2, Typeflag: tar.TypeReg}, []byte("{}"))
	write(&tar.Header{Name: "data", Mode: 0750, Uid: 1000, Gid: 2000, Typeflag: tar.TypeDir}, nil)
	write(&tar.Header{Name: "data/file.txt", Mode: 0640, Size: 4, Uid: 1000, Gid: 2000, Typeflag: tar.TypeReg}, []byte("data"))
	write(&tar.Header{Name: "data/link", Mode: 0777, Uid: 0, Gid: 0, Typeflag: tar.TypeSymlink, Linkname: "file.txt"}, nil)
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close archive: %v", err)
	}
}

func TestExtractBackupRecordsOwnershipManifest(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "backup.tar.gz")
	writeOwnedBackupArchive(t, archivePath)
	stage := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := extractBackupToStage(stage, archivePath); err != nil {
		t.Fatalf("extract backup: %v", err)
	}
	owners, err := readBackupOwnershipManifest(stage)
	if err != nil {
		t.Fatalf("read ownership manifest: %v", err)
	}
	for _, name := range []string{"data", "data/file.txt"} {
		got, ok := owners[name]
		if !ok || got.UID != 1000 || got.GID != 2000 {
			t.Fatalf("owner for %q = %+v (present=%v), want 1000:2000", name, got, ok)
		}
	}
	link, ok := owners["data/link"]
	if !ok || link.UID != 0 || link.GID != 0 {
		t.Fatalf("owner for symlink = %+v (present=%v), want 0:0", link, ok)
	}
	info, err := os.Stat(filepath.Join(stage, "data", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("extracted mode = %o, want 0640", info.Mode().Perm())
	}
}

func TestExtractBackupRejectsInvalidOwnership(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "bad.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	write := func(h *tar.Header, body []byte) {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if len(body) > 0 {
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(&tar.Header{Name: "container.json", Mode: 0600, Size: 2, Typeflag: tar.TypeReg}, []byte("{}"))
	write(&tar.Header{Name: "data", Mode: 0755, Typeflag: tar.TypeDir}, nil)
	write(&tar.Header{Name: "data/bad", Mode: 0600, Size: 1, Uid: -1, Gid: 0, Typeflag: tar.TypeReg}, []byte("x"))
	_ = tw.Close()
	_ = gw.Close()
	_ = f.Close()

	stage := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := extractBackupToStage(stage, archivePath); err == nil {
		t.Fatal("expected invalid negative ownership to be rejected")
	}
}

func TestAddTreeToTarRootlessTranslatesHostOwnership(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rootless translation test must run as a normal user")
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "file"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	uid := uint64(os.Geteuid())
	gid := uint64(os.Getegid())
	plan := userns.Plan{
		UID: []userns.Mapping{{ContainerStart: 0, HostStart: uid, Length: 1}},
		GID: []userns.Mapping{{ContainerStart: 0, HostStart: gid, Length: 1}},
	}
	archivePath := filepath.Join(t.TempDir(), "data.tar")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	if err := addTreeToTar(tw, source, "data", &plan); err != nil {
		t.Fatalf("addTreeToTar: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	tr := tar.NewReader(f)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read archive: %v", err)
		}
		if h.Name == "data/file" {
			found = true
			if h.Uid != 0 || h.Gid != 0 {
				t.Fatalf("translated owner = %d:%d, want 0:0 (host %d:%d)", h.Uid, h.Gid, uid, gid)
			}
		}
	}
	if !found {
		t.Fatal("data/file missing from archive")
	}
}

func TestApplyBackupTreeCollectsOwnershipOnlyForContainerData(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "stage", "data")
	if err := os.MkdirAll(source, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "file"), []byte("x"), 0640); err != nil {
		t.Fatal(err)
	}
	owners := map[string]backupOwner{
		"data":      {UID: 1000, GID: 1000},
		"data/file": {UID: 1000, GID: 1000},
	}
	dest := filepath.Join(base, "upper")
	changes, err := applyBackupTreeWithOwnership(source, dest, false, owners, "data")
	if err != nil {
		t.Fatalf("apply container tree: %v", err)
	}
	if len(changes) != 2 {
		t.Fatalf("ownership changes = %+v, want 2 entries", changes)
	}
	seen := map[string]container.RestoreOwnership{}
	for _, change := range changes {
		seen[filepath.Base(change.Path)] = change
		if change.UID != 1000 || change.GID != 1000 {
			t.Fatalf("change %+v does not preserve archive ownership", change)
		}
	}
	if _, ok := seen["upper"]; !ok {
		t.Fatalf("destination root ownership change missing: %+v", changes)
	}
	if _, ok := seen["file"]; !ok {
		t.Fatalf("file ownership change missing: %+v", changes)
	}

	bindSource := filepath.Join(base, "bind-src")
	if err := os.MkdirAll(bindSource, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bindSource, "file"), []byte("host"), 0644); err != nil {
		t.Fatal(err)
	}
	bindOwners := map[string]backupOwner{"binds/root": {UID: 123, GID: 456}, "binds/root/file": {UID: 123, GID: 456}}
	bindDest := filepath.Join(base, "bind-dest")
	bindChanges, err := applyBackupTreeWithOwnership(bindSource, bindDest, true, bindOwners, "binds/root")
	if err != nil {
		t.Fatalf("apply bind tree: %v", err)
	}
	if len(bindChanges) != 0 {
		t.Fatalf("bind restore must never produce ownership changes: %+v", bindChanges)
	}
	if _, err := os.Stat(filepath.Join(bindDest, "file")); err != nil {
		t.Fatalf("bind content was not restored: %v", err)
	}
}

func Example_backupOwner() {
	owner := backupOwner{UID: 1000, GID: 1000}
	fmt.Println(owner.UID, owner.GID)
	// Output: 1000 1000
}
