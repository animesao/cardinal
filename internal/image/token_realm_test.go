package image

import "testing"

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
