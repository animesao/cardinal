//go:build linux

package orchestrator

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// buildTestQuery encodes a single-question DNS query for name with the given
// QTYPE and QCLASS=IN.
func buildTestQuery(name string, qtype uint16) []byte {
	msg := make([]byte, 12)
	binary.BigEndian.PutUint16(msg[0:2], 0x1234)
	binary.BigEndian.PutUint16(msg[4:6], 1)
	for _, label := range splitLabels(name) {
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], 1)
	return append(msg, tail[:]...)
}

func splitLabels(name string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(name); i++ {
		if i == len(name) || name[i] == '.' {
			out = append(out, name[start:i])
			start = i + 1
		}
	}
	return out
}

func TestParseDNSQuestionAcceptsWellFormedQuery(t *testing.T) {
	q := buildTestQuery("web.svc.cluster.local", 1)
	name, end, qtype, qclass, ok := parseDNSQuestion(q)
	if !ok || name != "web.svc.cluster.local" || qtype != 1 || qclass != 1 || end != len(q) {
		t.Fatalf("parse = %q end=%d type=%d class=%d ok=%v", name, end, qtype, qclass, ok)
	}
	if extractServiceName(name) != "web" {
		t.Fatalf("service name = %q", extractServiceName(name))
	}
}

func TestParseDNSQuestionRejectsMalformedInput(t *testing.T) {
	valid := buildTestQuery("web.svc.cluster.local", 1)
	cases := map[string][]byte{
		"short":       valid[:8],
		"response":    append([]byte{}, valid...),
		"truncated":   valid[:len(valid)-3],
		"oversized":   make([]byte, maxDNSPacketSize+1),
		"pointer":     append(append([]byte{}, valid[:12]...), 0xc0, 0x0c, 0, 1, 0, 1),
		"control-chr": append(append([]byte{}, valid[:12]...), 3, 'a', '\n', 'b', 0, 0, 1, 0, 1),
	}
	cases["response"][2] |= 0x80 // QR bit set: not a query
	for name, packet := range cases {
		if _, _, _, _, ok := parseDNSQuestion(packet); ok {
			t.Errorf("%s: malformed packet accepted", name)
		}
	}
}

func TestExtractServiceNameRequiresClusterSuffix(t *testing.T) {
	if extractServiceName("web.example.com") != "" {
		t.Fatal("foreign domain resolved as a service")
	}
	if extractServiceName("bad_name.svc.cluster.local") != "" {
		t.Fatal("underscore label accepted")
	}
}

func TestBuildDNSResponseSelectsAddressFamily(t *testing.T) {
	q := buildTestQuery("web.svc.cluster.local", 1)
	qname := "web.svc.cluster.local"
	addrs := []string{"10.0.0.5", "fd00::5", "not-an-ip"}

	a := buildDNSResponseForType(q, qname, addrs, 1)
	if a == nil {
		t.Fatal("no A response")
	}
	if binary.BigEndian.Uint16(a[6:8]) != 1 {
		t.Fatalf("A answer count = %d, want 1", binary.BigEndian.Uint16(a[6:8]))
	}
	if got := a[len(a)-4:]; !(got[0] == 10 && got[1] == 0 && got[2] == 0 && got[3] == 5) {
		t.Fatalf("A rdata = %v", got)
	}

	aaaa := buildDNSResponseForType(q, qname, addrs, 28)
	if aaaa == nil {
		t.Fatal("no AAAA response")
	}
	if binary.BigEndian.Uint16(aaaa[6:8]) != 1 {
		t.Fatalf("AAAA answer count = %d", binary.BigEndian.Uint16(aaaa[6:8]))
	}
	if net.ParseIP("fd00::5").String() != net.IP(aaaa[len(aaaa)-16:]).String() {
		t.Fatalf("AAAA rdata mismatch")
	}

	if buildDNSResponseForType(q, qname, []string{"fd00::5"}, 1) != nil {
		t.Fatal("IPv6-only service answered an A query")
	}
}

func TestResolveServiceReturnsIndependentCopy(t *testing.T) {
	UpdateDNSEntry("copytest", []string{"10.9.0.1", "10.9.0.2"})
	got, err := ResolveService("copytest")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("addresses = %v", got)
	}
	got[0] = "203.0.113.99" // mutating the caller's slice must not touch the cache
	again, _ := ResolveService("copytest")
	if again[0] != "10.9.0.1" {
		t.Fatalf("cache aliased to caller slice: %v", again)
	}
}

func TestHandleDNSQueryAnswersOverUDP(t *testing.T) {
	UpdateDNSEntry("udptest", []string{"10.7.0.4"})
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	client, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	query := buildTestQuery("udptest.svc.cluster.local", 1)
	handleDNSQuery(server, client.LocalAddr().(*net.UDPAddr), query)

	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, maxDNSPacketSize)
	n, _, err := client.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no DNS reply: %v", err)
	}
	resp := buf[:n]
	if resp[2]&0x80 == 0 || binary.BigEndian.Uint16(resp[6:8]) != 1 {
		t.Fatalf("bad response header % x", resp[:12])
	}
	if binary.BigEndian.Uint16(resp[0:2]) != 0x1234 {
		t.Fatal("response transaction ID not preserved")
	}
}
