package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"cardinal/internal/state"
)

// ConfigDigest returns the digest from the manifest for display.
func configDigest(name, tag string) string {
	m := ReadManifest(name, tag)
	if m == nil {
		return ""
	}
	return shortDigest(m.Config.Digest)
}

func Push(ref, username, password string) error {
	name, tag := parseRef(ref)
	if err := CheckRegistryAllowed(name); err != nil {
		return err
	}
	host, _ := registryHostAndRepo(name)
	if err := checkRegistryHostNotInternal(host); err != nil {
		return err
	}

	img := LoadFromStore(name, tag)
	if img == nil {
		return fmt.Errorf("image %s:%s not found locally", name, tag)
	}

	fmt.Printf("Pushing %s:%s...\n", name, tag)
	token, err := getPushToken(name, username, password)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	manifestPath := filepath.Join(state.ImageDir(name, tag), "manifest.json")
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	var manifest ManifestV2
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}

	fmt.Printf("  Config: %s\n", shortDigest(manifest.Config.Digest))
	if err := uploadBlob(name, manifest.Config.Digest, token, func() ([]byte, error) {
		configPath := filepath.Join(state.ImageDir(name, tag), "config.json")
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, err
		}
		if len(data) > maxConfigBlobSize {
			return nil, fmt.Errorf("config blob exceeds %d bytes", maxConfigBlobSize)
		}
		return data, nil
	}); err != nil {
		return fmt.Errorf("upload config: %w", err)
	}

	for i, layer := range manifest.Layers {
		fmt.Printf("  Layer %d/%d: %s\n", i+1, len(manifest.Layers), shortDigest(layer.Digest))
		layerPath := ResolveLayerByIndex(name, tag, i, layer.Digest)
		if layerPath == "" {
			return fmt.Errorf("layer %d (%s) not found on disk", i, shortDigest(layer.Digest))
		}
		if err := uploadBlobFromFile(name, layer.Digest, token, layerPath); err != nil {
			return fmt.Errorf("upload layer %d: %w", i, err)
		}
	}

	fmt.Printf("  Manifest: %s:%s\n", name, tag)
	if err := uploadManifest(name, tag, token, manifestData); err != nil {
		return fmt.Errorf("upload manifest: %w", err)
	}
	fmt.Printf("Done: %s:%s\n", name, tag)
	return nil
}

func getPushToken(repo, username, password string) (string, error) {
	host, repoPath := registryHostAndRepo(repo)
	if username == "" || password == "" {
		storedUser, storedPassword := GetCredentials(repo)
		if username == "" {
			username = storedUser
		}
		if password == "" {
			password = storedPassword
		}
	}
	if !isDockerHubHost(host) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return registryChallengeTokenCredentials(ctx, host, repoPath,
			"repository:"+repoPath+":push,pull", username, password)
	}

	scope := "repository:" + repoPath + ":push,pull"
	query := url.Values{"service": {authService}, "scope": {scope}}
	req, err := http.NewRequest("GET", authURL+"?"+query.Encode(), nil)
	if err != nil {
		return "", err
	}
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("token HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}
	body, err := readRegistryBody(resp, maxRegistryResponseBody)
	if err != nil {
		return "", err
	}
	var ar authResponse
	if err := json.Unmarshal(body, &ar); err != nil {
		return "", err
	}
	if ar.Token != "" {
		return ar.Token, nil
	}
	return ar.AccessToken, nil
}

func registryAPIURL(repo, resource string) string {
	host, repoPath := registryHostAndRepo(repo)
	return (&url.URL{
		Scheme: "https",
		Host:   host,
		Path:   "/v2/" + repoPath + resource,
	}).String()
}

func blobExists(repo, digest, token string) (bool, error) {
	req, err := http.NewRequest("HEAD", registryAPIURL(repo, "/blobs/"+digest), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.docker.image.rootfs.diff.tar.gzip")
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return false, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, readRegistryError(resp))
}

func uploadBlob(repo, digest, token string, dataFn func() ([]byte, error)) error {
	exists, err := blobExists(repo, digest, token)
	if err != nil {
		return fmt.Errorf("check blob: %w", err)
	}
	if exists {
		fmt.Printf("    already exists, skipping\n")
		return nil
	}
	data, err := dataFn()
	if err != nil {
		return err
	}
	return monolithicUpload(repo, digest, token, data)
}

func uploadBlobFromFile(repo, digest, token, filePath string) error {
	exists, err := blobExists(repo, digest, token)
	if err != nil {
		return fmt.Errorf("check blob: %w", err)
	}
	if exists {
		fmt.Printf("    already exists, skipping\n")
		return nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > maxLayerDownloadSize {
		return fmt.Errorf("layer exceeds %d bytes", maxLayerDownloadSize)
	}
	return monolithicUploadReader(repo, digest, token, f, info.Size())
}

func monolithicUpload(repo, digest, token string, data []byte) error {
	return monolithicUploadReader(repo, digest, token, bytes.NewReader(data), int64(len(data)))
}

func monolithicUploadReader(repo, digest, token string, data io.Reader, size int64) error {
	u := registryAPIURL(repo, "/blobs/uploads/") + "?" + url.Values{"digest": {digest}}.Encode()
	req, err := http.NewRequest("POST", u, data)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", fmt.Sprintf("%d", size))
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload blob: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 && resp.StatusCode != 200 && resp.StatusCode != 202 {
		return fmt.Errorf("upload blob: HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}
	return nil
}

func uploadManifest(repo, tag, token string, manifestData []byte) error {
	req, err := http.NewRequest("PUT", registryAPIURL(repo, "/manifests/"+tag), bytes.NewReader(manifestData))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return fmt.Errorf("upload manifest: HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}
	return nil
}
