# Flotilla v0 — REST + SSE API Reference (`/api/v0`)

Base URL on this VM: **`http://127.0.0.1:8099/api/v0`** (localhost only; no auth in v0 —
see [`DEVELOPMENT.md` §10](./DEVELOPMENT.md)). All request/response bodies are JSON unless
noted; SSE endpoints stream `text/event-stream` with `data: ` lines.

Conventions: `{id}` path params are the resource ids returned on create
(`prj_…`, `svc_…`, `rel_…`). Errors return `{"error":"message"}` with a 4xx/5xx status.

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

## Services

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}` | — | Service (includes `desired_release_id`, `active_release_id`) |
| PATCH | `/services/{id}` | partial spec | Update image/repo/port/health/start_cmd (pointers; only sent fields change) |
| DELETE | `/services/{id}` | — | Destroy: remove all containers + routing |
| POST | `/services/{id}/deploy` | — | Create + roll out a new release. → `201` Release, or `502` `{"error","release"}` on health-gate abort |
| POST | `/services/{id}/scale` | `{"replicas":3}` | Scale replicas + update upstream live |
| POST | `/services/{id}/rollback` | `{"release_id":"rel_…"}` | Roll back to a prior release (code + config) |
| GET | `/services/{id}/releases` | — | `{"releases":[...]}` newest first |
| GET | `/services/{id}/events` | `?limit=N` | `{"events":[...]}` deploy/scale/rollback/restart lifecycle |
| GET | `/services/{id}/domains` | — | `{"domains":[{"hostname","managed",...}]}` |
| GET | `/services/{id}/metrics` | — | `ResourceStats` (cpu%, mem, per-replica) |

## Env vars / secrets

| Method | Path | Body | Description |
|---|---|---|---|
| GET | `/services/{id}/env` | — | `{"env":[{"key","secret","value":"••••••","updated_at"}]}` — **values always masked** |
| PUT | `/services/{id}/env` | `{"key":"K","value":"V","secret":true}` | Upsert one var → safe rolling restart |
| POST | `/services/{id}/env/import` | `{"dotenv":"A=1\nB=2","secret":false}` | Bulk import `.env` → `{"count":N,"status":"imported"}` |
| DELETE | `/services/{id}/env/{key}` | — | Remove a var |

## Attachments

| Method | Path | Body | Description |
|---|---|---|---|
| POST | `/services/{id}/attach` | `{"provider_id":"svc_…","env_key":"DATABASE_URL"}` | Link consumer→provider; auto-injects a connection string on reconcile. `env_key` defaults to `DATABASE_URL`. Connection host = provider slug over the project network |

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

# 1. Project + image service, deploy, live HTTPS
PID=$(curl -s -XPOST $API/projects -d '{"name":"demo"}' | jq -r .id)
SID=$(curl -s -XPOST $API/projects/$PID/services -d '{"name":"whoami","type":"web","source":"image","image":"traefik/whoami:latest","container_port":80,"health_path":"/","replicas":1}' | jq -r .id)
curl -s -XPOST $API/services/$SID/deploy
H=$(curl -s $API/services/$SID/domains | jq -r '.domains[0].hostname')
curl -sI https://$H/                 # HTTP/2 200

# 2. Scale to 3 + confirm load-balancing
curl -s -XPOST $API/services/$SID/scale -d '{"replicas":3}'
for i in $(seq 1 9); do curl -s https://$H/ | grep -i hostname; done   # 3 distinct

# 3. Change an env var (safe rolling restart)
curl -s -XPUT $API/services/$SID/env -d '{"key":"GREETING","value":"hi","secret":false}'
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
