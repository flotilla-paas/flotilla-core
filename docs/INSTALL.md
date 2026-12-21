# Installing, Upgrading, and Uninstalling Flotilla v1

## Supported hosts

Flotilla v1 targets Linux (`amd64`/`arm64`) with Docker Engine and nginx. The
installer does not install or configure Docker; install Docker Engine and ensure
the daemon is running first.

## Release install (recommended)

Pin an exact release tag. Never use an unpinned `main` URL:

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.1.0/deploy/install.sh | sh
```

The installer:

1. Detects Linux and `amd64`/`arm64`.
2. Downloads `flotilla_<tag>_linux_<arch>.tar.gz` and `checksums.txt` from the
   GitHub Release for that tag.
3. Verifies SHA-256 before extracting or installing anything.
4. Installs `flotillad`, `flotilla`, and `flotilla-agent` under `--prefix`
   (default `/usr/local`), Console static assets under
   `<prefix>/share/flotilla/console`, and deploy scripts/units under
   `<prefix>/share/flotilla/deploy`.
5. Optionally renders and installs `flotillad.service` (override directories
   with flags or environment variables), starts it, and waits for
   `/api/v1/health`.
6. Prints next-step guidance; the admin setup token is written on first start to
   `$FLOTILLA_ROOT/data/setup-token` (mode `0600`) and is never printed to
   persistent logs by the installer.

Flags: `--version <tag>`, `--prefix <dir>`, `--root <dir>`, `--no-systemd`,
`--no-start`, `--systemd-dir <dir>`, `--help`. `--base-url` exists only for
staging/clean-host smoke tests and must point at trusted artifacts.

Typical production environment variables:

```bash
FLOTILLA_ROOT=/var/lib/flotilla
FLOTILLA_PUBLIC_SUFFIX=example.com
FLOTILLA_PUBLIC_DOMAIN=example.com
FLOTILLA_CONSOLE_ORIGIN=https://console.example.com
FLOTILLA_CORS_ORIGINS=https://example.com,https://www.example.com,https://console.example.com
FLOTILLA_TRUSTED_PROXIES=127.0.0.1,::1
FLOTILLA_AGENT_LISTEN=0.0.0.0:9443
FLOTILLA_AGENT_ADVERTISE=192.168.1.10:9443
```

`install.sh` templates `FLOTILLA_ROOT`, `FLOTILLA_LISTEN`, `FLOTILLA_PUBLIC_SUFFIX`,
`FLOTILLA_INGRESS_MODE`, `FLOTILLA_NGINX_CONF_DIR`, `FLOTILLA_TRUSTED_PROXIES`,
`FLOTILLA_AGENT_LISTEN`, and `FLOTILLA_AGENT_ADVERTISE` into `flotillad.service`.
Add any additional variables such as `FLOTILLA_PUBLIC_DOMAIN`,
`FLOTILLA_CONSOLE_ORIGIN`, and `FLOTILLA_CORS_ORIGINS` with a systemd drop-in or
`EnvironmentFile=` after installation.

Print a pre-release/rc tag explicitly if the installer default differs:

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.1.0-rc.1/deploy/install.sh \
  | FLOTILLA_VERSION=v1.1.0-rc.1 sh
```

## Worker agents and multi-VM

The release archive includes `flotilla-agent`, `deploy/flotilla-agent.service`,
and `deploy/uninstall-agent.sh`. Set `FLOTILLA_AGENT_ADVERTISE=<control-plane
LAN address>:9443` on the control plane so enrollment keys and the agent TLS
certificate use an address workers can reach. Install the agent on a worker
with the pinned installer:

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/<tag>/deploy/install-agent.sh \
  | FLOTILLA_VERSION=<tag> sh
```

Or download the per-architecture `.deb` asset from the release and use apt:

```bash
curl -fSLO "https://github.com/flotilla-paas/flotilla-core/releases/download/<tag>/flotilla-agent_$(printf '%s' <tag> | sed 's/^v//; s/-/~/g')_amd64.deb"
sudo apt install ./flotilla-agent_*_amd64.deb
```

Create a single-use key with `flotilla nodes enroll-key`, then run
`sudo flotilla-agent enroll <key>` on the worker. Remove the agent with
`<prefix>/share/flotilla-agent/uninstall-agent.sh` (add `--purge-config` to
delete node credentials). See [`docs/V1.1-MULTI-VM.md`](./V1.1-MULTI-VM.md)
for ports, placement, and the full local-network dogfood flow.

## Console container image

Each release workflow publishes the static Console as
`ghcr.io/flotilla-paas/flotilla-console:<tag>` (static export from the same
release archive, served by nginx). The `flotilla-console` package is public, so anonymous `docker pull` works.
If a future release introduces a new GHCR package name, set visibility to
Public in GitHub package settings once; GitHub has no API for changing
organization package visibility.

## Manual download, inspect, and install

```bash
TAG=v1.1.0
ARCH=amd64 # or arm64
curl -fsSLO "https://github.com/flotilla-paas/flotilla-core/releases/download/$TAG/flotilla_${TAG}_linux_${ARCH}.tar.gz"
curl -fsSLO "https://github.com/flotilla-paas/flotilla-core/releases/download/$TAG/checksums.txt"
grep "flotilla_${TAG}_linux_${ARCH}.tar.gz" checksums.txt | sha256sum -c -
mkdir -p "/tmp/flotilla-$TAG" && tar -xzf "flotilla_${TAG}_linux_${ARCH}.tar.gz" -C "/tmp/flotilla-$TAG"
install -m 0755 "/tmp/flotilla-$TAG/flotillad" /usr/local/bin/flotillad
install -m 0755 "/tmp/flotilla-$TAG/flotilla" /usr/local/bin/flotilla
install -m 0755 "/tmp/flotilla-$TAG/flotilla-agent" /usr/local/bin/flotilla-agent
mkdir -p /usr/local/share/flotilla
cp -a "/tmp/flotilla-$TAG/console" /usr/local/share/flotilla/console
cp -a "/tmp/flotilla-$TAG/deploy" /usr/local/share/flotilla/deploy
```

Then install `deploy/flotillad.service` after replacing the placeholders
(`@BIN_DIR@`, `@STATE_ROOT@`, `@LISTEN@`, `@PUBLIC_SUFFIX@`, `@INGRESS_MODE@`,
`@NGINX_CONF_DIR@`, `@TRUSTED_PROXIES@`, `@AGENT_LISTEN@`,
`@AGENT_ADVERTISE@`).

## Upgrade

Upgrades overwrite binaries and Console/deploy assets in place and preserve the
state root (`$FLOTILLA_ROOT`), SQLite database, secrets, certificates, backups,
and setup-token files. Re-run the pinned installer for the new tag; it restarts
`flotillad` and waits for `/api/v1/health`.

```bash
curl -fsSL https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.0.1/deploy/install.sh | sh
```

### v0 -> v1 notes

- Start `flotillad` once against the existing v0 SQLite database. Migrations run
  automatically and attach existing v0 projects/services to a created
  `production` environment.
- v0 API routes are retired; clients must use `/api/v1` and the new auth
  endpoints (single admin setup/login, API tokens) plus `flotilla` CLI login.
- Configure `FLOTILLA_PUBLIC_DOMAIN`, `FLOTILLA_CONSOLE_ORIGIN`,
  `FLOTILLA_CORS_ORIGINS`, and trusted proxies; the Console gate and host-only
  cookies depend on these.
- `deploy/flotillad.service` now uses the release binary path and state root
  placeholders; re-render it with the v1 installer instead of the v0 template.
- Existing env vars remain encrypted and write-only; release snapshots are
  backfilled from the current service fields during migration.
- Custom domains/ACME, persistent database volume presets/backups, webhooks,
  and bounded logs/metrics are new v1 features.

## Uninstall

The installed uninstaller is available at
`/usr/local/share/flotilla/deploy/uninstall.sh` (and in every release
archive under `deploy/`). Worker-agent removal uses
`/usr/local/share/flotilla-agent/uninstall-agent.sh`, which preserves
`/etc/flotilla-agent` unless `--purge-config` is given. It stops and removes the systemd unit, removes the
Flotilla nginx drop-ins, binaries, Console assets, and deploy files, and
reloads nginx when the remaining config still validates. State is retained by
default:

```bash
sudo /usr/local/share/flotilla/deploy/uninstall.sh
```

Add `--purge-state` only when you intend to delete the database, encryption
key, certificates, setup token, and backups:

```bash
sudo /usr/local/share/flotilla/deploy/uninstall.sh --purge-state
```

Use `--prefix`, `--root`, `--systemd-dir`, and `--nginx-conf-dir` for custom
paths. Deployed service containers, volumes, and networks are not removed by
the uninstaller; clean those up with Docker after reviewing them.

## Clean-host release smoke

`./scripts/test-release-install.sh` stages release archives from the local
source tree, verifies checksums, runs the installer into a clean prefix, checks
binary versions and systemd template rendering, rejects tampered archives,
confirms missing-Docker guidance, verifies the uninstaller preserves state by
default, and verifies `--purge-state` removes it. It also confirms that existing
setup-token values are never printed or modified. Docker does not need to be
running for this smoke test; it provides a stub `docker` binary to exercise the
installer check. The real systemd VM lifecycle is covered by
`./scripts/test-harness.sh clean-host`, which boots a disposable Debian 12 VM
from a pinned cloud image and runs install, start, restart, upgrade,
uninstall, state purge, and installer-driven v0 SQLite migration through the
real systemd unit and nginx.
