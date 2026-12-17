# 0002 — Portable fleet state and cold-start bootstrap

Status: future idea, v1.x candidate. Not part of v1.0.

## Context

Rebuilding a running system on fresh machines is the recurring "how do I stand
this up again" problem for hand-managed Docker Compose stacks and local folders.
Flotilla's intent store and backend seam make it possible to treat the complete
platform setup as a portable, encrypted artifact rather than machine-local
configuration.

## Idea

Export a complete setup as a locked, authenticated, versioned file. Feeding it
to a fresh system initializes projects, environments, services, releases,
accounts/tokens, env/secrets, domains, and attachment intent.

- If previous machines are still present and recognizable, restore attaches them
  and reconciles the restored services onto them.
- Otherwise restore yields an initialized-but-not-running platform; the user
  joins new machines and Flotilla places pre-populated service instances
  (dependencies, env, secrets, release images/artifacts, database volumes/
  snapshots, optional blob data) onto them.
- The restored state must be resumable: importing intent does not imply
  workloads are immediately running or healthy.

## Design constraints

- Bundle is self-describing and versioned with a manifest, integrity checks,
  and explicit restore status/report.
- Lock with a user-supplied passphrase or recovery key derived with a modern
  KDF (e.g. Argon2id/scrypt); include/re-encrypt secrets deliberately so the
  file is portable to machines without the old master key.
- Intent excludes machine-specific IDs, container names, nginx paths, and
  transient cluster state.
- Workload artifacts (locally built images, volumes, object data) are a separate
  payload or referenced registry/storage layer; intent-only restore must be
  clearly distinguished from full data restore.
- Restore into a non-empty platform is rejected or requires explicit
  replace/merge confirmation with dry-run preview.
- Backup/restore must not weaken secrets handling, access control, or audit.

## Deferred from v1.0

v1.0 can later add a single-VM encrypted control-plane export/restore once
environments, auth, async operations, and persistent volumes exist. Multi-node
placement, machine adoption, and service rehydration belong with the multi-VM/
fleet work (see
[`0004-multi-vm-execution.md`](./0004-multi-vm-execution.md)).
