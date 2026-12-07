//go:build linux

package api

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"cardinal/internal/container"
	"cardinal/internal/image"
	"cardinal/internal/network"
	"cardinal/internal/state"
)

func handleContainersList(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}

	all := r.URL.Query().Get("all") == "1"
	limitStr := r.URL.Query().Get("limit")

	ctrs, err := container.List(all)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("list containers: %v", err))
		return
	}

	// Apply limit
	if limitStr != "" {
		limit, err := strconv.Atoi(limitStr)
		if err == nil && limit > 0 && limit < len(ctrs) {
			ctrs = ctrs[:limit]
		}
	}

	result := make([]Container, 0, len(ctrs))
	for _, c := range ctrs {
		result = append(result, containerToSummary(c))
	}

	writeJSON(w, 200, result)
}

func mountMode(v container.VolumeMount) string {
	var options []string
	if v.ReadOnly {
		options = append(options, "ro")
	} else {
		options = append(options, "rw")
	}
	if v.Propagation != "" {
		options = append(options, v.Propagation)
	}
	if v.SELinuxRelabel != "" {
		options = append(options, v.SELinuxRelabel)
	}
	if v.NoCopy {
		options = append(options, "nocopy")
	}
	return strings.Join(options, ",")
}

func mountSpec(v container.VolumeMount) string {
	value := v.Source + ":" + v.Target
	var options []string
	if v.ReadOnly {
		options = append(options, "ro")
	} else if v.Propagation != "" || v.SELinuxRelabel != "" || v.NoCopy {
		options = append(options, "rw")
	}
	if v.Propagation != "" {
		options = append(options, v.Propagation)
	}
	if v.SELinuxRelabel != "" {
		options = append(options, v.SELinuxRelabel)
	}
	if v.NoCopy {
		options = append(options, "nocopy")
	}
	if len(options) > 0 {
		value += ":" + strings.Join(options, ",")
	}
	return value
}

func containerToSummary(c *container.Container) Container {
	imageName := fmt.Sprintf("%s:%s", c.ImageName, c.ImageTag)
	cmd := strings.Join(c.Cmd, " ")

	var ports []Port
	for _, p := range c.Ports {
		ports = append(ports, Port{
			PrivatePort: uint16(p.ContainerPort),
			PublicPort:  uint16(p.HostPort),
			Type:        p.Protocol,
		})
	}

	var mounts []Mount
	for _, v := range c.Volumes {
		mountType := string(v.Type)
		if mountType == "" {
			mountType = "volume"
		}
		mounts = append(mounts, Mount{
			Type:        mountType,
			Source:      v.Source,
			Destination: v.Target,
			Mode:        mountMode(v),
			RW:          !v.ReadOnly,
		})
	}

	status := "exited"
	humanStatus := "Stopped"
	if c.Status == container.Running {
		status = "running"
		humanStatus = "Up"
	}

	netSettings := &NetworkSettings{
		IPAddress: c.IP,
	}
	if c.IP != "" {
		netSettings.Networks = map[string]NetworkEntry{
			"bridge": {
				IPAddress: c.IP,
				NetworkID: "cardinal0",
			},
		}
	}

	return Container{
		ID:              c.ID,
		Names:           []string{"/" + c.Name},
		Image:           imageName,
		ImageID:         "sha256:" + c.ImageTag,
		Command:         cmd,
		Created:         newTimestamp(c.CreatedAt),
		State:           status,
		Status:          humanStatus,
		Ports:           ports,
		Labels:          c.Labels,
		Mounts:          mounts,
		NetworkSettings: netSettings,
	}
}

func containerToInspect(c *container.Container) *ContainerInspect {
	created := newDate(c.CreatedAt)

	stateObj := &ContainerState{
		Pid:       c.PID,
		Status:    "exited",
		Running:   false,
		StartedAt: newDate(c.CreatedAt),
	}
	if c.Status == container.Running {
		stateObj.Status = "running"
		stateObj.Running = true
	} else if c.Status == container.Stopped {
		stateObj.Status = "exited"
		stateObj.ExitCode = 0
		stateObj.FinishedAt = newDate(time.Now())
	}

	env := c.Env
	if env == nil {
		env = []string{}
	}

	imageName := fmt.Sprintf("%s:%s", c.ImageName, c.ImageTag)
	var exposedPorts map[string]struct{}
	var portBindings map[string][]PortBinding
	if len(c.Ports) > 0 {
		exposedPorts = make(map[string]struct{})
		portBindings = make(map[string][]PortBinding)
		for _, p := range c.Ports {
			key := fmt.Sprintf("%d/%s", p.ContainerPort, p.Protocol)
			exposedPorts[key] = struct{}{}
			portBindings[key] = []PortBinding{{
				HostIP:   "0.0.0.0",
				HostPort: strconv.Itoa(p.HostPort),
			}}
		}
	}

	var restartPolicy *RestartPolicy
	switch c.Restart {
	case "always":
		restartPolicy = &RestartPolicy{Name: "always"}
	case "on-failure":
		restartPolicy = &RestartPolicy{Name: "on-failure"}
	case "unless-stopped":
		restartPolicy = &RestartPolicy{Name: "unless-stopped"}
	case "no", "":
		restartPolicy = &RestartPolicy{Name: "no"}
	}

	networkMode := c.NetworkMode
	if networkMode == "" {
		networkMode = "bridge"
	}

	config := &ContainerConfig{
		Hostname:      c.Hostname,
		User:          c.User,
		ExposedPorts:  exposedPorts,
		Env:           env,
		Cmd:           c.Cmd,
		Image:         imageName,
		WorkingDir:    c.WorkingDir,
		Entrypoint:    nil,
		Labels:        c.Labels,
		Volumes:       make(map[string]struct{}),
		StartupScript: c.StartupScript,
	}
	for _, v := range c.Volumes {
		config.Volumes[v.Target] = struct{}{}
	}

	hostConfig := &HostConfig{
		Binds:          make([]string, len(c.Volumes)),
		PortBindings:   portBindings,
		RestartPolicy:  restartPolicy,
		NetworkMode:    networkMode,
		Privileged:     false,
		ReadonlyRootfs: c.ReadonlyRootfs,
		DNS:            c.DNS,
		CapAdd:         c.CapAdd,
		CapDrop:        c.CapDrop,
		Memory:         c.MemoryLimit,
		NanoCPUs:       int64(c.CPUCount * 1_000_000_000),
		DiskLimit:      c.DiskLimit,
	}
	for i, v := range c.Volumes {
		hostConfig.Binds[i] = mountSpec(v)
	}

	var mounts []Mount
	for _, v := range c.Volumes {
		mountType := string(v.Type)
		if mountType == "" {
			mountType = "volume"
		}
		mounts = append(mounts, Mount{
			Type:        mountType,
			Source:      v.Source,
			Destination: v.Target,
			Mode:        mountMode(v),
			RW:          !v.ReadOnly,
		})
	}

	netSettings := &InspectNetwork{
		IPAddress: c.IP,
	}
	if c.IP != "" {
		netSettings.Networks = map[string]InspectNetworkEntry{
			"bridge": {
				IPAddress: c.IP,
				NetworkID: "cardinal0",
			},
		}
	}

	return &ContainerInspect{
		ID:              c.ID,
		Name:            "/" + c.Name,
		Created:         created,
		State:           stateObj,
		Image:           imageName,
		Config:          config,
		HostConfig:      hostConfig,
		NetworkSettings: netSettings,
		Mounts:          mounts,
	}
}

func handleContainersCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}

	var req CreateContainerRequest
	if err := decodeCreateRequest(r, &req); err != nil {
		writeError(w, 400, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	if req.Image == "" {
		writeError(w, 400, "image name required")
		return
	}

	// Reject malformed references before any network contact.
	if err := image.ValidateReference(req.Image); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid image reference %q: %v", req.Image, err))
		return
	}

	name := req.Hostname
	if name == "" {
		// Generate from image name
		name = image.DefaultContainerName(req.Image)
		if existing := container.FindByName(name); existing != nil {
			name = name + "_" + strconv.FormatInt(time.Now().UnixNano()%10000, 10)
		}
	} else if existing := container.FindByName(name); existing != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("container name already in use: %s", name))
		return
	}
	if !validContainerName(name) {
		writeError(w, http.StatusBadRequest, "invalid container name (letters, digits, dot, dash, underscore; max 63 chars)")
		return
	}

	// Parse port bindings from HostConfig
	var ports []container.PortMap
	if req.HostConfig != nil {
		for hostKey, bindings := range req.HostConfig.PortBindings {
			containerPortStr := strings.Split(hostKey, "/")[0]
			proto := "tcp"
			if strings.Contains(hostKey, "/") {
				proto = strings.Split(hostKey, "/")[1]
			}
			containerPort, err := parseDockerPort(containerPortStr)
			if err != nil || (proto != "tcp" && proto != "udp") {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid exposed port %q", hostKey))
				return
			}
			for _, b := range bindings {
				if b.HostIP != "" && net.ParseIP(b.HostIP) == nil {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid host IP %q", b.HostIP))
					return
				}
				hostPort := 0
				if b.HostPort != "" {
					hostPort, err = strconv.Atoi(b.HostPort)
					if err != nil || hostPort < 0 || hostPort > 65535 {
						writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid host port %q", b.HostPort))
						return
					}
				}
				ports = append(ports, container.PortMap{
					HostPort:      hostPort,
					ContainerPort: containerPort,
					Protocol:      proto,
				})
			}
		}
	}

	// Fallback: parse ExposedPorts
	if len(ports) == 0 && len(req.ExposedPorts) > 0 {
		for key := range req.ExposedPorts {
			portStr := strings.Split(key, "/")[0]
			proto := "tcp"
			if strings.Contains(key, "/") {
				proto = strings.Split(key, "/")[1]
			}
			p, err := parseDockerPort(portStr)
			if err != nil || (proto != "tcp" && proto != "udp") {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid exposed port %q", key))
				return
			}
			ports = append(ports, container.PortMap{
				ContainerPort: p,
				Protocol:      proto,
			})
		}
	} // Parse volumes from HostConfig.Binds

	// Конфликт host-портов: опубликованный порт может принадлежать только
	// одному контейнеру, иначе второй молча перехватывает DNAT-правило
	// первого (network.AddPortForwarding удаляет старое правило). CLI это
	// проверял, API — нет, а через API работают wings и панель.
	if conflict := container.CheckPortConflicts(ports, "", name); conflict != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf(
			"host port %d/%s is already mapped by container %q (%d -> %d/%s): one host port serves one container",
			conflict.HostPort, conflict.Protocol, conflict.OwnerName,
			conflict.ContainerPort, conflict.ContainerPort, conflict.Protocol))
		return
	}

	var volumes []container.VolumeMount
	if req.HostConfig != nil {
		for _, bind := range req.HostConfig.Binds {
			spec, parseErr := container.ParseVolumeSpec(bind)
			if parseErr != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid bind %q: %v", bind, parseErr))
				return
			}
			// Ensure the mount target is an absolute path.
			if spec.Target != "" && !strings.HasPrefix(spec.Target, "/") {
				spec.Target = "/" + spec.Target
			}
			volumes = append(volumes, container.VolumeMount{
				Type:           spec.Type,
				Source:         spec.Source,
				Target:         spec.Target,
				ReadOnly:       spec.ReadOnly,
				Propagation:    spec.Propagation,
				SELinuxRelabel: spec.SELinuxRelabel,
				NoCopy:         spec.NoCopy,
			})
		}
	}

	// Parse restart policy
	restart := ""
	if req.HostConfig != nil && req.HostConfig.RestartPolicy != nil {
		switch req.HostConfig.RestartPolicy.Name {
		case "always", "on-failure", "unless-stopped", "no":
			restart = req.HostConfig.RestartPolicy.Name
		default:
			writeError(w, http.StatusBadRequest, "invalid restart policy")
			return
		}
	}

	// Env
	env := req.Env
	if env == nil {
		env = []string{}
	}

	// Labels
	labels := req.Labels
	if labels == nil {
		labels = make(map[string]string)
	}

	// DNS
	var dns []string
	if req.HostConfig != nil {
		dns = req.HostConfig.DNS
	}

	// Capabilities
	var capAdd, capDrop []string
	if req.HostConfig != nil {
		capAdd = req.HostConfig.CapAdd
		capDrop = req.HostConfig.CapDrop
	}

	// Runtime hardening policy, same as the CLI gates: dangerous
	// capabilities and explicit root users need acknowledgement fields.
	// Docker's Privileged flag is refused outright — express the same
	// intent with explicit caps instead.
	allowDangerous, allowRoot := false, false
	if req.HostConfig != nil {
		allowDangerous = req.HostConfig.AllowDangerousCaps
		allowRoot = req.HostConfig.AllowRoot
		if req.HostConfig.Privileged {
			writeError(w, 403, "Privileged mode is not supported: request explicit CapAdd/AllowDangerousCaps instead")
			return
		}
	}
	if err := container.ValidateRuntimePolicy(capAdd, req.User, allowDangerous, allowRoot); err != nil {
		writeError(w, 403, err.Error())
		return
	}

	if req.HostConfig != nil && len(req.HostConfig.ExtraHosts) > 0 {
		writeError(w, http.StatusBadRequest, "ExtraHosts is not supported; use DNS configuration")
		return
	}

	// Resource limits
	var memLimit int64
	var cpuCount float64
	var diskLimit int64
	if req.HostConfig != nil {
		memLimit = req.HostConfig.Memory
		if req.HostConfig.NanoCPUs > 0 {
			cpuCount = float64(req.HostConfig.NanoCPUs) / 1_000_000_000
		}
		diskLimit = req.HostConfig.DiskLimit
	}

	if memLimit < 0 || diskLimit < 0 || req.HostConfig != nil && req.HostConfig.NanoCPUs < 0 {
		writeError(w, http.StatusBadRequest, "resource limits must not be negative")
		return
	}
	if cpuCount < 0 || cpuCount > 1024 {
		writeError(w, http.StatusBadRequest, "invalid CPU limit")
		return
	}
	for _, server := range dns {
		if net.ParseIP(server) == nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid DNS server %q", server))
			return
		}
	}
	healthcheck, err := healthcheckFromDocker(req.Healthcheck)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Network mode
	networkMode := "bridge"
	if req.HostConfig != nil && req.HostConfig.NetworkMode != "" {
		networkMode = req.HostConfig.NetworkMode
	}

	if networkMode != "bridge" && networkMode != "host" && networkMode != "none" {
		if _, err := network.LoadNetwork(networkMode); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown network mode %q", networkMode))
			return
		}
	}
	// Entrypoint
	var entrypoint string
	if len(req.Entrypoint) > 0 {
		entrypoint = strings.Join(req.Entrypoint, " ")
	}

	// Working dir
	workdir := req.WorkingDir
	if workdir != "" && !filepath.IsAbs(workdir) {
		writeError(w, http.StatusBadRequest, "WorkingDir must be absolute")
		return
	}

	opts := container.CreateOpts{
		Name:               name,
		Cmd:                req.Cmd,
		Ports:              ports,
		Volumes:            volumes,
		Env:                env,
		Hostname:           name,
		Restart:            restart,
		Detach:             true,
		Labels:             labels,
		CapAdd:             capAdd,
		CapDrop:            capDrop,
		AllowDangerousCaps: allowDangerous,
		AllowRoot:          allowRoot,
		MemoryLimit:        memLimit,
		CPUCount:           cpuCount,
		DiskLimit:          diskLimit,
		NetworkMode:        networkMode,
		Entrypoint:         entrypoint,
		WorkingDir:         workdir,
		DNS:                dns,
		User:               req.User,
		ReadonlyRootfs:     req.HostConfig != nil && req.HostConfig.ReadonlyRootfs,
		Healthcheck:        healthcheck,
		StartupScript:      req.StartupScript,
	}

	// The image is pulled only after every request field has been validated,
	// so a rejected request never causes registry traffic.
	img, pullErr := image.Pull(req.Image)
	if pullErr != nil {
		writeError(w, 404, fmt.Sprintf("image %s not found: %v", req.Image, pullErr))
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
		// Clean up the saved container file so it does not appear as a
		// permanent ghost in the container list. Best-effort; ignore error.
		_ = c.Remove(true)
		writeError(w, 500, fmt.Sprintf("start container: %v", err))
		return
	}

	writeJSON(w, 201, CreateContainerResponse{ID: c.ID})
}

func handleContainersRouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/containers/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) == 0 {
		writeError(w, 400, "missing container ID")
		return
	}

	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	// Docker API convention: DELETE /containers/{id} (no action segment)
	// means "remove the container". Remotes (wings, panel) rely on it.
	if r.Method == "DELETE" && action == "" && id != "json" {
		action = "remove"
	}

	if id == "json" && action == "" {
		handleContainersList(w, r)
		return
	}
	if id == "create" && action == "" {
		handleContainersCreate(w, r)
		return
	}

	c, err := container.Load(id)
	if err != nil {
		// Fallback: scan the containers directory and try prefix + name match
		c = nil
		if allContainers, listErr := container.List(true); listErr == nil {
			for _, candidate := range allContainers {
				if candidate.ID == id || strings.HasPrefix(candidate.ID, id) || candidate.Name == id {
					c = candidate
					break
				}
			}
		}
		if c == nil {
			writeError(w, 404, fmt.Sprintf("container %s not found", id))
			return
		}
	}

	switch action {
	case "json":
		handleContainerInspect(w, r, c)
	case "start":
		handleContainerStart(w, r, c)
	case "stop":
		handleContainerStop(w, r, c)
	case "restart":
		handleContainerRestart(w, r, c)
	case "kill":
		handleContainerKill(w, r, c)
	case "remove":
		handleContainerRemove(w, r, c)
	case "logs":
		handleContainerLogs(w, r, c)
	case "top":
		handleContainerTop(w, r, c)
	case "stats":
		handleContainerStats(w, r, c)
	case "rename":
		handleContainerRename(w, r, c)
	case "update":
		handleContainerUpdate(w, r, c)
	case "exec":
		handleContainerExec(w, r, c)
	case "wait":
		handleContainerWait(w, r, c)
	case "export":
		handleContainerExport(w, r, c)
	case "changes":
		handleContainerChanges(w, r, c)
	default:
		writeError(w, 404, fmt.Sprintf("unknown action: %s", action))
	}
}

func handleContainerInspect(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, containerToInspect(c))
}

func handleContainerStart(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	if c.Status == container.Running {
		writeJSON(w, 304, nil)
		return
	}
	if err := c.Start(); err != nil {
		writeError(w, 500, fmt.Sprintf("start: %v", err))
		return
	}
	writeJSON(w, 204, nil)
}

func handleContainerStop(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	if c.Status != container.Running {
		writeJSON(w, 304, nil)
		return
	}
	if err := c.Stop(); err != nil {
		writeError(w, 500, fmt.Sprintf("stop: %v", err))
		return
	}
	writeJSON(w, 204, nil)
}

func handleContainerRestart(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	if c.Status == container.Running {
		if err := c.Stop(); err != nil {
			writeError(w, 500, fmt.Sprintf("restart stop: %v", err))
			return
		}
	}
	c.Status = container.Created
	if err := c.Start(); err != nil {
		container.LogContainerEvent(container.AuditEventRestart, c, false, err)
		writeError(w, 500, fmt.Sprintf("restart: %v", err))
		return
	}
	container.LogContainerEvent(container.AuditEventRestart, c, true, nil)
	writeJSON(w, 204, nil)
}

func handleContainerKill(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	if err := c.Stop(); err != nil {
		writeError(w, 500, fmt.Sprintf("kill: %v", err))
		return
	}
	writeJSON(w, 204, nil)
}

func handleContainerRemove(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "DELETE" {
		writeError(w, 405, "method not allowed")
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if err := c.Remove(force); err != nil {
		writeError(w, 500, fmt.Sprintf("remove: %v", err))
		return
	}
	writeJSON(w, 204, nil)
}

func handleContainerUpdate(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		StartupScript      *string   `json:"StartupScript"`
		StartupScriptLower *string   `json:"startupScript"`
		StartupScriptSnake *string   `json:"startup_script"`
		MemoryLimit        *int64    `json:"memory_limit"`
		MemoryBytes        *int64    `json:"memory_bytes"`
		MemoryBytesCamel   *int64    `json:"memoryBytes"`
		CPUCount           *float64  `json:"cpu_count"`
		CPUs               *float64  `json:"cpus"`
		DiskLimit          *int64    `json:"disk_limit"`
		DiskBytes          *int64    `json:"disk_bytes"`
		Env                *[]string `json:"env"`
		EnvUpper           *[]string `json:"Env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	startupScript := req.StartupScript
	if startupScript == nil {
		startupScript = req.StartupScriptLower
	}
	if startupScript == nil {
		startupScript = req.StartupScriptSnake
	}
	mem := req.MemoryLimit
	if mem == nil {
		mem = req.MemoryBytes
	}
	if mem == nil {
		mem = req.MemoryBytesCamel
	}
	cpu := req.CPUCount
	if cpu == nil {
		cpu = req.CPUs
	}
	disk := req.DiskLimit
	if disk == nil {
		disk = req.DiskBytes
	}

	if startupScript == nil && mem == nil && cpu == nil && disk == nil && req.Env == nil && req.EnvUpper == nil {
		writeError(w, http.StatusBadRequest, "no supported changes supplied")
		return
	}
	if startupScript != nil && len(*startupScript) > 1024*1024 {
		writeError(w, http.StatusRequestEntityTooLarge, "startup script is too large")
		return
	}

	running := c.Status == container.Running
	// Disk limits are enforced by the per-container data image which cardinal
	// resizes at next start; memory/CPU are applied to the cgroup live.
	diskChanged := false

	if startupScript != nil {
		c.StartupScript = *startupScript
	}
	// Env changes are persisted and applied to the container on the next start
	// (init merges c.Env over the image environment). No live change is
	// possible — the environment is fixed when the process is spawned.
	envChanged := false
	if req.Env != nil || req.EnvUpper != nil {
		env := req.Env
		if env == nil {
			env = req.EnvUpper
		}
		c.Env = *env
		envChanged = true
	}
	if mem != nil {
		c.MemoryLimit = *mem
	}
	if cpu != nil {
		c.CPUCount = *cpu
	}
	if disk != nil {
		c.DiskLimit = *disk
		diskChanged = true
	}

	if err := c.Save(); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("save container: %v", err))
		return
	}

	// Apply new memory/CPU limits to the running container's cgroup. cgroup v2
	// accepts a rewritten limit immediately — no restart, no data loss.
	if running && (mem != nil || cpu != nil) {
		cgPath := c.CgroupPath
		if cgPath == "" {
			cgPath = filepath.Join("/sys/fs/cgroup/cardinal", c.ID)
		}
		if cgPath != "" {
			if mem != nil {
				val := []byte("max")
				if *mem > 0 {
					val = []byte(strconv.FormatInt(*mem, 10))
				}
				if err := os.WriteFile(filepath.Join(cgPath, "memory.max"), val, 0644); err != nil {
					fmt.Fprintf(os.Stderr, "update memory.max for %s: %v\n", c.ID, err)
				}
			}
			if cpu != nil {
				val := []byte("max")
				if *cpu > 0 {
					quota := int64(*cpu * 100000)
					val = []byte(fmt.Sprintf("%d %d", quota, 100000))
				}
				if err := os.WriteFile(filepath.Join(cgPath, "cpu.max"), val, 0644); err != nil {
					fmt.Fprintf(os.Stderr, "update cpu.max for %s: %v\n", c.ID, err)
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":               true,
		"restartRequired":  diskChanged || ((startupScript != nil || envChanged) && running),
		"diskLimitChanged": diskChanged,
	})
}

func decodeCreateRequest(r *http.Request, target interface{}) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxRequestBody+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("request must contain exactly one JSON object")
	}
	return nil
}

func parseDockerPort(value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q", value)
	}
	return port, nil
}

func healthcheckFromDocker(hc *DockerHealthcheck) (*container.HealthcheckConfig, error) {
	if hc == nil {
		return nil, nil
	}
	if hc.Interval < 0 || hc.Timeout < 0 || hc.Retries < 0 {
		return nil, fmt.Errorf("healthcheck values must not be negative")
	}
	if len(hc.Test) == 0 || len(hc.Test) == 1 && hc.Test[0] == "NONE" {
		return nil, nil
	}
	var command string
	switch hc.Test[0] {
	case "CMD":
		if len(hc.Test) < 2 {
			return nil, fmt.Errorf("CMD healthcheck requires a command")
		}
		command = strings.Join(hc.Test[1:], " ")
	case "CMD-SHELL":
		if len(hc.Test) != 2 || strings.TrimSpace(hc.Test[1]) == "" {
			return nil, fmt.Errorf("CMD-SHELL healthcheck requires one shell command")
		}
		command = hc.Test[1]
	default:
		return nil, fmt.Errorf("unsupported healthcheck test type %q", hc.Test[0])
	}
	return &container.HealthcheckConfig{Cmd: command, Interval: hc.Interval, Timeout: hc.Timeout, Retries: hc.Retries}, nil
}

func handleContainerLogs(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	tailStr := r.URL.Query().Get("tail")
	follow := r.URL.Query().Get("follow") == "1"
	stdout := r.URL.Query().Get("stdout") != "0"
	stderr := r.URL.Query().Get("stderr") != "0"
	tail := 0
	if tailStr != "" && tailStr != "all" {
		if parsed, err := strconv.Atoi(tailStr); err == nil && parsed > 0 {
			tail = parsed
		}
	}

	logPath := state.LogPath(c.ID)
	f, err := os.Open(logPath)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("read logs: %v", err))
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		writeError(w, 500, fmt.Sprintf("stat logs: %v", err))
		return
	}
	data, err := readBoundedLogTail(f, info.Size(), tail, maxLogResponse)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errLogTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	sent := info.Size()

	if stdout && !stderr {
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
	} else {
		w.Header().Set("Content-Type", "text/plain")
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		return
	}
	if !follow {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fi, err := os.Stat(logPath)
			if err != nil || fi.Size() < sent {
				_ = f.Close()
				f, err = os.Open(logPath)
				if err != nil {
					return
				}
				sent = 0
				fi, err = f.Stat()
				if err != nil {
					return
				}
			}
			if fi.Size() == sent {
				continue
			}
			if _, err := f.Seek(sent, io.SeekStart); err != nil {
				return
			}
			n, err := io.CopyN(w, io.LimitReader(f, maxLogFollowChunk), maxLogFollowChunk)
			sent += n
			flusher.Flush()
			if err != nil && err != io.EOF {
				return
			}
		}
	}
}

const (
	maxLogResponse    = 8 << 20
	maxLogFollowChunk = 1 << 20
)

var errLogTooLarge = errors.New("log response exceeds limit; use tail=N")

func readBoundedLogTail(f *os.File, size int64, tail int, limit int64) ([]byte, error) {
	if size <= 0 {
		return nil, nil
	}
	start := int64(0)
	if size > limit {
		if tail <= 0 {
			return nil, errLogTooLarge
		}
		start = size - limit
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, err
	}
	if tail > 0 {
		lines := bytes.Split(data, []byte("\n"))
		if len(lines) > tail {
			data = bytes.Join(lines[len(lines)-tail:], []byte("\n"))
		}
	}
	return data, nil
}

func handleContainerTop(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	if c.Status != container.Running {
		writeError(w, 409, "container is not running")
		return
	}

	psArgs := r.URL.Query().Get("ps_args")
	if psArgs == "" {
		psArgs = "aux"
	}

	out, err := c.TopString(psArgs)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("top: %v", err))
		return
	}

	// Docker API top returns structured data
	type TopResponse struct {
		Titles  []string `json:"Titles"`
		Process []string `json:"Processes"`
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	resp := TopResponse{}
	if len(lines) > 0 {
		resp.Titles = strings.Fields(lines[0])
		for _, line := range lines[1:] {
			line = strings.TrimSpace(line)
			if line != "" {
				resp.Process = append(resp.Process, line)
			}
		}
	}

	writeJSON(w, 200, resp)
}

func handleContainerStats(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	stream := r.URL.Query().Get("stream") != "0"

	if stream {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		for i := 0; i < 30; i++ {
			stats, err := container.ReadContainerStats(c)
			if err != nil {
				break
			}
			if err := json.NewEncoder(w).Encode(stats); err != nil {
				return
			}
			flusher.Flush()
			time.Sleep(1 * time.Second)
		}
	} else {
		stats, err := container.ReadContainerStats(c)
		if err != nil {
			writeError(w, 500, fmt.Sprintf("stats: %v", err))
			return
		}
		writeJSON(w, 200, stats)
	}
}

func handleContainerRename(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	newName := r.URL.Query().Get("name")
	if newName == "" {
		writeError(w, 400, "name parameter required")
		return
	}
	// Имя попадает в /etc/hosts контейнера и в DNS-регистрацию, поэтому
	// ограничиваем алфавит: иначе можно было засунуть в имя пробелы,
	// слэши и управляющие символы.
	if !validContainerName(newName) {
		writeError(w, 400, "invalid container name (letters, digits, dot, dash, underscore; max 63 chars)")
		return
	}
	oldName := c.Name
	c.Name = newName
	if err := c.Save(); err != nil {
		c.Name = oldName
		writeError(w, 500, fmt.Sprintf("rename: %v", err))
		return
	}
	writeJSON(w, 200, OKResponse{Message: "renamed"})
}

const maxExecOutput = 8 << 20

var errExecOutputLimit = errors.New("exec output limit exceeded")

type boundedOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	remaining *int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if int64(len(p)) > *b.remaining {
		return 0, errExecOutputLimit
	}
	n, err := b.buf.Write(p)
	*b.remaining -= int64(n)
	return n, err
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func handleContainerExec(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		Cmd          []string `json:"Cmd"`
		AttachStdin  bool     `json:"AttachStdin"`
		AttachStdout bool     `json:"AttachStdout"`
		AttachStderr bool     `json:"AttachStderr"`
		Tty          bool     `json:"Tty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	if len(req.Cmd) == 0 {
		writeError(w, 400, "Cmd required")
		return
	}

	if req.AttachStdin || req.Tty {
		writeError(w, 400, "interactive exec requires a TTY; use local `cardinal exec -it` or the wings terminal")
		return
	}
	var budget int64 = maxExecOutput
	stdout := &boundedOutput{remaining: &budget}
	stderr := &boundedOutput{remaining: &budget}
	runErr := c.ExecOptsIO(req.Cmd, false, false, nil, stdout, stderr)
	if errors.Is(runErr, errExecOutputLimit) {
		writeError(w, http.StatusRequestEntityTooLarge, "exec output exceeds limit")
		return
	}
	if runErr != nil && execExitCode(runErr) == -1 {
		writeError(w, 500, fmt.Sprintf("exec: %v", runErr))
		return
	}
	writeJSON(w, 200, map[string]interface{}{
		"Id":       shortID(c.ID, 12) + "_exec",
		"Output":   stdout.String(),
		"Stderr":   stderr.String(),
		"ExitCode": execExitCode(runErr),
	})
}

// execExitCode maps an ExecOptsIO result to a process exit code: nil → 0,
// *exec.ExitError → its status, anything else → -1 (start failure; the
// handler already returned 500 for those, so -1 is defensive).
func execExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func handleContainerWait(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, map[string]int{"StatusCode": 0})
}

func handleContainerExport(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	_, _, merged := c.OverlayDirs()
	info, err := os.Stat(merged)
	if err != nil || !info.IsDir() {
		writeError(w, 404, fmt.Sprintf("container filesystem for %s not found", c.Name))
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.WriteHeader(200)
	tw := tar.NewWriter(w)
	defer func() { _ = tw.Close() }()
	_ = filepath.Walk(merged, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(merged, path)
		if err != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		header, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return nil
		}
		header.Name = rel
		if fi.Mode()&os.ModeSymlink != 0 {
			link, readErr := os.Readlink(path)
			if readErr != nil {
				return nil
			}
			header.Linkname = filepath.ToSlash(link)
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			in, openErr := os.Open(path)
			if openErr != nil {
				return nil
			}
			_, copyErr := io.Copy(tw, in)
			_ = in.Close()
			if copyErr != nil {
				return copyErr
			}
		}
		return nil
	})
}

func handleContainerChanges(w http.ResponseWriter, r *http.Request, c *container.Container) {
	if r.Method != "GET" {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, []ContainerChange{})
}

// ListAllContainers returns all containers as ContainerInspect for system info
func ListAllContainers() ([]*ContainerInspect, error) {
	ctrs, err := container.List(true)
	if err != nil {
		return nil, err
	}
	result := make([]*ContainerInspect, len(ctrs))
	for i, c := range ctrs {
		result[i] = containerToInspect(c)
	}
	return result, nil
}
