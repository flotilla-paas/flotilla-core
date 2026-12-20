# Containerized control-plane launch

Status: target v1.2 candidate; deferred from v1.1 to keep the multi-VM
milestone focused.

## Idea

Let users launch Flotilla itself in a Docker container from a published image,
in addition to the current host-install script and systemd unit. The goal is a
small, supported way to try or run the control plane with a mounted state
volume and a documented provider/socket arrangement.

## Why it might earn its place

- Lowers the first-run barrier for self-hosters who already run Docker.
- Fits homelab and small-server workflows where a Compose stack is the normal
  deployment unit.
- Gives a disposable local/demo path without modifying host systemd or nginx
  packages.
- Creates one packaging target shared by the systemd installer and the test
  harness instead of duplicating configuration logic.

## Supported-deployment questions to settle

- **Control-plane process:** one `flotillad` container with its data root on a
  named or bind-mounted volume, or a Compose stack with separate web/router
  and control-plane services.
- **Docker access:** mount `/var/run/docker.sock`, use a restricted socket
  proxy, or document a Docker-in-Docker/separate-engine path. Mounting the
  host socket is privileged by nature and must be documented plainly.
- **Router and ports:** nginx currently runs on the host. A container launch
  needs either a bundled reverse proxy, a documented host-nginx arrangement,
  or an explicit external-proxy mode with the same system routes.
- **State and secrets:** SQLite, encryption key, setup token, certificates,
  backup archives, and generated nginx/ACME state must all live on persistent
  storage and keep their restrictive permissions across container restarts.
- **Networking and hostnames:** managed hostnames, custom domains, ACME
  HTTP-01 challenge serving, and container-to-container routing must work from
  inside the control-plane container or be explicitly delegated.
- **TLS:** document local `.test` CA mode, ACME public mode, and an external
  TLS terminator mode without silently falling back to insecure defaults.
- **Upgrades and backup:** pull a pinned image tag/digest, preserve the state
  volume, and document rollback/backup behavior.

## Non-goals

- Production HA or multi-node scheduling.
- A managed Kubernetes distribution.
- Replacing the systemd installer for bare-metal hosts.
- Storing operator SSH keys or adding a browser terminal.

## Acceptance

- A documented `docker run` or Compose launch path with a pinned image digest.
- A smoke test that boots the container against a fresh state volume, completes
  setup through the API host, deploys one service, and survives a container
  restart with state preserved.
- Shared configuration logic with the host installer; no divergent second set
  of nginx/system-route templates.
- Clear documentation of Docker-socket privilege, port publishing, TLS modes,
  and persistent-volume requirements.
