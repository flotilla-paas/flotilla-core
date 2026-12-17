# Flotilla v0 — REST + SSE API Reference (`/api/v0`)

Base URL on the control plane: **`http://127.0.0.1:8099/api/v0`** (localhost only; no auth
in v0 — see [`DEVELOPMENT.md` §10](./DEVELOPMENT.md)). All request/response bodies are JSON
unless noted; SSE endpoints stream `text/event-stream` with `data: ` lines.

Conventions: `{id}` path params are the resource ids returned on create
(`prj_…`, `svc_…`, `rel_…`). Errors return `{"error":"message"}` with a 4xx/5xx status:
validation errors are `400`, missing resources `404`, and deploy reconcile failures `502`
with the failed release in the body. v0 nginx vhosts listen on HTTP behind an external TLS
terminator; no certificate handling is built in.

---

## Meta

| Method | Path | Description |
|---|---|---|
| GET | `/health` | `{"status":"ok","time":...}` |
| GET | `/version` | `{"name":"flotilla","api":"v0"}` |

## Projects

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/projects` | `{"name":"demo"}` | Create project (+ dedicated docker network). → `201` Project |
| GET | `/projects` | — | `{"projects":[...]}` |
| GET | `/projects/{id}` | — | Project |
| GET | `/projects/{id}/services` | — | `{"services":[...]}` |
| POST | `/projects/{id}/services` | see below | Create a service. → `201` Service |

**Create service body** (fields optional unless noted):

```json
{
  "name": "api",                 // required
  "type": "web",                 // "web" (default) or "database"
  "source": "image",             // "image" or "git"
  "image": "traefik/whoami:latest",   // for source=image
  "repo_url": "https://github.com/you/app",  // for source=git
  "git_ref": "main",             // optional branch/ref
  "build_path": "",              // optional subdir within repo
  "start_cmd": "",               // optional (image: CMD override only, not ENTRYPOINT)
  "container_port": 80,          // port the app listens on
  "health_path": "/",            // HTTP health check path
  "replicas": 1,
  "engine": "redis"              // for type=database: postgres|mysql|redis
}
```

Validation (`400`): service `name` must slugify to a non-empty value (max 63 chars); `type`
must be `web` or `database`; `source` must be `image` (requires `image`) or `git` (requires
`repo_url`); `container_port` is 1–65535 (default 80); `health_path` must start with `/`
(default `/`); `replicas` must be >= 1 (default 1; negative rejected). `PATCH` applies the
same validation to the resulting service.

## Services

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}` | — | Service (includes `desired_release_id`, `active_release_id`) |
| PATCH | `/services/{id}` | partial spec | Update image/repo/port/health/start_cmd (pointers; only sent fields change); validated |
| DELETE | `/services/{id}` | — | Destroy: remove all containers + routing; retains the service if backend destruction fails |
| POST | `/services/{id}/deploy` | — | Create + roll out a new release. → `201` Release, or `502` `{"error","release"}` on health-gate abort |
| POST | `/services/{id}/scale` | `{"replicas":3}` | Scale replicas from the desired/active release intent (`replicas >= 1`; zero rejected) |
| POST | `/services/{id}/rollback` | `{"release_id":"rel_…"}` | Transactionally roll back to a prior built release (code + env snapshot); rejects failed/pending/building or snapshotless targets |
| GET | `/services/{id}/releases` | — | `{"releases":[...]}` newest first |
| GET | `/services/{id}/events` | `?limit=N` | `{"events":[...]}` deploy/scale/rollback/restart lifecycle |
| GET | `/services/{id}/domains` | — | `{"domains":[{"hostname","managed",...}]}` |
| GET | `/services/{id}/metrics` | — | `ResourceStats` (cpu%, mem, per-replica) |

## Env vars / secrets

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}/env` | — | `{"env":[{"key","secret","value":"••••••","updated_at"}]}` — **values always masked** |
| PUT | `/services/{id}/env` | `{"key":"K","value":"V","secret":true,"restart":false}` | Upsert one var; persists immediately and is applied on the next reconcile, or pass `restart:true` for an immediate safe rolling restart |
| POST | `/services/{id}/env/import` | `{"dotenv":"A=1\nB=2","secret":false,"restart":false}` | Bulk import `.env`; optional `restart:true` |
| DELETE | `/services/{id}/env/{key}` | `?restart=true` | Remove a var; optional immediate restart |

Env/config model: each deploy captures a sealed env snapshot on the release. Live env vars
are the current config for restarts and reconciler convergence; rollback restores the target
release's snapshot only after the backend converges, then atomically commits env + pointers.

## Attachments

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/services/{id}/attach` | `{"provider_id":"svc_…","env_key":"DATABASE_URL"}` | Link consumer→provider; auto-injects a connection string on reconcile (dynamic, not release-snapshotted). `env_key` defaults to `DATABASE_URL`. Connection host = provider slug over the project network |
| GET | `/services/{id}/attachments` | — | `{"attachments":[...]}` |
| DELETE | `/services/{id}/attach/{attachment_id}` | — | Remove attachment; restarts the consumer if deployed |

Connection-string formats by provider `engine`:
`postgres://user:pass@<slug>:<port>/db?sslmode=disable`, `redis://<slug>:<port>`,
`mysql://user:pass@<slug>:<port>/db`.

## Streaming (SSE — `text/event-stream`)

| Method | Path | Description |
|---|---|---|
| GET | `/services/{id}/logs` | Merged stdout/stderr across replicas, prefixed `[container] line` |
| GET | `/services/{id}/metrics/stream` | CPU/mem snapshots every 2s |
| GET | `/releases/{id}/buildlog` | Live build output for a git release (BuildKit/Nixpacks) |

Consume with `curl -N`:

```bash
curl -s -N http://127.0.0.1:8099/api/v0/services/$SID/logs
```

---

## End-to-end walkthrough (copy-paste)

```bash
API=http://127.0.0.1:8099/api/v0

# 1. Project + image service, deploy, route hostname
PID=$(curl -s -XPOST $API/projects -d '{"name":"demo"}' | jq -r .id)
SID=$(curl -s -XPOST $API/projects/$PID/services -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$SID/deploy
H=$(curl -s $API/services/$SID/domains | jq -r '.domains[0].hostname')
curl -sI http://$H/                  # route $H to nginx; terminate TLS at your edge for HTTPS

# 2. Scale to 3 + confirm load-balancing
curl -s -XPOST $API/services/$SID/scale -d '{"replicas":3}'
for i in $(seq 1 9); do curl -s http://$H/ | grep -i hostname; done   # 3 distinct

# 3. Change an env var (immediate safe rolling restart)
curl -s -XPUT $API/services/$SID/env -d '{"key":"GREETING","value":"hi","secret":false,"restart":true}'
curl -s $API/services/$SID/env       # value masked ••••••

# 4. Roll back to the previous release
PREV=$(curl -s $API/services/$SID/releases | jq -r '.releases[1].id')
curl -s -XPOST $API/services/$SID/rollback -d "{\"release_id\":\"$PREV\"}"

# 5. Git (Nixpacks, no Dockerfile) service
GSID=$(curl -s -XPOST $API/projects/$PID/services -d '{"name":"web","type":"web","source":"git","repo_url":"https://github.com/you/node-app","container_port":3000,"health_path":"/","replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$GSID/deploy      # blocks during build; watch buildlog:
# curl -s -N $API/releases/<rel_id>/buildlog

# 6. Attach a database
RSID=$(curl -s -XPOST $API/projects/$PID/services -d '{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7-alpine","container_port":6379,"replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$RSID/deploy
curl -s -XPOST $API/services/$GSID/attach -d "{\"provider_id\":\"$RSID\",\"env_key\":\"REDIS_URL\"}"
# -> REDIS_URL=redis://cache:6379 injected; reachable by slug over the project network
```
