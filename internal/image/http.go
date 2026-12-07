package image

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxRegistryResponseBody = 4 << 20
	maxConfigBlobSize       = 16 << 20
	maxRegistryErrorBody    = 64 << 10
	maxLayerDownloadSize    = 8 << 30
	maxRegistryRedirects    = 10
)

// httpClient is shared by pull and push. It validates every resolved address
// at dial time (closing the DNS-rebinding window), refuses internal addresses,
// and revalidates every redirect and token realm.
var httpClient = newRegistryHTTPClient()

func newRegistryHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve registry host %s: %w", host, err)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("registry host %s resolved no addresses", host)
			}
			if !IsInsecureRegistryAllowed() {
				for _, entry := range ips {
					if isInternalIP(entry.IP) {
						return nil, fmt.Errorf("registry host %s resolves to internal address %s", host, entry.IP)
					}
				}
			}
			var lastErr error
			for _, entry := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(entry.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   300 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRegistryRedirects {
				return fmt.Errorf("registry redirect limit exceeded")
			}
			return validateRedirectURL(req.URL)
		},
	}
}

// validateRegistryURL checks a URL that the user asked for. Its host must be in
// the registry allowlist in addition to the transport and address checks.
func validateRegistryURL(u *url.URL) error {
	if err := validateTransportURL(u); err != nil {
		return err
	}
	if !IsRegistryAllowed(u.Hostname()) {
		return fmt.Errorf("registry %q is not in the allowlist", u.Hostname())
	}
	return checkRegistryHostNotInternal(u.Host)
}

// validateRedirectURL checks a redirect target. Registries legitimately redirect
// blob downloads to their CDN or object-storage host (Docker Hub does this), so
// the allowlist applies to the host the user asked for, not to these hosts.
// Scheme, port and internal-address checks still apply. Go's HTTP client strips
// Authorization headers when a redirect leaves the original domain.
func validateRedirectURL(u *url.URL) error {
	if err := validateTransportURL(u); err != nil {
		return err
	}
	return checkRegistryHostNotInternal(u.Host)
}

func validateTransportURL(u *url.URL) error {
	if u == nil || u.Hostname() == "" {
		return fmt.Errorf("registry URL has no host")
	}
	if u.Scheme != "https" {
		if u.Scheme != "http" || !IsInsecureRegistryAllowed() {
			return fmt.Errorf("registry URL must use HTTPS: %s", u.Redacted())
		}
	}
	if u.Port() != "" && u.Port() != "443" && u.Port() != "80" && !IsInsecureRegistryAllowed() {
		return fmt.Errorf("registry URL uses a non-standard port: %s", u.Redacted())
	}
	if u.Scheme == "https" && u.Port() == "80" {
		return fmt.Errorf("registry URL mixes HTTPS with port 80")
	}
	if u.Scheme == "http" && u.Port() == "443" {
		return fmt.Errorf("registry URL mixes HTTP with port 443")
	}
	return nil
}

func readRegistryBody(resp *http.Response, limit int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("empty registry response")
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("registry response exceeds %d bytes", limit)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("registry response exceeds %d bytes", limit)
	}
	return data, nil
}

func readRegistryError(resp *http.Response) string {
	data, _ := readRegistryBody(resp, maxRegistryErrorBody)
	return strings.TrimSpace(string(data))
}
