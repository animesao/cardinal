package image

import (
	"net/url"
	"testing"
)

// Docker Hub challenges point at auth.docker.io, which is not a user-facing
// allowlist entry. The realm must still be accepted under strict mode.
func TestValidateTokenRealmAcceptsDockerHubAuth(t *testing.T) {
	t.Setenv("CARDINAL_REGISTRY_STRICT", "1")
	u, err := validateTokenRealm("registry-1.docker.io", "https://auth.docker.io/token")
	if err != nil {
		t.Fatalf("docker hub realm rejected: %v", err)
	}
	if u.Hostname() != "auth.docker.io" {
		t.Fatalf("unexpected realm host %q", u.Hostname())
	}
}

func TestValidateTokenRealmRejectsForeignAndUnsafeRealms(t *testing.T) {
	cases := map[string]struct{ host, realm string }{
		"foreign host":          {"registry-1.docker.io", "https://evil.example/token"},
		"plain http":            {"registry-1.docker.io", "http://auth.docker.io/token"},
		"non-standard port":     {"registry-1.docker.io", "https://auth.docker.io:8443/token"},
		"no host":               {"registry-1.docker.io", "https:///token"},
		"other registry's auth": {"ghcr.io", "https://auth.docker.io/token"},
	}
	for name, c := range cases {
		if _, err := validateTokenRealm(c.host, c.realm); err == nil {
			t.Errorf("%s: realm %q for %s was accepted", name, c.realm, c.host)
		}
	}
}

func TestValidateTokenRealmAcceptsRegistryOwnRealm(t *testing.T) {
	if _, err := validateTokenRealm("ghcr.io", "https://ghcr.io/token"); err != nil {
		t.Fatalf("own realm rejected: %v", err)
	}
}

// Blob downloads from Docker Hub redirect to a CDN or object-storage host that
// is not a user-facing allowlist entry. Such redirects must be accepted.
func TestValidateRedirectAcceptsRegistryCDN(t *testing.T) {
	t.Setenv("CARDINAL_REGISTRY_STRICT", "1")
	for _, raw := range []string{
		"https://production.cloudflare.docker.com/layers/blob",
		"https://docker-images-prod.example.r2.cloudflarestorage.com/blob",
	} {
		u := mustParseURL(t, raw)
		if err := validateRedirectURL(u); err != nil {
			t.Errorf("redirect to %s rejected: %v", raw, err)
		}
	}
}

func TestValidateRedirectRejectsUnsafeTargets(t *testing.T) {
	t.Setenv("CARDINAL_REGISTRY_STRICT", "1")
	for _, raw := range []string{
		"http://production.cloudflare.docker.com/blob",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.5/blob",
		"https://localhost/blob",
	} {
		u := mustParseURL(t, raw)
		if err := validateRedirectURL(u); err == nil {
			t.Errorf("unsafe redirect to %s was accepted", raw)
		}
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	return u
}
