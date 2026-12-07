#!/usr/bin/env bash
# Verify a release artifact against the keyless-signed checksum manifest.
# Usage: CARDINAL_RELEASE_TAG=v2.4.14 scripts/verify-release.sh ARCHIVE [ARCHIVE ...]
set -euo pipefail

TAG="${CARDINAL_RELEASE_TAG:-}"
[ -n "$TAG" ] || { echo "CARDINAL_RELEASE_TAG is required" >&2; exit 1; }
case "$TAG" in *[!0-9A-Za-z._-]*) echo "invalid release tag" >&2; exit 1;; esac
[ "$#" -ge 1 ] || { echo "usage: verify-release.sh ARCHIVE [ARCHIVE ...]" >&2; exit 1; }
command -v cosign >/dev/null 2>&1 || { echo "cosign is required to verify release signatures" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || { echo "curl is required" >&2; exit 1; }
command -v sha256sum >/dev/null 2>&1 || { echo "sha256sum is required" >&2; exit 1; }

BASE="https://github.com/animesao/cardinal/releases/download/${TAG}"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
curl -fsSL --connect-timeout 15 --max-time 120 "$BASE/SHA256SUMS.txt" -o "$WORK/SHA256SUMS.txt"
curl -fsSL --connect-timeout 15 --max-time 120 "$BASE/SHA256SUMS.txt.bundle" -o "$WORK/SHA256SUMS.txt.bundle"

IDENTITY="${CARDINAL_COSIGN_IDENTITY:-https://github.com/animesao/cardinal/.github/workflows/build.yml@refs/tags/${TAG}}"
ISSUER="${CARDINAL_COSIGN_ISSUER:-https://token.actions.githubusercontent.com}"
cosign verify-blob \
  --bundle "$WORK/SHA256SUMS.txt.bundle" \
  --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" \
  "$WORK/SHA256SUMS.txt" >/dev/null

for artifact in "$@"; do
  name="${CARDINAL_ARTIFACT_NAME:-$(basename "$artifact")}"
  expected="$(awk -v name="$name" 'NF == 2 && $2 == name { print $1 }' "$WORK/SHA256SUMS.txt")"
  case "$expected" in
    ''|*[!0-9a-fA-F]*) echo "no valid checksum entry for $name" >&2; exit 1;;
  esac
  [ "${#expected}" -eq 64 ] || { echo "invalid checksum for $name" >&2; exit 1; }
  actual="$(sha256sum "$artifact" | awk '{print $1}')"
  [ "$actual" = "$expected" ] || { echo "checksum mismatch for $name" >&2; exit 1; }
  echo "verified $name"
done
