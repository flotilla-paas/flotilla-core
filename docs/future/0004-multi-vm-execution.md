# 0004 — Multi-VM execution with worker agents

Status: future candidate for v1.1 (tentative); first intended personal
deployment target. Not planned for v1.0; evaluate after the v1.0 self-host
release and a dedicated design spike.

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

## Narrow candidate / scope boundary

- Single control plane VM with SQLite; no HA control plane or consensus layer.
- Worker VMs run a small outbound-connecting agent over mTLS.
- Agent owns local container reconciliation using the existing Backend seam.
- Explicit placement first: assign a service to a machine; all replicas remain
  on that machine initially.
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
  machine/agent concepts.
- Console/CLI expose placement as an advanced capability without turning
  machines or fleet health into the primary navigation or default vocabulary.

## What this should not become

Do not build a general cluster orchestrator: no HA control plane, distributed
scheduler/load balancing, autoscaling, multi-node overlay networking/CNI,
automatic live migration of stateful volumes, or a Kubernetes dashboard. K3s
is not a prerequisite for the first multi-VM milestone; `K3sBackend` remains a
later backend option behind the same execution seam.

## Open questions

- Agent protocol over mTLS vs remote Docker API: security, reconnection, and
  operation ownership after agent/control-plane crashes.
- Ingress model: shared edge gateway with private connectivity vs per-worker
  ingress and DNS; how ACME HTTP-01 challenges route to the right machine.
- Secret distribution to agents and ensuring plaintext secrets are not persisted
  outside the control plane or leaked in logs.
- Explicit placement only vs a minimal placement policy; how machine loss is
  surfaced and handled without automatic stateful rescheduling.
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

Verdict: defer to a tentative v1.1 milestone and design spike after the v1.0
self-host release; do not add multi-VM implementation work to v1.0.
