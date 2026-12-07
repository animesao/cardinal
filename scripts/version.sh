#!/bin/sh
# Print the version string embedded in the cardinal binary
# (-X cardinal/cmd.version=...).
#
# Usage: sh scripts/version.sh [GIT_REF]
#   GIT_REF defaults to $GITHUB_REF in CI, else the checked-out branch.
#
# Rules (install.sh and install.ps1 implement the same rules):
#   refs/tags/vX.Y.Z    -> vX.Y.Z               release build (the tag)
#   refs/heads/develop  -> vVERSION-dev+SHA7    development build
#   any other ref      -> vVERSION+SHA7         other branch build
#
# VERSION is the root VERSION file. SHA7 is the short commit hash; it is
# omitted when git is not available, which keeps source tarball builds working.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
base=$(tr -d '[:space:]' < "$ROOT/VERSION")
case "$base" in
  ''|*[!0-9A-Za-z.+~_-]*)
    echo "Invalid VERSION value: $base" >&2
    exit 1
    ;;
esac

ref="${1:-${GITHUB_REF:-}}"
sha=""
if command -v git >/dev/null 2>&1 && git -C "$ROOT" rev-parse --verify -q HEAD >/dev/null 2>&1; then
  sha=$(git -C "$ROOT" rev-parse --short=7 HEAD)
  if [ -z "$ref" ]; then
    ref="refs/heads/$(git -C "$ROOT" rev-parse --abbrev-ref HEAD)"
  fi
fi

case "$ref" in
  refs/tags/v*)
    printf '%s\n' "${ref#refs/tags/}"
    exit 0
    ;;
esac

branch="${ref#refs/heads/}"
out="v$base"
if [ "$branch" = "develop" ]; then
  out="$out-dev"
fi
if [ -n "$sha" ]; then
  out="$out+$sha"
fi
printf '%s\n' "$out"
