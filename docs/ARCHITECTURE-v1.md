# Flotilla v1.0 Architecture

This document describes the v1.0 control-plane architecture. The binding product
and API contract is [`V1-CONTRACT.md`](./V1-CONTRACT.md); the v0 details remain
in [`ARCHITECTURE-v0.md`](./ARCHITECTURE-v0.md).

## Control plane

`flotillad` is a single Go process on one host with SQLite (WAL) under
`$FLOTILLA_ROOT/data/flotilla.db`, an encrypted secret store
(`$FLOTILLA_ROOT/data/secret.key`), and a Docker backend. It exposes `/api/v1`
on `127.0.0.1:8099` behind nginx and serves static Console assets separately.
All state mutations flow through the HTTP API or CLI; the Console and CLI are
clients of the public v1 API.

## Environments and isolation

The object model is `Project -> Environment -> Service`. Every project gets a
`production` environment (and additional environments can be created
explicitly). Each environment owns its Docker network, services, env/secrets,
domains, releases, attachments, and operations. Cross-environment attachments
are rejected. Slugs are DNS-safe and uniqueness is scoped by parent.

## Network model and non-goals

v1.0 is single-host. Each environment owns a local Docker bridge network;
services in that environment can reach each other on that host, and nginx
provides HTTP/TLS ingress for managed and custom exact hostnames. Service
attachments inject connection values between services in the same environment.

v1.0 has no cross-host overlay or mesh network, no NAT traversal or subnet
routers, no edge-device agents, no private-only service routes, no raw TCP/UDP
or host-network ingress, no node/fleet registry or enrollment flow, and no
route between environments. Machine/network addresses are not part of
persisted intent. The future provider-abstracted network model and the v1.0
boundary are documented in
[`future/0006-environment-overlay-network.md`](./future/0006-environment-overlay-network.md);
node enrollment, inventory, and copyable access hints are part of
[`future/0004-multi-vm-execution.md`](./future/0004-multi-vm-execution.md).

## Operations and lifecycle

Mutating async actions (`deploy`, `scale`, `rollback`, `destroy`, config
restart, restore) create a persisted Operation and return `202`. The pure
transition function in `internal/lifecycle` defines legal transitions, commit
points, cancellation, recovery, and projected service states. Persisted
operation events back the SSE replay stream (`Last-Event-ID`, heartbeat,
terminal close). `Idempotency-Key` records are stored for 24 hours with request
fingerprints; mismatched reuse returns `409 Conflict`. On restart, active
operations fail as `interrupted`, uncommitted releases stay inactive, runtime
reconciles from the last committed release, and retry creates a new Operation.

## Releases and secrets

Releases are immutable, append-only runtime snapshots: image/digest, command,
port, health path, build settings, encrypted env snapshot, attachment snapshot,
and replicas. Domains/routing are separate and excluded from snapshots.
`GET /env` returns keys/metadata only; values are write-only, never logged, and
never returned by API responses. Rollback creates a new Release with
`rollback_of` pointing at the target and restores the exact snapshot without
rewriting history or changing domains.

## Authentication topology

Single admin account with Argon2id password hashing; sessions (7-day idle,
30-day absolute) and named full-admin API tokens stored in SQLite. The admin
session cookie is host-only to the API host (`HttpOnly; Secure;
SameSite=Lax`) and is never sent to deployed service hostnames. The Console
uses a separate host-only gate cookie minted by a single-use handoff and
validated by `/api/v1/auth/console/verify`; nginx `auth_request` returns `444`
for unauthenticated Console requests. Cookie mutations require exact-origin
`Origin` allowlisting and `X-CSRF-Token`; Bearer CLI/webhook traffic is exempt
from CSRF. `api.<domain>` and `console.<domain>` are separate system vhosts.

## Domains, TLS, and routing

Managed hostnames are `<service>.<env>.<project>.<public-suffix>`; custom
domains are exact hostnames, globally unique, and DNS-verified before issuance.
The certificate manager uses ACME HTTP-01 for exact hostnames with renewal
around 30 days before expiry and retry/backoff. Local `.test` development uses
configured local TLS cert/key files. Certificates and account material live
under `$FLOTILLA_ROOT/certs` with restrictive permissions. nginx vhosts are
rendered, validated with `nginx -t`, atomically replaced, and reloaded.

## Volumes and backups

Database presets (PostgreSQL, MySQL/MariaDB, Redis) map to named Docker volumes
at standard data paths; `data_path` overrides for other images. Destroying a
database requires `purge_data=true` and deletes the volume in the same
Operation. Manual backups are tar archives under `$FLOTILLA_ROOT/backups`
(`0700` directory, `0600` files), downloadable through the API and restorable
as a single offline Operation with safety-archive recovery.

## Observability boundaries

Docker json-file logs are fixed at `10m` x `5` per container. The logs API
supports tail/since/filter with a latest-1,000-line cap and secret redaction.
Metrics are sampled every 15 seconds into SQLite with 24-hour retention for CPU,
memory, network, and restart count, downsampled server-side for `5m`/`1h`/`24h`
queries. Alerting, tracing, and external observability stacks are out of scope.
