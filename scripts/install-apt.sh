#!/bin/sh
# Install cardinal .deb from GitHub Releases
# Usage: curl -sSL https://raw.githubusercontent.com/animesao/cardinal/main/scripts/install-apt.sh | sudo bash
set -eu

BOLD=$(tput bold 2>/dev/null || echo "")
RESET=$(tput sgr0 2>/dev/null || echo "")
GREEN=$(tput setaf 2 2>/dev/null || echo "")

info() { echo "${BOLD}${GREEN}[cardinal]${RESET} $*"; }
warn() { echo "${BOLD}[cardinal] WARN:${RESET} $*" >&2; }
err()  { echo "${BOLD}[cardinal] ERROR:${RESET} $*" >&2; exit 1; }

[ "$(id -u)" = "0" ] || err "must be run as root (or with sudo)"

command -v curl     >/dev/null 2>&1 || err "curl not found"
command -v dpkg     >/dev/null 2>&1 || err "dpkg not found"
command -v apt-get  >/dev/null 2>&1 || err "apt-get not found"

ARCH="$(dpkg --print-architecture 2>/dev/null || echo amd64)"
case "$ARCH" in
    amd64|arm64|armhf|i386) ;;
    *) err "unsupported architecture: $ARCH" ;;
esac


# Verify the keyless-signed manifest before trusting any artifact digest.
verify_release_artifact() {
  artifact="$1"; base="$2"; tag="$3"
  command -v cosign >/dev/null 2>&1 || { err "cosign is required to verify release signatures"; }
  name="$(basename "$artifact")"
  curl -fsSL --connect-timeout 15 --max-time 120 "$base/SHA256SUMS.txt" -o "$WORKDIR/SHA256SUMS.txt" || { echo "download checksum manifest failed" >&2; exit 1; }
  curl -fsSL --connect-timeout 15 --max-time 120 "$base/SHA256SUMS.txt.bundle" -o "$WORKDIR/SHA256SUMS.txt.bundle" || { echo "download signature bundle failed" >&2; exit 1; }
  cosign verify-blob --bundle "$WORKDIR/SHA256SUMS.txt.bundle" \
    --certificate-identity "https://github.com/animesao/cardinal/.github/workflows/build.yml@refs/tags/$tag" \
    --certificate-oidc-issuer "https://token.actions.githubusercontent.com" "$WORKDIR/SHA256SUMS.txt" >/dev/null \
    || { echo "release manifest signature verification failed" >&2; exit 1; }
  expected="$(awk -v name="$name" 'NF == 2 && $2 == name { print $1 }' "$WORKDIR/SHA256SUMS.txt")"
  case "$expected" in ''|*[!0-9a-fA-F]*) err "no valid checksum entry for $name";; esac
  [ "${#expected}" -eq 64 ] || { echo "invalid checksum for $name" >&2; exit 1; }
  actual="$(sha256sum "$artifact" | awk '{print $1}')"
  [ "$actual" = "$expected" ] || { echo "checksum mismatch for $name" >&2; exit 1; }
}

# --- detect latest tag ------------------------------------------------------
info "Detecting latest version..."
RAW_TAG=$(curl -fsSL --connect-timeout 10 --max-time 60 \
        https://api.github.com/repos/animesao/cardinal/releases/latest 2>/dev/null \
    | sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)

[ -n "${RAW_TAG:-}" ] || err "could not determine latest release tag from GitHub"

case "$RAW_TAG" in
    *[!0-9A-Za-z._-]*) err "suspicious tag from GitHub: $RAW_TAG" ;;
esac

TAG="$RAW_TAG"
LATEST="${RAW_TAG#v}"

info "Latest version: $LATEST (tag $TAG)"

# --- download ---------------------------------------------------------------
DEB_FILE="cardinal_${LATEST}_${ARCH}.deb"
BASE_URL="https://github.com/animesao/cardinal/releases/download/${TAG}"

WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT INT TERM
cd "$WORKDIR"

info "Downloading $DEB_FILE..."
curl -fsSL --connect-timeout 10 --max-time 300 \
    -o cardinal.deb "${BASE_URL}/${DEB_FILE}" \
    || err "failed to download ${BASE_URL}/${DEB_FILE}"

# sanity: is it really a .deb?
if ! head -c4 cardinal.deb | grep -q '!<arch>'; then
    err "downloaded file is not a .deb archive"
fi

# --- signature and SHA256 verification (mandatory) -------------------------
verify_release_artifact cardinal.deb "$BASE_URL" "$TAG"

# --- install ----------------------------------------------------------------
info "Installing..."
if ! dpkg -i cardinal.deb; then
    warn "dpkg reported errors; resolving dependencies with apt-get -f"
    apt-get install -f -y -qq
fi

dpkg -s cardinal >/dev/null 2>&1 \
    || err "cardinal is not installed after dpkg/apt"

info "cardinal v$LATEST installed"
