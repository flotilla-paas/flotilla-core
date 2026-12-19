# Flotilla v1.0 Dogfood Runbook

This runbook validates the internal dogfood gate using local `.test` hostnames,
a local CA, and the repository's dogfood assets in `examples/dogfood/`.

## Automated dogfood gate

The reliable, repeatable path is the containerized harness:

```bash
./scripts/test-harness.sh dogfood
```

It stages and installs a release, then runs real Docker, nginx, `.test` TLS,
API, CLI, Console/Playwright, signed webhook, invalid/replayed webhook,
rollback/domain invariance, env restart, logs, metrics ranges, custom-domain
DNS verification, the actual `flotilla-web` (website/docs/console/status) and
`flotilla-demo` (PostgreSQL + attached demo) stacks, backup download/restore
and purge-destroy, and cleanup inside an ephemeral container. Use the manual
runbook below for exploratory checks or for a dedicated VM with nginx bound to
ports 80/443.

## 1. Hosts and local TLS

Add these entries to `/etc/hosts`:

```
127.0.0.1 flotilla.test www.flotilla.test api.flotilla.test console.flotilla.test docs.flotilla.test status.flotilla.test
```

Create a local CA and a certificate covering the exact `.test` names with
`mkcert` (or your local CA tool of choice), then point Flotilla at the
certificate/key:

```bash
mkdir -p /tmp/flotilla-dogfood/certs
mkcert -install
mkcert -cert-file /tmp/flotilla-dogfood/certs/fullchain.pem \
  -key-file /tmp/flotilla-dogfood/certs/privkey.pem \
  flotilla.test www.flotilla.test api.flotilla.test console.flotilla.test docs.flotilla.test status.flotilla.test
```

## 2. Start the control plane locally

Use a dedicated state root and local test mode (never a production root):

```bash
export FLOTILLA_ROOT=/tmp/flotilla-dogfood
export FLOTILLA_PUBLIC_SUFFIX=flotilla.test
export FLOTILLA_PUBLIC_DOMAIN=flotilla.test
export FLOTILLA_CONSOLE_ORIGIN=https://console.flotilla.test
export FLOTILLA_CORS_ORIGINS=https://flotilla.test,https://www.flotilla.test,https://console.flotilla.test
export FLOTILLA_LOCAL_TEST=1
export FLOTILLA_ACME_EMAIL=admin@flotilla.test
export FLOTILLA_LOCAL_TLS_CERT=/tmp/flotilla-dogfood/certs/fullchain.pem
export FLOTILLA_LOCAL_TLS_KEY=/tmp/flotilla-dogfood/certs/privkey.pem
export FLOTILLA_NGINX_CONF_DIR=/tmp/flotilla-dogfood/nginx
mkdir -p "$FLOTILLA_ROOT/data" "$FLOTILLA_NGINX_CONF_DIR"
./bin/flotillad
```

Read the one-time setup token printed on first start or from
`$FLOTILLA_ROOT/data/setup-token` (mode `0600`), then complete setup through the
API host. Store the admin password only in your password manager.

## 3. CLI login

```bash
flotilla auth login --api-url https://api.flotilla.test --ca-file "$(mkcert -CAROOT)/rootCA.pem"
flotilla whoami
```

Use a separate API token for scripts (`flotilla tokens create --name dogfood`)
and never paste token values into shared logs.

## 4. Deploy dogfood services

Create the two dogfood projects and their services using the Console or CLI:

- `flotilla-web` (`production`): `website` (`examples/dogfood/website`),
  `docs` (`examples/dogfood/docs`), `console` (static Console export served as
  an image or nginx service), and `status` (`examples/dogfood/status`).
- `flotilla-demo` (`production`): `postgres` (database, `postgres:16-alpine`,
  port `5432`, engine `postgres`) and `demo` (`examples/dogfood/demo`,
  port `8080`, health path `/health`) attached to `postgres` with env key
  `DATABASE_URL`.

Assign custom domains `flotilla.test`, `www.flotilla.test`,
`docs.flotilla.test`, and `status.flotilla.test`, and point them at the
services. Verify `https://console.flotilla.test` returns `444` when
unauthenticated through the API-host login flow, then lands on the Console
after login.

Deploy once from the Console and once through the CLI. Trigger one more deploy
with a signed webhook fixture request (GitHub/GitLab/generic headers) and
confirm the accepted push creates an Operation.

## 5. Operational checks

Exercise each v1 loop and record evidence in `docs/V1-RELEASE-CHECKLIST.md`:

- Exact rollback to an earlier release; confirm domains are unchanged.
- Config restart: change a non-secret env var, confirm a new release and
  restart Operation, then test a failed restart and retry.
- Write-only env: verify list/detail responses contain keys only, never values.
- Logs: tail/since/filter and the 1,000-line cap; confirm secrets are redacted.
- Metrics: `5m`/`1h`/`24h` ranges render from sampled data.
- Backups: create, download with `0600`, restore offline, and destroy the
  database with `--purge-data` (typed confirmation + unchecked-by-default
  checkbox in Console).
- Operation recovery: restart `flotillad` during a running operation and
  confirm it becomes failed/interrupted, the previous release stays active, and
  retry creates a new Operation.
- Webhook: valid push creates a deploy Operation; invalid signature is
  rejected; repeated delivery is deduplicated.

## 6. Browser smoke script

`console/scripts/browser-smoke.mjs` is the Playwright smoke script. The
`dogfood` harness suite runs it automatically against the real TLS Console; it
can also be run manually against a local stack. It reads:

```
FLOTILLA_CONSOLE_URL=https://console.flotilla.test
FLOTILLA_API_URL=https://api.flotilla.test
FLOTILLA_ADMIN_PASSWORD=...
FLOTILLA_SERVICE_NAME=demo
FLOTILLA_LOCAL_CA_INSECURE=1   # local self-signed CA only
```

Run it with `node console/scripts/browser-smoke.mjs` after `npm ci` in
`console/`. It exits non-zero on failure and never prints passwords or tokens.
