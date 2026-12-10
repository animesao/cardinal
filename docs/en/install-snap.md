<!-- cardinal-version:start -->
**Documentation version:** `2.5.1`
**Project release:** `v2.5.1`
<!-- cardinal-version:end -->

# Installing cardinal via Snap

## Status

Snap packages are **not** published to GitHub Releases or the Snap Store yet, so the download commands that used to be here fail. Build the snap from this repository until a store release exists.

## Build from Source

```bash
git clone https://github.com/animesao/cardinal.git
cd cardinal
snapcraft
sudo snap install --dangerous --classic ./cardinal-cli_*.snap
```

## What You Get

- Binary at `/snap/bin/cardinal-cli`
- Classic confinement (full system access)

## Verify

```bash
cardinal-cli version
cardinal-cli doctor
```

## Uninstall

```bash
sudo snap remove cardinal-cli
cardinal-cli bootstrap --remove
sudo rm -rf ~/.cardinal
```
