//go:build linux

package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cardinal/internal/builder"
	"cardinal/internal/container"
	"cardinal/internal/image"
	"cardinal/internal/network"
)

// loadNetworkPolicyFile reads a per-container firewall policy. An empty path
// means no policy. Unknown JSON fields are rejected so a misspelled rule key
// cannot silently produce a more permissive policy.
func loadNetworkPolicyFile(path string) (*network.NetworkPolicy, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read network policy: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var policy network.NetworkPolicy
	if err := dec.Decode(&policy); err != nil {
		return nil, fmt.Errorf("parse network policy: %w", err)
	}
	if err := network.ValidateContainerPolicy(&policy); err != nil {
		return nil, fmt.Errorf("invalid network policy: %w", err)
	}
	return &policy, nil
}

type stringSlice []string

func (s *stringSlice) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func reorderRunFlags(args []string, fs *flag.FlagSet) []string {
	var flags, positional []string
	imageFlagSet := false
	for _, arg := range args {
		if arg == "--image" || strings.HasPrefix(arg, "--image=") {
			imageFlagSet = true
			break
		}
	}
	seenImage := imageFlagSet
	i := 0
	for i < len(args) {
		if args[i] == "--" {
			positional = append(positional, args[i:]...)
			break
		}
		if !strings.HasPrefix(args[i], "-") {
			positional = append(positional, args[i])
			if seenImage {
				// The container command has started; everything after it,
				// including flags such as -p or -h, belongs to the container.
				positional = append(positional, args[i+1:]...)
				break
			}
			seenImage = true
			i++
			continue
		}
		name := strings.TrimLeft(args[i], "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			flags = append(flags, args[i])
			i++
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			positional = append(positional, args[i])
			i++
			continue
		}
		flags = append(flags, args[i])
		if ib, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && ib.IsBoolFlag() {
			i++
		} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			flags = append(flags, args[i+1])
			i += 2
		} else {
			i++
		}
	}
	return append(flags, positional...)
}

func Run(args []string) {
	// Normalize combined bool shorthands like -it, -dit before flag parsing
	// stdlib flag does not handle -it as -i -t, but Docker-style expects it.
	normalizedRun := make([]string, 0, len(args)*2)
	for _, a := range args {
		if len(a) > 2 && a[0] == '-' && a[1] != '-' && !strings.Contains(a, "=") {
			// Check if all chars are known bool shorthands d,i,t
			isCombined := true
			for _, ch := range a[1:] {
				if ch != 'd' && ch != 'i' && ch != 't' {
					isCombined = false
					break
				}
			}
			if isCombined {
				for _, ch := range a[1:] {
					normalizedRun = append(normalizedRun, "-"+string(ch))
				}
				continue
			}
		}
		normalizedRun = append(normalizedRun, a)
	}
	args = normalizedRun
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	detach := fs.Bool("d", false, "Detach mode")
	name := fs.String("n", "", "Container name")
	interactive := fs.Bool("i", false, "Interactive mode")
	tty := fs.Bool("t", false, "Allocate TTY")
	rm := fs.Bool("rm", false, "Remove container on exit")
	replace := fs.Bool("replace", false, "Replace existing container with the same name (removes it first)")
	hostname := fs.String("h", "", "Container hostname")
	restart := fs.String("restart", "", "Restart policy")
	restartDelay := fs.String("restart-delay", "", "Delay before automatic restart (e.g. 10s, 1m)")
	restartMaxAttempts := fs.Int("restart-max-attempts", 0, "Maximum automatic restarts in the restart window (default: 5)")
	restartWindow := fs.String("restart-window", "", "Crash-loop restart window (e.g. 10m)")
	var envVars stringSlice
	fs.Var(&envVars, "e", "Environment variables (key=val)")
	envFile := fs.String("env-file", "", "Path to .env file")
	portMapping := fs.String("p", "", "Port mapping (host:container[/protocol])")
	portsAlias := fs.String("ports", "", "Port mapping (host:container[/protocol])")
	volumeMounts := fs.String("v", "", "Volume mounts (src:dst[:ro|rw])")
	volumeAlias := fs.String("volume", "", "Volume mounts (src:dst[:ro|rw])")
	volAlias := fs.String("vol", "", "Volume mounts (src:dst[:ro|rw])")
	memory := fs.String("memory", "", "Memory limit (e.g. 512m, 1g)")
	ramAlias := fs.String("ram", "", "Memory limit (e.g. 512m, 1g)")
	cpus := fs.Float64("cpus", 0, "CPU limit (number of CPUs, e.g. 1.5)")
	cpuAlias := fs.Float64("cpu", 0, "CPU limit (number of CPUs, e.g. 1.5)")
	disk := fs.String("disk", "", "Disk limit (e.g. 1G, 512M, 2T)")
	workdir := fs.String("workdir", "", "Working directory inside container")
	imageFlag := fs.String("image", "", "Container image")
	cmdFlag := fs.String("cmd", "", "Container command")
	commandFlag := fs.String("command", "", "Container command")

	// New flags
	entrypoint := fs.String("entrypoint", "", "Override image entrypoint")
	networkMode := fs.String("network", "", "Network mode or user-defined network name (bridge/host/none/name)")
	var labels stringSlice
	fs.Var(&labels, "label", "Container labels (key=val)")
	fs.Var(&labels, "l", "Container labels (key=val)")
	var capAdd stringSlice
	fs.Var(&capAdd, "cap-add", "Add Linux capabilities (e.g. NET_ADMIN)")
	var capDrop stringSlice
	fs.Var(&capDrop, "cap-drop", "Drop Linux capabilities (e.g. ALL)")
	user := fs.String("user", "", "Username or UID:GID")
	readonly := fs.Bool("readonly", false, "Make rootfs read-only")
	noNewPrivs := fs.Bool("no-new-privs", false, "Disable acquiring new privileges")
	var sysctls stringSlice
	fs.Var(&sysctls, "sysctl", "Sysctl options (key=val)")
	var ulimits stringSlice
	fs.Var(&ulimits, "ulimit", "Ulimit options (name=soft:hard)")
	var dns stringSlice
	fs.Var(&dns, "dns", "DNS server (can repeat)")

	// Healthcheck flags
	healthcheckCmd := fs.String("healthcheck-cmd", "", "Health check command")
	healthcheckInterval := fs.Int("healthcheck-interval", 0, "Health check interval (seconds)")
	healthcheckRetries := fs.Int("healthcheck-retries", 0, "Health check retries")
	healthcheckTimeout := fs.Int("healthcheck-timeout", 0, "Health check timeout (seconds)")

	startupScript := fs.String("startup", "", "Startup script (inline script or @filepath)")

	// Security flags
	seccompProfile := fs.String("seccomp-profile", "", "Path to seccomp profile JSON (default: built-in profile)")
	apparmorProfile := fs.String("apparmor-profile", "", "AppArmor profile name")
	isolated := fs.Bool("isolated", false, "Isolate container from other containers (network segmentation)")
	networkPolicyFile := fs.String("network-policy", "", "JSON file with a per-container network firewall policy (ingress/egress rules, default deny)")
	encryptedBackup := fs.Bool("encrypted-backup", false, "Encrypt backup archives with AES-256-GCM")
	auditLog := fs.Bool("audit-log", false, "Enable audit logging for container events")
	allowDangerousCaps := fs.Bool("allow-dangerous-caps", false, "Acknowledge unsafe capabilities (SYS_ADMIN, SYS_MODULE, SYS_RAWIO, SYS_PTRACE)")
	allowRoot := fs.Bool("allow-root", false, "Acknowledge running with --user 0 (UID/GID 0). Document the rationale in the audit log.")

	// Register all flags before reordering them. This allows Docker-style
	// options after the image (for example: image --workdir /app) to be
	// recognized as runtime options instead of being passed to the image CMD.
	args = reorderRunFlags(args, fs)
	mustParse(fs, args, "run")
	networkPolicy, err := loadNetworkPolicyFile(*networkPolicyFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		exitFunc(1)
	}

	freeArgs := fs.Args()

	// Security policy enforcement: refuse obviously-dangerous capability
	// escalations unless the operator explicitly acknowledges them.
	// This is the most common path that lets a container escape its
	// sandbox (e.g. by mounting cgroups, loading kernel modules, reading
	// physical memory). See SECURITY.md "Container runtime hardening".
	if len(capAdd) > 0 || *user != "" {
		if (*allowDangerousCaps && len(capAdd) > 0) || (*allowRoot && *user != "") {
			if err := container.InitAuditLogger(); err != nil {
				fmt.Fprintf(os.Stderr, "Error initializing audit logging: %v\n", err)
				exitFunc(1)
			}
		}
		if !validateDangerousRuntimeOptions(capAdd, *user, *allowDangerousCaps, *allowRoot) {
			exitFunc(ExitCodeUserError)
		}
	}

	// Merge aliases
	if *portMapping == "" && *portsAlias != "" {
		portMapping = portsAlias
	}
	if *volumeMounts == "" && *volumeAlias != "" {
		volumeMounts = volumeAlias
	}
	if *volumeMounts == "" && *volAlias != "" {
		volumeMounts = volAlias
	}
	if *memory == "" && *ramAlias != "" {
		memory = ramAlias
	}
	if *cpus == 0 && *cpuAlias != 0 {
		cpus = cpuAlias
	}

	imageRef := *imageFlag
	hasImageFlag := *imageFlag != ""
	if !hasImageFlag {
		if len(freeArgs) < 1 {
			fmt.Println("Usage: cardinal run [opts] <image> [cmd...]")
			exitFunc(1)
		}
		imageRef = freeArgs[0]
	}

	var cmd []string
	if *cmdFlag != "" {
		cmd = builder.SplitShellWords(*cmdFlag)
	} else if *commandFlag != "" {
		cmd = builder.SplitShellWords(*commandFlag)
	} else if hasImageFlag && len(freeArgs) > 0 {
		cmd = freeArgs
	} else if !hasImageFlag && len(freeArgs) > 1 {
		cmd = freeArgs[1:]
	}

	img, err := image.Pull(imageRef)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error pulling image: %v\n", err)
		exitFunc(1)
	}

	var ports []container.PortMap
	if *portMapping != "" {
		for _, p := range strings.Split(*portMapping, ",") {
			mappings, err := container.ParsePortMapping(p)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitFunc(1)
			}
			if len(mappings) == 1 && mappings[0].HostPort == 0 {
				fmt.Fprintf(os.Stderr, "Error: -p %s: anonymous host port is not supported by `run`; use <host>:<container>\n", p)
				exitFunc(1)
			}
			ports = append(ports, mappings...)
		}
	}

	if len(ports) > 0 {
		rejectCrossContainerPortConflicts(ports, "", *name)
		warnHostLocalPortConflicts(ports)
	}

	var volumes []container.VolumeMount
	if *volumeMounts != "" {
		for _, v := range container.SplitVolumeSpecs(*volumeMounts) {
			spec, err := container.ParseVolumeSpec(strings.TrimSpace(v))
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: invalid volume %q: %v\n", v, err)
				exitFunc(1)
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

	var env []string
	for _, e := range envVars {
		env = append(env, e)
	}
	if *envFile != "" {
		fileEnv, err := container.ParseEnvFile(*envFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading env file: %v\n", err)
			exitFunc(1)
		}
		env = append(env, fileEnv...)
	}

	memoryLimit, _ := container.ParseMemoryString(*memory)
	if *memory != "" && memoryLimit == 0 {
		fmt.Fprintf(os.Stderr, "Error: invalid memory value: %s\n", *memory)
		exitFunc(1)
	}

	diskLimit, _ := container.ParseDiskString(*disk)
	if *disk != "" && diskLimit == 0 {
		fmt.Fprintf(os.Stderr, "Error: invalid disk value: %s\n", *disk)
		exitFunc(1)
	}

	if *restartDelay != "" {
		delay, err := time.ParseDuration(*restartDelay)
		if err != nil || delay <= 0 {
			fmt.Fprintf(os.Stderr, "Error: invalid restart delay %q (use e.g. 10s, 1m)\n", *restartDelay)
			exitFunc(1)
		}
	}
	if *restartMaxAttempts < 0 {
		fmt.Fprintln(os.Stderr, "Error: restart-max-attempts cannot be negative")
		exitFunc(1)
	}
	if *restartWindow != "" {
		window, err := time.ParseDuration(*restartWindow)
		if err != nil || window <= 0 {
			fmt.Fprintf(os.Stderr, "Error: invalid restart window %q (use e.g. 10m)\n", *restartWindow)
			exitFunc(1)
		}
	}

	if *name != "" {
		if existing := container.FindByName(*name); existing != nil {
			if *replace {
				loaded, err := container.Load(existing.ID)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error loading existing container %q: %v\n", *name, err)
					exitFunc(1)
				}
				if err := loaded.Remove(true); err != nil {
					fmt.Fprintf(os.Stderr, "Error replacing container %q: %v\n", *name, err)
					exitFunc(1)
				}
				fmt.Fprintf(os.Stderr, "Replaced existing container %q\n", *name)
			} else {
				fmt.Fprintf(os.Stderr, "Error: container with name %q already exists (%s)\n", *name, shortID(existing.ID))
				fmt.Fprintln(os.Stderr, "Hint: `cardinal run --replace ...` to replace, `cardinal rm -f "+*name+"` to remove, or `cardinal start "+*name+"` to start the existing one")
				exitFunc(1)
			}
		}
	}

	if driver, detail := container.DetectStorageDriver(); driver == container.DriverVFS {
		fmt.Fprintf(os.Stderr, "Warning: storage driver vfs (%s). Containers will use a full copy without CoW.\n", detail)
		fmt.Fprintln(os.Stderr, "Hint: `sudo apt install -y fuse-overlayfs` or run `cardinal doctor` for details")
	}

	// Parse labels
	labelMap := make(map[string]string)
	for _, l := range labels {
		parts := strings.SplitN(l, "=", 2)
		if len(parts) == 2 {
			labelMap[parts[0]] = parts[1]
		}
	}

	// Parse sysctls
	sysctlMap := make(map[string]string)
	for _, s := range sysctls {
		parts := strings.SplitN(s, "=", 2)
		if len(parts) == 2 {
			sysctlMap[parts[0]] = parts[1]
		}
	}

	// Parse ulimits
	var parsedUlimits []container.Ulimit
	for _, u := range ulimits {
		parts := strings.SplitN(u, "=", 2)
		if len(parts) == 2 {
			limits := strings.SplitN(parts[1], ":", 2)
			if len(limits) == 2 {
				soft, _ := strconv.ParseUint(limits[0], 10, 64)
				hard, _ := strconv.ParseUint(limits[1], 10, 64)
				parsedUlimits = append(parsedUlimits, container.Ulimit{
					Name: parts[0],
					Soft: soft,
					Hard: hard,
				})
			}
		}
	}

	// Build healthcheck config
	var hc *container.HealthcheckConfig
	if *healthcheckCmd != "" {
		hc = &container.HealthcheckConfig{
			Cmd:      *healthcheckCmd,
			Interval: *healthcheckInterval,
			Retries:  *healthcheckRetries,
			Timeout:  *healthcheckTimeout,
		}
	}

	// Process startup script flag
	startupScriptVal := *startupScript
	if startupScriptVal != "" {
		if strings.HasPrefix(startupScriptVal, "@") {
			path := startupScriptVal[1:]
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error reading startup script file %q: %v\n", path, err)
				exitFunc(1)
			}
			startupScriptVal = string(data)
		}
	}

	opts := container.CreateOpts{
		Name:               *name,
		Cmd:                cmd,
		StartupScript:      startupScriptVal,
		Ports:              ports,
		Volumes:            volumes,
		Env:                env,
		Hostname:           *hostname,
		Restart:            *restart,
		RestartDelay:       *restartDelay,
		RestartMaxAttempts: *restartMaxAttempts,
		RestartWindow:      *restartWindow,
		Detach:             *detach,
		Interactive:        *interactive || *tty,
		TTY:                *tty,
		RemoveOnExit:       *rm,
		MemoryLimit:        memoryLimit,
		CPUCount:           *cpus,
		DiskLimit:          diskLimit,
		WorkingDir:         *workdir,
		Healthcheck:        hc,
		Labels:             labelMap,
		CapAdd:             capAdd,
		CapDrop:            capDrop,
		AllowDangerousCaps: *allowDangerousCaps,
		AllowRoot:          *allowRoot,
		User:               *user,
		ReadonlyRootfs:     *readonly,
		NoNewPrivileges:    *noNewPrivs,
		Sysctls:            sysctlMap,
		DNS:                dns,
		NetworkMode:        *networkMode,
		Entrypoint:         *entrypoint,
		Ulimits:            parsedUlimits,
		SeccompProfile:     *seccompProfile,
		AppArmorProfile:    *apparmorProfile,
		Isolated:           *isolated,
		NetworkPolicy:      networkPolicy,
		EncryptedBackup:    *encryptedBackup,
		AuditLogging:       *auditLog,
	}

	c := container.New(img, opts)
	if err := c.Save(); err != nil {
		fmt.Fprintf(os.Stderr, "Error saving container: %v\n", err)
		exitFunc(1)
	}

	// For foreground (non-detached) runs, listen for signals so SIGTERM/SIGINT
	// gracefully stop the container instead of leaving an orphaned process.
	// This must be registered before Start() because Start() blocks for
	// foreground containers — the signal handler runs concurrently while the
	// container process is alive.
	if !*detach {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			_ = c.Stop()
		}()
	}

	if err := c.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Error starting container: %v\n", err)
		if *name != "" {
			fmt.Fprintf(os.Stderr, "Container kept as %q (status created). Fix the cause, then `cardinal start %s` to retry or `cardinal rm %s` to drop it.\n", *name, *name, *name)
		} else {
			fmt.Fprintf(os.Stderr, "Container kept as %s (status created). Use `cardinal ps -a` to find it.\n", shortID(c.ID))
		}
		exitFunc(1)
	}
	if *restart == "always" || *restart == "unless-stopped" {
		ensureBootstrap()
	}
}
