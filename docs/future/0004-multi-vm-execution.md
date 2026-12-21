# 0004 — Multi-VM execution with worker agents

Status: v1.1 implementation in progress; see [`docs/V1.1-MULTI-VM.md`](../V1.1-MULTI-VM.md). First
intended personal deployment target. Not part of v1.0.

## Context

v1.0 is intentionally single-VM: one control plane, local Docker backend,
local nginx ingress, local SQLite, local volumes, and bounded local
observability. A common self-hosted setup is a hodge-podge of existing
machines, and users may want one Flotilla control plane to deploy services
across more than one VM without adopting a full Kubernetes platform.

Multi-VM execution is a real architecture milestone, not a small extension of
the Docker backend. It should be scoped after v1.0 proves the Console/CLI,
operations, release, storage, and ingress seams. The first intended personal
run is a Proxmox host with a few VMs; v1.0 dogfooding remains engineering
verification on a development machine.

## Idea

Run one authoritative Flotilla control plane on a primary VM and register
worker VMs that run a lightweight Flotilla agent. The agent connects outbound
over mTLS, drives local Docker, and reports capacity and health. Services are
placed on machines explicitly at first, while Service remains the primary unit
of thought in the Console, CLI, and API.

## Node registry, enrollment, and access information

Multi-VM needs an explicit machine record; v1.0 deliberately has no node
registry or fleet screen because there is only one host.

- A node joins with a one-time enrollment key, not by scanning the network.
  The UX should be as simple as Defined Networking's Nebula flow: install via
  curl one-liner or apt package, then run
  `flotilla-agent enroll <enrollment-key>` (one token, no hand-edited
  certificate/config files). The key carries or resolves the control-plane
  endpoint; the agent obtains and rotates its mTLS identity automatically.
  Enrollment must support token expiry, single use, revocation, node
  decommission/drain, and re-enrollment. Certificate rotation and agent
  upgrade orchestration are follow-up work (`0039`) after the first v1.1 RC;
  v1.1 node certificates are valid for 365 days.
- The outbound mTLS agent reports non-secret machine facts: hostname/addresses,
  OS/architecture, container runtime versions, resource capacity, labels,
  agent version, last seen, and health. The control plane owns the node record;
  machine-specific facts stay out of portable service intent.
- `flotilla nodes` and an advanced/system Console view list nodes, status,
  labels, placement, agent version, and offered services. Nodes are not the
  primary navigation or default vocabulary; Service remains the unit of
  thought.
- Node detail includes a copyable join/upgrade command. An operator may record
  a non-secret connection hint (`user@host[:port]`) separate from the agent's
  reported addresses; the Console renders a copyable `ssh` command and CLI
  `flotilla ssh <node>` can execute the local SSH client with that hint.
  Flotilla must not store SSH private keys, proxy sessions, or require a
  browser terminal. Break-glass remains direct SSH or the provider console;
  audited privileged access can be delegated to an external bastion such as
  BastionOS.
- A true node web/serial console (LISH-style) is explicitly not part of this
  milestone. Provider console links are at most a deep link convenience.

## Narrow candidate / scope boundary

- Single control plane VM with SQLite; no HA control plane, succession, or
  consensus layer (deferred to `0009`).
- Worker VMs run a small outbound-connecting agent over mTLS.
- Agent owns local container reconciliation using the existing Backend seam.
- Automatic placement is the default: adding a service to the cluster lets
  Flotilla choose an eligible node (and keep replicas on a node initially).
  Explicit placement is an optional constraint/escape hatch when an operator
  wants a service on a specific node. In v1.1 git-source builds remain on the
  control-plane node until remote build/transfer exists.
- Node registry, enrollment/revocation, machine facts, node listing, and
  copyable connection hints are required for this milestone; v1.0 keeps the
  single-host surface free of fake node controls.
- Persistent volumes stay local to the owning machine. Backups remain local
  and manual; restore can target the same or an explicitly chosen machine.
- No live migration or automatic rescheduling of stateful workloads.
- Shared ingress/routing and cross-machine attachments need a deliberate
  private-network approach (for example WireGuard/Tailscale) rather than a new
  overlay network built into Flotilla.
- First validation target is a Proxmox host plus a few VMs on the existing
  private network; Proxmox is the concrete first environment, not a hard
  product dependency.
- Single-VM remains the default deployment mode and must not gain mandatory
  machine/agent concepts. Multi-node users should not be forced to name machines
  for ordinary services; explicit placement is available when needed.
- Console/CLI expose placement and nodes as an advanced capability without
  turning machines or fleet health into the primary navigation or default
  vocabulary. No browser terminal or stored SSH keys.

## What this should not become

Do not build a general cluster orchestrator: no HA control plane, distributed
scheduler/load balancing, autoscaling, multi-node overlay networking/CNI,
automatic live migration of stateful volumes, or a Kubernetes dashboard. K3s
is not a prerequisite for the first multi-VM milestone; `K3sBackend` remains a
later backend option behind the same execution seam.

## Open questions

- Agent protocol over mTLS vs remote Docker API: security, reconnection, and
  operation ownership after agent/control-plane crashes.
- Node enrollment lifecycle: token expiry/revocation, node drain/decommission,
  re-enrollment, agent upgrade, and how node facts/connection hints are
  reported versus operator-supplied.
- Connection hint safety: where hints are stored, which users can see them,
  multiple address candidates/NAT paths, and how CLI/Console make clear that
  SSH credentials stay with the operator/provider, not Flotilla.
- Ingress model: shared edge gateway with private connectivity vs per-worker
  ingress and DNS; how ACME HTTP-01 challenges route to the right machine.
- Secret distribution to agents and ensuring plaintext secrets are not persisted
  outside the control plane or leaked in logs.
- Automatic placement policy and explicit placement constraints; how machine
  loss is surfaced and handled without automatic stateful rescheduling.
- Backup/restore targeting another machine and verifying that restored data is
  valid before serving.
- Whether attachments require same-machine placement initially or a configured
  private network between selected machines.
- Proxmox networking and storage layout: bridged interfaces, private
  network/WireGuard/Tailscale choice, VM vs LXC placement, and local disk vs
  attached storage for volumes and backups.

## Decision filter

1. **Core loop/dogfood:** No for v1.0; weak even for the first dogfood loop.
   Real later pain for users with multiple existing machines.
2. **Product surface:** No, if kept to execution placement and worker agents;
   yes if it grows into a scheduler/CNI/service-mesh/HA platform.
3. **Simpler mechanism:** Manual separate Flotilla instances per machine work
   for isolation, but lose one control plane, shared service view, and shared
   operation history. A lightweight agent is justified for v1.1.
4. **Optional/reversible:** Yes, if single-VM remains the default and placement
   is behind the Backend seam; no machine-specific IDs belong in portable
   intent.
5. **Evidence:** Speculative until v1.0 self-host validation; the concrete
   Proxmox-plus-VMs personal target supports v1.1, but scope should still be
   validated after v1.0 usage.
6. **Guidepost violation:** Avoided if Service stays the unit of thought,
   Kubernetes vocabulary stays out of the default UX, secrets remain
   control-plane owned, and API/CLI/Console parity holds.

Verdict: v1.1 milestone after the v1.0 self-host release; begin with a
dedicated design spike, and keep control-plane succession deferred to `0009`.
