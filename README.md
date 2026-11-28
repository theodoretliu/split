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
internal/db/             migrations/, queries.sql, sqlc-generated code
internal/splits/         creating, reading and updating splits, and who may edit them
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

Schema changes are [golang-migrate](https://github.com/golang-migrate/migrate)
migrations in `internal/db/migrations/`, named
`<UTC timestamp>_<description>.up.sql` (plus an optional `.down.sql`). They're
embedded in the binary and applied at startup, each in a transaction. The
`go_schema_migrations` table records the version and a `dirty` flag; golang-migrate's
default table name is taken by the Rails app's own `schema_migrations`, which is left
alone. If a migration fails, its changes roll back, the version stays dirty, and the
server won't start until you fix the migration and reset the row
(`UPDATE go_schema_migrations SET version = <last good>, dirty = 0`). Add a new
file rather than editing one that has shipped. sqlc reads the same directory as
the schema. After changing migrations or `internal/db/queries.sql`,
regenerate:

```sh
go generate ./...
```

Tests and checks (also run by `./deploy`): `bin/predeploy`.

## Routes

Who may edit a split is decided by a signed `user_id` cookie. The browser that
created a split can edit it. Anyone else with the link gets it read-only.

**API** (JSON in and out; errors are `{"error": "..."}`):

| Route | |
| --- | --- |
| `POST /api/splits` | create a split, optionally with `{"data": ...}` → `201 {"id"}`. The SPA calls this on a new split's first edit |
| `GET /api/splits/{id}` | `{"id", "data", "read_only"}` |
| `PUT /api/splits/{id}` | `{"data": ...}` replaces the split's data → `204`, or `403` if you didn't create it |

**MCP** (`internal/server/mcp.go`): `POST /mcp` on the host
`mcp.split.theodoretliu.com` (`MCP_HOST`) is a stateless
[MCP](https://modelcontextprotocol.io) server with no auth. With it an
assistant can turn a photo of a receipt into a split and hand back the share
link. It has the same create/get/update as the API:

- `create_split` creates a split and returns an `edit_token`. The token's
  SHA-256 goes in `split_edit_tokens`, and the split's `user_id` is `token`,
  which no browser cookie can hold, so the split is read-only in every browser.
- `update_split` replaces a split's contents and needs its `edit_token`.
  It can't change splits made in a browser.
- `get_split` reads any split.

Its input schemas, tool descriptions and server instructions tell the model
the data shape and how the math works.

It is also an [MCP App](https://modelcontextprotocol.io/extensions/apps): on
hosts that support it, each tool's result shows in the chat as a card with the
QR code of the share link, what each person owes, and the items, where the user
taps names to say who had what. The card is a small React app
(`web/src/mcp-app`), which `vite.mcp-app.config.ts` builds into one
self-contained file, `web/dist/mcp-app.html`. The tools name it as their
`ui://` resource, and the host renders it in an iframe and sends it the tool
result. Taps show at once (the card works out the new amounts itself) and are
saved half a second after the last one, together, with `assign_items`, which
hosts that support MCP Apps offer to the card but not the model (other clients
list it like any tool; it needs the edit token). It changes the items'
splitters only if they're all still what the card showed, and the card then
tells the model what changed (`ui/update-model-context`). `assign_item`, which
changes one item, is kept for cards that hosts have cached. Cards made by `create_split` or
`update_split` can edit (they have the edit token); `get_split` cards can't.
Without a built card (e.g. `go test`), the tools don't link to one. To try
the card, `bin/dev` rebuilds it as it changes, and the Go server reads it from
`web/dist` in development.

`/mcp` 404s on the site's host, and the
MCP host serves only `/mcp` and `/healthz`, redirecting other pages to the
site. In development (`bin/dev`) `/mcp` is served on every host: point an MCP
client (e.g. `npx @modelcontextprotocol/inspector`) at `http://localhost:8080/mcp`.

**Pages:**

| Route | |
| --- | --- |
| `GET /splits/{id}`, `GET /splits/{id}/view` | the SPA (redirects home if the split doesn't exist) |
| `GET /`, `GET /splits` | the editor for a new split, which isn't saved until its first edit, so visits (and crawlers) write nothing. With `?q=` (a base64 JSON import, see `internal/server/import.go`) the server creates the split and redirects to it |
| `GET /splits/{id}/qr`, `GET /splits/{id}/qr.svg` | a page with a big QR code of the share link (`/view`), to show people in person; or just the SVG |
| `GET /assets/*` | Vite's hashed build output, cached forever |
| `GET /healthz` | 200 when the database is reachable (Fly health check) |
| anything else | the static 404 page (`web/public/404.html`) |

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

Set in `fly.toml` (`PORT`, `DATABASE_PATH`), with defaults for `PUBLIC_URL`
(the origin used in links the MCP tools return, `https://split.theodoretliu.com`)
and `MCP_HOST` (`mcp.split.theodoretliu.com`), and Fly secrets:

- `COOKIE_SECRET`: 32+ random bytes that sign the `user_id` cookie. Set it
  once with `fly secrets set -a split-rails --stage COOKIE_SECRET="$(openssl rand -hex 32)"`.
  Changing it makes every existing split read-only to its creator.
