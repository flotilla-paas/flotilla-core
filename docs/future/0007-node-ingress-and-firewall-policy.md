# 0007 — Node ingress profile and firewall policy boundary

Status: preflight/recommended rules planned for v1.1; automatic host firewall
mutation remains optional later work. Not part of v1.0.

## Context

Operators face firewall rules in several places: cloud provider firewalls,
host firewalls, overlay subnet firewalls, and Docker/nginx port handling.
Trying to configure the same posture separately at each layer is error-prone,
and a passive DevOps operator reasonably wants a box initialized with safe
ingress rules.

But these layers solve different problems and cannot all be owned by Flotilla.
Conflating system standup, overlay packet filtering, host hardening, and system
administration creates a second product, a lockout risk, and false confidence
about provider-side rules.

## Idea

Define a narrow, optional **node ingress/bootstrap profile** applied at
install or node join:

- Declare the ports Flotilla's ingress needs (typically 80/443), the admin
  source allowlist (SSH/admin only from a VPN or specified ranges), and any
  required node/agent/overlay connectivity.
- Support a dry-run/diff that prints the exact host firewall changes before
  applying them, with an explicit confirmation and auto-revert timer if
  connectivity is lost.
- Use a small host firewall backend abstraction (for example nftables/ufw/
  firewalld) that is Docker-aware and preserves unrelated existing rules and
  chains; never blindly flush the host firewall.
- Validate effective ingress and report drift: required ports open, unwanted
  ports closed, admin source allowlist intact. The report can also flag
  provider-firewall questions without mutating provider rules.
- For v1.0, scope is documentation/preflight validation and recommended rules
  only. Applying a profile becomes useful with multi-VM node join
  (`0004`), where machines are enrolled with a role/profile.

## Narrow candidate / scope boundary

- Optional per-node profile at install/join; single-host default remains
  usable without Flotilla managing the host firewall.
- Keep provider perimeter firewalls, overlay packet filtering/ACLs, and
  privileged access/session audit separate:
  - provider firewall: external;
  - overlay ACL/network policy: overlay provider + Flotilla reachability intent
    (`0006`);
  - host kernel firewall: narrow optional ingress profile here;
  - system/app access auth: Authentik/app OIDC and BastionOS/provider console.
- Emit clear recommended rules and drift reports even when Flotilla does not
  apply them.
- Audit profile changes as operations/events, with node and actor recorded.

## What this should not become

Do not build a general-purpose firewall rule editor, packet-filter engine,
cloud firewall manager, or overlay policy compiler in Flotilla. Do not manage
arbitrary port forwards, NAT, VLANs, or provider security groups. Do not
silently remove existing host rules, require a single firewall backend, or make
the node unreachable to recover without provider console/break-glass. Do not
put privileged access/session recording in this feature.

## Open questions

- Which host firewall backends are in scope, and how to test them on Debian/
  Ubuntu/RHEL-family clean-host fixtures without breaking nested Docker?
- How does Docker's published-port behavior interact with each backend, and
  what is the safe rule for container ports that should not be public?
- How are existing operator rules represented and preserved idempotently?
- What auto-revert mechanism works across SSH sessions, network loss, and
  daemon restarts? How is recovery documented?
- Which rules belong to the node ingress profile versus overlay ACLs versus
  provider firewalls, and what drift can Flotilla actually observe?
- How do node roles/labels (for example `edge-gateway`) select profiles, and
  how are profile changes rolled out across multiple VMs?
- IPv4/IPv6 parity and behavior on hosts behind NAT/home routers.

## Decision filter

1. **Core loop/dogfood:** Moderate — host hardening and install security
   matter, but not the active v1.0 deploy/rollback loop.
2. **Product surface:** High risk of becoming a generic firewall manager; keep
   it to a narrow node ingress/bootstrap profile and reports.
3. **Simpler mechanism:** Provider/host/overlay firewalls already enforce;
   start with generated rules, preflight checks, and optional host apply.
4. **Optional/reversible:** Yes if opt-in, dry-run, diff, preserve rules, and
   auto-revert; danger is a root-level lockout.
5. **Evidence:** Concrete operator pain, especially across home/cloud layers;
   validate with multi-VM node join and home/private-ingress runbooks before
   building host mutation.
6. **Guidepost violation:** Avoided if API/CLI/Console intent parity holds,
   changes are explicit and auditable, and Flotilla does not claim provider/
   overlay ownership or hide security boundaries.

Verdict: defer to a future note; implement v1.0 preflight/docs and consider the
optional node profile with v1.1+ node enrollment, not as a standalone firewall
product.
