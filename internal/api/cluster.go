//go:build linux

package api

import (
	"fmt"
	"net/http"
	"strings"

	"cardinal/internal/builder"
	"cardinal/internal/container"
	"cardinal/internal/image"
	"cardinal/internal/orchestrator"
)

func handleClusterRouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/cluster/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) == 0 {
		writeError(w, 400, "missing cluster endpoint")
		return
	}

	endpoint := parts[0]
	switch endpoint {
	case "replicas":
		if _, err := orchestrator.ValidateClusterClientIdentity(r, false); err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		handleReplicas(w, r)
	case "join", "leave", "heartbeat", "info":
		orchestrator.ClusterHandler(w, r)
	case "health":
		writeJSON(w, 200, map[string]string{"status": "ok"})
	default:
		writeError(w, 404, fmt.Sprintf("unknown cluster endpoint: %s", endpoint))
	}
}

type CreateReplicaRequest struct {
	ServiceName string              `json:"service_name"`
	Image       string              `json:"image"`
	ReplicaID   string              `json:"replica_id"`
	Ports       []ReplicaPort       `json:"ports,omitempty"`
	Env         map[string]string   `json:"env,omitempty"`
	Volumes     []string            `json:"volumes,omitempty"`
	Command     string              `json:"command,omitempty"`
	Restart     string              `json:"restart,omitempty"`
	Memory      string              `json:"memory,omitempty"`
	CPUs        float64             `json:"cpus,omitempty"`
	Labels      map[string]string   `json:"labels,omitempty"`
	Healthcheck *ReplicaHealthcheck `json:"healthcheck,omitempty"`
}

type ReplicaHealthcheck struct {
	Test     []string `json:"test"`
	Interval int      `json:"interval"`
	Timeout  int      `json:"timeout"`
	Retries  int      `json:"retries"`
}

type ReplicaPort struct {
	Port       int    `json:"port"`
	TargetPort int    `json:"target_port"`
	Protocol   string `json:"protocol"`
}

func handleReplicas(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		handleReplicaCreate(w, r)
	case http.MethodDelete:
		handleReplicaRemove(w, r)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func handleReplicaCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateReplicaRequest
	if err := decodeCreateRequest(r, &req); err != nil {
		writeError(w, 400, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	if req.Image == "" {
		writeError(w, 400, "image required")
		return
	}

	// Syntax-check the reference and every request field before any pull.
	if err := image.ValidateReference(req.Image); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid image reference %q: %v", req.Image, err))
		return
	}

	var ports []container.PortMap
	for _, p := range req.Ports {
		if p.TargetPort < 1 || p.TargetPort > 65535 || p.Port < 0 || p.Port > 65535 {
			writeError(w, http.StatusBadRequest, "invalid replica port")
			return
		}
		hp := p.Port
		if hp == 0 {
			hp = p.TargetPort
		}
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		if proto != "tcp" && proto != "udp" {
			writeError(w, http.StatusBadRequest, "replica protocol must be tcp or udp")
			return
		}
		ports = append(ports, container.PortMap{
			HostPort:      hp,
			ContainerPort: p.TargetPort,
			Protocol:      proto,
		})
	}

	var volumes []container.VolumeMount
	for _, v := range req.Volumes {
		mount, parseErr := container.VolumeMountFromSpec(v)
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid volume %q: %v", v, parseErr))
			return
		}
		volumes = append(volumes, mount)
	}

	env := make([]string, 0, len(req.Env))
	for k, v := range req.Env {
		env = append(env, k+"="+v)
	}

	labels := req.Labels
	if labels == nil {
		labels = make(map[string]string)
	}
	if req.ServiceName != "" {
		labels["cardinal.service"] = req.ServiceName
	}
	if req.ReplicaID != "" {
		labels["cardinal.replica"] = req.ReplicaID
	}

	restart := req.Restart
	if restart == "" {
		restart = "no"
	}
	switch restart {
	case "no", "always", "on-failure", "unless-stopped":
	default:
		writeError(w, http.StatusBadRequest, "invalid restart policy")
		return
	}

	name := req.ServiceName
	if name == "" {
		name = image.DefaultContainerName(req.Image)
	}
	if req.ReplicaID != "" {
		name = name + "." + shortID(req.ReplicaID, 8)
	}
	if !validContainerName(name) || !validContainerName(req.ServiceName) && req.ServiceName != "" {
		writeError(w, http.StatusBadRequest, "invalid service or replica name")
		return
	}
	if conflict := container.CheckPortConflicts(ports, "", name); conflict != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("host port %d/%s is already mapped by container %q", conflict.HostPort, conflict.Protocol, conflict.OwnerName))
		return
	}
	var memoryLimit int64
	if req.Memory != "" {
		parsed, err := container.ParseMemoryString(req.Memory)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "invalid memory limit")
			return
		}
		memoryLimit = parsed
	}
	if req.CPUs < 0 {
		writeError(w, http.StatusBadRequest, "invalid CPU limit")
		return
	}

	opts := container.CreateOpts{
		Name:        name,
		Ports:       ports,
		Volumes:     volumes,
		Env:         env,
		Restart:     restart,
		Detach:      true,
		Labels:      labels,
		MemoryLimit: memoryLimit,
		CPUCount:    req.CPUs,
	}
	if req.Healthcheck != nil {
		test := req.Healthcheck.Test
		if len(test) > 0 && test[0] != "CMD" && test[0] != "CMD-SHELL" && test[0] != "NONE" {
			test = append([]string{"CMD"}, test...)
		}
		hc, err := healthcheckFromDocker(&DockerHealthcheck{Test: test, Interval: req.Healthcheck.Interval, Timeout: req.Healthcheck.Timeout, Retries: req.Healthcheck.Retries})
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		opts.Healthcheck = hc
	}
	if req.Command != "" {
		opts.Cmd = builder.SplitShellWords(req.Command)
	}

	// Pull only after the complete request has been validated.
	img, pullErr := image.Pull(req.Image)
	if pullErr != nil {
		writeError(w, 404, fmt.Sprintf("pull image %s: %v", req.Image, pullErr))
		return
	}

	c := container.New(img, opts)
	if err := c.Save(); err != nil {
		container.LogContainerEvent(container.AuditEventCreate, c, false, err)
		writeError(w, 500, fmt.Sprintf("save container: %v", err))
		return
	}
	container.LogContainerEvent(container.AuditEventCreate, c, true, nil)

	if err := c.Start(); err != nil {
		writeError(w, 500, fmt.Sprintf("start container: %v", err))
		return
	}

	writeJSON(w, 201, map[string]interface{}{
		"container_id": c.ID,
		"name":         c.Name,
		"status":       "running",
	})
}

func handleReplicaRemove(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/cluster/replicas/")
	containerID := strings.TrimSuffix(path, "/")

	if containerID == "" || strings.ContainsAny(containerID, "/\\") || containerID == "." || containerID == ".." {
		writeError(w, 400, "invalid container ID")
		return
	}

	c, err := container.Load(containerID)
	if err != nil {
		writeError(w, 404, fmt.Sprintf("container %s not found", containerID))
		return
	}

	if err := c.Remove(true); err != nil {
		writeError(w, 500, fmt.Sprintf("remove container: %v", err))
		return
	}

	writeJSON(w, 200, map[string]string{"status": "removed"})
}

func handleListContainersOnNode(w http.ResponseWriter, r *http.Request) {
	if _, err := orchestrator.ValidateClusterClientIdentity(r, false); err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}

	ctrs, err := container.List(true)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("list containers: %v", err))
		return
	}

	type containerInfo struct {
		ID     string            `json:"id"`
		Name   string            `json:"name"`
		Image  string            `json:"image"`
		Status string            `json:"status"`
		Labels map[string]string `json:"labels,omitempty"`
	}

	result := make([]containerInfo, 0, len(ctrs))
	for _, c := range ctrs {
		status := "exited"
		if c.Status == container.Running {
			status = "running"
		}
		result = append(result, containerInfo{
			ID:     c.ID,
			Name:   c.Name,
			Image:  c.ImageName + ":" + c.ImageTag,
			Status: status,
			Labels: c.Labels,
		})
	}

	writeJSON(w, 200, result)
}
