//go:build linux

package container

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cardinal/internal/image"
	"cardinal/internal/log"
	"cardinal/internal/state"
)

func New(img *image.Image, opts CreateOpts) *Container {
	id := generateID()
	hostname := opts.Hostname
	if hostname == "" {
		hostname = id[:12]
	}
	name := opts.Name
	if name == "" {
		name = id[:12]
	}
	workdir := opts.WorkingDir
	if workdir == "" {
		if cfg, err := image.ReadConfig(img.Name, img.Tag); err == nil && cfg.Config.WorkingDir != "" {
			workdir = cfg.Config.WorkingDir
		} else {
			// When an image has no working directory, run application commands
			// from the first mounted directory. This is the expected behavior for
			// generic service containers (for example /server/server.jar) and
			// avoids silently running relative commands from /home/container.
			for _, volume := range opts.Volumes {
				if strings.HasPrefix(volume.Target, "/") && volume.Target != "/" {
					workdir = volume.Target
					break
				}
			}
			if workdir == "" {
				workdir = "/home/container"
			}
		}
	}
	user := opts.User
	if user == "" {
		if cfg, err := image.ReadConfig(img.Name, img.Tag); err == nil {
			user = cfg.Config.User
		}
	}
	cmd := opts.Cmd
	if len(cmd) == 0 {
		if cfg, err := image.ReadConfig(img.Name, img.Tag); err == nil {
			if opts.Entrypoint != "" {
				cmd = append([]string{opts.Entrypoint}, cfg.Config.Cmd...)
			} else if len(cfg.Config.Entrypoint) > 0 {
				cmd = append(cfg.Config.Entrypoint, cfg.Config.Cmd...)
			} else {
				cmd = cfg.Config.Cmd
			}
		}
		if len(cmd) == 0 {
			cmd = []string{"/bin/sh"}
		}
	} else {
		if opts.Entrypoint != "" {
			cmd = append([]string{opts.Entrypoint}, cmd...)
		} else if cfg, err := image.ReadConfig(img.Name, img.Tag); err == nil && len(cfg.Config.Entrypoint) > 0 {
			cmd = append(cfg.Config.Entrypoint, cmd...)
		}
	}

	return &Container{
		ID:                 id,
		Name:               name,
		ImageName:          img.Name,
		ImageTag:           img.Tag,
		Status:             Created,
		Cmd:                cmd,
		StartupScript:      opts.StartupScript,
		CreatedAt:          time.Now(),
		Ports:              opts.Ports,
		Volumes:            opts.Volumes,
		Env:                opts.Env,
		Hostname:           hostname,
		Restart:            opts.Restart,
		RestartDelay:       opts.RestartDelay,
		RestartMaxAttempts: opts.RestartMaxAttempts,
		RestartWindow:      opts.RestartWindow,
		AutoBackup:         opts.AutoBackup,
		BackupInterval:     opts.BackupInterval,
		BackupRetention:    opts.BackupRetention,
		BackupDir:          opts.BackupDir,
		Detach:             opts.Detach,
		Interactive:        opts.Interactive,
		TTY:                opts.TTY,
		RemoveOnExit:       opts.RemoveOnExit,
		MemoryLimit:        opts.MemoryLimit,
		CPUCount:           opts.CPUCount,
		DiskLimit:          opts.DiskLimit,
		WorkingDir:         workdir,
		Healthcheck:        opts.Healthcheck,
		Labels:             opts.Labels,
		CapAdd:             opts.CapAdd,
		CapDrop:            opts.CapDrop,
		AllowDangerousCaps: opts.AllowDangerousCaps,
		AllowRoot:          opts.AllowRoot,
		User:               user,
		ReadonlyRootfs:     opts.ReadonlyRootfs,
		NoNewPrivileges:    opts.NoNewPrivileges,
		Sysctls:            opts.Sysctls,
		DNS:                opts.DNS,
		NetworkMode:        opts.NetworkMode,
		Entrypoint:         opts.Entrypoint,
		Ulimits:            opts.Ulimits,
		SeccompProfile:     opts.SeccompProfile,
		AppArmorProfile:    opts.AppArmorProfile,
		Isolated:           opts.Isolated,
		NetworkPolicy:      opts.NetworkPolicy,
		EncryptedBackup:    opts.EncryptedBackup,
		AuditLogging:       opts.AuditLogging,
	}
}

func Load(id string) (*Container, error) {
	path := state.ContainerPath(id)
	if state.FileExists(path) {
		c, err := readContainerState(path)
		if err != nil {
			return nil, err
		}
		normalizeLoadedState(c)
		return c, nil
	}

	entries, err := os.ReadDir(state.ContainersDir())
	if err != nil {
		return nil, fmt.Errorf("container %s not found", id)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if strings.HasPrefix(name, id) {
			c, err := readContainerState(filepath.Join(state.ContainersDir(), e.Name()))
			if err != nil {
				return nil, err
			}
			normalizeLoadedState(c)
			return c, nil
		}
	}
	// Fallback: look up by name
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		c, err := readContainerState(filepath.Join(state.ContainersDir(), e.Name()))
		if err != nil {
			continue
		}
		if c.Name == id {
			normalizeLoadedState(c)
			return c, nil
		}
	}
	return nil, fmt.Errorf("container %s not found", id)
}

func normalizeLoadedState(c *Container) {
	c.dataMu.Lock()
	// A container is only truly stopped when every recorded process is gone.
	// The persisted init PID can be stale (exec races, PID reuse, states written
	// before unshare PID tracking), so never downgrade a live container to
	// "stopped" based on a dead single PID while the real tree is still alive.
	changed := c.Status == Running && !c.processAlive()
	if changed {
		// State files created before namespace identities were persisted cannot
		// be used safely by exec/cp/top. Persist the stopped state so the
		// supervisor cannot make a decision from stale JSON on the next boot.
		c.Status = Stopped
		c.PID = 0
		c.UnsharePID = 0
		c.MountNamespace = 0
		c.PIDNamespace = 0
		c.NetworkNamespace = 0
		c.IPCNamespace = 0
		c.UTSNamespace = 0
	}
	c.dataMu.Unlock()
	if changed {
		if err := c.Save(); err != nil {
			log.Warn("persist normalized container state %s: %v", c.ID, err)
		}
	}
}

// processAlive reports whether the container's recorded process tree is still
// alive. The unshare PID is verified against its command line (it always
// contains the container ID) so a recycled PID cannot be mistaken for a live
// container; the init PID is used as a fallback for legacy states.
func (c *Container) processAlive() bool {
	if c == nil {
		return false
	}
	if c.UnsharePID > 0 && pidAlive(c.UnsharePID) && strings.Contains(processCmdline(c.UnsharePID), c.ID) {
		return true
	}
	if c.PID > 0 && pidAlive(c.PID) {
		return true
	}
	return false
}

// ContainerProcessAlive reports whether the container's recorded process tree
// is still alive. It is used by the supervisor's exit detection loop.
func ContainerProcessAlive(c *Container) bool {
	return c.processAlive()
}

func generateID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing means the OS entropy source is broken;
		// nothing can proceed safely. Panic (instead of os.Exit) so the
		// failure surfaces with a stack trace and stays recoverable in
		// tests and library-style callers.
		panic(fmt.Sprintf("crypto/rand.Read failed: %v", err))
	}
	return hex.EncodeToString(b)
}

func FindByName(name string) *Container {
	all, _ := List(true)
	for _, c := range all {
		if c.Name == name {
			return c
		}
	}
	return nil
}
