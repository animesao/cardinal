#!/usr/bin/env bash
# ============================================================
# cardinal — Universal Installer
#
# Installs cardinal (container runtime) + bootstrap (supervisor)
# in one shot. Works on any Linux distribution with systemd.
#
# cardinal-wings (node manager) is a separate project with its own
# installer — it is NOT installed by this script.
#
# Hosted on GitHub. Usage:
#   curl -fsSL https://raw.githubusercontent.com/animesao/cardinal/main/install.sh | sudo bash
#   curl -fsSL .../install.sh | sudo CARDINAL_CHANNEL=dev bash
#
# Channels (CARDINAL_CHANNEL=stable|dev, asked interactively when unset):
#   stable  latest signed release from main (default)
#   dev     develop branch, built from source with a pinned Go toolchain.
#           Not signed; updated more often; may contain unreleased changes.
#           Optional CARDINAL_SOURCE_COMMIT=<40-hex> pins a develop commit.
#
# Everything (version detection, binaries, checksums) is downloaded
# exclusively from the official GitHub repository.
# ============================================================
set -euo pipefail

# ---- colours / logging ----
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; NC='\033[0m'
log()  { echo -e "${GREEN}[+]${NC} $1"; }
warn() { echo -e "${YELLOW}[!]${NC} $1"; }
err()  { echo -e "${RED}[x]${NC} $1" >&2; exit 1; }
info() { echo -e "${CYAN}[i]${NC} $1"; }

if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
  err "Must run as root: sudo bash install.sh"
fi

# ---- env / defaults ----
CARDINAL_BIN="/usr/local/bin/cardinal"
REPO="animesao/cardinal"

# ---- robust download: retries, hard timeouts, IPv4 fallback ----
download() {
  local url="$1" dest="$2"
  local tmp="${dest}.tmp.$$"
  local try

  for try in 1 2 3; do
    rm -f "$tmp"

    if curl -fsSL --retry 2 --connect-timeout 15 --max-time 300 "$url" -o "$tmp" \
      || curl -4 -fsSL --retry 2 --connect-timeout 15 --max-time 300 "$url" -o "$tmp"; then
      if [[ -s "$tmp" ]]; then
        mv -f "$tmp" "$dest"
        return 0
      fi
      warn "Downloaded empty file from $url"
      rm -f "$tmp"
    else
      warn "Download attempt ${try}/3 failed for $url"
      rm -f "$tmp"
    fi

    sleep 2
  done

  echo "error: failed to download $url after 3 attempts" >&2
  return 1
}


# Verify the keyless-signed manifest before trusting any artifact digest.
verify_release_artifact() {
  local artifact="$1" base="$2" tag="$3" name expected actual
  command -v cosign >/dev/null 2>&1 || { err "cosign is required to verify release signatures"; }
  name="$(basename "$artifact")"
  curl -fsSL --connect-timeout 15 --max-time 120 "$base/SHA256SUMS.txt" -o "$TMP_SUMS" || err "download checksum manifest failed"
  curl -fsSL --connect-timeout 15 --max-time 120 "$base/SHA256SUMS.txt.bundle" -o "$TMP_SUMS.bundle" || err "download signature bundle failed"
  cosign verify-blob --bundle "$TMP_SUMS.bundle" \
    --certificate-identity "https://github.com/animesao/cardinal/.github/workflows/build.yml@refs/tags/$tag" \
    --certificate-oidc-issuer "https://token.actions.githubusercontent.com" "$TMP_SUMS" >/dev/null \
    || err "release manifest signature verification failed"
  expected="$(awk -v name="$name" 'NF == 2 && $2 == name { print $1 }' "$TMP_SUMS")"
  case "$expected" in ''|*[!0-9a-fA-F]*) err "no valid checksum entry for $name";; esac
  [ "${#expected}" -eq 64 ] || err "invalid checksum for $name"
  actual="$(sha256sum "$artifact" | awk '{print $1}')"
  [ "$actual" = "$expected" ] || err "checksum mismatch for $name"
}

# ---- OS / arch detection ----
[[ -f /etc/os-release ]] || err "Cannot detect OS — /etc/os-release not found"
# shellcheck disable=SC1091
. /etc/os-release
log "OS: ${PRETTY_NAME:-${ID:-unknown} ${VERSION_ID:-}}"

ARCH="amd64"
case "$(uname -m)" in
  x86_64)  ARCH="amd64" ;;
  aarch64) ARCH="arm64" ;;
  armv7l)  ARCH="armv6" ;;
  *)       warn "Unknown arch $(uname -m), defaulting to amd64" ;;
esac
info "Architecture: $ARCH"

# ---- package manager detection ----
PKG_MGR=""
PKG_INSTALL=""
PKG_DEPS=""
SERVICE_RELOAD=""

case "${ID:-}" in
  ubuntu|debian|linuxmint|pop|elementary|zorin|kali|raspbian)
    PKG_MGR="apt"
    PKG_INSTALL="apt-get install -y -qq"
    PKG_DEPS="curl tar gzip sudo ufw util-linux iproute2 iptables procps git ca-certificates"
    SERVICE_RELOAD="systemctl daemon-reload"
    ;;
  arch|manjaro|endeavouros|garuda|arco|athena)
    PKG_MGR="pacman"
    PKG_INSTALL="pacman -S --noconfirm --needed"
    PKG_DEPS="curl tar gzip sudo iptables-nft procps-ng iproute2 git ca-certificates"
    SERVICE_RELOAD="systemctl daemon-reload"
    ;;
  fedora|rhel|centos|rocky|alma|nobara|rawhide)
    PKG_MGR="dnf"
    PKG_INSTALL="dnf install -y -q"
    PKG_DEPS="curl tar gzip sudo iptables procps-ng iproute git ca-certificates"
    SERVICE_RELOAD="systemctl daemon-reload"
    if ! command -v dnf >/dev/null 2>&1 && command -v yum >/dev/null 2>&1; then
      PKG_MGR="yum"
      PKG_INSTALL="yum install -y -q"
    fi
    ;;
  opensuse*|sles|opensuse-tumbleweed)
    PKG_MGR="zypper"
    PKG_INSTALL="zypper install -y -n"
    PKG_DEPS="curl tar gzip sudo iptables procps iproute2 git ca-certificates"
    SERVICE_RELOAD="systemctl daemon-reload"
    ;;
  alpine)
    PKG_MGR="apk"
    PKG_INSTALL="apk add --no-cache"
    PKG_DEPS="curl tar gzip sudo iptables procps iproute2 git ca-certificates"
    SERVICE_RELOAD=""
    ;;
  *)
    warn "Unknown distro: ${ID:-unknown}. Will try to install binary only."
    PKG_MGR="manual"
    ;;
esac

[[ "$PKG_MGR" != "manual" ]] && info "Package manager: $PKG_MGR"

# ---- install dependencies ----
if [[ -n "${PKG_DEPS:-}" ]]; then
  log "Installing dependencies..."
  case "$PKG_MGR" in
    apt)    apt-get update -qq ;;
    pacman) pacman -Sy --noconfirm --needed 2>/dev/null || true ;;
  esac
  # shellcheck disable=SC2086
  $PKG_INSTALL $PKG_DEPS 2>/dev/null || warn "Some dependencies may be missing"
fi

# ============================================================
# resolve_latest_tag — определение последней версии без GitHub API
# ============================================================
# Порядок:
#   1) переменная окружения CARDINAL_VERSION
#   2) git ls-remote --tags     (не использует API, нет rate limit)
#   3) HTML-редирект releases/latest  (не использует API)
#   4) GitHub API /releases/latest    (fallback, rate limit 60/час)
resolve_latest_tag() {
  local repo="$1"
  local tag=""

  # 1. явное указание версии
  if [[ -n "${CARDINAL_VERSION:-}" ]]; then
    echo "${CARDINAL_VERSION}"
    return 0
  fi

  # 2. git ls-remote --tags
  if command -v git >/dev/null 2>&1; then
    tag="$(git ls-remote --tags --refs "https://github.com/${repo}.git" 2>/dev/null \
      | awk -F/ '{print $NF}' \
      | grep -E '^v?[0-9]+\.[0-9]+\.[0-9]+$' \
      | sort -V \
      | tail -1 || true)"
    if [[ -n "$tag" ]]; then
      echo "$tag"
      return 0
    fi
  fi

  # 3. HTML-редирект /releases/latest → /releases/tag/<tag>
  tag="$(curl -sI -o /dev/null -w '%{redirect_url}\n' \
    --connect-timeout 12 --max-time 25 \
    "https://github.com/${repo}/releases/latest" 2>/dev/null \
    | sed -n 's|.*/tag/||p' | head -1 || true)"
  if [[ -n "$tag" ]]; then
    echo "$tag"
    return 0
  fi

  # 4. GitHub API /releases/latest (с User-Agent — иначе 403)
  tag="$(curl -fsSL \
    -H 'User-Agent: cardinal-installer' \
    -H 'Accept: application/vnd.github+json' \
    --connect-timeout 12 --max-time 25 \
    "https://api.github.com/repos/${repo}/releases/latest" 2>/dev/null \
    | grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' \
    | head -1 | cut -d'"' -f4 || true)"
  if [[ -n "$tag" ]]; then
    echo "$tag"
    return 0
  fi

  return 1
}

# ============================================================
# Channel selection
# ============================================================
choose_channel() {
  if [[ -z "${CARDINAL_CHANNEL:-}" ]]; then
    if { : </dev/tty; } 2>/dev/null; then
      echo ""
      echo "Update channel:"
      echo "  1) stable - signed release from the main branch (recommended)"
      echo "  2) dev    - develop branch built from source; updated more often, may be unstable"
      local ans=""
      read -r -p "Choose 1 or 2 [1]: " ans </dev/tty || ans=""
      case "$ans" in
        ""|1|stable) CARDINAL_CHANNEL="stable" ;;
        2|dev)       CARDINAL_CHANNEL="dev" ;;
        *)           err "Unknown choice: '$ans' (enter 1 or 2)" ;;
      esac
    else
      CARDINAL_CHANNEL="stable"
    fi
  fi
  case "$CARDINAL_CHANNEL" in
    stable|dev) ;;
    *) err "CARDINAL_CHANNEL must be 'stable' or 'dev' (got '${CARDINAL_CHANNEL}')" ;;
  esac
}

# ============================================================
# Dev channel: build the develop branch from source
# ============================================================
# Go toolchain used for the dev build. The archive checksums come from the
# official go.dev download listing for this exact version.
GO_TOOLCHAIN_VERSION="1.26.11"

go_archive_sha256() {
  case "$1" in
    amd64) echo "9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec" ;;
    arm64) echo "6c2f29b458b5add0835f18b776f69c8881a6d88428f1484a6da55755e620757e" ;;
    *)     return 1 ;;
  esac
}

dev_go_arch() {
  case "$ARCH" in
    amd64|arm64) echo "$ARCH" ;;
    *) err "The dev channel supports amd64 and arm64 (this host: $(uname -m))." ;;
  esac
}

# Use the system Go when it is new enough; otherwise install the pinned
# toolchain under /opt/cardinal-go. Puts it first in PATH for this run.
ensure_go() {
  local have="" tgz sha
  if command -v go >/dev/null 2>&1; then
    have="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
  fi
  if [[ -n "$have" ]] && \
     [[ "$(printf '%s\n%s\n' "$GO_TOOLCHAIN_VERSION" "$have" | sort -V | head -1)" == "$GO_TOOLCHAIN_VERSION" ]]; then
    return 0
  fi

  sha="$(go_archive_sha256 "$GO_GOARCH")" || err "No pinned Go toolchain for ${GO_GOARCH}."
  tgz="$TMP_DIR/go.tar.gz"
  log "Installing Go ${GO_TOOLCHAIN_VERSION} for the dev build..."
  download "https://go.dev/dl/go${GO_TOOLCHAIN_VERSION}.linux-${GO_GOARCH}.tar.gz" "$tgz" \
    || err "Go download failed"
  echo "${sha}  ${tgz}" | sha256sum -c --quiet - || err "Go archive checksum mismatch; refusing to install it"
  rm -rf "$TMP_DIR/go"
  tar -xzf "$tgz" -C "$TMP_DIR"
  rm -rf /opt/cardinal-go
  mv "$TMP_DIR/go" /opt/cardinal-go
  export PATH="/opt/cardinal-go/bin:$PATH"
  log "Go: $(go version)"
}

build_dev_cardinal() {
  local src="$TMP_DIR/src" commit ver
  GO_GOARCH="$(dev_go_arch)"

  log "Cloning the develop branch..."
  git clone --quiet --depth 1 --branch develop "https://github.com/${REPO}.git" "$src" \
    || err "git clone of the develop branch failed"
  commit="$(git -C "$src" rev-parse HEAD)"
  if [[ -n "${CARDINAL_SOURCE_COMMIT:-}" ]]; then
    [[ "$commit" == "$CARDINAL_SOURCE_COMMIT" ]] \
      || err "Source commit mismatch: expected ${CARDINAL_SOURCE_COMMIT}, got ${commit}"
  else
    warn "develop is not pinned; building ${commit:0:12}. Set CARDINAL_SOURCE_COMMIT=<40-hex> to pin."
  fi
  # Same rule as scripts/version.sh: vVERSION-dev+SHA7 for develop.
  ver="v$(tr -d '[:space:]' < "$src/VERSION")-dev+${commit:0:7}"

  ensure_go
  log "Building cardinal ${ver} (${GO_GOARCH})..."
  (
    cd "$src"
    CGO_ENABLED=0 GOOS=linux GOARCH="$GO_GOARCH" GOTOOLCHAIN=local \
      go build -trimpath -ldflags "-s -w -buildid= -X cardinal/cmd.version=${ver}" -o "$TMP_DIR/cardinal" .
  ) || err "cardinal build failed"
  install -m 0755 "$TMP_DIR/cardinal" "$CARDINAL_BIN"
}

install_release_cardinal() {
  local archive_name
  LATEST_TAG="$(resolve_latest_tag "$REPO" || true)"
  if [[ -z "$LATEST_TAG" ]]; then
    err "Не удалось определить последнюю версию cardinal.
Проверьте доступ к GitHub или укажите версию вручную:
  CARDINAL_VERSION=v2.1.0 sudo -E bash install.sh"
  fi
  log "Latest release: ${LATEST_TAG}"

  TMP_ARCHIVE="$TMP_DIR/cardinal-archive.tar.gz"
  TMP_SUMS="$TMP_DIR/cardinal-checksums.txt"
  archive_name="cardinal_${LATEST_TAG#v}_linux_${ARCH}.tar.gz"

  log "Downloading cardinal ${LATEST_TAG} (${ARCH})..."
  download "https://github.com/${REPO}/releases/download/${LATEST_TAG}/${archive_name}" "$TMP_ARCHIVE" \
    || err "Download failed: ${archive_name}"

  # Authenticity is mandatory: the manifest's keyless signature is checked
  # before any archive digest is trusted. Install cosign from a trusted source
  # (for example the pinned sigstore/cosign-installer action) before running.
  verify_release_artifact "$TMP_ARCHIVE" "https://github.com/${REPO}/releases/download/${LATEST_TAG}" "$LATEST_TAG"

  # Extract (archive contains binary named 'cardinal')
  tar -xzf "$TMP_ARCHIVE" -C "$TMP_DIR" cardinal
  install -m 0755 "$TMP_DIR/cardinal" "$CARDINAL_BIN"
}

# ============================================================
# PART 1: cardinal binary
# ============================================================
log "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
log "  Installing cardinal (container runtime)"
log "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

choose_channel
log "Channel: ${CARDINAL_CHANNEL}"

TMP_DIR="$(mktemp -d -t cardinal-install.XXXXXX)"
trap 'rm -rf "$TMP_DIR"' EXIT

if [[ "$CARDINAL_CHANNEL" == "dev" ]]; then
  warn "dev channel: building the develop branch from source. It is not covered by a release signature and may contain unreleased changes."
  build_dev_cardinal
else
  install_release_cardinal
fi

# Verify; never silently substitute a moving source branch for a release.
if ! "$CARDINAL_BIN" --version >/dev/null 2>&1; then
  err "Binary failed to run. Use a compatible release, or use the dev channel with a pinned CARDINAL_SOURCE_COMMIT."
fi

log "cardinal installed: $("$CARDINAL_BIN" --version 2>/dev/null || echo 'ok')"

# ============================================================
# PART 2: systemd setup
# ============================================================
log "Installing systemd services..."

# IP forwarding (bridge networking)
if [[ -f /proc/sys/net/ipv4/ip_forward ]]; then
  echo 1 > /proc/sys/net/ipv4/ip_forward
  if ! grep -q "^net.ipv4.ip_forward=1" /etc/sysctl.conf 2>/dev/null; then
    echo "net.ipv4.ip_forward=1" >> /etc/sysctl.conf
  fi
fi

# Bootstrap (cardinal supervisor)
if [[ -d /run/systemd/system ]]; then
  "$CARDINAL_BIN" bootstrap --install 2>/dev/null || warn "bootstrap --install failed (continuing)"
fi

if [[ -n "${SERVICE_RELOAD:-}" ]]; then
  $SERVICE_RELOAD 2>/dev/null || true
fi

# ============================================================
# PART 3: firewall (keep SSH reachable)
# ============================================================
ssh_port() {
  local p
  p="$(grep -Ei '^[[:space:]]*Port[[:space:]]+[0-9]+' /etc/ssh/sshd_config 2>/dev/null \
       | tail -1 | awk '{print $2}')"
  echo "${p:-22}"
}

if command -v ufw >/dev/null 2>&1; then
  sshp="$(ssh_port)"
  echo "==> opening firewall port: SSH :${sshp}"
  ufw allow "${sshp}/tcp" 2>/dev/null || true
  ufw --force enable 2>/dev/null || true
elif command -v firewall-cmd >/dev/null 2>&1; then
  systemctl enable --now firewalld >/dev/null 2>&1 || true
  firewall-cmd --permanent --add-service=ssh 2>/dev/null || true
  firewall-cmd --reload 2>/dev/null || true
elif command -v iptables >/dev/null 2>&1; then
  sshp="$(ssh_port)"
  iptables -A INPUT -p tcp --dport "${sshp}" -j ACCEPT 2>/dev/null || true
fi

# ============================================================
# DONE
# ============================================================
echo ""
log "════════════════════════════════════════════════════════════"
log "  cardinal installed successfully!"
log "════════════════════════════════════════════════════════════"
log ""
log "  cardinal: $("$CARDINAL_BIN" --version 2>/dev/null || echo 'installed')"
log ""
log "  Quick start:"
log "    cardinal pull alpine"
log "    cardinal run --rm alpine echo hello"
log "    cardinal --help"
log ""