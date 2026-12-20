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
- [x] Remote GitHub Actions CI run passed on `main` (evidence: 2026-12-20, commit `c48b42c`, run `50570869314`; verify, Console, integration, release, clean-host VM, and dogfood)

## Self-host release gate (`v1.0.0`)

- [x] Clean-host install smoke completed:
  `./scripts/test-release-install.sh` (or equivalent staging) with checksums verified (evidence: 2026-12-19, commit `b2988f6`, `./scripts/test-harness.sh release`)
- [x] Clean-host systemd VM install/start/restart/upgrade/uninstall completed through the staged installer over a pinned Debian 12 cloud image (evidence: 2026-12-19, commit `010acec`, `./scripts/test-harness.sh clean-host`; pinned GitHub installer URL still requires push/tag verification)
- [ ] `flotillad` and `flotilla` report the tagged version
- [ ] Linux amd64 and arm64 release archives and `checksums.txt` present
- [ ] Console OCI image published to GHCR with the release tag and static assets in archive
- [ ] Pinned installer URL verified: `https://raw.githubusercontent.com/flotilla-paas/flotilla-core/<tag>/deploy/install.sh`
- [x] Installer refuses missing Docker with clear guidance; no unpinned URL; checksum enforced (evidence: 2026-12-19, commit `b2988f6`, `./scripts/test-harness.sh release` covers missing Docker, tamper rejection, and checksum verification; pinned tag URL reviewed in `deploy/install.sh`)
- [x] Upgrade from v0 SQLite database migrates in place and services attach to `production` (evidence: 2026-12-19, commit `010acec`, `scripts/test-clean-host.sh` legacy fixture + `scripts/fixtures/v0-legacy.sql`)
- [x] No secrets printed to persistent logs/files during install or startup (evidence: 2026-12-19, commit `b2988f6`; installer output check and dogfood daemon-log check)
- [x] Install, manual install, upgrade, and uninstall docs checked (evidence: 2026-12-19, commit `b2988f6`; `docs/INSTALL.md` updated for `deploy/uninstall.sh`)
- [ ] `v1.0.0` tagged after clean-host smoke; GitHub release published

## Commercial launch gate (post-release)

- [ ] Production TLD chosen and configured; real DNS/ACME verified
- [ ] Live GitHub webhook delivery verified
- [ ] Marketing/trust/legal/changelog pages published
- [ ] Public launch smoke test recorded
