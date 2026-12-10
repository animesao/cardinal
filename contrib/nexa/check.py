#!/usr/bin/env python3
"""Check Nexa's install manifest against the pinned Cardinal release."""
import pathlib
import re
import tomllib

root = pathlib.Path(__file__).resolve().parents[2]
m = tomllib.loads((root / "contrib/nexa/package.toml").read_text())
version = (root / "VERSION").read_text().strip()
assert m["schema"] == 1
assert m["package"]["id"] == "cardinal"
# Nexa's PackageId does not accept dots (older submission docs suggest otherwise).
assert re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", m["package"]["id"])
assert m["package"]["version"] == version, "Nexa package version is stale"
assert m["compatibility"]["systems"] == ["x86_64-linux", "aarch64-linux"]
assert m["build"]["backend"] == "nix"
assert m["build"]["attribute"] == "cardinal"
assert re.fullmatch(r"github:animesao/cardinal/[0-9a-f]{40}", m["build"]["flake"])
assert (root / "flake.nix").exists()
print(f"Nexa manifest: {m['package']['id']} {version}; pinned flake {m['build']['flake']}")
print("Structural checks only: Nix build, Nexa validation and catalogue publication remain necessary.")
