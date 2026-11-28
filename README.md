# Split

Bill splitting at [split.theodoretliu.com](https://split.theodoretliu.com): add
people and items, then share a link so everyone sees what they owe and can pay
by Venmo.

- **Server**: Go, [chi](https://github.com/go-chi/chi) for routing,
  [sqlc](https://sqlc.dev) over SQLite ([modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), pure Go).
- **Frontend**: React + MobX + Tailwind, built with Vite and embedded into the Go binary.
- **Hosting**: one Fly.io machine (app `split-rails`, region `sjc`) with the
  database on a Fly volume, behind Cloudflare.

## Layout

```
main.go                  config + server startup
internal/server/         HTTP handlers and routes
internal/db/             schema.sql, queries.sql, sqlc-generated code
internal/signedcookie/   HMAC-signed cookies
web/                     Vite SPA; web/dist is embedded via web/embed.go
deploy, bin/dev          deploy to production / run locally
```

## Develop

Needs Go 1.27+ and Node 24+.

```sh
bin/dev
```

Open http://localhost:5173. Vite serves the SPA with hot reload and proxies API
calls to the Go server on :8080, which restarts when `.go` or `.sql` files
change. Data goes in `data/development.sqlite`.

After editing `internal/db/queries.sql` or `schema.sql`, regenerate:

```sh
go generate ./...
```

Tests and checks (also run by `./deploy`): `bin/predeploy`.

## API

Who may edit a split is decided by a signed `user_id` cookie. The browser that
created a split can edit it. Anyone else with the link gets it read-only.

| Route | |
| --- | --- |
| `GET /`, `GET /splits` | create a split and redirect to it. `?q=` imports a base64 JSON split (see `internal/server/import.go`) |
| `POST /splits` | create a split, returns `{"id"}` |
| `GET /splits/{id}`, `GET /splits/{id}/view` | the SPA |
| `GET /splits/{id}.json` | `{"id", "data", "read_only"}` |
| `PUT /splits/{id}` | `{"data": ...}` replaces the split's data (owner only, 202) |
| `GET /healthz` | 200 when the database is reachable |

## Deploy

```sh
./deploy            # checks, volume snapshot, build on Fly's builder, release, smoke test
./deploy --help     # --build-only, --local (build with local Docker), -y, ...
```

`fly deploy` builds the `Dockerfile` from this directory and rolls the machine.
The script refuses to deploy uncommitted changes, snapshots the database volume
first, and prints the previous image so a rollback is one command:

```sh
fly deploy -a split-rails --image <previous image>
```

### Configuration

Set in `fly.toml` (`PORT`, `DATABASE_PATH`) and Fly secrets:

- `COOKIE_SECRET`: 32+ random bytes that sign the `user_id` cookie. Set it
  once with `fly secrets set -a split-rails --stage COOKIE_SECRET="$(openssl rand -hex 32)"`.
  Changing it makes every existing split read-only to its creator.
