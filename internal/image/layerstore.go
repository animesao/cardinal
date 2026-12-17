package image

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"cardinal/internal/state"
)

// EnsureLayer stores a layer file in the shared content-addressable cache.
// Returns the sha256 digest and size. Cache replacement is serialized and
// atomic, so readers never observe a partially copied layer.
func EnsureLayer(layerPath string) (digest string, size int, err error) {
	f, err := os.Open(layerPath)
	if err != nil {
		return "", 0, fmt.Errorf("open layer: %w", err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash layer: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", 0, fmt.Errorf("close layer: %w", err)
	}
	digest = "sha256:" + hex.EncodeToString(h.Sum(nil))
	size = int(n)

	cachePath := state.LayerPath(digest)
	if err := os.MkdirAll(filepath.Dir(cachePath), 0700); err != nil {
		return "", 0, err
	}
	if err := os.Chmod(filepath.Dir(cachePath), 0700); err != nil {
		return "", 0, err
	}
	lock, err := os.OpenFile(cachePath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", 0, fmt.Errorf("open layer cache lock: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if err := lock.Chmod(0600); err != nil {
		return "", 0, fmt.Errorf("secure layer cache lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return "", 0, fmt.Errorf("lock layer cache: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()

	if cached, err := os.Open(cachePath); err == nil {
		cachedHash := sha256.New()
		_, hashErr := io.Copy(cachedHash, cached)
		closeErr := cached.Close()
		if hashErr == nil && closeErr == nil && hex.EncodeToString(cachedHash.Sum(nil)) == strings.TrimPrefix(digest, "sha256:") {
			return digest, size, nil
		}
	}

	src, err := os.Open(layerPath)
	if err != nil {
		return "", 0, fmt.Errorf("reopen layer: %w", err)
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(cachePath), ".layer-cache-*")
	if err != nil {
		return "", 0, fmt.Errorf("create layer cache temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return "", 0, fmt.Errorf("secure temporary layer: %w", err)
	}
	copyHash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, copyHash), src); err != nil {
		_ = tmp.Close()
		return "", 0, fmt.Errorf("copy layer into cache: %w", err)
	}
	if hex.EncodeToString(copyHash.Sum(nil)) != strings.TrimPrefix(digest, "sha256:") {
		_ = tmp.Close()
		return "", 0, fmt.Errorf("layer changed while being cached")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", 0, fmt.Errorf("sync cached layer: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("close cached layer: %w", err)
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return "", 0, fmt.Errorf("publish cached layer: %w", err)
	}
	return digest, size, nil
}

// VerifyLayerDigest confirms that path contains the bytes named by digest.
func VerifyLayerDigest(path, digest string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash layer: %w", err)
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != digest {
		return fmt.Errorf("layer digest mismatch: expected %s, got %s", digest, got)
	}
	return nil
}

// ResolveLayer returns the path to the cached layer file for the given digest.
// Returns empty string if the layer is not found in cache.
func ResolveLayer(digest string) string {
	cachePath := state.LayerPath(digest)
	if state.FileExists(cachePath) {
		return cachePath
	}
	return ""
}

// ResolveLayerByIndex resolves a layer from an image directory.
// Checks cache first, then falls back to local image dir.
func ResolveLayerByIndex(name, tag string, index int, digest string) string {
	// Use the shared cache only when its content still matches the requested
	// digest. A truncated/corrupted cache entry must not shadow the durable
	// per-image copy.
	if p := ResolveLayer(digest); p != "" && VerifyLayerDigest(p, digest) == nil {
		return p
	}

	imgDir := state.ImageDir(name, tag)

	// Check layer_N.tar.gz (from build.go)
	layerPath := filepath.Join(imgDir, fmt.Sprintf("layer_%d.tar.gz", index))
	if state.FileExists(layerPath) {
		return layerPath
	}

	// Check layer.tar.gz (from commit.go)
	layerPath2 := filepath.Join(imgDir, "layer.tar.gz")
	if state.FileExists(layerPath2) {
		return layerPath2
	}

	// Check layers/<digest_with_underscore> (from pull.go)
	cacheKey := strings.ReplaceAll(digest, ":", "_")
	layerPath3 := filepath.Join(imgDir, "layers", cacheKey)
	if state.FileExists(layerPath3) {
		return layerPath3
	}

	return ""
}

// EnsureAllLayers reads the manifest and imports all layers into the shared cache.
func EnsureAllLayers(name, tag string) error {
	manifest := ReadManifest(name, tag)
	if manifest == nil {
		return fmt.Errorf("manifest not found for %s:%s", name, tag)
	}

	for i, layer := range manifest.Layers {
		layerPath := ResolveLayerByIndex(name, tag, i, layer.Digest)
		if layerPath == "" {
			return fmt.Errorf("layer %d (%s) not found", i, shortDigest(layer.Digest))
		}

		// Ensure in shared cache
		digest, _, err := EnsureLayer(layerPath)
		if err != nil {
			return fmt.Errorf("cache layer %d: %w", i, err)
		}

		// Verify digest matches
		if digest != layer.Digest {
			return fmt.Errorf("layer %d digest mismatch: expected %s, got %s", i, layer.Digest, digest)
		}
	}

	return nil
}

// ReadManifest reads the OCI manifest from the image directory.
// Falls back to reconstructing from config.json and layers/ directory.
func ReadManifest(name, tag string) *ManifestV2 {
	imgDir := state.ImageDir(name, tag)

	// The OCI/Docker manifest is kept separate from cardinal's internal image.json metadata.
	// Keep a read-only fallback for images written by older cardinal versions.
	for _, f := range []string{"manifest.json", "oci-manifest.json"} {
		p := filepath.Join(imgDir, f)
		if !state.FileExists(p) {
			continue
		}
		var m ManifestV2
		if err := state.ReadJSON(p, &m); err == nil && len(m.Layers) > 0 {
			return &m
		}
	}

	// Fallback: reconstruct from layers/ directory
	layersDir := filepath.Join(imgDir, "layers")
	entries, err := os.ReadDir(layersDir)
	if err != nil {
		return nil
	}
	var m ManifestV2
	m.SchemaVersion = 2
	m.MediaType = "application/vnd.docker.distribution.manifest.v2+json"
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		d := strings.ReplaceAll(e.Name(), "_", ":")
		fi, _ := e.Info()
		m.Layers = append(m.Layers, struct {
			MediaType string `json:"mediaType"`
			Size      int    `json:"size"`
			Digest    string `json:"digest"`
		}{
			MediaType: "application/vnd.docker.image.rootfs.diff.tar.gzip",
			Size:      int(fi.Size()),
			Digest:    d,
		})
	}
	if len(m.Layers) == 0 {
		return nil
	}
	return &m
}
