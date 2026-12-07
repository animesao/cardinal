//go:build linux

package orchestrator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ClusterTLSConfig contains the node identity and the CA shared by cluster
// members. Peer RPC always uses HTTPS with mutual certificate verification.
type ClusterTLSConfig struct {
	CertFile string
	KeyFile  string
	CAFile   string
}

var (
	clusterTLSMu      sync.RWMutex
	clusterTLS        *tls.Config
	clusterTLSFiles   ClusterTLSConfig
	clusterTrusted    []*net.IPNet
	clusterTrustedDNS []string
	// Trust derived from persisted membership is kept apart from operator
	// flags so that reconfiguring flags cannot silently drop it.
	clusterMemberTrusted    []*net.IPNet
	clusterMemberTrustedDNS []string
)

func hasExtKeyUsage(cert *x509.Certificate, usage x509.ExtKeyUsage) bool {
	for _, u := range cert.ExtKeyUsage {
		if u == usage {
			return true
		}
	}
	return false
}

// ConfigureClusterTLS loads and validates the node certificate, private key,
// and membership CA. A missing or invalid configuration fails closed.
func ConfigureClusterTLS(cfg ClusterTLSConfig) error {
	if cfg.CertFile == "" || cfg.KeyFile == "" || cfg.CAFile == "" {
		return fmt.Errorf("cluster TLS requires --tls-cert, --tls-key and --tls-ca")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("load cluster identity: %w", err)
	}
	caPEM, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return fmt.Errorf("read cluster CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("cluster CA contains no certificates")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return fmt.Errorf("parse cluster identity: %w", err)
	}
	// The same node certificate authenticates both directions of the RPC:
	// it is presented as a server to peers and as a client to peers, so it
	// must carry both extended key usages and chain to the membership CA
	// for each.
	if !hasExtKeyUsage(leaf, x509.ExtKeyUsageServerAuth) || !hasExtKeyUsage(leaf, x509.ExtKeyUsageClientAuth) {
		return fmt.Errorf("cluster identity must carry both serverAuth and clientAuth extended key usages")
	}
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return fmt.Errorf("cluster identity is not signed by the membership CA for usage %d: %w", usage, err)
		}
	}
	server := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
	clusterTLSMu.Lock()
	clusterTLSFiles = cfg
	clusterTLS = server
	clusterTLSMu.Unlock()
	return nil
}

// ConfigureClusterTrustedPeers restricts peer-provided addresses. Entries may
// be IP addresses, CIDRs, or exact DNS names. Empty means only the join peer
// and the local bind address are trusted.
func ConfigureClusterTrustedPeers(entries []string) error {
	var networks []*net.IPNet
	var names []string
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err != nil {
				return fmt.Errorf("invalid trusted peer CIDR %q: %w", entry, err)
			}
			networks = append(networks, network)
			continue
		}
		if net.ParseIP(entry) != nil {
			bits := 128
			if ip := net.ParseIP(entry); ip.To4() != nil {
				bits = 32
			}
			networks = append(networks, &net.IPNet{IP: net.ParseIP(entry), Mask: net.CIDRMask(bits, bits)})
			continue
		}
		if len(entry) > 253 || strings.ContainsAny(entry, "/\\ \t\r\n") {
			return fmt.Errorf("invalid trusted peer name %q", entry)
		}
		names = append(names, strings.ToLower(strings.TrimSuffix(entry, ".")))
	}
	clusterTLSMu.Lock()
	clusterTrusted = networks
	clusterTrustedDNS = names
	clusterTLSMu.Unlock()
	return nil
}

func clusterHTTPConfig(serverName string) (*tls.Config, error) {
	clusterTLSMu.RLock()
	configured := clusterTLS
	files := clusterTLSFiles
	clusterTLSMu.RUnlock()
	if configured == nil {
		return nil, fmt.Errorf("cluster TLS is not configured")
	}
	cert, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(files.CAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("invalid cluster CA")
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   serverName,
		MinVersion:   tls.VersionTLS13,
	}, nil
}

// ClusterServerTLSConfig is consumed by the API listener. Client certificates
// are mandatory, so merely knowing the bearer token is insufficient for RPC.
func ClusterServerTLSConfig() (*tls.Config, error) {
	clusterTLSMu.RLock()
	defer clusterTLSMu.RUnlock()
	if clusterTLS == nil {
		return nil, fmt.Errorf("cluster TLS is not configured")
	}
	return clusterTLS.Clone(), nil
}

// ClusterHTTPClient returns a redirect-disabled client bound to the expected
// peer DNS name. It never forwards credentials to a redirect destination.
func ClusterHTTPClient(serverName string) (*http.Client, error) {
	tlsConfig, err := clusterHTTPConfig(serverName)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: tlsConfig},
		Timeout:   10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func trustedPeerAddress(address string) bool {
	host := strings.TrimSuffix(strings.ToLower(address), ".")
	clusterTLSMu.RLock()
	defer clusterTLSMu.RUnlock()
	ip := net.ParseIP(host)
	for _, networks := range [][]*net.IPNet{clusterTrusted, clusterMemberTrusted} {
		for _, network := range networks {
			if ip != nil && network.Contains(ip) {
				return true
			}
		}
	}
	for _, names := range [][]string{clusterTrustedDNS, clusterMemberTrustedDNS} {
		for _, name := range names {
			if host == name {
				return true
			}
		}
	}
	return false
}

func validateNodeAddress(node *Node, allowedJoinHost string) error {
	if node == nil {
		return fmt.Errorf("nil cluster node")
	}
	host := strings.TrimSpace(node.Address)
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/\\ \t\r\n") {
		return fmt.Errorf("invalid peer address %q", node.Address)
	}
	if net.ParseIP(host) == nil {
		// Only DNS names are accepted; no schemes, userinfo, paths or ports.
		if len(strings.Split(host, ".")) > 128 {
			return fmt.Errorf("invalid peer hostname %q", host)
		}
	}
	if node.APIPort < 1 || node.APIPort > 65535 {
		return fmt.Errorf("invalid peer API port %d", node.APIPort)
	}
	if !trustedPeerAddress(host) && !strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(strings.ToLower(allowedJoinHost), ".")) {
		return fmt.Errorf("peer address %q is outside the trusted membership policy", host)
	}
	return nil
}

func parseClusterPeerURL(raw string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid cluster peer URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("cluster peer must be an HTTPS host and port without credentials, query or path")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "2375")
	}
	return u, nil
}

func clusterNodeRequest(node *Node, method, path string, body io.Reader) (*http.Response, error) {
	return clusterNodeRequestContext(context.Background(), node, method, path, body)
}

func clusterNodeRequestContext(ctx context.Context, node *Node, method, path string, body io.Reader) (*http.Response, error) {
	target, err := clusterNodeURL(node, path)
	if err != nil {
		return nil, err
	}
	client, err := ClusterHTTPClient(node.Address)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	setClusterAuth(req)
	return client.Do(req)
}

// rememberTrustedNodes records the addresses of persisted cluster members.
// IP addresses are stored as single-host networks and DNS names as exact
// names; the two are never mixed, so IP peers remain verifiable after a
// restart (see loadClusterConfig).
func rememberTrustedNodes(nodes map[string]*Node) {
	clusterTLSMu.Lock()
	defer clusterTLSMu.Unlock()
	for _, node := range nodes {
		if node == nil {
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(node.Address)), ".")
		if host == "" {
			continue
		}
		if ip := net.ParseIP(host); ip != nil {
			bits := 128
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
				bits = 32
			}
			network := &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}
			if !containsNetwork(clusterMemberTrusted, network) {
				clusterMemberTrusted = append(clusterMemberTrusted, network)
			}
			continue
		}
		if !containsString(clusterMemberTrustedDNS, host) {
			clusterMemberTrustedDNS = append(clusterMemberTrustedDNS, host)
		}
	}
}

func containsNetwork(networks []*net.IPNet, want *net.IPNet) bool {
	for _, n := range networks {
		if n.IP.Equal(want.IP) && bytes.Equal(n.Mask, want.Mask) {
			return true
		}
	}
	return false
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func validateClusterNodeID(id string) error {
	if len(id) != 16 {
		return fmt.Errorf("invalid cluster node ID %q", id)
	}
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return fmt.Errorf("invalid cluster node ID %q", id)
		}
	}
	return nil
}

// ValidateClusterClientIdentity authenticates a request to its mTLS node
// identity. Join is the only operation allowed to introduce a new identity.
func ValidateClusterClientIdentity(r *http.Request, joining bool) (string, error) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return "", fmt.Errorf("cluster request requires a verified client certificate")
	}
	identity := r.TLS.PeerCertificates[0].Subject.CommonName
	if err := validateClusterNodeID(identity); err != nil {
		return "", err
	}
	clusterLock.RLock()
	defer clusterLock.RUnlock()
	if joining {
		return identity, nil
	}
	node, ok := clusterConf.Nodes[identity]
	if !ok || node.State != NodeStateActive {
		return "", fmt.Errorf("certificate identity is not an active cluster member")
	}
	return identity, nil
}

func clusterNodeURL(node *Node, path string) (string, error) {
	if err := validateNodeAddress(node, ""); err != nil {
		return "", err
	}
	host := node.Address
	if net.ParseIP(host) == nil {
		host = strings.TrimSuffix(host, ".")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("https://%s:%d%s", host, node.APIPort, path), nil
}
