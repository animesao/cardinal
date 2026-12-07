<!-- cardinal-version:start -->
**Documentation version:** `2.5.0`
**Project release:** `v2.5.0`
<!-- cardinal-version:end -->

# Installing cardinal via Snap

## Status

Snap packages are **not** published to GitHub Releases or the Snap Store yet, so the download commands that used to be here fail. Build the snap from this repository until a store release exists.

## Build from Source

```bash
git clone https://github.com/animesao/cardinal.git
cd cardinal
snapcraft
sudo snap install --dangerous --classic ./cardinal_*.snap
```

## What You Get

- Binary at `/snap/bin/cardinal`
- Classic confinement (full system access)
- Automatic alias: `cardinal` command available globally

## Verify

```bash
cardinal version
cardinal doctor
```

## Uninstall

```bash
sudo snap remove cardinal
cardinal bootstrap --remove
sudo rm -rf ~/.cardinal
```
