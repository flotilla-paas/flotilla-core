# Flotilla dogfood assets

Deployable services used by `docs/V1-DOGFOOD.md` to exercise Flotilla with its
own surfaces.

| Service | Type | Source/build path | Port / health | Notes |
|---|---|---|---|---|
| `website` | web (static) | git, build path `examples/dogfood/website` | `80`, `/` | Landing page with a Login link that resolves `api.<current-domain>/login` at runtime |
| `docs` | web (static) | git, build path `examples/dogfood/docs` | `80`, `/` | Public docs site; `content/` is refreshed from repository docs before dogfood |
| `status` | web (static) | git, build path `examples/dogfood/status` | `80`, `/` | Checks the API health endpoint from the browser |
| `demo` | web | git, build path `examples/dogfood/demo` | `8080`, `/health` | Reads `DATABASE_URL` from an attachment to the PostgreSQL provider |

Suggested Flotilla project layout:

- `flotilla-web`: `website`, `docs`, `console`, `status`
- `flotilla-demo`: `postgres` (database, engine `postgres`, image `postgres:16-alpine`, port `5432`),
  then `demo` attached with env key `DATABASE_URL`.

`demo` verifies database reachability on `GET /health`. Static images are built
from nginx alpine; `demo` uses Python's standard library only and binds
`0.0.0.0:8080`.
