//go:build linux

package cmd

// cobra_commands.go — central registration of every cobra sub-command.
//
// Each cobra command is a thin wrapper around the existing legacy free
// function (Run(args []string), Stop(args []string), etc.). The wrappers
// exist so the legacy functions stay 1-1 testable and so this file is the
// single, auditable place that decides which commands are exposed.
//
// To add a new command: define `func Foo(args []string)` somewhere in
// this package, then add an entry below in `allCommands`.

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// runFn is the legacy free-function shape used by every legacy command
// implementation. It receives the positional args (already parsed by
// cobra's flag machinery) and is expected to interact with the OS directly.
type runFn func(args []string)

// commandSpec captures one cobra command registration. Keeping it as a
// value type lets the table be inspected, linted and re-ordered easily.
type commandSpec struct {
	use   string
	short string
	run   runFn
	long  string
}

// allCommands is the registry of top-level cobra commands. Sub-commands
// (e.g. `cardinal backup enable`, `cardinal network create`) are attached below
// from a separate path; the cobra command-graph builder constructs them.
var allCommands []*cobra.Command

// register adds a top-level cobra command and appends it to the package
// registry. The wrapper preserves SilenceUsage so legacy functions can
// print their own usage blocks without cobra double-reporting them.
//
// For the `run` command we additionally disable cobra's flag parsing so
// every argument after `cardinal run` — including `--rm`, `--network`,
// `--memory`, `--cap-add`, `--label`, `--healthcheck-cmd` and 30+ other
// legacy flags — is forwarded verbatim to `Run(args)`, where the legacy
// stdlib `flag.NewFlagSet` already knows how to parse them. Without
// this knob, cobra would reject any run-level flag that is not in its
// own flag set, which historically means every cardinal invocation that we
// wrote and tested before the cobra migration. Phased migration of
// run flags into cobra is tracked as a follow-up.
func stripGlobalFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--json" || a == "--quiet" {
			continue
		}
		if a == "--log-level" && i+1 < len(args) {
			i++
			continue
		}
		if a == "--log-level=debug" || a == "--log-level=info" || a == "--log-level=warn" || a == "--log-level=warning" || a == "--log-level=error" {
			continue
		}
		if len(a) > 12 && a[:12] == "--log-level=" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func register(spec commandSpec) *cobra.Command {
	cmd := &cobra.Command{
		Use:   spec.use,
		Short: spec.short,
		Long:  spec.long,
		// SilenceUsage prevents cobra from appending a usage block to
		// every error reported from the legacy function (which has its
		// own usage message printing).
		SilenceUsage: true,
		// SilenceErrors so the caller (`Execute`) decides how to surface
		// failures — this gives us uniform ExitCode behaviour for tests.
		SilenceErrors: true,
		Run: func(c *cobra.Command, args []string) {
			// Commands that keep legacy flag parsing enabled (notably
			// `run` and `serve`) never let cobra consume --help. Handle
			// the long help form here before forwarding arguments to the
			// stdlib FlagSet, whose default behaviour calls os.Exit(0).
			// `run` needs its own predicate because -h is the container
			// hostname flag there, not a help shorthand.
			wantsHelp := hasLongHelpArgument(args)
			if spec.use == "run" {
				wantsHelp = hasRunHelpArgument(args)
			}
			if wantsHelp {
				_ = c.Help()
				return
			}
			// For DisableFlagParsing commands, cobra leaves global flags
			// (--json/--quiet/--log-level) in args. Strip them so legacy
			// flag parsing does not see unknown flag errors. Remote flags
			// (--host/-H/--token) are extracted into package vars on the
			// way through so remote-capable commands can see them — except
			// for `serve` itself, where --host/-H/--token are the SERVER's
			// own bind/auth options and must reach its stdlib FlagSet
			// verbatim (stripping them silently dropped the serve token).
			if c.DisableFlagParsing {
				args = stripGlobalFlags(args)
				if spec.use != "serve" {
					args = extractRemoteFlags(args)
				}
			}
			spec.run(args)
		},
	}
	if spec.use == "run" || spec.use == "serve" {
		// Skip cobra's unknown-flag detection. PersistentFlags such as
		// --log-level / --json / --quiet cannot be applied to `run`
		// through cobra any more; document the trade-off. The legacy
		// flag.NewFlagSet in Run() implements the same semantics
		// internally because it ignores unknown flags and the legacy
		// command ignores the global log-level flag by design.
		cmd.DisableFlagParsing = true
		// DisableFlagParsing implies cobra.OnInitialize-style hooks do
		// not fire from this subcommand, which is harmless for `run`.
		cmd.Args = cobra.ArbitraryArgs
	} else if spec.use != "ps" {
		// Legacy commands still parse flags via stdlib flag.NewFlagSet
		// inside their handler (stop --all, rm -f, logs -f, exec -it,
		// up -f, down -a, update --check, etc.). Until they are fully
		// migrated to cobra pflags, disable cobra parsing so the legacy
		// parser receives the raw args verbatim. This fixes the
		// `unknown flag` regressions introduced by the cobra migration
		// and also handles `cardinal rm -r` (alias for -f) correctly.
		// run/serve already use this mode; ps keeps cobra parsing for -a.
		cmd.DisableFlagParsing = true
		cmd.Args = cobra.ArbitraryArgs
	}
	allCommands = append(allCommands, cmd)
	return cmd
}

// runLongHelp is the single source of truth for the `run` flag reference.
// It is reused by the root help text in cobra.go so both stay in sync.
const runLongHelp = `Usage: cardinal run [opts] <image> [cmd...]

Resource limits:
  --ram, --memory string     Memory limit (e.g. 512m, 8g)
  --cpu, --cpus float        CPU limit (e.g. 0.5, 2)
  --disk string              Disk limit (e.g. 1G, 512M)

Networking:
  -p, --ports string         Port mapping (host:container[/protocol])
  --network string           Network mode (bridge/host/none/name)
  --dns stringSlice          DNS server (repeatable)

Storage:
  -v, --volume, --vol string Volume mount (src:dst[:ro|rw], repeatable)

Environment:
  -e string                  Env var key=val (repeatable)
  --env-file string          Path to .env file

Identity and security:
  -n string                  Container name
  -h string                  Hostname
  --user string              UID:GID or username
  --cap-add stringSlice      Add capabilities (e.g. NET_ADMIN)
  --cap-drop stringSlice     Drop capabilities (e.g. ALL)
  --readonly                 Read-only rootfs
  --no-new-privs             Block privilege escalation
  --isolated                 Isolate from other containers
  --seccomp-profile string   Seccomp profile path
  --apparmor-profile string  AppArmor profile name

Lifecycle:
  -d                         Detach (background)
  --rm                       Remove on exit
  --restart string           Policy (always|on-failure|unless-stopped)
  --restart-delay string     Delay before restart (e.g. 10s)
  --restart-max-attempts int Max restarts in window
  --restart-window string    Crash-loop window (e.g. 10m)

Execution:
  -it                        Interactive TTY
  --entrypoint string        Override entrypoint
  --workdir string           Working directory
  --cmd, --command string    Command override
  --image string             Container image (alternative to positional)
  --label, -l string         Label key=val (repeatable)
  --sysctl string            Sysctl key=val (repeatable)
  --ulimit string            Ulimit name=soft:hard (repeatable)

Health and startup:
  --healthcheck-cmd string   Health check command
  --healthcheck-interval int Interval (seconds)
  --healthcheck-retries int  Retries
  --healthcheck-timeout int  Timeout (seconds)
  --startup string           Startup script or @filepath

Safety:
  --allow-dangerous-caps     Acknowledge unsafe caps (SYS_ADMIN etc)
  --allow-root               Acknowledge running as UID 0
  --audit-log                Enable audit logging
  --encrypted-backup         Encrypt backup archives

Examples:
  cardinal run -d --ram 8g --cpu 2 -p 8081:80 --name web nginx
  cardinal run -it --rm alpine sh
  cardinal run -d -v /data:/app -e DB_HOST=localhost myapp:latest`

// setLongHelp is the single source of truth for the `set` flag reference.
// It is reused by the root help text in cobra.go so both stay in sync.
const setLongHelp = `Usage: cardinal set <container> [flags]

Flags:
  --ram, --memory string   Memory limit (e.g. 512m, 8g)
  --cpu, --cpus float      CPU limit (e.g. 1.5)
  --disk string            Disk limit (e.g. 1G)
  --restart string         Restart policy (no|always|on-failure|unless-stopped)
  --restart-delay string   Delay before restart
  -e string                Env var key=val (repeatable)
  --workdir string         Working directory
  --entrypoint string      Override entrypoint
  --user string            UID:GID or username
  --readonly               Read-only rootfs
  --no-new-privs           Block privilege escalation
  -h string                Hostname
  --network string         Network mode (bridge/none/host)
  --startup string         Startup script or @filepath

Example:
  cardinal set myweb --ram 4g --cpu 2 --restart always
  cardinal set myweb --startup @/opt/my-startup.sh`

func init() {
	// Image operations
	register(commandSpec{"pull", "Pull an image from a registry", Pull, ""})
	register(commandSpec{"push", "Push an image to a registry", Push, ""})
	register(commandSpec{"images", "List local images", Images, ""})
	register(commandSpec{"verify", "Verify an image manifest and layer digests", Verify, ""})
	register(commandSpec{"search", "Search images on Docker Hub", Search, ""})
	register(commandSpec{"rmi", "Remove an image", Rmi, ""})
	register(commandSpec{"commit", "Create an image from a container", Commit, ""})
	register(commandSpec{"build", "Build an image from a Dockerfile", Build, ""})
	register(commandSpec{"export", "Export an image to a tar.gz archive", Export, ""})

	// Container operations
	register(commandSpec{"run", "Create and run a container", Run, runLongHelp})
	register(commandSpec{"start", "Start a stopped container", StartCmd, ""})
	register(commandSpec{"stop", "Stop a running container", Stop, ""})
	register(commandSpec{"restart", "Restart a container", Restart, ""})
	register(commandSpec{"rm", "Remove a container", Rm, ""})
	register(commandSpec{"rename", "Rename a container", Rename, ""})
	register(commandSpec{"set", "Modify container parameters", Set, setLongHelp})
	psCmd := register(commandSpec{"ps", "List containers", Ps, ""})
	psCmd.Flags().BoolP("all", "a", false, "Show all containers (running + stopped)")
	psCmd.Run = func(c *cobra.Command, args []string) {
		if hasLongHelpArgument(args) {
			_ = c.Help()
			return
		}
		if v, err := c.Flags().GetBool("all"); err == nil {
			psShowAll = v
		}
		Ps(args)
	}
	register(commandSpec{"inspect", "Inspect a container (JSON)", Inspect, ""})
	register(commandSpec{"logs", "Show container logs", Logs, ""})
	register(commandSpec{"stats", "Show CPU/memory/IO statistics", Stats, ""})
	register(commandSpec{"top", "Show running processes", Top, ""})
	register(commandSpec{"info", "System-wide information", Info, ""})

	// Execution
	register(commandSpec{"exec", "Execute a command in a container", Exec, ""})
	register(commandSpec{"console", "Open a web terminal in a container", Console, ""})
	register(commandSpec{"console-serve", "Run the console HTTP backend only", ConsoleServe, ""})
	register(commandSpec{"attach", "Attach to the main container process", Attach, ""})

	// Filesystem
	register(commandSpec{"fs", "Browse container filesystem (ls|cat|tree|find)", Fs, ""})
	register(commandSpec{"cp", "Copy files between host and a container", Cp, ""})

	// Network
	register(commandSpec{"port", "Show or modify port mappings", Port, ""})
	register(commandSpec{"network", "Manage user-defined bridge networks", Network, ""})
	register(commandSpec{"login", "Log in to a registry", Login, ""})
	register(commandSpec{"logout", "Log out from a registry", Logout, ""})
	register(commandSpec{"events", "Stream container events", Events, ""})

	// Backup
	register(commandSpec{"backup", "Manage container backups", Backup, ""})

	// Composition
	register(commandSpec{"up", "Bring up containers from a Compose file", Up, ""})
	register(commandSpec{"down", "Tear down containers from a Compose file", Down, ""})
	register(commandSpec{"blueprint", "Apply a pre-canned blueprint", Blueprint, ""})
	register(commandSpec{"service", "Manage long-running services", Service, ""})
	register(commandSpec{"cluster", "Cluster orchestration commands", Cluster, ""})
	register(commandSpec{"fn", "Run a serverless function", Fn, ""})

	// Diagnostics & lifecycle
	register(commandSpec{"doctor", "Read-only host/runtime diagnostics", Doctor, ""})
	register(commandSpec{"security", "Security-focused diagnostics (alias for 'doctor security')", Security, ""})
	register(commandSpec{"serve", "Run the Docker-compatible HTTP API", Serve, `Usage: cardinal serve [flags] [on|off|status]

Start the Docker-compatible HTTP API server.

Subcommands:
  cardinal serve on [--port 2375]   Install as systemd service (auto-start on boot)
  cardinal serve off                Stop and remove systemd service
  cardinal serve status             Show service status

Flags:
  -p int                  API port (default 2375)
  -H string               API host (default 127.0.0.1)
  -d                      Run as daemon (foreground by default)
  --token string          Auth token (prefer CARDINAL_TOKEN env: a flag is visible in ps)
  --tls-cert string       TLS certificate file
  --tls-key string        TLS private key file

Examples:
  CARDINAL_TOKEN=... cardinal serve      # foreground, port 2375 (token is required)
  CARDINAL_TOKEN=... cardinal serve -p 2376 -d   # daemon, port 2376
  sudo cardinal serve on -p 2375         # systemd service, auto-start
  sudo cardinal serve off                # stop and disable service
  cardinal serve status                  # check if running
  journalctl -u cardinal-serve -f        # tail logs`})
	register(commandSpec{"supervisor", "Run the container supervisor (foreground)", Supervisor, ""})
	register(commandSpec{"bootstrap", "Install the systemd supervisor unit", Bootstrap, ""})
	register(commandSpec{"update", "Self-update cardinal", Update, ""})
	register(commandSpec{"version", "Print version information", versionCommand, ""})

	// Volumes & images import
	register(commandSpec{"volume", "Manage named volumes", Volume, ""})
	register(commandSpec{"system", "System-wide maintenance (prune, df)", System, ""})
	register(commandSpec{"init", "Initialize a container's namespaces (internal)", initContainer, ""})

	// Registry allowlist
	register(commandSpec{"registry", "Manage registry allowlist and credentials", Registry, ""})

	// Import (the legacy command was created depending on user vector; it
	// is treated as an image operation).
	register(commandSpec{"import", "Import an image from a tar.gz archive", Import, ""})

	helperMount := register(commandSpec{"helper-mount", "Privileged overlay mount helper (internal, via sudo)", HelperMount, ""})
	helperMount.Hidden = true

	// Внутренний helper exec'а: запускается внутри контейнера и применяет
	// к процессу capability-набор, пользователя, no_new_privs и seccomp
	// контейнера перед exec'ом целевой команды. Регистрируется напрямую
	// (не через register), чтобы extractRemoteFlags не вырезал из аргументов
	// целевой команды --host/--token.
	allCommands = append(allCommands, newExecHelperCommand())
	allCommands = append(allCommands, newBuildExecCommand())

	for _, c := range allCommands {
		if c.Use == "init" {
			c.Aliases = append(c.Aliases, "init-container")
		}
		if c.Use == "console-serve" {
			c.Hidden = true
		}
	}

	// Sub-command examples: extend `backup` (legacy dispatch supports
	// `backup create|list|restore|enable|disable|status|verify|remove|generate-key`)
	// and the security command.
	attachBackupSubcommands()
	attachSecuritySubcommands()
}

func hasLongHelpArgument(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" || arg == "help" {
			return true
		}
	}
	return false
}

// hasRunHelpArgument reports whether `cardinal run` should print help.
//
// It differs from hasLongHelpArgument in two ways. First, -h is not help for
// `run`: it is the container hostname flag, and container commands commonly
// use it themselves (for example `httpd -f -p 80 -h /`). Second, scanning
// stops once the container command starts, so everything after the image —
// including `help` or `--help` — is forwarded to the container.
//
// A token is treated as the image once it is a positional argument that was
// not consumed as the value of the preceding flag. Boolean run flags are
// listed here so their following token is still recognised as the image;
// keep runBoolFlag in sync with the fs.Bool registrations in Run.
func hasRunHelpArgument(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if arg == "--help" || arg == "help" {
			return true
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return false
		}
		name := strings.TrimLeft(arg, "-")
		if strings.IndexByte(name, '=') >= 0 {
			continue
		}
		if !runBoolFlag(name) && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
		}
	}
	return false
}

// runBoolFlag reports whether name is a boolean flag of `cardinal run`
// (including combined shorthands such as -dit). Non-boolean and unknown flags
// are assumed to consume the following token when it does not start with "-".
func runBoolFlag(name string) bool {
	switch name {
	case "d", "i", "t", "rm", "replace", "readonly", "no-new-privs",
		"isolated", "encrypted-backup", "audit-log",
		"allow-dangerous-caps", "allow-root":
		return true
	}
	if name == "" {
		return false
	}
	for _, ch := range name {
		if ch != 'd' && ch != 'i' && ch != 't' {
			return false
		}
	}
	return true
}

// versionCommand is the cobra-shaped implementation of `cardinal version`.
// It is intentionally a tiny function so unit tests can override it.
func versionCommand(_ []string) {
	fmt.Println("cardinal version", version)
	fmt.Println("Run 'cardinal update --check' to check for newer versions.")
}

// attachBackupSubcommands adds explicit cobra sub-commands so that
// `cardinal backup --help` lists the supported verbs. The legacy `Backup`
// function still dispatches on the first positional argument so the call
// graph is unchanged; this only enriches the help UI.
func attachBackupSubcommands() {
	backup := findCommand("backup")
	if backup == nil {
		return
	}
	for _, sub := range []struct {
		use, short string
	}{
		{"create", "Create a backup archive of a stopped container"},
		{"list", "List existing backups"},
		{"enable", "Enable scheduled backups for a container"},
		{"disable", "Disable scheduled backups for a container"},
		{"status", "Show scheduled backup status for a container"},
		{"verify", "Verify the SHA-256 checksum of a backup archive"},
		{"remove", "Delete a backup archive and its checksum"},
		{"generate-key", "Generate an encryption key for encrypted backups"},
	} {
		s := sub
		subCmd := &cobra.Command{
			Use:   s.use,
			Short: s.short,
			Run: func(c *cobra.Command, args []string) {
				if hasLongHelpArgument(args) {
					_ = c.Help()
					return
				}
				Backup(append([]string{s.use}, args...))
			},
		}
		subCmd.DisableFlagParsing = true
		subCmd.Args = cobra.ArbitraryArgs
		backup.AddCommand(subCmd)
	}

	// Restore subcommand: DisableFlagParsing so --rebind and other
	// legacy flags reach the Backup() dispatcher unchanged.
	restoreCmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore a stopped container from a backup",
		Run: func(c *cobra.Command, args []string) {
			Backup(append([]string{"restore"}, args...))
		},
	}
	restoreCmd.DisableFlagParsing = true
	restoreCmd.Args = cobra.ArbitraryArgs
	backup.AddCommand(restoreCmd)
}

// attachSecuritySubcommands adds `cardinal security check` so users see the
// verb in --help. Same delegation pattern as backup.
func attachSecuritySubcommands() {
	sec := findCommand("security")
	if sec == nil {
		return
	}
	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "Run security-focused diagnostics (alias for `cardinal doctor --strict`)",
		Run: func(c *cobra.Command, args []string) {
			if hasLongHelpArgument(args) {
				_ = c.Help()
				return
			}
			Security(append([]string{"check"}, args...))
		},
	}
	checkCmd.DisableFlagParsing = true
	checkCmd.Args = cobra.ArbitraryArgs
	sec.AddCommand(checkCmd)
}

func findCommand(use string) *cobra.Command {
	for _, c := range allCommands {
		if c.Name() == use {
			return c
		}
	}
	return nil
}
