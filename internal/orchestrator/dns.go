//go:build linux

package orchestrator

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// DNSEntry maps a service name to container IPs.
type DNSEntry struct {
	Name      string    `json:"name"`
	Addresses []string  `json:"addresses"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	dnsCache   = make(map[string]*DNSEntry)
	dnsCacheMu sync.RWMutex
)

// ResolveService returns an independent copy of the cached address slice.
func ResolveService(name string) ([]string, error) {
	dnsCacheMu.RLock()
	entry, ok := dnsCache[name]
	if ok && time.Since(entry.UpdatedAt) < 30*time.Second {
		addresses := append([]string(nil), entry.Addresses...)
		dnsCacheMu.RUnlock()
		return addresses, nil
	}
	dnsCacheMu.RUnlock()

	addresses := discoverService(name)
	dnsCacheMu.Lock()
	dnsCache[name] = &DNSEntry{Name: name, Addresses: append([]string(nil), addresses...), UpdatedAt: time.Now()}
	dnsCacheMu.Unlock()
	return append([]string(nil), addresses...), nil
}

// UpdateDNSEntry replaces and copies the addresses for a service.
func UpdateDNSEntry(name string, addresses []string) {
	copied := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if ip := net.ParseIP(address); ip != nil {
			copied = append(copied, ip.String())
		}
	}
	dnsCacheMu.Lock()
	dnsCache[name] = &DNSEntry{Name: name, Addresses: copied, UpdatedAt: time.Now()}
	dnsCacheMu.Unlock()
}

func discoverService(name string) []string {
	svc, err := GetService(name)
	if err != nil || svc == nil {
		return nil
	}
	if _, err := GetServiceReplicas(name); err != nil {
		return nil
	}
	// Replica container addresses are not yet persisted by the scheduler.
	return nil
}

const (
	maxDNSPacketSize  = 512
	maxDNSConcurrency = 64
)

// StartDNSServer starts the service-discovery DNS listener until the context
// is canceled. Packet buffers are never shared and dispatch is bounded.
func StartDNSServer(ctx context.Context, addr string) error {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return fmt.Errorf("resolve dns addr: %w", err)
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return fmt.Errorf("listen dns: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	sem := make(chan struct{}, maxDNSConcurrency)
	var workers sync.WaitGroup
	for {
		buf := make([]byte, maxDNSPacketSize)
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				workers.Wait()
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				workers.Wait()
				return fmt.Errorf("dns listener closed: %w", err)
			}
			// Transient read errors back off instead of spinning.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		packet := append([]byte(nil), buf[:n]...)
		select {
		case sem <- struct{}{}:
		default:
			continue // bounded queue: drop excess work rather than exhaust memory
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-sem }()
			handleDNSQuery(conn, remote, packet)
		}()
	}
}

func handleDNSQuery(conn *net.UDPConn, remote *net.UDPAddr, data []byte) {
	qname, questionEnd, qtype, qclass, ok := parseDNSQuestion(data)
	if !ok || qclass != 1 {
		return
	}
	serviceName := extractServiceName(qname)
	if serviceName == "" {
		return
	}
	addresses, err := ResolveService(serviceName)
	if err != nil {
		return
	}
	resp := buildDNSResponseForType(data[:questionEnd], qname, addresses, qtype)
	if resp != nil {
		_, _ = conn.WriteToUDP(resp, remote)
	}
}

func parseDNSQuestion(data []byte) (name string, end, qtype, qclass int, ok bool) {
	if len(data) < 12 || len(data) > maxDNSPacketSize {
		return "", 0, 0, 0, false
	}
	flags := binary.BigEndian.Uint16(data[2:4])
	if flags&0x8000 != 0 || binary.BigEndian.Uint16(data[4:6]) != 1 {
		return "", 0, 0, 0, false
	}
	labels, next, valid := decodeDNSLabels(data, 12)
	if !valid || next+4 > len(data) {
		return "", 0, 0, 0, false
	}
	name = strings.Join(labels, ".")
	if name == "" {
		return "", 0, 0, 0, false
	}
	return name, next + 4, int(binary.BigEndian.Uint16(data[next : next+2])), int(binary.BigEndian.Uint16(data[next+2 : next+4])), true
}

func decodeDNSLabels(data []byte, offset int) ([]string, int, bool) {
	var labels []string
	total := 0
	for {
		if offset >= len(data) || len(labels) >= 127 {
			return nil, 0, false
		}
		length := int(data[offset])
		offset++
		if length == 0 {
			return labels, offset, total <= 253
		}
		// Compression pointers are not valid in the question name.
		if length&0xc0 != 0 || length > 63 || offset+length > len(data) {
			return nil, 0, false
		}
		label := string(data[offset : offset+length])
		for _, r := range label {
			if r <= ' ' || r == 0x7f {
				return nil, 0, false
			}
		}
		labels = append(labels, label)
		total += length + 1
		offset += length
	}
}

func parseDNSName(data []byte) string {
	labels, _, ok := decodeDNSLabels(data, 0)
	if !ok {
		return ""
	}
	return strings.Join(labels, ".")
}

func extractServiceName(qname string) string {
	parts := strings.Split(strings.TrimSuffix(qname, "."), ".")
	if len(parts) == 4 && parts[1] == "svc" && parts[2] == "cluster" && parts[3] == "local" {
		for _, r := range parts[0] {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
				return ""
			}
		}
		return parts[0]
	}
	return ""
}

// buildDNSResponse is retained for callers constructing A responses.
func buildDNSResponse(query []byte, qname string, addresses []string) []byte {
	return buildDNSResponseForType(query, qname, addresses, 1)
}

func buildDNSResponseForType(query []byte, qname string, addresses []string, qtype int) []byte {
	if len(query) < 12 {
		return nil
	}
	filtered := make([]string, 0, len(addresses))
	for _, address := range addresses {
		ip := net.ParseIP(address)
		if ip == nil {
			continue
		}
		if qtype == 1 && ip.To4() != nil {
			filtered = append(filtered, ip.To4().String())
		} else if qtype == 28 && ip.To4() == nil {
			filtered = append(filtered, ip.String())
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	response := make([]byte, 12, 12+len(filtered)*16)
	copy(response, query)
	binary.BigEndian.PutUint16(response[2:4], 0x8180)
	binary.BigEndian.PutUint16(response[4:6], 1)
	binary.BigEndian.PutUint16(response[6:8], uint16(len(filtered)))
	binary.BigEndian.PutUint16(response[8:10], 0)
	binary.BigEndian.PutUint16(response[10:12], 0)
	// The caller passes exactly the encoded question section.
	response = append(response, query[12:]...)
	for _, address := range filtered {
		ip := net.ParseIP(address)
		record := make([]byte, 12)
		record[0], record[1] = 0xc0, 0x0c
		binary.BigEndian.PutUint16(record[2:4], uint16(qtype))
		binary.BigEndian.PutUint16(record[4:6], 1)
		binary.BigEndian.PutUint32(record[6:10], 60)
		if qtype == 1 {
			binary.BigEndian.PutUint16(record[10:12], 4)
			response = append(response, record...)
			response = append(response, ip.To4()...)
		} else {
			binary.BigEndian.PutUint16(record[10:12], 16)
			response = append(response, record...)
			response = append(response, ip.To16()...)
		}
	}
	return response
}

func AddDNSRecord(containerName, serviceName, containerIP string) {
	if net.ParseIP(containerIP) == nil || extractServiceName(serviceName+".svc.cluster.local") != serviceName {
		return
	}
	dnsCacheMu.Lock()
	entry := dnsCache[serviceName]
	if entry == nil {
		entry = &DNSEntry{Name: serviceName}
		dnsCache[serviceName] = entry
	}
	found := false
	for _, address := range entry.Addresses {
		if address == containerIP {
			found = true
			break
		}
	}
	if !found {
		entry.Addresses = append(entry.Addresses, containerIP)
	}
	entry.UpdatedAt = time.Now()
	dnsCacheMu.Unlock()
}

func RemoveDNSRecord(containerName, serviceName, containerIP string) {
	dnsCacheMu.Lock()
	if entry := dnsCache[serviceName]; entry != nil {
		updated := make([]string, 0, len(entry.Addresses))
		for _, address := range entry.Addresses {
			if address != containerIP {
				updated = append(updated, address)
			}
		}
		entry.Addresses = updated
		entry.UpdatedAt = time.Now()
	}
	dnsCacheMu.Unlock()
}
