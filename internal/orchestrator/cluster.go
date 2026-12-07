//go:build linux

package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"cardinal/internal/log"
	"cardinal/internal/state"
)

var (
	clusterLock  sync.RWMutex
	tokenLock    sync.RWMutex
	clusterConf  *ClusterConfig
	clusterToken string
)

// SetAPIToken configures the token used for authenticated peer requests.
func SetAPIToken(token string) {
	tokenLock.Lock()
	clusterToken = token
	tokenLock.Unlock()
}

func clusterAuthHeader() string {
	tokenLock.RLock()
	token := clusterToken
	tokenLock.RUnlock()
	if token == "" {
		token = os.Getenv("CARDINAL_TOKEN")
	}
	if token != "" {
		return "Bearer " + token
	}
	return ""
}

func setClusterAuth(req *http.Request) {
	if auth := clusterAuthHeader(); auth != "" {
		req.Header.Set("Authorization", auth)
	}
}

// requireClusterToken fails closed when no peer token is configured.
// Cluster RPCs carry images, env secrets and start commands — sending them
// (or acting on them) without authentication must never happen silently.
func requireClusterToken(op string) error {
	tokenLock.RLock()
	token := clusterToken
	tokenLock.RUnlock()
	if token == "" {
		token = os.Getenv("CARDINAL_TOKEN")
	}
	if token == "" {
		return fmt.Errorf("cluster %s requires CARDINAL_TOKEN (refusing unauthenticated peer RPC)", op)
	}
	return nil
}

func init() {
	clusterConf = &ClusterConfig{
		Nodes:    make(map[string]*Node),
		Services: make(map[string]*Service),
	}
}

func generateID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		log.Warn("generate cluster ID using fallback: %v", err)
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// InitCluster initializes a new cluster on this node
func InitCluster(name string, bindAddr string, bindPort int) error {
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if err := loadClusterConfig(); err == nil && clusterConf.ClusterID != "" {
		return fmt.Errorf("already part of cluster %s", clusterConf.ClusterID)
	}

	clusterConf.ClusterID = generateID()
	clusterConf.ClusterName = name
	clusterConf.NodeID = generateID()
	clusterConf.NodeName = hostname()
	clusterConf.BindAddr = bindAddr
	clusterConf.BindPort = bindPort
	clusterConf.CreatedAt = time.Now()

	node := &Node{
		ID:       clusterConf.NodeID,
		Name:     clusterConf.NodeName,
		Address:  bindAddr,
		APIPort:  bindPort,
		Role:     NodeRoleLeader,
		State:    NodeStateActive,
		CPUCores: cpuCores(),
		MemTotal: memTotal(),
		MemAvail: memTotal(),
		LastSeen: time.Now(),
		JoinedAt: time.Now(),
	}

	clusterConf.Nodes[node.ID] = node

	if err := saveClusterConfig(); err != nil {
		return fmt.Errorf("save cluster config: %w", err)
	}

	log.Info("Initialized cluster %s (%s)", clusterConf.ClusterName, clusterConf.ClusterID)
	log.Info("  Node ID: %s", node.ID)
	log.Info("  Node name: %s", node.Name)
	log.Info("  Bind address: %s:%d", bindAddr, bindPort)

	return nil
}

// JoinCluster joins an existing cluster via a peer address
func JoinCluster(peerAddr string, bindAddr string, bindPort int) error {
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if err := requireClusterToken("join"); err != nil {
		return err
	}
	if err := loadClusterConfig(); err == nil && clusterConf.ClusterID != "" {
		return fmt.Errorf("already part of cluster %s", clusterConf.ClusterID)
	}

	// Register ourselves with the peer
	tmpID := generateID()
	tmpName := hostname()

	reqBody, _ := json.Marshal(map[string]interface{}{
		"node_id":   tmpID,
		"node_name": tmpName,
		"address":   bindAddr,
		"api_port":  bindPort,
	})

	peerURL, err := parseClusterPeerURL(peerAddr)
	if err != nil {
		return err
	}
	client, err := ClusterHTTPClient(peerURL.Hostname())
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost,
		peerURL.String()+"/cluster/join",
		strings.NewReader(string(reqBody)))
	if err != nil {
		return fmt.Errorf("create join request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	setClusterAuth(req)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("join request to %s: %w", peerAddr, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("join rejected by %s: status %d", peerAddr, resp.StatusCode)
	}

	var clusterInfo struct {
		ClusterID   string              `json:"cluster_id"`
		ClusterName string              `json:"cluster_name"`
		Nodes       map[string]*Node    `json:"nodes"`
		Services    map[string]*Service `json:"services"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&clusterInfo); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	clusterConf.ClusterID = clusterInfo.ClusterID
	clusterConf.ClusterName = clusterInfo.ClusterName
	clusterConf.NodeID = tmpID
	clusterConf.NodeName = tmpName
	clusterConf.BindAddr = bindAddr
	clusterConf.BindPort = bindPort
	clusterConf.CreatedAt = time.Now()

	if clusterInfo.ClusterID == "" {
		return fmt.Errorf("join response is missing cluster identity")
	}
	for id, n := range clusterInfo.Nodes {
		if err := validateClusterNodeID(id); err != nil {
			return err
		}
		if n == nil || n.ID != id {
			return fmt.Errorf("invalid node entry %q", id)
		}
		if err := validateNodeAddress(n, peerURL.Hostname()); err != nil {
			return err
		}
		clusterConf.Nodes[id] = n
	}
	rememberTrustedNodes(clusterInfo.Nodes)
	for name, s := range clusterInfo.Services {
		clusterConf.Services[name] = s
	}

	if err := saveClusterConfig(); err != nil {
		return fmt.Errorf("save cluster config: %w", err)
	}

	log.Info("Joined cluster %s (%s)", clusterConf.ClusterName, clusterConf.ClusterID)
	log.Info("  Node ID: %s", clusterConf.NodeID)
	log.Info("  Peers: %d", len(clusterConf.Nodes))

	return nil
}

// LeaveCluster removes this node from the cluster
func LeaveCluster() error {
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if err := loadClusterConfig(); err != nil {
		return err
	}
	if clusterConf.ClusterID == "" {
		return fmt.Errorf("not part of a cluster")
	}

	// Notify peers
	for id, node := range clusterConf.Nodes {
		if id == clusterConf.NodeID {
			continue
		}
		if _, err := clusterNodeRequest(node, http.MethodPost, "/cluster/leave", strings.NewReader(fmt.Sprintf(`{"node_id":%q}`, clusterConf.NodeID))); err != nil {
			log.Warn("notify cluster peer %s: %v", node.ID, err)
		}
	}

	// Reset local config
	backupPath := filepath.Join(state.DataDir(), ClusterStateDir, "cluster.json.bak")
	if err := saveClusterConfigTo(backupPath); err != nil {
		return fmt.Errorf("backup cluster config: %w", err)
	}

	previousName := clusterConf.ClusterName
	previousConfig := clusterConf
	newConfig := &ClusterConfig{
		Nodes:    make(map[string]*Node),
		Services: make(map[string]*Service),
	}
	clusterConf = newConfig
	if err := saveClusterConfig(); err != nil {
		clusterConf = previousConfig
		return fmt.Errorf("reset cluster config: %w", err)
	}

	log.Info("Left cluster %s", previousName)
	return nil
}

// ListNodes returns all cluster nodes
func ListNodes() ([]*Node, error) {
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if err := loadClusterConfig(); err != nil {
		return nil, err
	}

	nodes := make([]*Node, 0, len(clusterConf.Nodes))
	for _, n := range clusterConf.Nodes {
		nodes = append(nodes, n)
	}

	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].JoinedAt.Before(nodes[j].JoinedAt)
	})

	return nodes, nil
}

// GetNode returns the local node info
func GetNode() (*Node, error) {
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if err := loadClusterConfig(); err != nil {
		return nil, err
	}
	if clusterConf.NodeID == "" {
		return nil, fmt.Errorf("not part of a cluster")
	}
	return clusterConf.Nodes[clusterConf.NodeID], nil
}

// GetClusterInfo returns current cluster info
func GetClusterInfo() *ClusterConfig {
	clusterLock.Lock()
	defer clusterLock.Unlock()
	if err := loadClusterConfig(); err != nil {
		log.Warn("load cluster config: %v", err)
	}
	return clusterConf
}

// ClusterHandler is the HTTP handler for cluster API requests
func ClusterHandler(w http.ResponseWriter, r *http.Request) {
	joining := r.URL.Path == "/cluster/join"
	identity, err := ValidateClusterClientIdentity(r, joining)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/cluster/join":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handleJoinIdentity(w, r, identity)
	case "/cluster/leave":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handleLeaveIdentity(w, r, identity)
	case "/cluster/heartbeat":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handleHeartbeatIdentity(w, r, identity)
	case "/cluster/info":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clusterLock.RLock()
		defer clusterLock.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(clusterConf); err != nil {
			log.Warn("encode cluster response: %v", err)
		}
	default:
		http.NotFound(w, r)
	}
}

func handleJoinIdentity(w http.ResponseWriter, r *http.Request, identity string) {
	var req struct {
		NodeID   string `json:"node_id"`
		NodeName string `json:"node_name"`
		Address  string `json:"address"`
		APIPort  int    `json:"api_port"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := validateClusterNodeID(req.NodeID); err != nil || req.NodeID != identity {
		http.Error(w, "node ID does not match client certificate", http.StatusForbidden)
		return
	}
	if err := validateNodeAddress(&Node{Address: req.Address, APIPort: req.APIPort}, ""); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	clusterLock.Lock()
	defer clusterLock.Unlock()
	if clusterConf.ClusterID == "" {
		http.Error(w, "cluster is not initialized", http.StatusConflict)
		return
	}

	node := &Node{
		ID:       req.NodeID,
		Name:     req.NodeName,
		Address:  req.Address,
		APIPort:  req.APIPort,
		Role:     NodeRoleWorker,
		State:    NodeStateActive,
		CPUCores: cpuCores(),
		MemTotal: memTotal(),
		MemAvail: memTotal(),
		LastSeen: time.Now(),
		JoinedAt: time.Now(),
	}
	clusterConf.Nodes[node.ID] = node
	if err := saveClusterConfig(); err != nil {
		http.Error(w, fmt.Sprintf("save cluster config: %v", err), http.StatusInternalServerError)
		return
	}

	if err := json.NewEncoder(w).Encode(map[string]interface{}{
		"cluster_id":   clusterConf.ClusterID,
		"cluster_name": clusterConf.ClusterName,
		"node_id":      clusterConf.NodeID,
		"nodes":        clusterConf.Nodes,
		"services":     clusterConf.Services,
	}); err != nil {
		log.Warn("encode cluster join response: %v", err)
	}
}

func handleLeaveIdentity(w http.ResponseWriter, r *http.Request, identity string) {
	var req struct {
		NodeID string `json:"node_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if req.NodeID != identity {
		http.Error(w, "node ID does not match client certificate", http.StatusForbidden)
		return
	}
	clusterLock.Lock()
	defer clusterLock.Unlock()

	if n, ok := clusterConf.Nodes[req.NodeID]; ok {
		n.State = NodeStateLeft
		if err := saveClusterConfig(); err != nil {
			http.Error(w, fmt.Sprintf("save cluster config: %v", err), http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
}

func handleHeartbeatIdentity(w http.ResponseWriter, r *http.Request, identity string) {
	var req struct {
		NodeID   string `json:"node_id"`
		MemAvail int64  `json:"mem_avail"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if req.NodeID != identity {
		http.Error(w, "node ID does not match client certificate", http.StatusForbidden)
		return
	}
	clusterLock.Lock()
	if n, ok := clusterConf.Nodes[req.NodeID]; ok {
		n.LastSeen = time.Now()
		n.State = NodeStateActive
		if req.MemAvail > 0 {
			n.MemAvail = req.MemAvail
		}
	}
	clusterLock.Unlock()

	w.WriteHeader(http.StatusOK)

	// Propagate to other peers
	go propagateHeartbeat(req.NodeID)
}

func propagateHeartbeat(nodeID string) {
	clusterLock.RLock()
	nodes := make([]*Node, 0)
	for _, n := range clusterConf.Nodes {
		if n.ID != clusterConf.NodeID && n.State == NodeStateActive {
			nodes = append(nodes, n)
		}
	}
	clusterLock.RUnlock()

	b, _ := json.Marshal(map[string]string{"node_id": nodeID})
	for _, n := range nodes {
		if _, err := clusterNodeRequest(n, http.MethodPost, "/cluster/heartbeat", strings.NewReader(string(b))); err != nil {
			log.Warn("propagate heartbeat to %s: %v", n.ID, err)
		}
	}
}

// StartHeartbeat starts periodic heartbeat to cluster peers
func StartHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			sendHeartbeat()
		case <-ctx.Done():
			return
		}
	}
}

func sendHeartbeat() {
	clusterLock.RLock()
	if clusterConf.ClusterID == "" || clusterConf.NodeID == "" {
		clusterLock.RUnlock()
		return
	}
	myID := clusterConf.NodeID
	peers := make([]*Node, 0)
	for _, n := range clusterConf.Nodes {
		if n.ID != myID && n.State == NodeStateActive {
			peers = append(peers, n)
		}
	}
	clusterLock.RUnlock()

	for _, peer := range peers {
		body := fmt.Sprintf(`{"node_id":%q,"mem_avail":%d}`, myID, memAvail())
		if _, err := clusterNodeRequest(peer, http.MethodPost, "/cluster/heartbeat", strings.NewReader(body)); err != nil {
			log.Warn("heartbeat to %s: %v", peer.ID, err)
		}
	}
}

// --- internal helpers ---

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}

func loadClusterConfig() error {
	path := filepath.Join(state.DataDir(), ClusterStateDir, "cluster.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("not part of a cluster")
		}
		return err
	}
	var cfg ClusterConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	clusterConf.Nodes = cfg.Nodes
	if clusterConf.Nodes == nil {
		clusterConf.Nodes = make(map[string]*Node)
	}
	clusterConf.Services = cfg.Services
	if clusterConf.Services == nil {
		clusterConf.Services = make(map[string]*Service)
	}
	clusterConf.ClusterID = cfg.ClusterID
	clusterConf.ClusterName = cfg.ClusterName
	clusterConf.NodeID = cfg.NodeID
	clusterConf.NodeName = cfg.NodeName
	clusterConf.BindAddr = cfg.BindAddr
	clusterConf.BindPort = cfg.BindPort
	clusterConf.CreatedAt = cfg.CreatedAt
	// Restore peer trust from persisted membership so that IP-addressed
	// members remain trusted across restarts.
	rememberTrustedNodes(clusterConf.Nodes)
	return nil
}

func saveClusterConfig() error {
	dir := filepath.Join(state.DataDir(), ClusterStateDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "cluster.json")
	return saveClusterConfigTo(path)
}

func saveClusterConfigTo(path string) error {
	data, err := json.MarshalIndent(clusterConf, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(path, data, 0600)
}

func cpuCores() int {
	return runtime.NumCPU()
}

func memTotal() int64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				val := int64(0)
				if _, err := fmt.Sscanf(parts[1], "%d", &val); err != nil {
					continue
				}
				return val * 1024 // kB to bytes
			}
		}
	}
	return 0
}

func memAvail() int64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemAvailable:") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				val := int64(0)
				if _, err := fmt.Sscanf(parts[1], "%d", &val); err != nil {
					continue
				}
				return val * 1024 // kB to bytes
			}
		}
	}
	return 0
}

// GetMyAddress returns the best address for peer communication
func GetMyAddress() string {
	clusterLock.RLock()
	defer clusterLock.RUnlock()
	if clusterConf.BindAddr != "" {
		return clusterConf.BindAddr
	}
	return resolveLocalAddr()
}

func resolveLocalAddr() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer func() { _ = conn.Close() }()
	addr := conn.LocalAddr().(*net.UDPAddr)
	return addr.IP.String()
}
