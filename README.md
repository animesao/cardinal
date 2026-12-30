<!-- cardinal-version:start -->
**Documentation version:** `2.6.0`
**Project release:** `v2.6.0`
<!-- cardinal-version:end -->

<p align="center">
  <img src="img/cardinal.png" alt="cardinal logo" width="200">
</p>

<p align="center">
  <!-- cardinal-version-badge:start -->
  <img src="https://img.shields.io/badge/version-v2.6.0-blue?style=flat-square">
  <!-- cardinal-version-badge:end -->
  <img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?style=flat-square&logo=go">
  <img src="https://img.shields.io/badge/license-Apache--2.0-green?style=flat-square">
  <img src="https://img.shields.io/badge/no%20daemon-%E2%9C%93-brightgreen?style=flat-square">
</p>

<h1 align="center">cardinal — Lightweight Container Runtime</h1>

<p align="center">
  <b>No daemon. No Docker. Just containers.</b><br>
  Single static binary · OCI images · bridge networking · backups · cluster · FaaS
</p>

<p align="center">
  <a href="docs/en/running.md">Running Guide</a> · <a href="docs/ru/running.md">Руководство (RU)</a> ·
  <a href="CONTRIBUTING.md">🤝 Contributing</a> ·
  <a href="https://github.com/animesao/cardinal/graphs/contributors">GitHub contributors</a> ·
  <a href="LICENSE">Apache-2.0 License</a>
</p>

```bash
cardinal run --rm alpine echo "hello from cardinal!"
cardinal run -d -n web -p 8081:80 nginx:alpine
curl http://localhost:8081
```

---

## What is cardinal

cardinal runs OCI/Docker images as isolated Linux containers. It is one Go binary that uses Linux namespaces, overlayfs, cgroups v2 limits, dropped capabilities and a seccomp filter.

There is no `dockerd`. Each container is started by its own `cardinal run` process tree. A systemd unit (`cardinal-bootstrap`) is installed only when you use automatic restart policies or scheduled backups.

Main features:

- Pull images from Docker Hub and other registries (with an allowlist), build from a Dockerfile, export and import images.
- Port mapping (iptables DNAT), user-defined networks, bind mounts and named volumes.
- Restart policies with crash-loop protection, health checks, startup scripts.
- Scheduled, optionally encrypted backups of container data.
- Browse and copy files without starting a shell (`cardinal fs`, `cardinal cp`).
- Multi-container configs (`cardinal.toml`, `cardinal up` / `cardinal down`).
- Cluster orchestration, services and functions (FaaS).
- Docker-style REST API (`cardinal serve`) and a remote CLI mode (`cardinal --host`).

---

## Quick Start

```bash
# Linux installer, stable channel (latest signed release from main)
curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/install.sh | sudo bash

# Same installer without the prompt, on the stable channel
curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/install.sh | sudo CARDINAL_CHANNEL=stable bash

# Debian/Ubuntu APT repository installer (optional)
curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/scripts/install-apt.sh | sudo bash

# Pull and run
cardinal pull nginx:alpine
cardinal run -d -n web -p 8081:80 nginx:alpine

# Check
cardinal ps
curl http://localhost:8081

# Logs and exec
cardinal logs web
cardinal exec web cat /etc/hostname

# Interactive shell
cardinal run -i -t alpine sh

# Stop and remove
cardinal stop web && cardinal rm web
```

### Installation channels

| Channel | What you get | Signature check |
|---|---|---|
| `stable` (default) | Latest release from `main`, for example `v2.6.0` | Yes, release signatures are verified |
| `dev` | `develop` branch built from source with a pinned Go toolchain. Updated more often, may be unstable. Binary reports `v2.6.0-dev+<sha7>` | No, builds from source |

On Linux, `install.sh` asks for the channel when a terminal is available (press Enter for `stable`). Without a terminal, for example in CI or cron, it uses `stable`. Set the channel explicitly to skip the prompt:

```bash
curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/install.sh | sudo CARDINAL_CHANNEL=dev bash
# Pin a specific develop commit (40 hex characters)
curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/install.sh | sudo CARDINAL_CHANNEL=dev CARDINAL_SOURCE_COMMIT=<40-hex> bash
```

On Windows, `install.ps1` builds the CLI from source:

```powershell
.\install.ps1 -Channel dev
.\install.ps1 -Channel stable -SourceCommit <40-hex commit of the release tag>
```

Binary versions follow the branch: a release build reports `vX.Y.Z`, a `develop` build reports `vX.Y.Z-dev+<sha7>`, and other branches report `vX.Y.Z+<sha7>`.

### Requirements

Linux with `unshare`, `nsenter`, `ip`, `iptables`, `mount`, `pgrep`, PID/Mount/Net/UTS/IPC namespaces, and overlayfs. Run `cardinal doctor` to check the host.

> **Reserved host ports:** `cardinal-wings` (the panel agent) listens on `127.0.0.1:8080` by default and `cardinal serve` on `2375`, so the examples map nginx to host port `8081`. `cardinal run` warns when the requested host port is already bound, and refuses a port already mapped by another container. If `curl http://localhost:8080` returns `{"error":"missing bearer token"}`, you reached wings, not your container. Check with `ss -tlnp | grep 8080` and use another host port.

### Release formats

GitHub Releases provide native `.deb`, `.rpm`, `.pkg.tar.zst` and `.apk` packages, and static `.tar.gz` archives, for `amd64` and `arm64`. There is also an `amd64` AppImage. AppImage needs no package manager, but cardinal still requires the Linux kernel features listed above.

Snap packages are not published yet. Build one from the repository with `snapcraft` as described in the [Snap guide](docs/en/install-snap.md). ARMv6 binaries are not part of the releases; cross-build them as described in [Build & Versioning](docs/build.md).

On a Linux desktop, double-clicking the AppImage opens a terminal installer. It copies the embedded static binary to `/usr/local/bin/cardinal` and enables the systemd supervisor when available. The AppImage stays portable. You can run the installer explicitly:

```bash
TAG="$(curl -fsSL https://api.github.com/repos/animesao/cardinal/releases/latest | sed -n 's/.*"tag_name": "\([^"]*\)".*/\1/p')"
test -n "$TAG" || { echo "Could not determine the latest release" >&2; exit 1; }
FILE="cardinal-${TAG#v}-linux-amd64.AppImage"
curl -fL -o "$FILE" "https://github.com/animesao/cardinal/releases/download/$TAG/$FILE"
chmod +x "$FILE"
"./$FILE" --install
```

On a headless VPS, run the AppImage from SSH instead of double-clicking it.

---

## Running containers

Use `-n` for the container name. `cardinal run` does not accept `--name` or `--env`; use `-n` and `-e`.

```bash
cardinal run -d \
  --restart always \
  -n web \
  -p 8081:80 \
  -v /data/site:/usr/share/nginx/html:ro \
  --memory 512m --cpus 1 \
  nginx:alpine
```

The image can also be given with `--image`, and the command with `--cmd`, which is useful for long scripted commands:

```bash
cardinal run -d \
  --image python:3.12 \
  --cmd "python /bot/bot.py" \
  --workdir /bot \
  --restart always \
  -n bot \
  -v /data/bot:/bot \
  -e BOT_TOKEN=your_token
```

### Run options

| Flag | Description |
|------|-------------|
| `-d` | Run detached (in the background) |
| `-n NAME` | Container name |
| `-p, --ports HOST:CONT[/proto]` | Port mapping. Host ranges such as `8000-8010:80` are supported |
| `-v, --volume SRC:DST[:ro\|rw]` | Volume or bind mount |
| `-e KEY=VAL` | Environment variable (repeatable) |
| `--env-file FILE` | Read environment variables from a file |
| `-i`, `-t` | Keep stdin open / allocate a TTY (`-it` together) |
| `--rm` | Remove the container when it exits |
| `--restart` | `no`, `always`, `on-failure`, `unless-stopped`. `always` and `unless-stopped` are supervised for detached containers |
| `--restart-delay` | Wait before an automatic restart (e.g. `10s`, `1m`) |
| `--restart-max-attempts` | Crash-loop budget: automatic restart is blocked after N failures in the window (default 5) |
| `--restart-window` | Window for the crash-loop budget (e.g. `10m`, `1h`) |
| `--memory` (`--ram`) | Memory limit (e.g. `512m`, `2g`) |
| `--cpus` (`--cpu`) | CPU limit (e.g. `1.5`, `4`) |
| `--disk` | Disk limit (e.g. `10G`). Without loop devices the container starts without a quota and a warning (see `CARDINAL_STRICT_DISK_LIMIT`) |
| `--image IMAGE` | Image (alternative to the positional argument) |
| `--cmd CMD` (`--command`) | Command override |
| `--entrypoint` | Entrypoint override |
| `--workdir DIR` | Working directory inside the container |
| `--user UID:GID` | Run as this user |
| `--network MODE` | `bridge` (default), `host`, `none`, or a user-defined network name |
| `--dns IP` | DNS server (repeatable). Default: `8.8.8.8`, `8.8.4.4` |
| `-h HOSTNAME` | Container hostname |
| `--readonly` | Read-only root filesystem |
| `--no-new-privs` | Block privilege escalation |
| `--cap-add`, `--cap-drop` | Add or drop Linux capabilities. Dangerous capabilities (e.g. `SYS_ADMIN`) need `--allow-dangerous-caps` |
| `--allow-root` | Acknowledge that the container runs as UID 0 |
| `--isolated` | Isolate the container from other containers (network segmentation) |
| `--startup SCRIPT` | Startup script, inline or `@file`. Overrides the image command |
| `--healthcheck-cmd`, `--healthcheck-interval`, `--healthcheck-retries`, `--healthcheck-timeout` | Health check (interval and timeout in seconds) |
| `-l, --label KEY=VAL` | Label (repeatable) |
| `--sysctl KEY=VAL`, `--ulimit NAME=SOFT:HARD` | Kernel parameters and resource limits (repeatable) |
| `--audit-log` | Enable audit logging for container events |
| `--encrypted-backup` | Encrypt backup archives with AES-256-GCM |
| `--seccomp-profile`, `--apparmor-profile` | Accepted but **refused** for now: custom profiles are not enforced yet, so cardinal fails instead of silently ignoring them |

### Examples

**Minecraft Paper:**

```bash
cardinal run -d --restart always \
  -n mc-paper -p 25565:25565 \
  -v "$PWD":/data --memory 4G --cpus 4 \
  --workdir /data \
  --image eclipse-temurin:21-jdk \
  --cmd "java -Xmx3500M -jar paper-1.21.11-116.jar nogui"
```

**Discord bot:**

```bash
cardinal run -d --restart always \
  -n discord-bot \
  -v /data/bot:/bot --workdir /bot \
  -e BOT_TOKEN=your_token \
  --image python:3.12 \
  --cmd "sh -c 'pip install -r /bot/requirements.txt && exec python /bot/bot.py'"
```

**Telegram bot:**

```bash
cardinal run -d --restart always \
  -n tg-bot \
  -v /data/tg-bot:/bot --workdir /bot \
  -e BOT_TOKEN=your_token \
  --image python:3.12 \
  --cmd "sh -c 'pip install -r /bot/requirements.txt && exec python /bot/bot.py'"
```

**PostgreSQL:**

```bash
cardinal run -d --restart always \
  -n postgres -p 5432:5432 \
  -v pg_data:/var/lib/postgresql/data \
  -e POSTGRES_DB=myapp -e POSTGRES_PASSWORD=secret \
  --image postgres:16
```

**Redis:**

```bash
cardinal run -d --restart always \
  -n redis -p 6379:6379 \
  -v redis_data:/data \
  --image redis:7 \
  --cmd "redis-server --appendonly yes"
```

**Nginx (static site):**

```bash
cardinal run -d --restart always \
  -n web -p 8081:80 \
  -v /data/site:/usr/share/nginx/html \
  --network host \
  --image nginx:alpine
```

> **Networking:** bridge containers get internet access and DNS out of the box (default `8.8.8.8` / `8.8.4.4`, override with `--dns`). `--network host` is only needed when the application must listen directly on the host's interfaces.

---

## Key concepts

| Concept | Description |
|---------|-------------|
| **Image** | Read-only root filesystem (`python:3.12-slim`, `nginx:alpine`). Pulled once with `cardinal pull`. |
| **Container** | Image plus a writable overlay layer. Changes live in the overlay, not in the image. |
| **Overlay** | The writable layer. It persists across restarts, so packages stay installed. It stays mounted after `stop`, so you can browse it with `cardinal fs`. |
| **Volume** | Named volume or host bind mount. `-v /data/mybot:/bot` mounts `/data/mybot` as `/bot`. |
| **Network** | Each bridge container gets an IP `10.0.2.X` on bridge `cardinal0`. The host is `10.0.2.1`. |

```
Host:        cardinal0  10.0.2.1/24
Container A: eth0  10.0.2.2
Container B: eth0  10.0.2.3

A → host:      ping 10.0.2.1      (host is the gateway)
host → A:      ping 10.0.2.2      (host has a route)
A → B:         ping 10.0.2.3      (via the bridge)
A → B's port:  curl 10.0.2.1:8080 (DNAT: host_port → B:container_port)
```

---

## Command reference

Run `cardinal <command> --help` or see the full references: [English](docs/en/commands.md) · [Русский](docs/ru/commands.md).

```bash
# Images
cardinal pull <image> [--platform linux/amd64]
cardinal images                          # list local images
cardinal rmi <image>
cardinal search <query>                  # Docker Hub search
cardinal verify <image>                  # check manifest and digests
cardinal build -t name:tag [-f Dockerfile] [--no-cache] [--build-arg K=V] .
cardinal commit <container> <image:tag>  # image from a container
cardinal export <image> [-o file.tar.gz] # also: cardinal import file.tar.gz
cardinal push <image> [-u USER -p PASS]

# Container lifecycle
cardinal ps [-a]
cardinal start|stop|restart <c>
cardinal stop --all
cardinal rm [-f] <c>                     # -f deletes the container's files
cardinal rename <old> <new>
cardinal set <c> --memory 2g --cpus 4 --restart always --restart-delay 1m
cardinal inspect [--sensitive] <c>
cardinal stats [--no-stream]             # CPU, memory, I/O, PIDs
cardinal top <c>                         # processes inside the container
cardinal logs [-f] [--tail N] [--previous | --all] <c>
cardinal attach <c>                      # main process stdin/stdout, Ctrl+C safe
cardinal exec [-i] [-t] <c> <cmd...>     # run a new command
cardinal console <c>                     # interactive shell, auto-detected
cardinal cp <src> <dst>                  # host ↔ container, e.g. web:/etc/nginx/nginx.conf .
cardinal fs ls|cat|tree|find <c> ...     # browse files; also works on stopped containers
cardinal port <c>                        # show port mappings
cardinal port add <c> HOST:CONT[/proto]
cardinal port rm <c> HOST[/proto]        # also: cardinal port remove

# Networks and volumes
cardinal network create <name> [--subnet CIDR]
cardinal network ls | inspect <name> | rm <name>
cardinal volume create <name> [-d driver] [-l KEY=VAL]
cardinal volume ls | inspect <name> | rm <name> | prune

# Multi-container configs (cardinal.toml)
cardinal up [-f cardinal.toml] [service...]
cardinal up --generate                   # write cardinal.toml from running containers
cardinal down [-f cardinal.toml] [-a]

# Backups
cardinal backup create <c> [-o PATH] [-e]   # -e encrypts the archive
cardinal backup list
cardinal backup restore <name>           # restore only into a stopped container
cardinal backup verify FILE.tar.gz       # check the SHA-256 sidecar
cardinal backup enable <c> --interval 6h --retention 14 [--dir DIR]
cardinal backup status <c> | disable <c>
cardinal backup generate-key

# Registry access
cardinal login -u USER -p PASS           # or --password-stdin
cardinal logout
cardinal registry add|rm <host>
cardinal registry list

# Services and functions (FaaS)
cardinal service create --name NAME --replicas 2 -p 8080:80 -e KEY=VAL
cardinal service ls | rm <name> | scale <name> N | update --name NAME --image IMAGE
cardinal fn deploy --name NAME --port PORT --handler HANDLER
cardinal fn ls | rm <name> | call <name> -d DATA

# Cluster
cardinal cluster init --name NAME --bind IP --port PORT
cardinal cluster join --bind IP --port PORT --token TOKEN
cardinal cluster info | ls | leave
cardinal cluster serve -p PORT -H HOST --token TOKEN

# REST API
cardinal serve [-H 127.0.0.1] [-p 2375] [--token TOKEN] [--tls-cert F --tls-key F] [-d]
cardinal serve on [--port 2375]          # install systemd service
cardinal serve off | status

# Diagnostics, system and maintenance
cardinal doctor [--strict]
cardinal security check                  # security-focused subset; add --strict to fail on warnings
cardinal info
cardinal events [--since 2026-10-04T00:00:00Z]
cardinal system df
cardinal system prune                    # unused containers, images, volumes
cardinal version
cardinal update [--check]
cardinal bootstrap --install | --remove  # systemd supervisor
```

### Logs, attach and files

```bash
cardinal logs web                        # current run
cardinal logs --previous web             # previous run
cardinal logs --all web                  # current and rotated runs
cardinal logs -f web                     # follow
cardinal fs ls web /etc/nginx
cardinal fs cat web /etc/nginx/conf.d/default.conf
cardinal fs tree web /etc
cardinal fs find web /etc/nginx --name "*.conf" --grep "server_name" --type f
cardinal cp ./index.html web:/usr/share/nginx/html/index.html
cardinal cp web:/var/log/nginx/ ./logs/
```

`cardinal fs find` without a container name searches all containers.

> **exec vs attach:** `attach` connects to the main process stdin/stdout. `exec` runs a new command inside the container. `console` is a shortcut for `exec -it` with an auto-detected shell.

A new container start creates a fresh stdout/stderr log. Application logs written into bind mounts or named volumes are kept.

### Disk usage

```bash
cardinal system df
```

```
TYPE            TOTAL     SIZE      PATH
Images (3)      45.2 GB   12 items  /root/.cardinal/images
Containers (5)   2.1 GB   10 items  /root/.cardinal/containers
Overlay (5)      1.8 GB   20 items  /root/.cardinal/overlay
Volumes (2)    512.0 MB    8 items  /root/.cardinal/volumes
Logs (3)       128.5 MB    3 items  /root/.cardinal/logs
Backups          2.3 GB    6 items  /root/.cardinal/backups
Cache            3.1 GB   15 items  /root/.cardinal/cache

Total disk usage: 55.1 GB
Data directory:   /root/.cardinal
```

### Automatic backups

Scheduled backups are run by the persistent systemd supervisor. The archive includes the container's writable overlay and named volumes, but not host bind mounts. To keep the archive consistent, cardinal briefly stops a running container, creates the backup and starts the container again. Enabling a schedule does not create an archive immediately; the first archive is created after the configured interval.

```bash
cardinal backup enable minecraft --interval 6h --retention 14
cardinal backup enable minecraft --interval 24h --retention 7 --dir /data/backups/minecraft
cardinal backup status minecraft
cardinal backup list
cardinal backup disable minecraft
cardinal bootstrap --install             # the supervisor must be installed for scheduled backups
```

Backups go to `$CARDINAL_DATA_DIR/backups/<container>/` by default. Manual backups are made with `cardinal backup create`. Verify an archive with `cardinal backup verify FILE.tar.gz`.

### Auto-start and recovery

Containers with `--restart always` or `--restart unless-stopped` start automatically after a reboot. cardinal installs a persistent systemd supervisor when you run a container with an automatic restart policy. The supervisor survives the short `cardinal run -d` command and handles boot recovery. The container monitor applies `--restart-delay` after crashes.

Repeated quick crashes are limited by a crash-loop budget (default 5 restarts, tunable with `--restart-max-attempts` and `--restart-window`). When the budget is used up, automatic restart is blocked: `cardinal inspect NAME` shows `"restart_blocked": true`, and the container stays stopped until an explicit `cardinal start`.

```bash
cardinal bootstrap --install      # install and start the supervisor
cardinal bootstrap --remove       # stop and remove it
systemctl status cardinal-bootstrap
```

### Port management

Add or remove port mappings on a running container without restarting it. Rules are applied immediately with iptables DNAT, and the ports persist across restarts.

```bash
cardinal port add web 8082:80
cardinal port rm web 8082
```

---

## Examples

### Web server

```bash
cardinal run -d --restart always -n web -p 80:80 nginx:alpine
curl localhost
```

### Python Flask app

```bash
mkdir -p /data/flask-app && cd /data/flask-app
cat > app.py << 'EOF'
from flask import Flask
app = Flask(__name__)
@app.route('/')
def hello():
    return 'Hello from cardinal!'
if __name__ == '__main__':
    app.run(host='0.0.0.0', port=5000)
EOF
echo "flask==3.0.0" > requirements.txt

cardinal run -d --restart always \
  -n flask -p 5000:5000 \
  -v /data/flask-app:/app \
  python:3.11-slim sh -c "pip install -r /app/requirements.txt && python /app/app.py"
curl http://localhost:5000
```

### MySQL

```bash
cardinal run -d --restart always \
  -n mysql -p 3306:3306 \
  -v mysql_data:/var/lib/mysql \
  -e MYSQL_ROOT_PASSWORD=rootpass \
  -e MYSQL_DATABASE=myapp \
  mysql:8
mysql -h localhost -u root -prootpass myapp
```

### Node.js app

```bash
mkdir -p /data/node-app && cd /data/node-app
cat > index.js << 'EOF'
const http = require('http');
http.createServer((req, res) => res.end('Hello from cardinal!\n')).listen(3000);
EOF

cardinal run -d --restart always \
  -n node-app -p 3000:3000 \
  -v /data/node-app:/app \
  --image node:20 --cmd "node /app/index.js"
curl http://localhost:3000
```

### Discord bot

```bash
mkdir -p /data/discord-bot && cd /data/discord-bot

cat > bot.py << 'EOF'
import os, discord
from discord.ext import commands
TOKEN = os.environ["BOT_TOKEN"]
intents = discord.Intents.default()
intents.message_content = True
bot = commands.Bot(command_prefix="!", intents=intents)
@bot.event
async def on_ready():
    print(f"Logged in as {bot.user}")
@bot.command()
async def ping(ctx):
    await ctx.send("pong")
bot.run(TOKEN)
EOF
echo "discord.py==2.4.0" > requirements.txt

cardinal run -d --restart always \
  -n discord-bot \
  -v /data/discord-bot:/bot \
  --workdir /bot \
  -e BOT_TOKEN=your_token_here \
  --startup "pip install -r /bot/requirements.txt && exec python /bot/bot.py" \
  --image python:3.11-slim
```

### Telegram bot

```bash
mkdir -p /data/tg-bot && cd /data/tg-bot

cat > bot.py << 'EOF'
import os
from telegram import Update
from telegram.ext import Application, CommandHandler
TOKEN = os.environ["BOT_TOKEN"]
async def start(update: Update, context):
    await update.message.reply_text("Hello from cardinal!")
async def ping(update: Update, context):
    await update.message.reply_text("pong")
app = Application.builder().token(TOKEN).build()
app.add_handler(CommandHandler("start", start))
app.add_handler(CommandHandler("ping", ping))
app.run_polling()
EOF
echo "python-telegram-bot==20.7" > requirements.txt

cardinal run -d --restart always \
  -n tg-bot \
  -v /data/tg-bot:/bot \
  --workdir /bot \
  -e BOT_TOKEN=your_token_here \
  --startup "pip install -r /bot/requirements.txt && exec python /bot/bot.py" \
  --image python:3.11-slim
```

### Bot + database

```bash
# 1. PostgreSQL
cardinal run -d --restart always \
  -n bot-db \
  -v bot_pgdata:/var/lib/postgresql/data \
  -e POSTGRES_DB=botdb \
  -e POSTGRES_USER=bot -e POSTGRES_PASSWORD=secret \
  --image postgres:16

# 2. The bot connects to the database through the host address 10.0.2.1
cardinal run -d --restart always \
  -n db-bot \
  -v /data/mybot:/bot \
  -e BOT_TOKEN=token -e DB_HOST=10.0.2.1 \
  --startup "pip install -r /bot/requirements.txt && exec python /bot/bot.py" \
  --image python:3.11-slim
```

Packages installed by the startup script stay in the overlay and survive restarts.

### Minecraft server with a startup script

The script below downloads Paper, checks the JAR and starts the server with a local Java 21 when the system has none. It is run with `--startup`.

<details>
<summary>mc-startup.sh</summary>

```bash
#!/bin/bash

# ==============================================================
# Paper Minecraft Server download and startup script
# Version: 1.21.11 (build 116)
# ==============================================================

set -e

# --- Version and URL (your direct link) ---
SERVER_JAR="paper-1.21.11-116.jar"
API_URL="https://fill-data.papermc.io/v1/objects/e708e8c132dc143ffd73528cccb9532e2eb17628b1a0eee74469bf466c7003f8/paper-1.21.11-116.jar"

# --- Java ---
JAVA_CMD="java"
JDK_DIR="./jdk"

check_java_version() {
    local cmd="$1"
    if ! command -v "$cmd" &>/dev/null; then
        return 1
    fi
    local ver
    ver=$("$cmd" -version 2>&1 | head -1 | cut -d '"' -f2 | sed 's/^1\.//' | cut -d '.' -f1)
    [ "$ver" -ge 21 ]
}

# --- Local Java ---
if [ -f "$JDK_DIR/bin/java" ]; then
    echo "ℹ️  Found local Java in $JDK_DIR"
    if check_java_version "$JDK_DIR/bin/java"; then
        JAVA_CMD="$JDK_DIR/bin/java"
        echo "✅ Using local Java 21+"
    else
        echo "⚠️  Local Java is outdated. Removing it."
        rm -rf "$JDK_DIR"
    fi
fi

# --- System Java or download ---
if [ "$JAVA_CMD" = "java" ]; then
    if check_java_version "java"; then
        echo "✅ Found system Java 21+"
    else
        echo "⬇️  Downloading Java 21..."
        JDK_URL="https://github.com/adoptium/temurin21-binaries/releases/download/jdk-21.0.2%2B13/OpenJDK21U-jdk_x64_linux_hotspot_21.0.2_13.tar.gz"
        JDK_TAR="OpenJDK21U-jdk_x64_linux_hotspot_21.0.2_13.tar.gz"
        curl -# -L -o "$JDK_TAR" "$JDK_URL" || { echo "❌ Failed to download Java"; exit 1; }
        mkdir -p "$JDK_DIR"
        tar -xzf "$JDK_TAR" -C "$JDK_DIR" --strip-components=1 || { echo "❌ Failed to extract Java"; exit 1; }
        rm -f "$JDK_TAR"
        [ -f "$JDK_DIR/bin/java" ] || { echo "❌ Java not found after extraction"; exit 1; }
        JAVA_CMD="$JDK_DIR/bin/java"
        echo "✅ Java 21 installed locally."
    fi
fi

# --- Final Java check ---
[ -x "$JAVA_CMD" ] || { echo "❌ Error: Java not found ($JAVA_CMD)"; exit 1; }
echo "🔍 Using Java: $("$JAVA_CMD" -version 2>&1 | head -1)"

# --- JAR validation (ZIP signature) ---
is_jar_valid() {
    local f="$1"
    [ -f "$f" ] || return 1
    local hex
    hex=$(dd if="$f" bs=1 count=4 2>/dev/null | od -An -tx1 | tr -d ' ')
    [ "$hex" = "504b0304" ]
}

# --- Download Paper with response check ---
download_paper() {
    echo "⬇️  Downloading Paper 1.21.11 (build 116)..."
    
    http_code=$(curl -s -L -w "%{http_code}" -o "$SERVER_JAR" "$API_URL")
    
    if [ "$http_code" -ne 200 ]; then
        echo "❌ HTTP error $http_code."
        if [ -f "$SERVER_JAR" ]; then
            echo "   Response content (first 5 lines):"
            head -n 5 "$SERVER_JAR"
        fi
        rm -f "$SERVER_JAR"
        return 1
    fi

    if is_jar_valid "$SERVER_JAR"; then
        echo "✅ Download successful, JAR is valid."
        return 0
    else
        echo "❌ Downloaded file is corrupted or not a JAR."
        rm -f "$SERVER_JAR"
        return 1
    fi
}

# --- Download logic ---
if [ -f "$SERVER_JAR" ] && is_jar_valid "$SERVER_JAR"; then
    echo "ℹ️  File $SERVER_JAR already exists and is valid."
else
    [ -f "$SERVER_JAR" ] && rm -f "$SERVER_JAR"
    if ! download_paper; then
        echo "⚠️  First attempt failed. Retrying in 5 seconds..."
        sleep 5
        if ! download_paper; then
            echo "❌ Failed to download a valid JAR after two attempts."
            exit 1
        fi
    fi
fi

# --- EULA ---
if [ ! -f "eula.txt" ]; then
    echo "📄 Creating eula.txt..."
    echo "eula=true" > eula.txt
else
    echo "ℹ️  eula.txt already exists."
fi

# --- Memory settings ---
MAX_PERCENT=${MAX_RAM_PERCENT:-80.0}
INIT_PERCENT=${INIT_RAM_PERCENT:-40.0}
echo "🧠 JVM: MaxRAMPercentage=$MAX_PERCENT%, InitialRAMPercentage=$INIT_PERCENT%"

# --- Launch ---
echo "🚀 Starting Paper 1.21.11 (build 116) server..."
exec "$JAVA_CMD" -XX:MaxRAMPercentage="$MAX_PERCENT" -XX:InitialRAMPercentage="$INIT_PERCENT" -jar "$SERVER_JAR" nogui
```

</details>

Simple launch when Java is already in the image and the JAR is in the directory:

```bash
cardinal run -d --restart always \
  -n mc-paper -p 25565:25565 \
  -v "$PWD":/data --memory 4G --cpus 4 \
  --workdir /data \
  --network host \
  --image eclipse-temurin:21-jdk \
  --cmd "java -Xmx3500M -jar paper-1.21.11-116.jar nogui"
```

More Minecraft examples (modded servers, custom JARs, backups): [docs/en/websites.md](docs/en/websites.md#minecraft-server)

### Copy files into a container

```bash
cardinal cp ./index.html web:/usr/share/nginx/html/
cardinal cp ./static/ web:/usr/share/nginx/html/static/
cardinal cp ./bot.py discord-bot:/bot/
cardinal cp ./nginx.conf web:/etc/nginx/conf.d/default.conf
```

Use `-v` (bind mount) for live file sharing: changes on the host are visible inside the container at once.

More deployment guides: [websites](docs/en/websites.md) · [bots](docs/en/bots.md) · [FaaS](docs/en/faas.md)

---

## Configuration

### cardinal.toml (multi-container config)

Define containers in a TOML file and start them all with one command:

```toml
[container.web]
image = "nginx:alpine"
ports = ["80:80", "443:80", "8000-8002:8080"]
volumes = ["./html:/usr/share/nginx/html"]
restart = "always"

[container.db]
image = "postgres:16"
ports = ["5432:5432"]
env = { POSTGRES_PASSWORD = "secret", POSTGRES_DB = "myapp" }
volumes = ["pg_data:/var/lib/postgresql/data"]
restart = "always"
```

```bash
cardinal up              # create or start all containers
cardinal up web          # start only web
cardinal down            # stop and remove all
cardinal down -a         # remove ALL containers (ignore the config)
```

| Field | Description | Example |
|-------|-------------|---------|
| `image` | Container image (required) | `"nginx:alpine"` |
| `command` | Startup command | `"python3 app.py"` |
| `ports` | Port mappings (ranges such as `8000-8010:80` are supported) | `["443:80"]` |
| `volumes` | Volume mounts | `["./data:/data"]` |
| `env` | Environment variables | `{ KEY = "val" }` |
| `env_file` | Environment file(s) | `".env"` |
| `restart` | Restart policy | `"always"` |
| `restart_delay` | Delay before an automatic restart | `"30s"` |
| `hostname` | Container hostname | `"myserver"` |
| `memory`, `cpus` | Resource limits | `"2g"`, `1.5` |
| `workdir`, `entrypoint`, `user` | Working directory, entrypoint, user | `"/app"` |
| `network` / `network_mode` | Network | `"host"` |
| `cap_add`, `cap_drop`, `readonly`, `no_new_privs` | Hardening options | `["NET_ADMIN"]` |
| `healthcheck` | Health check: `cmd`, `interval`, `retries`, `timeout` | `{ cmd = "...", interval = 30, retries = 3, timeout = 5 }` |

A health check runs its command inside the container at the given interval. After `retries` consecutive failures the container is killed and restarted.

### Startup scripts

`--startup` runs a script instead of the image's command. The script is written to `/startup.sh` inside the container and run with `/bin/sh`. It **replaces** the image's `CMD` and entrypoint.

```bash
# Inline script
cardinal run -d --startup "#!/bin/sh
echo 'Hello from startup'" alpine sleep infinity

# From a file
cardinal run -d --startup @./myscript.sh ubuntu
```

These variables are set automatically for startup scripts:

| Variable | Description |
|----------|-------------|
| `CARDINAL_CONTAINER_ID` | Container ID |
| `CARDINAL_CONTAINER_NAME` | Container name |
| `CARDINAL_IMAGE_NAME` | Image name |
| `CARDINAL_IMAGE_TAG` | Image tag |
| `CARDINAL_HOSTNAME` | Container hostname |
| `CARDINAL_MEMORY` | Memory limit (bytes) |
| `CARDINAL_CPU` | CPU limit (cores) |
| `CARDINAL_IP` | Container IP address |
| `CARDINAL_RESTART` | Restart policy |

### Environment variables

| Variable | Used by | Description |
|----------|---------|-------------|
| `CARDINAL_DATA_DIR` | all | Data directory (default `~/.cardinal`, which is `/root/.cardinal` for root) |
| `CARDINAL_TOKEN` | `serve`, remote mode | Bearer token for the API and for `--host` |
| `CARDINAL_REMOTE_HOST` | remote mode | Remote `cardinal serve` URL (same as `--host`) |
| `CARDINAL_REGISTRY_STRICT` | pull and push | Registry allowlist is enforced by default. `0` allows any registry |
| `CARDINAL_REGISTRY_ALLOWLIST` | pull and push | Extra allowed registries, colon-separated |
| `CARDINAL_REGISTRY_BLOCKLIST` | pull and push | Registries that are always refused, colon-separated |
| `CARDINAL_ALLOW_INSECURE_REGISTRY` | pull and push | `1` allows internal (private-address) registries |
| `CARDINAL_ALLOWED_HOST_PATHS` | bind mounts | Extra host paths allowed as bind-mount sources, colon-separated |
| `CARDINAL_SECCOMP` | run | `0` disables the built-in seccomp filter. Not recommended; cardinal logs a warning |
| `CARDINAL_STRICT_DISK_LIMIT` | run | `1` refuses to start a container with `--disk` when there are no loop devices |
| `CARDINAL_ROUTE_LOCALNET` | port publishing | Optional global opt-in for `route_localnet`, for ports published on `127.0.0.1` |
| `CARDINAL_REQUIRE_SIGNATURE` | `update` | `0` skips release signature verification. Not recommended |
| `CARDINAL_COSIGN_PUBKEY` | `update` | Path to an on-disk public key for verifying release signatures |
| `CARDINAL_UPDATE_MIRROR` | `update` | Alternative download base URL |
| `CARDINAL_AUDIT_LOG` | CLI | `1` enables audit logging for one-shot CLI commands |
| `CARDINAL_CORS_ORIGINS` | `serve` | Extra comma-separated origins allowed by CORS |
| `CARDINAL_METRICS_REQUIRES_AUTH` | `serve` | Metrics endpoint requires the token by default. `0` makes it public |
| `CARDINAL_BACKUP_HMAC_KEY` | backups | External key for backup integrity checks |
| `CARDINAL_CHANNEL`, `CARDINAL_SOURCE_COMMIT` | `install.sh` | Install channel (`stable` or `dev`) and an optional pinned `develop` commit |

---

## Security

- **Seccomp:** every container gets the built-in seccomp filter. It is allow-by-default and blocks dangerous syscalls such as `mount`, `pivot_root`, `chroot`, `ptrace`, `bpf` and `keyctl` (they return `EPERM`). If the filter cannot be installed, the container does not start.
- **Capabilities:** containers start with a reduced capability set. Dangerous capabilities need `--allow-dangerous-caps`, and running as UID 0 needs `--allow-root`.
- **API:** `cardinal serve` refuses to start without a token, including on loopback. External binds should also use TLS. See [API authentication](#api-authentication-cardinal-serve).
- **Registries:** only allowlisted registries are pulled from. Add one with `cardinal registry add <host>`.
- **Host paths:** bind mounts of credential directories (`.ssh`, `.aws`, `.kube`, `.docker`, `.gnupg`, `.netrc`) are always refused.
- **Updates:** `cardinal update` verifies the release signature before it replaces the binary.
- **Known limitations (2.4.15):** read-only remounts of `/proc/sys` and `/sys` are best-effort on the GitHub-hosted build runner. Custom seccomp and AppArmor profiles are refused, because they are not enforced yet. The `dev` channel builds from source and is not signed.

To report a vulnerability, see [SECURITY.md](SECURITY.md). The full security model is in the [security docs](docs/architecture/security.md).

---

## Remote mode

Point the CLI at a remote `cardinal serve` with `--host`/`-H` and `--token` (or `CARDINAL_REMOTE_HOST` / `CARDINAL_TOKEN`). Remote mode supports `ps`, `info`, `logs` (including `-f`), `start`, `stop`, `restart`, `exec`, `stats`, `top`, `inspect` and `events`:

```bash
cardinal --host http://192.168.1.10:2375 start web
cardinal --host http://192.168.1.10:2375 stop web
cardinal --host http://192.168.1.10:2375 stop --all
cardinal --host http://192.168.1.10:2375 restart web
cardinal --host http://192.168.1.10:2375 logs -f web
cardinal --host http://192.168.1.10:2375 exec web cat /etc/hostname
cardinal --host http://192.168.1.10:2375 stats web --no-stream
cardinal --host http://192.168.1.10:2375 top web
cardinal --host http://192.168.1.10:2375 inspect web
cardinal --host http://192.168.1.10:2375 events --since 2026-10-04T00:00:00Z
```

`stop --all` lists containers remotely and stops each one from the client (it continues on error).

Limits:

- No interactive exec: `-i` and `-t` fail loudly. Use local `cardinal exec` or the wings terminal.
- Remote `stats` polls `?stream=0` once per second (there is no server-side stream).
- Remote `inspect` returns Docker-schema JSON from `serve`, which differs from the local state dump. `--sensitive` has no effect remotely.
- Remote `events --since` filters on the client from the time of subscription.
- `logs --previous` and `logs --all` work only locally.
- Remote `logs -f` survives log rotation (the offset resets on a fresh `start`), but it ends if the container is removed.

---

## API authentication (cardinal serve)

`cardinal serve` exposes a Docker-compatible REST API. Whoever can call it can `exec` into and `create` arbitrary containers, which is root on the host. For that reason the API requires a Bearer token on every bind, including loopback (since v2.3.13).

Generate a token once:

```bash
openssl rand -hex 32
```

Run with it. The flag wins if both are set:

```bash
cardinal serve -H 127.0.0.1 -p 2375 --token <token>
CARDINAL_TOKEN=<token> cardinal serve -H 127.0.0.1 -p 2375
```

Call the API with the token:

```bash
curl -s -H "Authorization: Bearer <token>" http://127.0.0.1:2375/version
curl -s -H "Authorization: Bearer <token>" http://127.0.0.1:2375/containers/json
```

Systemd unit. The token is root-equivalent, so keep the file at mode `0600`:

```ini
[Service]
ExecStart=/usr/local/bin/cardinal serve -H 127.0.0.1 -p 2375
Environment=CARDINAL_TOKEN=<token>
```

```bash
sudo chmod 600 /etc/systemd/system/cardinal-serve.service
sudo systemctl daemon-reload && sudo systemctl restart cardinal-serve
```

Notes:

- External binds (`-H 0.0.0.0`) should also use `--tls-cert` and `--tls-key`. Without TLS the Bearer token travels in cleartext.
- `cardinal-wings` passes a random token itself when it starts `cardinal serve`. Nothing to configure there.
- Portainer and the remote CLI use the same header: `cardinal --host http://IP:2375 --token <token> ...`.

---

## Architecture

```
Storage: $CARDINAL_DATA_DIR (default: ~/.cardinal, /root/.cardinal for root)

images/        OCI rootfs per tag
containers/    state JSON files
overlay/       upper/work/merged per container
logs/          container stdout/stderr
consoles/      Unix sockets for attach
networks/      IP allocation pool

cardinal run -d
  ├─ unshare --fork --pid --mount --net --uts --ipc cardinal init <id>
  │   └─ cardinal init → pivot_root into the overlay → set up lo/eth0 → exec CMD
  └─ cardinal console-serve <id>
      ├─ reads the stdout pipe
      ├─ writes the log file
      ├─ listens on a Unix socket
      └─ broadcasts to all attach clients
```

---

## Comparison

| Feature | cardinal | Docker |
|---------|----------|--------|
| Daemon | No daemon | `dockerd` required |
| Binary size | Single static binary | Several components |
| Namespaces | PID, Mount, Net, UTS, IPC | All |
| Bridge network | `cardinal0` (10.0.2.0/24) | `docker0` |
| Port mapping | iptables DNAT | iptables DNAT |
| Auto-start | Persistent systemd supervisor | systemd `dockerd` |
| Image format | OCI / Docker V2 | OCI / Docker V2 |
| Multi-stage build | ✅ | ✅ |
| Compose `depends_on` | ✅ | ✅ |
| Cluster orchestration | ✅ | ✅ (Swarm) |
| Rolling updates | ✅ | ✅ |
| Seccomp profile | ✅ built-in default filter (custom profiles planned) | ✅ |
| AppArmor profile | ❌ (planned, custom profiles refused) | ✅ |
| Network segmentation | ✅ (`--isolated`) | ✅ (network policies) |
| Backup encryption | ✅ (AES-256-GCM) | ❌ |
| Audit logging | ✅ | ❌ (auditd integration) |

---

## Updating

```bash
cardinal update           # download and install the latest release
cardinal update --check   # only check whether a new version is available
```

`cardinal update` downloads the release, verifies its signature and only then replaces `/usr/local/bin/cardinal`. Signature verification is on by default. The download allows up to five minutes. If it fails, each method (Go client, curl, wget) reports its own error. Manual installation is described in the [Running Guide](docs/en/running.md).

---

## Changelog

<!-- cardinal-release:start -->
**v2.6.0 (2026-12-30)** - Rootless runtime foundation: verified user-namespace creation with UID/GID mapping (R1), container/host ownership translation (R2), delegated cgroup v2 (R4) and user-namespace-aware init mounts (T-17); `cardinal doctor` gains real mapping and cgroup probes; the rootless `sudo helper-mount` fallback is removed. Rootless end-to-end run still needs storage (R3) and networking (R5). Latest release: **v2.6.0**.

**v2.5.1 (2026-12-17)** - Security/toolchain update to Go 1.26.12; adds a Nexa package recipe and pinned Nix inputs; hardens concurrent container state writes and atomic image-layer caching. The signed Nexa catalogue still needs separate publication. Latest release: **v2.5.1**.

**v2.4.15** - Security remediation release for the 2.4.14 audit (token required for `cardinal serve`, plaintext `/cluster/*` refused, registry token realm and redirect checks, audit coverage for container and image operations) and installer channels: `install.ps1 -Channel stable|dev` on Windows and `CARDINAL_CHANNEL=stable|dev` in `install.sh` on Linux (`dev` builds the `develop` branch from source). Binary versions show the branch: `v2.4.15-dev+<sha>` for develop. Known limitation: `/proc/sys` and `/sys` read-only remounts are best-effort on the GitHub-hosted runner.

**v2.4.14** - Security hardening release. Added unprivileged `exec-helper` execution with `context.WithTimeout`, clean environment, and capability dropping for container healthchecks (`execHealthcheck`) and container copy commands (`CopyFromContainer`, `CopyToContainer`), preventing host root execution leaks and container escapes. Volume permission adjustment walks in `InitContainer` now skip symbolic links to guard against symlink path traversal attacks. Bumped Go language version to 1.26.10.

**v2.4.13** - Security hardening release. Added SSRF and DNS rebinding protections to registry host validation (`checkRegistryHostNotInternal` verifies resolved IPs against private, loopback, and metadata ranges). `IsProtectedHostPath` ensures sensitive credential directories (`.ssh`, `.aws`, `.kube`, `.docker`, `.gnupg`, `.netrc`) remain blocked from container bind mounts even when parent folders are allowlisted. Bounded timeouts applied across cluster peer RPCs and heartbeats, avoiding stalls from unresponsive nodes. `forwardToFunction` in FaaS now caps response sizes at 32 MB and sets a 30-second timeout, guarding against memory exhaustion DoS.

**v2.4.12** - Version and tag alignment release. `VERSION` now reads `2.4.12` and the annotated `v2.4.12` tag points at this commit, so the tag-consistency gate, release artefacts, and the checksum manifest all agree on the declared version. The previous `v2.4.12` tag pointed at the `v2.4.11` release commit and would have failed `tag matches VERSION`. No runtime changes.

**v2.4.11** - Published ports bound to `127.0.0.1` now work. `-p 127.0.0.1:8080:80` created the DNAT rule but the kernel dropped loopback-sourced packets on the bridge interface, and reverse NAT sent replies back to `127.0.0.1` into the INPUT filters. The runtime now installs a scoped POSTROUTING MASQUERADE (`-s 127.0.0.0/8 -d <bridge subnet>`) plus `net.ipv4.conf.<bridge>.route_localnet=1` for that bridge, with both INPUT guards exempting `ESTABLISHED,RELATED` and still failing closed; `CARDINAL_ROUTE_LOCALNET=1` remains an optional global opt-in. `cardinal run` no longer reorders or drops container arguments that follow the image, so `cardinal run alpine echo --help` reaches the container intact. Go dependencies were bumped (`prometheus/client_golang` 1.25.0, `x/sys` 0.49.0), GitHub Actions moved to the Node 24 majors (`checkout@v7`, `setup-go@v7`, `upload-artifact@v7`, `download-artifact@v8`), and the stale npm Dependabot entry that failed every run with `dependency_file_not_found` was removed.

**v2.4.10** - `cardinal system prune` now removes unused volumes as well as containers, images and overlay directories. Volumes outlive their containers, so a node with no containers kept its volumes forever: `system prune` reported "Nothing to prune" while the disk was full and SQLite refused every write with "database or disk is full". A volume that is still mounted by a container is never removed.

**v2.4.9** - The runtime is built with Go 1.26.10, the first release carrying the `crypto/x509` fix for GO-2026-6809 (distrust of compromised intermediate certificates). Go 1.26.9 carried the vulnerability, so a runtime built with it stayed exposed when validating certificate chains. `go.mod` and every build workflow now pin 1.26.10. Update a node with `sudo cardinal update`.

**v2.4.8** - Fix: `cardinal update` no longer fails on the signature check. Verification was on by default but looked for a signature next to the per-file checksums (`cardinal_<ver>_checksums.txt.sig`, which the release does not contain) and pinned the certificate identity to `release.yml`, a workflow that does not exist in the repository - the release is signed by `build.yml`, and the signature lives next to the `SHA256SUMS.txt` manifest. Both are fixed: the manifest itself is verified (it covers every release artifact at once) and the identity points at `build.yml`, bound to the tag. The signature and certificate are now uploaded to the release (they were created and dropped before). When a release is unsigned the error says so instead of "cosign binary not found". New `CARDINAL_COSIGN_PUBKEY` points at an on-disk public key - it lives in the repository, so a compromised release host cannot forge a signature and `cosign` is not needed on the host. Signature verification stays on by default; set `CARDINAL_REQUIRE_SIGNATURE=0` for unsigned releases (the check runs before the new binary is written to disk and before the installed binary is replaced).

**v2.4.7** - Security: `cardinal exec` no longer runs the command with the daemon's credentials. The container's own profile - capability set without `SYS_ADMIN` and `MKNOD`, the container user, `no_new_privs` and the seccomp filter - is applied inside the container before the command starts, which closes the `mknod` + `mount` escape. The daemon's environment (`CARDINAL_TOKEN`, `CARDINAL_BACKUP_KEY`, `DOCKER_PASSWORD`) no longer reaches tenant containers. `POST /containers/create` rejects a conflicting host port (409) instead of stealing the DNAT rule of another container, the API rejects foreign `Origin` and `Host` headers, the registry allowlist is strict by default (`CARDINAL_REGISTRY_STRICT=0` to relax), release signatures are verified by default (`CARDINAL_REQUIRE_SIGNATURE=0` to skip), the backup key is derived with PBKDF2 over a per-archive salt, and `cardinal build` gets a fresh procfs so a RUN step cannot reach `/proc/1/root`. Behaviour change: containers started before this release need one restart before `cardinal exec` works again.

**v2.4.6** - **Behaviour change:** every container now gets a seccomp filter. `mount`, `pivot_root`, `chroot`, `bpf`, `ptrace`, `keyctl` and friends return EPERM inside the container; everything else is untouched (allow-by-default). `--cap-add` does not lift it - set `CARDINAL_SECCOMP=0` for containers that genuinely need `mount`/`chroot`. Fail-closed: if the filter cannot be installed the container refuses to start.

**v2.4.5** - Internal: the default seccomp profile is really compiled now - an `AUDIT_ARCH_*` guard, an x32 range reject on amd64 and a per-syscall deny list, with syscall numbers taken from `unix.SYS_*` in per-arch tables. The profile switched to allow-by-default because the previous KILL-by-default allow-list omitted `futex`/`epoll_*`/`statx`/`rseq` and would have killed every container. Not yet enabled in container init; `--seccomp-profile` still errors instead of pretending to work. No behaviour change in this release.

**v2.4.4** - Security: 9 stdlib CVEs (`net/http`, `net/textproto`, `crypto/tls`) closed by building against Go 1.26.9 - `go.mod` now pins `toolchain go1.26.9`, and the scheduled scan, e2e, `install.ps1` and `snapcraft.yaml` all use it. `internal/image` builds again on non-Linux (the registry allowlist was behind a `//go:build linux` tag although the code is platform-neutral).

**v2.4.3** - Disk limits no longer block container starts on hosts without loop devices (LXC/OpenVZ-style VDS): cardinal warns and runs without a quota; `CARDINAL_STRICT_DISK_LIMIT=1` keeps it fail-closed. `cardinal doctor` reports the capability.

**v2.4.2** — Diagnostics: disk-limit mount failures name the missing piece (image, mount point, loop devices) instead of a bare ENOENT.

**v2.4.1** — Fix rollup: cobra wrapper keeps `serve` bind/auth flags (tokenless spawns refused since v2.3.13 are fixed); disk-limit setup surfaces mkdir errors instead of a cryptic mount failure.

**v2.3.14** — Fix: the cobra wrapper no longer strips `--token` / `-H` from `cardinal serve`. The flag arrived empty, so `serve` with a required token refused to start, which broke spawning from wings and e2e.

**v2.3.13** — Security hardening: minimal container `/dev` (pruned to pseudo-devices, `MKNOD` out of the default capabilities), API refuses to serve without a token (loopback included), registry token-realm pinning, decompression-bomb caps on layer extraction, registry allowlist enforced on pull/push, egress DROP for `127/8` + `169.254/16`, backup-restore warning without checksum sidecar, blueprint repos https-only, cluster RPCs fail closed without token, no-echo password prompt in `login`.

**v2.3.12** — `cardinal attach`: console input is written to the log (errcheck fix in CI).

**v2.3.11** — `cardinal attach`: console input is written to the log with a `> ` prefix, so reconnects show the commands next to the responses instead of responses alone.

**v2.3.10** — `cardinal attach`: the log-tail replay starts at a line boundary (no cut lines, panel deduplication works, commands appear next to responses).

**v2.3.9** — `cardinal attach`: local echo of piped stdin lines (errcheck fix in CI).

**v2.3.8** — `cardinal attach` shows typed lines with piped input (container stdin is a pipe without echo; terminal behaviour is unchanged).

**v2.3.7** — Security hardening: serve unit with the API token is written `0600` (was world-readable), DNS/hostnames are validated before landing in `resolv.conf` and neighbours' `/etc/hosts`, port protocols are allowlisted before reaching `iptables`.

**v2.3.6** — `cardinal stats` redraws the table in place instead of scrolling (both local and remote modes).

**v2.3.5** — Stats fix: `disk_usage_bytes` now includes named volumes (servers kept in `volumes/` showed kilobytes on gigabyte data); full tree walks cached per container (60s TTL).

**v2.3.1** — Green build: test-harness fixes only (errcheck-clean stubs, race-free SSE/logs-follow tests). No runtime changes since v2.3.0.
<!-- cardinal-release:end -->

**v2.3.0** — Remote mode expansion: `exec` (captured output), `stats`, `top`, `inspect`, `events` (SSE), `start`/`stop`/`restart` and streaming `logs -f` via `cardinal --host URL [--token]`; host-port conflict warnings in `run`/`port add`.

**v2.2.0** — Read-only remote mode: `cardinal --host URL [--token]` queries a remote `cardinal serve` for `ps`, `info` and `logs --tail` (new `internal/client`, `CARDINAL_REMOTE_HOST`/`CARDINAL_TOKEN` env).

**v1.24.0** — Major security hardening: seccomp profile (blocks 30+ dangerous syscalls), AppArmor profile, device restrictions (/dev/shm, /dev/mqueue, /proc/sys, /sys read-only), network segmentation (`--isolated`), backup encryption (AES-256-GCM with `--encrypt`), audit logging for container lifecycle events, new CLI flags (`--seccomp-profile`, `--apparmor-profile`, `--isolated`, `--encrypted-backup`, `--audit-log`).

**v1.23.0** — Persistent restart supervisor with configurable delays and crash-loop protection (`--restart-max-attempts`/`--restart-window`, `restart_blocked`), per-container scheduled backups with checksum verification (`cardinal backup verify`), offline image verification (`cardinal verify`), reliable `cardinal update`, runtime hardening (zombie-exit detection, `cardinal rm` tombstones, safe OCI layer extraction, protected bind sources, `:ro`/`:rw` and tmpfs/NFS volume modes), instant startup for `--network none`/`host` containers, and the complete bilingual EN/RU documentation suite.

**v1.22.38** — Reliable `cardinal update` (5-minute download timeout, per-method errors), crash-loop protection with `--restart-max-attempts`/`--restart-window` and `restart_blocked` state, zombie-exit detection so exited detached containers are finalized and restarted on schedule, `cardinal rm` no longer races supervisor auto-restarts (tombstone marker), and instant startup for `--network none`/`host` containers (no 20s eth0 wait).

**v1.22.31** — OCI image extraction, protected bind-source validation, persistent restart policies with delays and systemd recovery, rotated cardinal logs, inspect JSON, manual and scheduled safe container backups with retention, cluster orchestration, FaaS, blueprints, services, Compose, healthchecks, startup scripts, dynamic ports, events, stats, Docker-compatible REST API, cross-architecture CI builds, read-only doctor/security diagnostics, optional HTTPS API, and complete EN/RU CLI references with practical examples.

**v1.20.0** — Dynamic port management (`cardinal port add/rm`). Russian (ru) docs.

**v1.15.0** — `pivot_root` security fix. `cardinal stop --all`. `cardinal exec -i/-t` flags. Disk limit fix.

**v1.14.0** — Disk limit support (`--disk`). Multi-arch image resolution.

**v1.13.0** — `--startup` flag, `--healthcheck-*` flags, CARDINAL_* env vars, cgroups v2 resource limits.

**v1.11.0** — Debian packaging, APT repository, release workflow.

**v1.10.0** — `cardinal stats` command (live CPU/RAM/IO/PIDs from cgroup v2).

**v1.4.7** — `cardinal attach` rewritten (Unix socket, history + live, Ctrl+C safe).

**v1.3.0** — `cardinal.toml` config, `cardinal up`/`cardinal down`.

**v1.1.0** — First stable release.

---

## Documentation

- [Contributors and contribution guide](CONTRIBUTING.md)
- [Security model and vulnerability reporting](SECURITY.md)
- [Build, CI, and versioning](docs/build.md): local checks, cross-compilation, release automation

### Installation guides

| English | Русский |
|---|---|
| [Linux (Universal)](docs/en/install-linux.md) | [Linux (Универсальная)](docs/ru/install-linux.md) |
| [Debian / Ubuntu](docs/en/install-debian.md) | [Debian / Ubuntu](docs/ru/install-debian.md) |
| [Fedora / RHEL](docs/en/install-fedora.md) | [Fedora / RHEL](docs/ru/install-fedora.md) |
| [Arch Linux](docs/en/install-arch.md) | [Arch Linux](docs/ru/install-arch.md) |
| [Alpine Linux](docs/en/install-alpine.md) | [Alpine Linux](docs/ru/install-alpine.md) |
| [NixOS](docs/en/install-nixos.md) | [NixOS](docs/ru/install-nixos.md) |
| [Gentoo / Funtoo](docs/en/install-gentoo.md) | [Gentoo / Funtoo](docs/ru/install-gentoo.md) |
| [Void Linux](docs/en/install-void.md) | [Void Linux](docs/ru/install-void.md) |
| [Snap](docs/en/install-snap.md) | [Snap](docs/ru/install-snap.md) |
| [AppImage](docs/en/install-appimage.md) | [AppImage](docs/ru/install-appimage.md) |
| [Manual Binary](docs/en/install-manual.md) | [Ручная установка](docs/ru/install-manual.md) |

### Guides

| English | Русский |
|---|---|
| [Running Guide](docs/en/running.md) | [Руководство по запуску](docs/ru/running.md) |
| [Complete CLI Reference](docs/en/commands.md) | [Полный справочник CLI](docs/ru/commands.md) |
| [Command Examples](docs/en/examples.md) | [Примеры команд](docs/ru/examples.md) |
| [Usage & Commands](docs/en/usage.md) | [Команды и использование](docs/ru/usage.md) |
| [Deploying Websites](docs/en/websites.md) | [Развёртывание сайтов](docs/ru/websites.md) |
| [Bots (Telegram, Discord)](docs/en/bots.md) | [Боты (Telegram, Discord)](docs/ru/bots.md) |
| [Compose / Deployment](docs/en/compose.md) | [Compose / Развёртывание](docs/ru/compose.md) |
| [Compose Examples (15 configs)](docs/en/compose-examples.md) | [Примеры Compose](docs/ru/compose-examples.md) |
| [Cluster Orchestration](docs/en/cluster.md) | [Кластерная оркестрация](docs/ru/cluster.md) |
| [FaaS / Serverless](docs/en/faas.md) | [FaaS / Serverless](docs/ru/faas.md) |
| [Build & Versioning](docs/build.md) | [Сборка и версионирование](docs/build.md) |

---

## cardinal-wings — container management agent

[cardinal-wings](https://github.com/animesao/cardinal-wings) is a REST API daemon for managing containers remotely. It runs as a systemd service, and frontends such as cardinal-panel use it to control containers over HTTP.

```bash
# Install (GitHub Releases; prints the URL and the API token for the panel)
curl -fsSL https://github.com/animesao/cardinal-wings/releases/latest/download/install.sh -o /tmp/install-wings.sh
sudo bash /tmp/install-wings.sh

# Start
systemctl enable --now cardinal-wings

# API (Bearer token from /etc/cardinal-wings/config.toml)
curl -H "Authorization: Bearer <api_key>" http://localhost:8080/v1/containers
```

> If GitHub is unreachable (for example `curl: (28) SSL connection timeout`), install [cardinal-wings](https://github.com/animesao/cardinal-wings) manually from its GitHub releases. The cardinal installer downloads everything only from [the official cardinal repository](https://github.com/animesao/cardinal).

---

## Uninstall

```bash
cardinal bootstrap --remove
rm /usr/local/bin/cardinal
rm -rf ~/.cardinal
```

## Contributing

The project maintainer and verified contributors are listed in [`CONTRIBUTING.md`](CONTRIBUTING.md). GitHub's contributor graph is generated from commit authors, so contributors should use their own GitHub identity when they open pull requests or submit commits.

- [animesao](https://github.com/animesao): maintainer and primary author.
- [MASHINISTPROJECT](https://github.com/MASHINISTPROJECT): installer, image pull progress bar, uninstall script fixes.
- `github-actions[bot]`: automated release and versioning workflow.
- `dependabot[bot]`: automated dependency updates.

See [CONTRIBUTING.md](CONTRIBUTING.md) for contribution rules and the process for adding new contributors with their permission.

## License

This project is released under the Apache License, Version 2.0. The full license text is in [LICENSE](LICENSE).

* License: Apache-2.0: [LICENSE](LICENSE)
* Attribution: [NOTICE](NOTICE)
* Brand policy: [TRADEMARKS.md](TRADEMARKS.md)
* Commercial model: [COMMERCIAL.md](COMMERCIAL.md)

cardinal-wings is a separate project with its own license (AGPL-3.0-or-later), see [animesao/cardinal-wings](https://github.com/animesao/cardinal-wings).

Contributor and maintainer attribution: [CONTRIBUTING.md](CONTRIBUTING.md).
