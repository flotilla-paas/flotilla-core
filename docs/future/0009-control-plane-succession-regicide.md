# 0009 — Control-plane succession (regicide)

Status: future HA planning note. Not part of v1.0 or v1.1; revisit after
multi-VM execution is in use.

## Context

v1.0 and the planned v1.1 multi-VM milestone run one authoritative control
plane. If that node dies, the API, operation coordination, reconciliation, and
ingress configuration changes stop until an operator restores a backup or
reinstalls. Backups and portable fleet state make recovery possible, but they do
not make failover automatic.

The long-term goal is a small group of control-plane nodes that already know
the succession order before a failure: if the active node dies, one of N
pre-elected successors takes over without an operator choosing a new leader or
restoring state by hand. Internally this is the regicide plan; the product
vocabulary should describe control-plane availability and succession plainly.

## Idea

Run one active control-plane node and N standby candidates. The candidates keep
enough replicated control-plane state to take over, and the next successor is
pre-elected rather than chosen by an ad hoc election after the failure.

- The active control plane holds a lease or term and is the only writer.
- Standby candidates monitor the active node and maintain replicated state.
- The pre-elected successor for the next term promotes on lease expiry or a
  confirmed failure, fences the previous active node, and increments the term.
- Clients, the CLI/Console, and worker agents reconnect to a stable control-plane
  endpoint. Agents re-authenticate and receive the current term before acting.
- Operations, releases, and agent assignments carry term/fencing metadata so an
  old leader or partitioned node cannot commit or duplicate work.
- State needed to continue includes the SQLite/control-plane data, sealed
  secret key, admin/session/token state, certificates, webhook secrets, and
  node enrollment trust. A lost standby must be replaceable without choosing a
  new architecture.
- Planned operator actions cover draining/demoting a node, replacing a standby,
  pausing succession during maintenance, and breaking a stuck term.

## Why it might earn its place

- Removes the control-plane node as a single point of failure for small
  self-hosted installations.
- Makes worker agents and multi-VM services resilient to a control-plane reboot
  or host loss without manual restore.
- Reuses the portable fleet state and backup format rather than inventing a
  separate disaster-recovery path.

## Scope boundary and non-goals

- Not active-active multi-writer control planes, global consensus for every API
  request, or zero-downtime ingress for every workload.
- Not automatic rescheduling or live migration of stateful workloads; that
  belongs to placement and volume work.
- Not a requirement for v1.1 multi-VM execution. v1.1 keeps one control plane
  and must not bake leader-specific assumptions into the API, agent protocol,
  or portable intent.
- Not a full distributed database project unless evidence shows the existing
  store seam cannot support replicated state cleanly.
- Ingress failover (VIP/DNS/edge) is a separate question from control-plane
  succession; the control plane can recover before public routing does.

## Open questions

- What is the minimum useful group: three candidates with one active and two
  standbys, or a different count? How are pre-election terms and quorum
  calculated?
- Replicate SQLite directly, move the control-plane store behind a replicated
  embedded store, or use PostgreSQL for HA mode while keeping the `Store`
  interface?
- How is fencing enforced for agents, nginx/ACME work, and API writes so a
  partitioned former leader cannot race the new term?
- How do secret-key, certificate, token, and enrollment trust state replicate
  securely without exposing plaintext to standby disks?
- Stable endpoint: DNS name, floating VIP, proxy, or provider load balancer?
  What is the manual bootstrap path when no candidate is healthy?
- How do backup/restore, upgrade, and uninstall work across a standby group?
- How are split-brain, stuck-leader, and lost-quorum states shown in Console
  and CLI without turning node/fleet vocabulary into default service UX?

## Seams to preserve now

- Keep control-plane state access behind the store interface and versioned
  backups/export format; avoid machine-specific identity in portable intent.
- Keep operation IDs, idempotency records, and effect commits ready for a
  term/fencing field.
- Keep agent authentication and enrollment re-targetable to a stable endpoint
  and a new leader without re-enrolling the machine.
- Keep ingress, secrets, certificates, and state backups owned by the control
  plane rather than by a specific hostname.

## Decision filter

1. **Core loop/dogfood:** Low for v1.1; becomes real when a control-plane outage
   interrupts deployed services or operator work.
2. **Product surface:** Keep it behind availability/succession concepts; avoid
   exposing consensus internals as normal service UX.
3. **Simpler mechanism:** Backups plus documented restore are enough until
   multiple control-plane nodes and real outage evidence justify automatic
   succession.
4. **Optional/reversible:** It should be an opt-in HA mode; single control-plane
   stays the default.
5. **Evidence:** Validate after v1.1 multi-VM dogfooding records real
   control-plane recovery pain.
6. **Guidepost violation:** Avoided if services remain the unit of thought,
   secrets stay control-plane owned, and operator intent remains portable.

Verdict: capture as a future HA candidate after v1.1; do not add succession,
leader election, or replicated control-plane work to v1.1.
