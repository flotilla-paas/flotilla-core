# Flotilla v1.0 Release Checklist

Record evidence for each gate. Do not tag `v1.0.0` until the self-host release
gate below is checked.

## Internal dogfood gate (local `.test`)

Run the same launcher locally and remotely (see `docs/TESTING.md`):

- [x] `./scripts/test-harness.sh verify` passes (evidence: 2026-12-19, commit `b2988f6`; all packages green, lint 0 issues)
- [x] `./scripts/test-harness.sh console` passes (evidence: 2026-12-19, commit `b2988f6`; 16 tests, build ok)
- [x] `./scripts/test-harness.sh integration` passes (evidence: 2026-12-19, commit `b2988f6`)
- [x] `./scripts/test-harness.sh release` passes (evidence: 2026-12-19, commit `b2988f6`)
- [x] `./scripts/test-harness.sh dogfood` passes (evidence: 2026-12-19, commit `b2988f6`)
- [x] `/etc/hosts` and local CA/mkcert setup completed (automated exact-hostname CA + hosts setup in `scripts/test-dogfood.sh`)
- [x] Admin bootstrap/setup token delivered securely and setup completed (0600 token, setup 201, token file removed)
- [x] CLI login with local CA works; `flotilla whoami` succeeds
- [x] `flotilla-web` services (`website`, `docs`, `console`, `status`) deployed (dogfood builds and deploys examples)
- [x] `flotilla-demo` (`postgres` + attached `demo`) deployed and `/health` returns 200
- [x] Custom domains assigned (`flotilla.test`, `www`, `docs`, `status`, `demo`); HTTP redirects 301; Console unauthenticated gate configured `return 444;`
- [x] Signed webhook push creates deploy Operation; invalid signature 403; replay deduplicated to same operation
- [x] Exact rollback confirmed, domains unchanged (snapshot comparison and `TestExactRollbackRestoresSnapshotAndKeepsDomains`)
- [x] Config restart creates Release + Operation; failed restart retry works (`TestConfigChangeCreatesReleaseAndRestartOperation`, `TestFailedConfigRestartKeepsPreviousActiveAndRetries`)
- [x] Env values are write-only; no value appears in API or Console output
- [x] Logs cap/filter and secret redaction verified (`TestLogsAPICapFilterAndValidation`, `TestLogsRedactsOverlappingAndMultilineSecrets`, dogfood SSE)
- [x] Metrics 5m/1h/24h verified
- [x] Backup create/download (0600)/restore/purge-destroy verified (dogfood + `TestDockerVolumePersistenceBackupRestoreAndPurge`)
- [x] Operation recovery after daemon restart verified (`TestRecoverInterruptedOperationsPreservesCommittedReleaseAndRetryCreatesNew`, `TestOperationAPIRecoveryMarksInterrupted`)
- [x] Browser smoke script passed (dogfood Playwright against real TLS Console)
- [x] Real ACME HTTP-01 issuance and failure path verified against local pinned Pebble (`TestPebbleACMEHTTP01Integration`, `2026-12-19`, commit `b2988f6`)
- [x] Legacy v0 schema upgrade fixture verified (`TestLegacyV0MigrationCreatesProductionEnvironment`, `2026-12-19`, commit `b2988f6`)
- [x] Nested test images pinned by digest; backup helper image pinned by digest (`2026-12-19`, commit `b2988f6`)
- [x] No setup token or admin password leaked into daemon logs during dogfood (`2026-12-19`, commit `b2988f6`)
- [x] `v1.0.0-rc.1` tagged after dogfood gate
- [x] Next-release process: push an RC tag through the full remote release workflow before the final tag; use `workflow_dispatch` to retry without moving tags
- [x] Remote GitHub Actions CI run passed on `main` (evidence: 2026-12-20, commit `c48b42c`, run `50570869314`; verify, Console, integration, release, clean-host VM, and dogfood)
- [x] Remote GitHub Actions release workflow passed for `v1.0.0` (evidence: 2026-12-20, commit `6159d68`, run `50574653020`; all suites, release build, GitHub release, GHCR login, and Console image push)

## Self-host release gate (`v1.0.0`)

- [x] Clean-host install smoke completed:
  `./scripts/test-release-install.sh` (or equivalent staging) with checksums verified (evidence: 2026-12-19, commit `b2988f6`, `./scripts/test-harness.sh release`)
- [x] Clean-host systemd VM install/start/restart/upgrade/uninstall completed through the staged installer over a pinned Debian 12 cloud image (evidence: 2026-12-19, commit `010acec`, `./scripts/test-harness.sh clean-host`; remote release workflow ran the same suite for `v1.0.0`)
- [x] `flotillad` and `flotilla` report the tagged version (evidence: 2026-12-20, `v1.0.0` amd64 release archive reports `v1.0.0 (6159d688a050)`)
- [x] Linux amd64 and arm64 release archives and `checksums.txt` present (evidence: 2026-12-20, GitHub release `v1.0.0` assets downloaded and SHA-256 verified)
- [x] Console OCI image published to GHCR with the release tag and static assets in archive (evidence: 2026-12-20, `ghcr.io/flotilla-paas/flotilla-console:v1.0.0` pushed by release workflow)
- [x] Console GHCR package visibility switched to Public in GitHub package settings (evidence: 2026-12-20, user confirmed public package; one-time manual step because GitHub API cannot change organization package visibility)
- [x] Pinned installer URL verified: `https://raw.githubusercontent.com/flotilla-paas/flotilla-core/v1.0.0/deploy/install.sh` (evidence: 2026-12-20, fetched raw URL matches tag `deploy/install.sh` and passes `bash -n`)
- [x] Installer refuses missing Docker with clear guidance; no unpinned URL; checksum enforced (evidence: 2026-12-19, commit `b2988f6`, `./scripts/test-harness.sh release` covers missing Docker, tamper rejection, and checksum verification; pinned tag URL reviewed in `deploy/install.sh`)
- [x] Upgrade from v0 SQLite database migrates in place and services attach to `production` (evidence: 2026-12-19, commit `010acec`, `scripts/test-clean-host.sh` legacy fixture + `scripts/fixtures/v0-legacy.sql`)
- [x] No secrets printed to persistent logs/files during install or startup (evidence: 2026-12-19, commit `b2988f6`; installer output check and dogfood daemon-log check)
- [x] Install, manual install, upgrade, and uninstall docs checked (evidence: 2026-12-19, commit `b2988f6`; `docs/INSTALL.md` updated for `deploy/uninstall.sh`)
- [x] `v1.0.0` tagged after clean-host smoke; GitHub release published (evidence: 2026-12-20, tag `v1.0.0` at `6159d68`, GitHub release with 3 assets)

## Commercial launch gate (post-release)

- [ ] Production TLD chosen and configured; real DNS/ACME verified
- [ ] Live GitHub webhook delivery verified
- [ ] Marketing/trust/legal/changelog pages published
- [ ] Public launch smoke test recorded
