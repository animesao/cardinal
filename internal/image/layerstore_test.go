package image

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cardinal/internal/state"
)

func TestEnsureLayerConcurrentPublishesCompleteContent(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	source := filepath.Join(t.TempDir(), "layer.tar.gz")
	content := bytes.Repeat([]byte("layer-content-"), 128*1024)
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	digests := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			digest, size, err := EnsureLayer(source)
			if err != nil {
				errCh <- err
				return
			}
			if size != len(content) {
				errCh <- fmt.Errorf("size = %d, want %d", size, len(content))
				return
			}
			digests <- digest
		}()
	}
	wg.Wait()
	close(errCh)
	close(digests)
	for err := range errCh {
		t.Error(err)
	}
	var wantDigest string
	for digest := range digests {
		if wantDigest == "" {
			wantDigest = digest
		} else if digest != wantDigest {
			t.Errorf("inconsistent digest %q, want %q", digest, wantDigest)
		}
	}
	if wantDigest == "" {
		t.Fatal("no worker successfully cached the layer")
	}

	cached, err := os.ReadFile(state.LayerPath(wantDigest))
	if err != nil {
		t.Fatalf("read cached layer: %v", err)
	}
	if !bytes.Equal(cached, content) {
		t.Fatal("cached layer is incomplete or corrupted")
	}
}

func TestEnsureLayerRepairsCorruptCacheEntry(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	source := filepath.Join(t.TempDir(), "layer.tar.gz")
	content := []byte("verified layer data")
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}
	digest, _, err := EnsureLayer(source)
	if err != nil {
		t.Fatalf("initial EnsureLayer: %v", err)
	}
	cachePath := state.LayerPath(digest)
	if err := os.WriteFile(cachePath, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, _, err := EnsureLayer(source); err != nil || got != digest {
		t.Fatalf("repair EnsureLayer = %q, %v; want %q, nil", got, err, digest)
	}
	cached, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read repaired cache: %v", err)
	}
	if !bytes.Equal(cached, content) {
		t.Fatalf("repaired cache = %q, want %q", cached, content)
	}
}

func TestResolveLayerByIndexFallsBackFromCorruptCache(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	const name, tag = "example/layer-test", "latest"
	localDir := filepath.Join(state.ImageDir(name, tag), "layers")
	if err := os.MkdirAll(localDir, 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("durable image layer")
	source := filepath.Join(t.TempDir(), "layer.tar.gz")
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}
	digest, _, err := EnsureLayer(source)
	if err != nil {
		t.Fatalf("EnsureLayer: %v", err)
	}
	localPath := filepath.Join(localDir, "sha256_"+digest[len("sha256:"):])
	if err := os.WriteFile(localPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state.LayerPath(digest), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	got := ResolveLayerByIndex(name, tag, 0, digest)
	if got != localPath {
		t.Fatalf("ResolveLayerByIndex = %q, want local fallback %q", got, localPath)
	}
	if err := VerifyLayerDigest(got, digest); err != nil {
		t.Fatalf("local fallback failed digest verification: %v", err)
	}
}
