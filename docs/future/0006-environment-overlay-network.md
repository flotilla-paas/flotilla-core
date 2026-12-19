# 0006 — Environment overlay networks, mesh connectivity, and edge devices

Status: future planning note; design spike candidate after v1.0, with pieces
possibly pulled into v1.x. Not part of v1.0.

## Context

The long-term vision describes Flotilla spanning ordinary machines across
providers, home networks, and NAT, with services in a project able to reach
each other by name over an encrypted private network. v1.0 deliberately
implements only single-host networking:

- one local Docker bridge network per environment;
- services in that environment can reach each other on the local host;
- nginx provides public HTTP/TLS ingress for exact hostnames;
- no cross-host overlay, CNI mesh, service mesh, NAT traversal, subnet router,
  edge agent, or non-HTTP ingress path.

That boundary is intentional and should be stated plainly. This note records
the target network model, candidate technologies, constraints, and staged path
so future work does not accidentally assume a mesh exists or bake one
implementation into the product model.

## Product abstraction

Flotilla's unit is the **Environment network**, not a global mesh. A future
network provider should expose:

- **Membership**: which services, hosts, gateways, and enrolled devices belong
  to a project/environment network.
- **Service naming**: stable internal DNS names for services, separate from
  public ingress hostnames.
- **Reachability classes**: public HTTP/TLS, private-only service-to-service,
  and gateway-reachable subnets/devices.
- **Host and gateway nodes**: hosts that run workloads and nodes that advertise
  local subnets (for example a home LAN, camera VLAN, or edge site).
- **Identity**: separate identities for nodes/devices and for application users
  or service TLS; overlay keys are transport identity, not application auth.
- **Policy**: isolation between projects/environments and explicit
  service-to-service access; default-deny across boundaries.
- **Observability/diagnostics**: member status, last-seen, routes, and
  connectivity failures without exposing transport internals as default UI
  vocabulary.

The control plane owns membership, naming, intent, and policy. The data plane
is a pluggable overlay transport. Public ingress stays separate: a private
service should not need a public hostname just to be reachable in its
environment.

## Candidate transport technologies

| Candidate | Strengths | Costs and role |
|---|---|---|
| **Tailscale / Headscale** | WireGuard data plane, NAT traversal, stable node addresses, MagicDNS, ACLs/tags, subnet routers, device enrollment; Headscale is self-hostable | Headscale is another control plane with its own HA/backup story; Tailscale SaaS is an external dependency. Best default product-fit reference for subnet routers/DNS/ACL semantics. |
| **Nebula** | Self-hosted CA and lighthouses, UDP mesh, NAT hole-punching, groups/tags, host and device agents, redundant lighthouses | DNS and subnet-router ergonomics are more DIY; lighthouse placement and certificate lifecycle are operator concerns. Strong self-hosted static-PKI option. |
| **NetBird** | Open-source WireGuard-based overlay with DNS, ACLs, SSO, self-hosted control plane and relays | Heavier control-plane stack; self-hosted HA still needs planning. |
| **ZeroTier** | L2 virtual Ethernet, arbitrary IPv4/IPv6, LAN-like bridging, multicast/broadcast | Controller/root infrastructure and licensing/operational model; L2 can be too broad for strict environment isolation. |
| **Yggdrasil** | No central controller, self-organizing encrypted IPv6 mesh, cryptographically derived addresses, outbound NAT-friendly peering, route reconvergence | IPv6-only overlay, no built-in DNS/ACL/subnet-router model, private isolation requires deliberate configuration, global addressability needs firewall discipline. Good optional/experimental transport, not default product foundation. |
| **cjdns** | Similar decentralized IPv6 mesh philosophy | Smaller ecosystem and less operational polish than Yggdrasil. |
| **Innernet / plain WireGuard** | Simple, predictable, easy to reason about | Hub-and-spoke or manual routing; little NAT traversal/discovery; not a resilient mesh by itself. |
| **Docker/Swarm overlay** | Familiar container networking | Less aligned with portable/self-hosted edge devices; does not solve NAT traversal, home devices, or subnet gateways. |

### Yggdrasil-specific evaluation

Yggdrasil is attractive for a home/edge mesh because there is no
Flotilla-operated coordination server to lose: nodes peer outbound, routing
reconverges when a path fails, and key-derived IPv6 addresses give stable
overlay identity. It is a poor default for the product abstraction because:

- Docker bridges, databases, cameras, and many embedded devices are IPv4-first;
  an IPv6 overlay requires NAT64/dual-stack gateways and host routing.
- Flotilla still needs internal DNS, service discovery, and per-environment
  policy, which Yggdrasil does not provide.
- Subnet gateways for cameras/LANs/sensors are not a first-class primitive;
  Tailscale-style subnet routers map more directly to those use cases.
- Global cryptographic addressability is not authorization; firewall and
  isolation mistakes are easy.
- High-availability routing gives connectivity resilience, not HA for the
  Flotilla control plane, SQLite, or databases.

Yggdrasil should remain an optional transport provider if zero-controller
resilient mesh is a real requirement, not the reason to reshape the core data
model around global IPv6.

## Planning traps

- **Do not put an agent in every application container.** Prefer host or
  gateway agents that advertise local Docker bridges and device subnets;
  application containers stay unprivileged and portable.
- **Devices will not all run agents.** IP cameras, sensors, and lab instruments
  need a gateway/subnet-router pattern and likely stay on isolated VLANs.
- **Public ingress and internal service naming are different planes.** Keep
  public hostnames explicit and avoid leaking internal DNS into public DNS.
- **Environment isolation must survive the overlay.** Separate projects/
  environments must not become one flat L2/L3 network by accident.
- **NAT traversal needs coordination infrastructure.** A home control plane
  behind NAT may need outbound connections to lighthouses/coordination/relay
  nodes rather than inbound reachability.
- **Overlay keys are not app auth.** Device enrollment, service TLS, and user
  auth remain separate concerns.
- **Local DNS/CA is part of the product.** Many private hostnames require
  local DNS and local CA distribution; the exact-hostname certificate policy
  makes wildcard conveniences unavailable.
- **Mesh HA is not control-plane HA.** Multi-VM and portable fleet state need
  their own HA/backup story.

## Firewall and access layering

Do not collapse system standup, network packet filtering, host hardening, and
system administration into one Flotilla feature. The layers are distinct:

- **Cloud/provider perimeter firewall** — outside the machine; provider-owned.
  Flotilla may eventually report/validate drift, but it cannot be the sole
  source of truth for provider edge rules.
- **Host firewall / node ingress profile** — required public ports (for
  example 80/443), SSH/admin source allowlists, and Docker-aware rule handling
  applied at install/join with dry-run, diff, and auto-revert. Optional narrow
  host management is proposed in
  [`0007-node-ingress-and-firewall-policy.md`](./0007-node-ingress-and-firewall-policy.md).
- **Overlay/network packet filtering** — east-west ACLs, project/environment
  isolation, and service-to-service policy. The overlay provider enforces
  packet filtering; Flotilla expresses membership and reachability intent.
- **Application/system access identity** — who may use a web app or log into a
  host. Authentik/app OIDC covers application auth; BastionOS or the provider
  console covers privileged access and session audit. Flotilla operator RBAC
  is a separate concern.

Flotilla should own only the node/service intent it can enforce portably, emit
preflight/recommended rules, and make the boundary visible. It should not
pretend to replace cloud firewalls, overlay ACLs, OpenBao, or privileged-access
recording.

## Staged path

1. **v1.0 — document the boundary.** Single-host per-environment Docker
   networks and host nginx ingress only; no overlay or edge agents.
2. **v1.x — internal services and external overlay.** Add private-only/
   internal service routes, service DNS names, and an explicit "external
   overlay" mode where the host provides WireGuard/Tailscale/Headscale/Nebula
   reachability. Do not bundle a control plane yet.
3. **Post-v1.1 — nodes, gateways, and devices.** Combine with multi-VM
   execution (`0004`) and portable fleet state (`0002`): registered nodes,
   subnet-router gateways, device enrollment, heartbeat/last-seen, and
   explicit placement. Define affinity/placement for services that need a
   specific gateway or local network.
4. **Later — bundled provider if evidence warrants.** Prefer a
   Headscale/Tailscale-compatible or Nebula-compatible provider boundary over
   writing a VPN from scratch. Keep Yggdrasil as an optional experimental
   backend.

## Open questions

- Per-environment private network vs project-wide private network? v1.0
  scopes an environment as the isolation boundary; the long-term vision says
  a project shares a private network. Decide explicitly and keep the contract
  consistent.
- DNS implementation: internal authoritative DNS, overlay MagicDNS, split
  horizon with local resolver, and how service names resolve from containers
  and devices.
- Gateway model: which node runs an overlay agent, how local Docker bridges
  and device VLANs are advertised, and how ingress/ACME reaches backends on
  other hosts.
- Policy model: project/environment isolation plus explicit service access;
  whether ACLs are generated from service intent as in the long-term vision.
- Device enrollment/bootstrap, key rotation, revocation, and offline/edge
  buffering.
- Non-HTTP workloads: raw TCP/UDP game servers, RTSP/ONVIF cameras, MQTT/UDP
  sensors, and host-network/privileged service profiles.
- Relation to worker agents and mTLS in `0004-multi-vm-execution.md`; whether
  the overlay is a separate daemon or part of the node agent.
- Testability: real nested WireGuard/TUN, NAT simulation, subnet-router
  fixtures, and edge-device simulators without shimming correctness gates.
- Firewall ownership boundary: which required ports and admin allowlists
  belong in the node ingress profile versus provider firewall or overlay ACL,
  and how Flotilla reports drift without lockout risk (see `0007`).

## What this should not become

Do not build a general CNI, service mesh, router/firewall, NVR, or IoT broker
inside Flotilla. Do not make multi-node, overlay, or device concepts mandatory
for single-host users. Do not put Kubernetes networking vocabulary in the
default UX. Do not let NAT traversal or device management distract from the
core service loop until the baseline and expected-gap runbooks justify it.

## Decision filter

1. **Core loop/dogfood:** Not required for v1.0; becomes real for home/edge,
   multi-VM, and game/camera runbooks.
2. **Product surface:** Yes if it stays "environment network membership,
   naming, and private reachability"; no if it becomes generic mesh/CNI/edge
   fleet management.
3. **Simpler mechanism:** External overlay plus host/gateway agents is simpler
   and safer than a bundled mesh or per-container agents.
4. **Optional/reversible:** Yes as a provider seam; single-host Docker remains
   the default and must keep working unchanged.
5. **Evidence:** Collect from the runbooks in `docs/RUNBOOKS.md` and the first
   Proxmox multi-VM deployment before choosing a provider.
6. **Guidepost violation:** Avoided if Service remains the unit of thought,
   internal networking stays out of default vocabulary, secrets remain
   control-plane owned, and public ingress remains explicit.

Verdict: document the v1.0 boundary now; keep overlay/edge connectivity as a
provider-abstracted future subsystem, not a v1.0 requirement.
