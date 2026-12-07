package image

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cardinal/internal/overlayutil"
	"cardinal/internal/state"
)

const (
	registryURL   = "https://registry-1.docker.io"
	authURL       = "https://auth.docker.io/token"
	authService   = "registry.docker.io"
	dockerHubHost = "registry-1.docker.io"
)

// registryHostAndRepo splits a repository reference into the registry host
// and the unqualified repository path. References whose first component looks
// like a host (contains '.' or ':', or is "localhost") target that registry
// (ghcr.io/..., quay.io/..., gcr.io/...); everything else is Docker Hub.
func registryHostAndRepo(name string) (string, string) {
	first, rest, _ := strings.Cut(name, "/")
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return first, rest
	}
	return dockerHubHost, name
}

func isDockerHubHost(host string) bool {
	switch strings.ToLower(normalizeRegistryHostname(host)) {
	case "docker.io", "registry.docker.io", "registry-1.docker.io", "auth.docker.io":
		return true
	default:
		return false
	}
}

// registryChallengeToken obtains a pull token from a foreign registry by
// following its WWW-Authenticate challenge (Docker token auth, as used by
// ghcr.io, quay.io, gcr.io and self-hosted registries). Credentials from
// GetCredentials (auth.json or DOCKER_USERNAME/DOCKER_PASSWORD) are attached
// when present; anonymous pulls work for public images.
func registryChallengeToken(ctx context.Context, host, repo string) (string, error) {
	return registryChallengeTokenScope(ctx, host, repo, "repository:"+repo+":pull")
}

func registryChallengeTokenScope(ctx context.Context, host, repo, scope string) (string, error) {
	return registryChallengeTokenCredentials(ctx, host, repo, scope, "", "")
}

func registryChallengeTokenCredentials(ctx context.Context, host, repo, scope, username, password string) (string, error) {
	if username == "" || password == "" {
		storedUser, storedPassword := GetCredentials(host)
		if username == "" {
			username = storedUser
		}
		if password == "" {
			password = storedPassword
		}
	}
	probeURL := "https://" + host + "/v2/"
	req, err := http.NewRequestWithContext(ctx, "GET", probeURL, nil)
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
	challenge := resp.Header.Get("WWW-Authenticate")
	_ = resp.Body.Close()

	realm, service, challengeScope := parseBearerChallenge(challenge)
	if realm == "" {
		return "", fmt.Errorf("registry %s did not return a WWW-Authenticate challenge", host)
	}
	if scope == "" {
		scope = pullScope(challengeScope, repo)
	}
	realmURL, err := validateTokenRealm(host, realm)
	if err != nil {
		return "", err
	}
	if err := checkRegistryHostNotInternal(realmURL.Host); err != nil {
		return "", err
	}
	query := realmURL.Query()
	query.Set("service", service)
	query.Set("scope", scope)
	realmURL.RawQuery = query.Encode()
	req2, err := http.NewRequestWithContext(ctx, "GET", realmURL.String(), nil)
	if err != nil {
		return "", err
	}
	if username != "" || password != "" {
		req2.SetBasicAuth(username, password)
	}
	resp2, err := httpClient.Do(req2)
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()
	if resp2.StatusCode < http.StatusOK || resp2.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("token HTTP %d: %s", resp2.StatusCode, readRegistryError(resp2))
	}
	body, err := readRegistryBody(resp2, maxRegistryResponseBody)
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

// pullScope picks the token scope to request for a repository. ghcr.io (and
// some other registries) answer the root /v2/ probe with a placeholder scope
// ("repository:user/image:pull") that has nothing to do with the repository
// we actually want; requesting a token for that scope fails with 403 DENIED.
// Only trust the challenge scope when it already references our repository,
// otherwise build the scope ourselves.
func pullScope(challengeScope, repo string) string {
	want := "repository:" + repo + ":pull"
	if challengeScope == "" || !strings.Contains(strings.ToLower(challengeScope), strings.ToLower(repo)) {
		return want
	}
	return challengeScope
}

// allowedTokenHosts lists registries whose token endpoint legitimately
// lives on a different host than the registry API itself.
var allowedTokenHosts = map[string][]string{
	"registry-1.docker.io": {"auth.docker.io", "registry-1.docker.io", "registry.docker.io"},
	"registry.docker.io":   {"auth.docker.io", "registry-1.docker.io", "registry.docker.io"},
	"docker.io":            {"auth.docker.io", "registry-1.docker.io", "registry.docker.io"},
}

// validateTokenRealm checks the token realm advertised by a registry
// challenge. The realm must be https on the standard port and must belong to
// the registry itself or to one of its known auth hosts (see allowedTokenHosts).
//
// The realm host is deliberately not checked against the user-facing registry
// allowlist: that list names registries (for example docker.io), while the
// auth host of such a registry (auth.docker.io) is an implementation detail.
// Requiring it there rejected every Docker Hub pull under strict mode.
func validateTokenRealm(registryHost, realm string) (*url.URL, error) {
	realmURL, err := url.Parse(realm)
	if err != nil || realmURL.Scheme != "https" || realmURL.Hostname() == "" {
		return nil, fmt.Errorf("registry %s returned an invalid token realm %q", registryHost, realm)
	}
	if realmURL.Port() != "" && realmURL.Port() != "443" {
		return nil, fmt.Errorf("registry %s returned a token realm on a non-standard port", registryHost)
	}
	if !allowedTokenHost(registryHost, realmURL.Hostname()) {
		return nil, fmt.Errorf("registry %s redirected auth to foreign realm host %q", registryHost, realmURL.Hostname())
	}
	return realmURL, nil
}

// allowedTokenHost reports whether realmHost may receive credentials meant
// for registryHost. Default: same host only.
func allowedTokenHost(registryHost, realmHost string) bool {
	if strings.EqualFold(realmHost, registryHost) {
		return true
	}
	for _, h := range allowedTokenHosts[strings.ToLower(registryHost)] {
		if strings.EqualFold(realmHost, h) {
			return true
		}
	}
	return false
}

// parseBearerChallenge extracts realm, service and scope from a
// WWW-Authenticate header of the form
//
//	Bearer realm="https://ghcr.io/token",service="ghcr.io",scope="repository:x:y:pull"
func parseBearerChallenge(header string) (realm, service, scope string) {
	for _, part := range strings.Split(header, ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		value = strings.Trim(value, "\"")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "bearer realm":
			realm = value
		case "service":
			service = value
		case "scope":
			scope = value
		}
	}
	return realm, service, scope
}

// PullContext is like Pull but accepts a context for cancellation and timeout control.
func PullContext(ctx context.Context, ref string) (*Image, error) {
	return PullWithPlatformContext(ctx, ref, "", "")
}

type authResponse struct {
	Token       string `json:"token"`
	AccessToken string `json:"access_token"`
}

func Pull(ref string) (*Image, error) {
	return PullContext(context.Background(), ref)
}

func PullWithPlatform(ref, platformOS, platformArch string) (*Image, error) {
	return PullWithPlatformContext(context.Background(), ref, platformOS, platformArch)
}

// PullWithPlatformContext is like PullWithPlatform but accepts a context.
func PullWithPlatformContext(ctx context.Context, ref, platformOS, platformArch string) (*Image, error) {
	if err := os.MkdirAll(state.ImagesDir(), 0700); err != nil {
		return nil, err
	}

	name, tag := parseRef(ref)
	if img := LoadFromStore(name, tag); img != nil {
		fmt.Printf("Image %s:%s already exists\n", name, tag)
		return img, nil
	}

	// Registry allowlist gate: по умолчанию pulls from hosts outside the
	// allowlist are refused before any network contact. The strict gate can
	// be turned off with CARDINAL_REGISTRY_STRICT=0.
	if err := CheckRegistryAllowed(name); err != nil {
		return nil, err
	}

	// SSRF-барьер: хост реестра не должен указывать во внутреннюю сеть.
	// Даже с allowlist'ом в него может попасть запись, добавленная
	// оператором или через переменную окружения.
	host, _ := registryHostAndRepo(name)
	if err := checkRegistryHostNotInternal(host); err != nil {
		return nil, err
	}

	fmt.Printf("Pulling %s:%s...\n", name, tag)

	token, err := getTokenWithRetry(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}

	manifest, err := getResolvedManifestWithContext(ctx, name, tag, token, platformOS, platformArch)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}

	configData, err := downloadBlobWithContext(ctx, name, manifest.Config.Digest, token)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}

	var cfg ContainerConfig
	if err := json.Unmarshal(configData, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	rootfsDir := state.ImageRootfsDir(name, tag)
	layersDir := filepath.Join(state.ImageDir(name, tag), "layers")
	if err := os.MkdirAll(layersDir, 0700); err != nil {
		return nil, fmt.Errorf("create layers directory: %w", err)
	}

	isTerminal := isTerminalOutput()

	for i, layer := range manifest.Layers {
		label := fmt.Sprintf(" %s", shortDigest(layer.Digest))
		if isTerminal {
			fmt.Printf("  %s\033[K\r", label)
		} else {
			fmt.Printf("  Layer %d/%d: %s\n", i+1, len(manifest.Layers), shortDigest(layer.Digest))
		}
		cachePath := filepath.Join(layersDir, strings.ReplaceAll(layer.Digest, ":", "_"))

		if err := verifyFileDigest(cachePath, layer.Digest); err != nil {
			percentFn := func(pct int) {
				if isTerminal {
					fmt.Printf("  %s [%s] %d%%\033[K\r", label, bar(pct, 30), pct)
				}
			}
			if err := downloadBlobToFile(name, layer.Digest, token, cachePath, percentFn); err != nil {
				if isTerminal {
					fmt.Print("\033[K\n")
				}
				return nil, fmt.Errorf("layer %d: %w", i, err)
			}
			if isTerminal {
				fmt.Printf("  %s [%s] 100%%\033[K\n", label, bar(100, 30))
			}
		}

		if isTerminal {
			fmt.Printf("  %s extracting...\033[K\r", label)
		}
		if err := extractLayer(cachePath, rootfsDir); err != nil {
			if isTerminal {
				fmt.Print("\033[K\n")
			}
			return nil, fmt.Errorf("extract layer %d: %w", i, err)
		}
	}
	if isTerminal {
		fmt.Print(strings.Repeat(" ", 80) + "\r")
	}

	if err := saveConfig(state.ImageDir(name, tag), configData); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	// Save the OCI/Docker manifest separately from cardinal's internal image.json metadata.
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	if err := state.WriteFileAtomic(filepath.Join(state.ImageDir(name, tag), "manifest.json"), manifestData, 0600); err != nil {
		return nil, fmt.Errorf("save manifest: %w", err)
	}

	img := &Image{Name: name, Tag: tag, Digest: manifest.Config.Digest}
	if err := SaveToStore(img); err != nil {
		return nil, err
	}

	fmt.Printf("Done: %s:%s\n", name, tag)
	return img, nil
}

func getResolvedManifest(repo, ref, token, platformOS, platformArch string) (*ManifestV2, error) {
	return getResolvedManifestWithContext(context.Background(), repo, ref, token, platformOS, platformArch)
}

func fetchRawManifest(repo, ref, token string) (*ManifestV2, []byte, error) {
	return fetchRawManifestWithContext(context.Background(), repo, ref, token)
}

const maxManifestDepth = 8

func getResolvedManifestWithContext(ctx context.Context, repo, ref, token, platformOS, platformArch string) (*ManifestV2, error) {
	return getResolvedManifestDepth(ctx, repo, ref, token, platformOS, platformArch, 0, make(map[string]bool))
}

func getResolvedManifestDepth(ctx context.Context, repo, ref, token, platformOS, platformArch string, depth int, seen map[string]bool) (*ManifestV2, error) {
	if depth > maxManifestDepth {
		return nil, fmt.Errorf("manifest list depth exceeds %d", maxManifestDepth)
	}
	if seen[ref] {
		return nil, fmt.Errorf("manifest list cycle at %s", shortDigest(ref))
	}
	seen[ref] = true
	m, raw, err := fetchRawManifestWithContext(ctx, repo, ref, token)
	if err != nil {
		return nil, err
	}
	if m.MediaType == "application/vnd.docker.distribution.manifest.list.v2+json" ||
		m.MediaType == "application/vnd.oci.image.index.v1+json" {
		var list ManifestList
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("parse manifest list: %w", err)
		}
		targetArch := platformArch
		targetOS := platformOS
		if targetArch == "" {
			targetArch = "amd64"
		}
		if targetOS == "" {
			targetOS = "linux"
		}
		var targetDigest string
		for _, entry := range list.Manifests {
			if entry.Platform.Architecture == targetArch && entry.Platform.OS == targetOS {
				targetDigest = entry.Digest
				break
			}
		}
		if targetDigest == "" && len(list.Manifests) > 0 {
			targetDigest = list.Manifests[0].Digest
		}
		if targetDigest == "" {
			return nil, fmt.Errorf("no suitable manifest found in list")
		}
		fmt.Printf("  Resolved multi-arch to %s\n", shortDigest(targetDigest))
		return getResolvedManifestDepth(ctx, repo, targetDigest, token, platformOS, platformArch, depth+1, seen)
	}
	if m.SchemaVersion == 0 || len(m.Layers) == 0 {
		var v2 ManifestV2
		if err := json.Unmarshal(raw, &v2); err != nil {
			return nil, fmt.Errorf("parse manifest v2: %w", err)
		}
		if v2.SchemaVersion == 0 || len(v2.Layers) == 0 {
			return nil, fmt.Errorf("unrecognized manifest format (mediaType: %s)", m.MediaType)
		}
		return &v2, nil
	}
	return m, nil
}

func fetchRawManifestWithContext(ctx context.Context, repo, ref, token string) (*ManifestV2, []byte, error) {
	host, repoPath := registryHostAndRepo(repo)
	u := fmt.Sprintf("https://%s/v2/%s/manifests/%s", host, repoPath, ref)
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept",
		"application/vnd.docker.distribution.manifest.v2+json,"+
			"application/vnd.oci.image.manifest.v1+json,"+
			"application/vnd.docker.distribution.manifest.list.v2+json,"+
			"application/vnd.oci.image.index.v1+json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}
	raw, err := readRegistryBody(resp, maxRegistryResponseBody)
	if err != nil {
		return nil, nil, err
	}
	var m ManifestV2
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("parse manifest: %w", err)
	}
	return &m, raw, nil
}

func saveConfig(dir string, data []byte) error {
	return state.WriteFileAtomic(filepath.Join(dir, "config.json"), data, 0600)
}

func ReadConfig(name, tag string) (*ContainerConfig, error) {
	path := filepath.Join(state.ImageDir(name, tag), "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg ContainerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func getToken(repo string) (string, error) {
	return getTokenWithContext(context.Background(), repo)
}

// tokenFetchTimeout is deliberately generous: auth.docker.io from WSL2
// or behind a slow DNS regularly exceeds a few seconds, and a hard 5s
// timeout used to turn that into `context deadline exceeded`.
const tokenFetchTimeout = 30 * time.Second

var tokenRetryBackoffs = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// getTokenWithRetry fetches a registry pull token with per-attempt timeout
// and exponential backoff. It honors parent context cancellation between
// attempts and aggregates every attempt into the final error.
func getTokenWithRetry(ctx context.Context, repo string) (string, error) {
	var errs []string
	attempts := len(tokenRetryBackoffs) + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(tokenRetryBackoffs[attempt-1]):
			}
			fmt.Printf("  auth retry %d/%d...\n", attempt+1, attempts)
		}
		tctx, cancel := context.WithTimeout(ctx, tokenFetchTimeout)
		token, err := getTokenWithContext(tctx, repo)
		cancel()
		if err == nil {
			return token, nil
		}
		errs = append(errs, err.Error())
	}
	return "", fmt.Errorf("token after %d attempts (%s); check DNS/proxy (env HTTP_PROXY/HTTPS_PROXY) and reachability of auth.docker.io",
		attempts, strings.Join(errs, "; "))
}

func getManifest(repo, ref, token string) (*ManifestV2, error) {
	return getResolvedManifest(repo, ref, token, "", "")
}

func downloadBlob(repo, digest, token string) ([]byte, error) {
	return downloadBlobWithContext(context.Background(), repo, digest, token)
}

func downloadBlobWithContext(ctx context.Context, repo, digest, token string) ([]byte, error) {
	host, repoPath := registryHostAndRepo(repo)
	u := fmt.Sprintf("https://%s/v2/%s/blobs/%s", host, repoPath, digest)
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}
	data, err := readRegistryBody(resp, maxConfigBlobSize)
	if err != nil {
		return nil, err
	}
	if err := verifyDigest(data, digest); err != nil {
		return nil, err
	}
	return data, nil
}

func downloadBlobToFile(repo, digest, token, dest string, onProgress progressFn) error {
	host, repoPath := registryHostAndRepo(repo)
	u := fmt.Sprintf("https://%s/v2/%s/blobs/%s", host, repoPath, digest)
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.docker.image.rootfs.diff.tar.gzip")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, readRegistryError(resp))
	}

	contentLength := resp.ContentLength
	if contentLength > maxLayerDownloadSize {
		return fmt.Errorf("layer exceeds %d bytes", maxLayerDownloadSize)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".cardinal-layer-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}

	hasher := sha256.New()
	writer := io.MultiWriter(tmp, hasher)
	limited := &io.LimitedReader{R: resp.Body, N: maxLayerDownloadSize + 1}
	written, copyErr := io.Copy(writer, limited)
	if copyErr != nil {
		_ = tmp.Close()
		return copyErr
	}
	if written > maxLayerDownloadSize {
		_ = tmp.Close()
		return fmt.Errorf("layer exceeds %d bytes", maxLayerDownloadSize)
	}
	if onProgress != nil && contentLength > 0 {
		onProgress(int(written * 100 / contentLength))
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	actual := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		return fmt.Errorf("digest mismatch: expected %s, got %s", digest, actual)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	return nil
}

func verifyFileDigest(path, expected string) error {
	actual, size := overlayutil.HashFile(path)
	if actual == "" {
		return fmt.Errorf("layer cache unavailable: %s", path)
	}
	if expected != "sha256:"+actual {
		return fmt.Errorf("cached layer digest mismatch: expected %s, got sha256:%s", expected, actual)
	}
	if size < 0 {
		return fmt.Errorf("invalid cached layer size")
	}
	return nil
}

func verifyDigest(data []byte, expected string) error {
	h := sha256.Sum256(data)
	actual := "sha256:" + hex.EncodeToString(h[:])
	if actual != expected {
		return fmt.Errorf("digest mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func extractLayer(cachePath, rootfsDir string) error {
	return overlayutil.ExtractLayer(cachePath, rootfsDir)
}

func shortDigest(d string) string {
	return overlayutil.ShortDigest(d)
}

type progressFn func(pct int)

func isTerminalOutput() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// bar returns a progress-bar fragment of the given width, filled proportionally
// to pct. The remainder is padded with spaces so the rendered line keeps a
// stable length across frames — required for ANSI in-place redraws to look
// correct (see PullWithPlatformContext).
func bar(pct, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := pct * width / 100
	if filled > width {
		filled = width
	}
	return strings.Repeat("=", filled) + strings.Repeat(" ", width-filled)
}

// Context-aware HTTP helpers that accept context for cancellation support.

func getTokenWithContext(ctx context.Context, repo string) (string, error) {
	host, repoPath := registryHostAndRepo(repo)
	if host != dockerHubHost {
		return registryChallengeToken(ctx, host, repoPath)
	}
	u := fmt.Sprintf("%s?service=%s&scope=repository:%s:pull", authURL, authService, repoPath)
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return "", err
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
