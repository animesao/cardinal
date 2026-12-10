<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Cardinal through `nexa install`

`package.toml` is a Nexa **schema-1 package recipe** for `cardinal`.
It builds Cardinal's 2.5.1 source from a pinned Git revision with the
Nix-backed Nexa profile. It targets Linux x86_64 and aarch64. Unlike a native-manager variant,
it does not depend on apt/dnf/pacman/zypper/apk/xbps/portage having Cardinal
in their package repositories. **Nix is required** for this Nexa build path,
including on non-NixOS distributions; Nexa alone is not enough.

The recipe uses the existing repository-root `flake.nix` and its `cardinal`
package output. The pinned revision includes the 2.5.1 candidate source plus
a `flake.lock` added after the release tag; it is not the tag commit itself.
That lock pins `nixpkgs`, `flake-utils` and their dependencies. CI verifies
Nix builds on x86_64 and aarch64 and runs `nexa publish validate` and
`nexa publish build` on x86_64. A signed catalogue publication and a real
client-side `nexa install` are still required before calling it available.

## Verify before publishing

```sh
python3 contrib/nexa/check.py
# On a host with Nix and network access:
nix build 'github:animesao/cardinal/09189a45c3c8b028639803bc72c67abd7c1b2c15#cardinal'
./result/bin/cardinal version
# On a host with Nexa:
nexa publish validate contrib/nexa/package.toml
nexa publish build contrib/nexa/package.toml
```

Then submit the recipe to a **signed, configured Nexa repository** following
Nexa's package-submission and repository-index instructions. Merely keeping
this manifest in Cardinal does not make it discoverable by Nexa. The Nexa
repository must publish an index containing this manifest, and clients must
trust and sync it before install. Do not invent a root-key fingerprint:
obtain it from that repository's owner through a trusted channel.

Once the repository is published and configured, on each target system:

```sh
nexa sync <configured-repository-name>
nexa search cardinal
nexa info cardinal
nexa install cardinal --dry-run
nexa install cardinal
cardinal version
nexa verify
```

Exercise install/remove on throwaway Debian, Ubuntu, Fedora, Arch, openSUSE,
Alpine, Void, Gentoo and NixOS systems (both supported CPU architectures where
possible). `nexa install` installs a binary; running containers still requires
appropriate Linux kernel facilities and privileges. No cross-distro install
has been verified by the local structural check. Nexa's `github:` source
adapter and its catalogue-based `nexa install` are separate paths; the recipe
here is for the latter.
