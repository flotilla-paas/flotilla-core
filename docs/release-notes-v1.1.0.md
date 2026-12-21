# Flotilla v1.1 Release Notes

Flotilla v1.1 adds multi-VM worker execution: one control plane can place and
run services on additional Docker hosts through outbound-connecting agents.

## Highlights

- **Worker agents over mTLS**: `flotilla-agent` connects outbound to the
  control plane on TCP `9443` using a private CA and mutual TLS. No remote
  Docker API is exposed.
- **One-key enrollment**: `flotilla nodes enroll-key` produces a single-use,
  expiring key embedding the control-plane endpoint and CA. Install the agent
  with the pinned curl installer or the release `.deb`, then run
  `sudo flotilla-agent enroll <key>`.
- **Node registry and operations**: `flotilla nodes list|get|enroll-key|drain|undrain|hint|remove|ssh`,
  online/offline state, drain for new placement, non-secret SSH connection
  hints, and node removal protection while services remain.
- **Automatic placement with explicit escape hatch**: new services choose the
  least-loaded online, non-draining node automatically (workers preferred on
  ties). `node_id` / `--node` pins a service to a node; an active service can
  be moved if its current node is offline.
- **Remote lifecycle**: reconcile/rolling deploy, scale, rollback through the
  reconciled release, logs, metrics, backup/restore streams, destroy, network
  cleanup, and volume delete work through the authenticated agent channel.
- **Central ingress**: the control plane keeps public TLS/ACME and exact
  hostname routing, proxying to each worker's private local proxy.
- **Console**: advanced **Nodes** view with enrollment command, node status,
  drain/remove controls, plus an automatic/explicit placement selector in the
  new-service dialog.
- **Packaging**: release archives include `flotilla-agent` and its systemd
  unit/installers/uninstallers, and release builds publish per-architecture
  `flotilla-agent_<version>_<arch>.deb` assets alongside the archives and
  checksums.
- **Clean-host validation**: the clean Debian VM gate now installs the agent,
  enrolls a worker node, auto-places and deploys a service through worker
  ingress, destroys it, tests drain/remove refusal, removes and re-enrolls the
  worker, and uninstalls the agent.

## Upgrade from v1.0

Use the v1.1 installer with the new tag. Existing projects, environments,
services, releases, domains, volumes, backups, and secrets migrate in place;
existing services remain on the local control-plane node (`node_local`). The
v1.1 systemd unit adds `FLOTILLA_AGENT_LISTEN` and
`FLOTILLA_AGENT_ADVERTISE`; set `FLOTILLA_AGENT_ADVERTISE` to an address
workers can reach before creating enrollment keys.

## Limits and non-goals in v1.1

- Single control plane; no control-plane HA/succession yet (`0038`).
- No bundled overlay network, NAT traversal, or multi-node CNI; workers must
  share private reachability with the control plane and proxy port `18080`
  should be firewalled to the control plane.
- No automatic workload rescheduling or live volume migration; volumes remain
  local to the owning node.
- Attachments require both services on the same node.
- Git-source builds run on the control-plane node; remote builds are follow-up
  work (`0042`).
- Node certificates are valid for 365 days; certificate rotation and agent
  upgrade orchestration are follow-up work (`0039`). Re-running
  `deploy/install-agent.sh` upgrades the binary and restarts an active agent.
- Generic persistent volumes, containerized control-plane launch, preview
  environments, object storage, and teams/RBAC remain later work.
