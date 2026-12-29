//go:build linux

package container

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitInUserNamespaceDetectsHandshakeEnv(t *testing.T) {
	t.Setenv(usernsReadyEnv, "")
	t.Setenv(usernsGoEnv, "")
	if initInUserNamespace() {
		t.Fatal("initInUserNamespace must be false without handshake env")
	}
	t.Setenv(usernsReadyEnv, "3")
	if !initInUserNamespace() {
		t.Fatal("initInUserNamespace must detect CARDINAL_USERNS_READY_FD")
	}
	t.Setenv(usernsReadyEnv, "")
	t.Setenv(usernsGoEnv, "4")
	if !initInUserNamespace() {
		t.Fatal("initInUserNamespace must detect CARDINAL_USERNS_GO_FD")
	}
}

func TestPrepareRootlessDevDirectory(t *testing.T) {
	root := t.TempDir()
	dir, err := prepareRootlessDevDirectory(root)
	if err != nil {
		t.Fatalf("prepare missing dev dir: %v", err)
	}
	if dir != filepath.Join(root, "dev") {
		t.Fatalf("dev dir = %q", dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("dev dir was not created: %v", err)
	}

	fileRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileRoot, "dev"), []byte("not a directory"), 0644); err != nil {
		t.Fatalf("write dev file: %v", err)
	}
	if _, err := prepareRootlessDevDirectory(fileRoot); err == nil {
		t.Fatal("expected error when /dev is not a directory")
	}

	linkRoot := t.TempDir()
	if err := os.Symlink("target", filepath.Join(linkRoot, "dev")); err != nil {
		t.Fatalf("create dev symlink: %v", err)
	}
	if _, err := prepareRootlessDevDirectory(linkRoot); err == nil {
		t.Fatal("expected error when /dev is a symlink")
	}
}
