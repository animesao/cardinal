//go:build linux

package orchestrator

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cardinal/internal/state"
)

func resetClusterTrust(t *testing.T) {
	t.Helper()
	clusterTLSMu.Lock()
	clusterTrusted = nil
	clusterTrustedDNS = nil
	clusterMemberTrusted = nil
	clusterMemberTrustedDNS = nil
	clusterTLSMu.Unlock()
	t.Cleanup(func() {
		clusterTLSMu.Lock()
		clusterTrusted = nil
		clusterTrustedDNS = nil
		clusterMemberTrusted = nil
		clusterMemberTrustedDNS = nil
		clusterTLSMu.Unlock()
	})
}

type testPKI struct {
	dir    string
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cardinal-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	writePEM(t, filepath.Join(dir, "ca.pem"), "CERTIFICATE", der)
	return &testPKI{dir: dir, caCert: caCert, caKey: key}
}

func writePEM(t *testing.T, path, typ string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
}

// issue writes cert/key files for a node. usages controls the extended key
// usages; CN is the node identity.
func (p *testPKI) issue(t *testing.T, name, cn string, usages []x509.ExtKeyUsage) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(p.dir, name+"-cert.pem")
	keyFile = filepath.Join(p.dir, name+"-key.pem")
	writePEM(t, certFile, "CERTIFICATE", der)
	writePEM(t, keyFile, "EC PRIVATE KEY", keyDER)
	return certFile, keyFile
}

const testNodeID = "0123456789abcdef"

func TestRememberTrustedNodesSeparatesIPsAndNames(t *testing.T) {
	resetClusterTrust(t)
	rememberTrustedNodes(map[string]*Node{
		"0123456789abcdef": {ID: "0123456789abcdef", Address: "10.0.0.5", APIPort: 2375},
		"fedcba9876543210": {ID: "fedcba9876543210", Address: "peer.example.", APIPort: 2375},
	})
	if !trustedPeerAddress("10.0.0.5") {
		t.Fatal("IP member was not trusted")
	}
	if trustedPeerAddress("10.0.0.6") {
		t.Fatal("unrelated IP was trusted")
	}
	if !trustedPeerAddress("peer.example") {
		t.Fatal("DNS member was not trusted")
	}
	if trustedPeerAddress("evil.example") {
		t.Fatal("unrelated DNS name was trusted")
	}
}

func TestMemberTrustSurvivesFlagReconfiguration(t *testing.T) {
	resetClusterTrust(t)
	rememberTrustedNodes(map[string]*Node{"a": {ID: "a", Address: "192.0.2.10", APIPort: 2375}})
	if err := ConfigureClusterTrustedPeers(nil); err != nil {
		t.Fatal(err)
	}
	if !trustedPeerAddress("192.0.2.10") {
		t.Fatal("member trust dropped when trusted-peer flags were reconfigured")
	}
}

func TestLoadClusterConfigRestoresIPPeerTrust(t *testing.T) {
	resetClusterTrust(t)
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	cfg := ClusterConfig{
		ClusterID: "c1",
		NodeID:    testNodeID,
		Nodes: map[string]*Node{
			"fedcba9876543210": {ID: "fedcba9876543210", Address: "198.51.100.7", APIPort: 2375, State: NodeStateActive},
		},
		Services: map[string]*Service{},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state.DataDir(), ClusterStateDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cluster.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadClusterConfig(); err != nil {
		t.Fatal(err)
	}
	if !trustedPeerAddress("198.51.100.7") {
		t.Fatal("IP peer from persisted membership is not trusted after restart")
	}
}

func TestClusterIdentityRequiresServerAndClientUsage(t *testing.T) {
	pki := newTestPKI(t)
	clientOnlyCert, clientOnlyKey := pki.issue(t, "client-only", testNodeID, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	if err := ConfigureClusterTLS(ClusterTLSConfig{CertFile: clientOnlyCert, KeyFile: clientOnlyKey, CAFile: filepath.Join(pki.dir, "ca.pem")}); err == nil {
		t.Fatal("client-only certificate accepted as a cluster identity")
	}
	certFile, keyFile := pki.issue(t, "node", testNodeID, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth})
	if err := ConfigureClusterTLS(ClusterTLSConfig{CertFile: certFile, KeyFile: keyFile, CAFile: filepath.Join(pki.dir, "ca.pem")}); err != nil {
		t.Fatalf("valid node identity rejected: %v", err)
	}
}

func caPool(t *testing.T, caFile string) *x509.CertPool {
	t.Helper()
	pem, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("CA not parsed")
	}
	return pool
}

func TestClusterMutualTLSRequiresClientCertificate(t *testing.T) {
	resetClusterTrust(t)
	pki := newTestPKI(t)
	caFile := filepath.Join(pki.dir, "ca.pem")
	serverCert, serverKey := pki.issue(t, "server", testNodeID, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth})
	clientCert, clientKey := pki.issue(t, "client", "fedcba9876543210", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth})
	if err := ConfigureClusterTLS(ClusterTLSConfig{CertFile: serverCert, KeyFile: serverKey, CAFile: caFile}); err != nil {
		t.Fatal(err)
	}
	serverTLS, err := ClusterServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}

	var identity string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := ValidateClusterClientIdentity(r, true)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		identity = id
		_, _ = io.WriteString(w, "ok")
	}))
	srv.TLS = serverTLS
	srv.StartTLS()
	defer srv.Close()

	// Authenticated peer: presents the node certificate loaded by
	// ConfigureClusterTLS and verifies the server against the membership CA.
	if err := ConfigureClusterTLS(ClusterTLSConfig{CertFile: clientCert, KeyFile: clientKey, CAFile: caFile}); err != nil {
		t.Fatal(err)
	}
	client, err := ClusterHTTPClient("localhost")
	if err != nil {
		t.Fatal(err)
	}
	client.Transport.(*http.Transport).TLSClientConfig.RootCAs = caPool(t, caFile)
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("authenticated RPC failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || identity != "fedcba9876543210" {
		t.Fatalf("status=%d identity=%q", resp.StatusCode, identity)
	}

	// Peer without any client certificate must be refused at the TLS layer.
	anon := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs:    caPool(t, caFile),
		ServerName: "localhost",
		MinVersion: tls.VersionTLS13,
	}}}
	if resp, err := anon.Get(srv.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatal("request without a client certificate was accepted")
	}
}
