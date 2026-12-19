# Flotilla Runbooks

Status: planning catalog. Runbooks describe concrete stacks and operator
procedures. They are not promises that every stack works in v1.0; the catalog
records what each setup proves, which v1.0 capability gaps it exposes, and
which runbooks should become executable harness recipes.

The repeatable internal dogfood gate remains
[`test-harness.sh dogfood`](../scripts/test-harness.sh) and
[`V1-DOGFOOD.md`](./V1-DOGFOOD.md). This catalog covers setups beyond that
single stack.

## What counts as a runbook

Every runbook should eventually contain both:

1. **Human instructions** — prerequisites, topology, setup steps, verification,
   day-2 checks, cleanup, and the expected v1.0 boundary or failure.
2. **An executable recipe** — a CLI/API-driven check that creates uniquely
   named resources, asserts served behavior or operation state, cleans up on
   success and failure, and never uses network or backend shims. Missing
   prerequisites fail the suite; they do not skip it.

A runbook that fails because a capability is absent is useful. It becomes
evidence for a future note or ticket instead of being hidden behind manual
workarounds.

Every setup runbook should cover the relevant day-2 operations: deploy and
update, failed deploy and rollback, env change and restart, custom domain/TLS,
backup and restore, failed operation recovery, and destroy/cleanup.

## Stack runbooks

### Baseline: should work with v1.0

- **Company website stack** — marketing site, docs, status page, blog or CMS.
  Proves static/image and git services, multiple services in one environment,
  managed hostnames, custom domains, and certificate lifecycle.
- **Web app + PostgreSQL** — one app service attached to one database. Proves
  write-only env, config restart, releases, exact rollback, backup, restore,
  and destroy with retained archives.
- **Git monorepo app** — monorepo with `build_path`, build log, signed push
  webhook, failed build, and rollback. Proves the git path and delivery
  deduplication.
- **Staging/production twin** — the same web+DB stack in two environments.
  Proves environment isolation and domain uniqueness; exposes manual
  environment cloning/promotion as a gap.
- **API + frontend + database** — the minimal SaaS/mobile backend. Proves the
  normal HTTP + database path; if email, push, or async processing is added,
  it exposes missing worker/cron service types.
- **Internal tool/admin dashboard** — web + DB behind a hostname. Exposes the
  single-admin/no-RBAC boundary.
- **Documentation/open-source project site** — docs, demo app, status page.
  The cheapest baseline and a good first executable runbook.
- **PaaS dogfood** — the existing `flotilla-web` + `flotilla-demo` topology.
  Extend it with a customer-like SaaS app, a staging environment, and an
  upgrade/restore drill. A single-admin Flotilla is not multi-tenant for the
  customer's own users.

### Expected-gap: useful because they do not fully fit v1.0

- **Vercel-style preview platform** — git push to production, branch/PR
  preview environment, immutable preview URL and branch alias, preview
  protection, environment scoping, build log, promotion, rollback, and
  automatic preview cleanup. v1.0 has production git deploys, immutable
  releases, and rollback; it does not have preview environments, aliases, or
  build cache.
- **Forum/community** — web app, PostgreSQL, Redis, search service, and
  uploads. Exposes persistent/object storage for uploads, one-off migration or
  init jobs, and service-to-service wiring.
- **E-commerce/booking/membership** — storefront, API, PostgreSQL, and
  payment-provider webhooks into the API service. Valuable for inbound HTTP
  webhooks, TLS, DNS, and external service env vars; keep card data with the
  payment provider. Email/fulfillment work exposes the worker gap.
- **Authentik external/internal access split** — Authentik with a public
  support forum (`support.example.com`) for a `customers` group and an
  internal Git service (`git.example.com`) for an `engineers` group; apps use
  native OIDC. Use `support.example.com`, not `/support`, unless the app itself
  routes the path. Exposes the Authentik worker/background-service gap,
  internal-only hostname exposure, and the separation between application
  identity/RBAC and Flotilla operator RBAC. Flotilla does not implement the
  IdP.
- **Game company** — split into two runbooks:
  - **Game control plane**: website, docs, accounts API, leaderboards,
    matchmaking HTTP API, and PostgreSQL. Fits v1.0.
  - **Game serial/match server**: TCP/UDP game servers, fixed ports, binary
    protocols, persistent match state, and direct client connections. Does not
    fit v1.0's HTTP/TLS ingress, health model, or container networking; keep it
    as a design-target runbook and record the raw-protocol gap.
- **Edge sensor ingestion** — an HTTP ingest service and PostgreSQL; simulated
  or embedded devices post readings with per-device tokens; a dashboard reads
  them. The HTTP ingest pattern works with v1.0. True device identity (mTLS),
  MQTT/UDP/CoAP, offline buffering, and fleet management are future work.
- **Home private cloud** — file sharing, family photo/Instagram-like app,
  music streaming, and private dashboards. Needs generic persistent volumes and
  backups for non-database services, local DNS and local CA ergonomics,
  private-only hostnames, and likely object storage. Local NAT/VLAN/VPN remains
  the network's job; Flotilla manages services inside it.
- **Camera/telemetry gateway** — HTTP event/snapshot collector and dashboard
  beside an external or host-network NVR/camera stack. IP cameras use
  RTSP/ONVIF/UDP and cannot run Flotilla agents; keep the camera protocol
  boundary outside v1.0 and record the raw-port/host-network/device gap.
- **Worker-backed app** — API + queue + worker + database. Exposes the missing
  worker/non-public service type; v1.0 has only `web` and `database`.
- **Agency/client hosting** — multiple projects for different clients under
  one admin. Tests project isolation and domains; exposes missing RBAC,
  customer self-service, quotas, and billing.
- **Hybrid cloud + home lab** — one public Flotilla instance and one local
  instance, or a control plane spanning both. Exposes the lack of
  multi-execution/federated state and overlay networking.

### Design-target runbook: not v1.0

- **Media/YouTube clone** — web app, API, PostgreSQL, transcode workers, queue,
  object storage, CDN/streaming cache, and HA control plane. Most of its
  prerequisites are explicit v1.0 non-goals: workers, object storage, HA
  databases, autoscaling, multi-region routing, and CDN. Keep as a boundary/
  architecture exercise, not a basic setup.

## Operator runbooks

These are prerequisites for trusting the platform and should also become
executable suites where possible:

- Fresh install on a clean host
- Upgrade from the previous version
- Backup and restore drill, verifying restored data through the served service
- Rollback after a failed deploy and after a failed config restart
- Custom domain DNS verification and certificate failure recovery
- Lost admin password via `reset-password`
- API token revocation and webhook secret rotation
- Destroy with retained backup archives
- Uninstall/cleanup and reinstall
- Local `.test` CA/DNS and exact-hostname certificate setup
- Audited privileged access (optional external companion): deploy BastionOS
  beside Flotilla for SSH/database/Proxmox/web-admin sessions, session
  recording, and chained audit; keep Authentik for app identity, Flotilla for
  service lifecycle, and provider console/direct SSH as break-glass. Verify
  license/source availability and edition gating (SIEM export/OIDC/SAML, HA,
  multi-organization) before depending on it. Do not embed BastionOS in
  Flotilla or merge OpenBao with Flotilla env secrets.
- Multi-VM node enrollment and access hints (v1.1+): register a box with a
  one-time join command/outbound mTLS agent, list nodes, and show a copyable
  `ssh` command from an operator-provided non-secret connection hint. No web
  terminal, no stored SSH keys, and no fake node registry in single-host
  v1.0. Break-glass remains provider console/direct SSH.
- Do not build a Flotilla LISH/serial console or browser web terminal; use
  provider/web admin consoles or an audited external bastion.

## Recommended order

1. Company website + docs + status
2. Web app + PostgreSQL + backup/restore
3. Git monorepo + signed push deploy
4. Staging/production twin
5. Expanded PaaS dogfood
6. Operator install/upgrade/restore runbooks; audited admin access runbook
7. Authentik external/internal access split (expected-gap evidence)
8. Forum and edge sensor ingestion (expected-gap evidence)
9. Game control plane, then game serial-server boundary
10. Home private cloud and camera/telemetry gateway
11. Vercel-style preview platform
12. Multi-VM node join/inventory/access hints after v1.1
13. Media/YouTube clone as a future design document

## Capability gaps surfaced by the catalog

| Missing or limited capability | Runbooks that expose it | Planning note |
|---|---|---|
| Generic persistent volumes and backups for non-database services | Home cloud, forum uploads, music/photo apps, internal tools | Future storage work; `0006` network note is separate |
| Object storage | Home cloud, forum, media clone, uploads | v1.x+ platform boundary |
| Preview/ephemeral environments and aliases | Vercel-style platform, staging workflow | v1.x candidates in `ROADMAP-v1.md` |
| Workers, cron, and one-off jobs/migrations | Worker-backed app, forum, e-commerce, media clone | Additional service types in `ROADMAP-v1.md` |
| Non-HTTP protocols, host networking, devices, raw ports | Game serial server, cameras, home automation | `docs/future/0006-environment-overlay-network.md` |
| Private-only services, subnet gateways, NAT traversal, edge agents | Home cloud, camera gateway, edge sensors, hybrid lab | `docs/future/0006-environment-overlay-network.md` |
| Node enrollment/inventory and copyable box access hints | Multi-VM node join, operator access, hybrid lab | `docs/future/0004-multi-vm-execution.md` |
| Node ingress/bootstrap profile and firewall-layer ownership | Home/private ingress, multi-VM join, good firewall hygiene | `docs/future/0007-node-ingress-and-firewall-policy.md` |
| Application SSO/RBAC and privileged-access session audit | Authentik split, BastionOS operator runbook, agency/PaaS | External products; keep separate from Flotilla operator RBAC |
| Cross-host Docker networking and overlay mesh | Multi-VM, edge, game, home | `docs/future/0004-multi-vm-execution.md`, `0006` |
| Local DNS/local CA ergonomics for many private hostnames | Home cloud, camera gateway, local dogfood | Future local/private ingress work |
| HA control plane/databases, streaming cache/CDN, autoscaling | Media/YouTube clone, high-availability B2B | v1.x+ non-goals |
| Teams/RBAC/SSO, quotas, billing | Agency hosting, multi-tenant PaaS | v1.x+ |

## References

- [`V1-CONTRACT.md`](./V1-CONTRACT.md) — v1.0 scope and boundaries
- [`V1-DOGFOOD.md`](./V1-DOGFOOD.md) — existing internal dogfood runbook
- [`TESTING.md`](./TESTING.md) — harness and executable test rules
- [`future/0002-portable-fleet-state.md`](./future/0002-portable-fleet-state.md)
- [`future/0004-multi-vm-execution.md`](./future/0004-multi-vm-execution.md)
- [`future/0006-environment-overlay-network.md`](./future/0006-environment-overlay-network.md)
- [`future/0007-node-ingress-and-firewall-policy.md`](./future/0007-node-ingress-and-firewall-policy.md)
