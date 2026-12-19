# Flotilla v1.0 Release Checklist

Record evidence for each gate. Do not tag `v1.0.0` until the self-host release
gate below is checked.

## Internal dogfood gate (local `.test`)

Run the same launcher locally and remotely (see `docs/TESTING.md`):

- [ ] `./scripts/test-harness.sh verify` passes (evidence: date, commit, output)
- [ ] `./scripts/test-harness.sh console` passes
- [ ] `./scripts/test-harness.sh integration` passes
- [ ] `./scripts/test-harness.sh release` passes
- [ ] `./scripts/test-harness.sh dogfood` passes
- [ ] `/etc/hosts` and local CA/mkcert setup completed
- [ ] Admin bootstrap/setup token delivered securely and setup completed
- [ ] CLI login with local CA works; `flotilla whoami` succeeds
- [ ] `flotilla-web` services (`website`, `docs`, `console`, `status`) deployed
- [ ] `flotilla-demo` (`postgres` + attached `demo`) deployed and `/health` returns 200
- [ ] Custom domains assigned; HTTP redirects to HTTPS; Console unauthenticated gate returns 444
- [ ] Signed webhook push creates deploy Operation; invalid signature rejected; replay deduplicated
- [ ] Exact rollback confirmed, domains unchanged
- [ ] Config restart creates Release + Operation; failed restart retry works
- [ ] Env values are write-only; no value appears in API or Console output
- [ ] Logs cap/filter and secret redaction verified
- [ ] Metrics 5m/1h/24h verified
- [ ] Backup create/download (0600)/restore/purge-destroy verified
- [ ] Operation recovery after daemon restart verified
- [ ] Browser smoke script passed (operator: link/result)
- [ ] `v1.0.0-rc.1` tagged after dogfood gate

## Self-host release gate (`v1.0.0`)

- [ ] Clean-host install smoke completed:
  `./scripts/test-release-install.sh` (or equivalent staging) with checksums verified
- [ ] `flotillad` and `flotilla` report the tagged version
- [ ] Linux amd64 and arm64 release archives and `checksums.txt` present
- [ ] Console OCI image published to GHCR with the release tag and static assets in archive
- [ ] Pinned installer URL verified: `https://raw.githubusercontent.com/flotilla-paas/flotilla-core/<tag>/deploy/install.sh`
- [ ] Installer refuses missing Docker with clear guidance; no unpinned URL; checksum enforced
- [ ] Upgrade from v0 SQLite database migrates in place and services attach to `production`
- [ ] No secrets printed to persistent logs/files during install or startup
- [ ] Install, manual install, upgrade, and uninstall docs checked
- [ ] `v1.0.0` tagged after clean-host smoke; GitHub release published

## Commercial launch gate (post-release)

- [ ] Production TLD chosen and configured; real DNS/ACME verified
- [ ] Live GitHub webhook delivery verified
- [ ] Marketing/trust/legal/changelog pages published
- [ ] Public launch smoke test recorded
