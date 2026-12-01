# Run the development stack

`make dev` serves the Go site at `http://localhost:4000` and rebuilds it when source files change.

## Prerequisites

- Install Go at the version specified in `go.mod`.
- Install Air: `go install github.com/air-verse/air@latest`.
- Install Docker with Compose support.
- Install Rust/Cargo to build the native fitting worker (`make build-dogma`).
- Install Node 24+ and browser dependencies: `npm --prefix frontend ci --ignore-scripts`.

## Procedure

1. Create `.env` from `.env.example` if the file does not exist.
2. Configure the local services in `.env`:

   ```dotenv
   DATABASE_URL=postgresql://evekill:evekill@127.0.0.1:5432/evekill?sslmode=disable
   DATABASE_READ_URL=postgresql://evekill:evekill@127.0.0.1:5432/evekill?sslmode=disable
   REDIS_HOST=127.0.0.1
   REDIS_PORT=6379
   REDIS_PASSWORD=
   REDIS_DB=0
   MEMGRAPH_URL=bolt://127.0.0.1:7687
   NODE_ENV=development
   PORT=4000
   ```

3. Start the dependencies: `docker compose up -d postgres valkey memgraph`.
4. Build the application: `make build`.
5. Check connectivity: `./bin/shrike doctor`.
6. Inspect the schema: `./bin/shrike db:migrations`.
7. Apply pending application migrations: `./bin/shrike db:migrate --apply`.
8. Apply queue migrations: `./bin/shrike queue:migrate`.
9. Start the site: `make dev`.
10. Open `http://localhost:4000`.

`make dev DEV_PORT=4001` selects another port. Stop the server with Ctrl+C.
Local PostgreSQL data persists under `.data/postgres`; restarting Compose preserves it.

## Upgrade local PostgreSQL 18 data

The PostgreSQL 19 image checks the bind mount for clusters from earlier major
versions and exits if it finds an 18 cluster. To keep the default local
`evekill` database, stop Shrike and all writers, then dump the running 18
database. If you have already switched images, temporarily set the Compose
PostgreSQL image to `postgres:18.6` and start that service first.

```sh
dump=$(mktemp .data/evekill-18.XXXXXX)
docker compose exec -T postgres pg_dump -U evekill -d evekill -Fc > "$dump"
```

Continue after the dump succeeds. If you created additional roles, create
them in the new cluster before restoring objects they own. The Compose init
scripts create the standard `evekill` and `evekill_read` roles.

```sh
docker compose stop postgres
test ! -e .data/postgres-18 && mv .data/postgres .data/postgres-18
```

After the move succeeds, select the PostgreSQL 19 image in Compose and start
the new cluster. Restore the dump and check the schema before restarting any writers.

```sh
docker compose up -d --wait postgres
docker compose exec -T postgres pg_restore -U evekill -d evekill --clean --if-exists --exit-on-error < "$dump"
./bin/shrike db:migrate --apply
./bin/shrike queue:migrate
```

Keep the dump and `.data/postgres-18` until you have checked your local data.
To return to 18 before resuming writes, stop PostgreSQL, move the new cluster
directory aside, move `.data/postgres-18` back to `.data/postgres`, and start
the service with the 18.6 image.

## Verification

```sh
curl --fail http://localhost:4000/health
curl --fail http://localhost:4000/
```

All migrated pages are served by Go/templ; unknown routes return HTTP 404.

All HTTP surfaces run in Go: pages, API, authentication, images, and WebSockets.
The backend starts native Rust fitting workers on demand. Their calculation
code and the browser WASM remain pinned to the same upstream engine and SDE.

Templates and frontend assets live in `internal/frontend`. Air regenerates templates and rebuilds Go after source changes.
Open pages share one development reload stream and reload automatically after each Air rebuild. Browsers without a working SharedWorker use short version checks instead, so multiple tabs cannot reserve all HTTP connections. Generated Go files are checked in; the templ tool version is pinned in `go.mod`.
Browser sources live in `frontend/src/browser`; JavaScript output is generated in
`internal/frontend/static`. `make dev` starts a source watcher alongside Air, so
TypeScript, styles and relevant page-source changes rebuild and reload
automatically. Development output includes readable code and linked source maps.
Production builds are minified and remove owned development maps.
All authored browser controllers are strict TypeScript. Stimulus owns component
actions and lifecycle; pure helpers and transport remain ordinary typed modules.
Edit sources under `frontend/`, rather than the generated JavaScript.

```sh
npm --prefix frontend ci --ignore-scripts
make build-browser-assets
make test-frontend
```

`make build` compiles browser sources before Go. A direct `go build` can still use
checked-in production bundles. Asset-group Make targets remain available; JS
changes rebuild the complete shared graph. Rebuild Rust changes with
`make build-dogma` and restart Go to replace its existing worker pool. See
[the browser source guide](../architecture/browser-assets.md).

`DOGMA_WORKER_PATH` overrides the native executable (default `bin/shrike-dogma`).
`DOGMA_SDE_DIR` overrides its FlatBuffer directory; `DOGMA_WORKER_PROCESSES`
sets the pool size (default 4, range 1–32). Both worker and data paths are
explicitly configured in the production image.

Custom-domain requests retain their original Host header. Test an existing board with:

```sh
curl --fail -H 'Host: void.localhost:4000' http://localhost:4000/api/site
```

Custom boards use their configured widgets, themes, navigation and entity scope.

## Recovery

If startup reports a database connection failure, run `docker compose ps` and `./bin/shrike doctor`.
Confirm both database URLs point to the local database. Process environment variables override `.env`.

If migrations report existing tables without a ledger, inspect the database before using `db:baseline`.
Do not baseline an empty database: it needs the initial schema migration.

If port 4000 is occupied, stop its existing server or choose another `DEV_PORT`.

`dev` uses HTTP. To test HTTPS, stop it and run
`./bin/shrike serve --port 4000 --tls-cert cert.pem --tls-key key.pem`
with a trusted development certificate. See [local HTTPS](tls.md#local-https).

Images use the local Go image service. The previous Nuxt remote-image proxy is removed.
Configure `IMAGE_STORAGE_PATH` or the image object-store settings when image testing is needed.

Shared Rust adapter changes require `make build-dogma-wasm` as well as the native build. Install the Rust WASM target and wasm-bindgen-cli 0.2.128 for that optional task; checked-in WASM remains sufficient for ordinary development.
