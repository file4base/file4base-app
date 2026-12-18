# <img src="docs/file4base-icon.png" alt="File4Base Icon" width="40" style="vertical-align: middle;"> File4Base (f4b)

[![GitHub Release](https://img.shields.io/github/v/release/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/releases)
[![Docker API Image](https://img.shields.io/docker/v/cloudresources/file4base-api?label=docker%20api&style=flat-square&color=blue&logo=docker)](https://hub.docker.com/r/cloudresources/file4base-api)
[![Docker Web Image](https://img.shields.io/docker/v/cloudresources/file4base-web?label=docker%20web&style=flat-square&color=blue&logo=docker)](https://hub.docker.com/r/cloudresources/file4base-web)
[![Go Version](https://img.shields.io/github/go-mod/go-version/file4base/file4base-app?filename=server%2Fgo.mod&style=flat-square&logo=go)](https://github.com/file4base/file4base-app/blob/main/server/go.mod)
[![Flutter](https://img.shields.io/badge/Flutter-Desktop%20%26%20Web-02569B?style=flat-square&logo=flutter)](https://github.com/file4base/file4base-app/tree/main/client)
[![Go Report Card](https://goreportcard.com/badge/github.com/file4base/file4base-app?style=flat-square)](https://goreportcard.com/report/github.com/file4base/file4base-app)
[![License](https://img.shields.io/github/license/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/blob/main/LICENSE)
[![CI / Code Quality](https://img.shields.io/github/actions/workflow/status/file4base/file4base-app/code_quality.yml?branch=main&label=CI%20%26%20Analysis&style=flat-square)](https://github.com/file4base/file4base-app/actions/workflows/code_quality.yml)
[![Desktop & Docker Release](https://img.shields.io/github/actions/workflow/status/file4base/file4base-app/desktop_release.yml?branch=main&label=Desktop%20%26%20Docker%20CI%2FCD&style=flat-square)](https://github.com/file4base/file4base-app/actions/workflows/desktop_release.yml)
[![Documentation](https://img.shields.io/badge/docs-GitHub%20Pages-blue?style=flat-square)](https://file4base.github.io/file4base-app/)
[![GitHub issues](https://img.shields.io/github/issues/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/issues)
[![GitHub pull requests](https://img.shields.io/github/issues-pr/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/pulls)
[![GitHub stars](https://img.shields.io/github/stars/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/network)
[![Docker Pulls (API)](https://img.shields.io/docker/pulls/cloudresources/file4base-api?label=api%20pulls&style=flat-square&logo=docker)](https://hub.docker.com/r/cloudresources/file4base-api)
[![Docker Pulls (Web)](https://img.shields.io/docker/pulls/cloudresources/file4base-web?label=web%20pulls&style=flat-square&logo=docker)](https://hub.docker.com/r/cloudresources/file4base-web)
[![Docker Image Size](https://img.shields.io/docker/image-size/cloudresources/file4base-api/latest?style=flat-square&color=blue&logo=docker)](https://hub.docker.com/r/cloudresources/file4base-api)
[![Go Reference](https://img.shields.io/badge/go-reference-blue?style=flat-square&logo=go)](https://pkg.go.dev/github.com/file4base/file4base-app)
[![GitHub contributors](https://img.shields.io/github/contributors/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/graphs/contributors)
[![GitHub repo size](https://img.shields.io/github/repo-size/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app)
[![GitHub last commit](https://img.shields.io/github/last-commit/file4base/file4base-app?style=flat-square)](https://github.com/file4base/file4base-app/commits/main)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/file4base/file4base-app)

**File4Base** is a powerful open-source low-code relational database and visual layout platform that combines the **rapid visual design of classic desktop database studios** (drag-and-drop layouts, portals, scripts, Kiosk mode, and instant form/list/report views) with the **reliability of a modern cloud-native stack** (decoupled Go REST API, SQLite or PostgreSQL 16 persistence, multi-user RBAC + TOTP MFA, and Dockerized Web & Native Desktop clients).

File4Base is an independent project. References to Claris products do not imply
affiliation, sponsorship or endorsement. Claris, FileMaker and FileMaker
WebDirect are trademarks of Claris International Inc. See the
[license and reference-material guidance](docs/LEGAL.md) and
[contribution guidelines](CONTRIBUTING.md).

## Architecture Highlights
- **Backend (Go 1.26+)**: REST API with per-database sessions and role-based authorization, Clean Architecture, `pgx/v5`, PostgreSQL 16. Real-time WebSocket sync is planned (Roadmap Phase 6).
- **Frontend (Flutter Desktop & Web Client)**: Native desktop application targeting macOS (Apple Silicon M-series & Intel), Windows, and Linux, plus the containerized **File4Base Web Client** served via Nginx, compiled to WebAssembly (WasmGC) with a JavaScript bundle shipped alongside it as a fallback for browsers without WasmGC support.
- **Server Tools & Container Update Watcher**: Built-in administration console for container monitoring, version update detection & pre-backup stack upgrades, point-in-time snapshots, ACME SSL/TLS, live API telemetry, and cron schedules.
- **Environment & Preflight Engine**: Automated startup check verifying Docker presence, daemon state, and host architecture, with direct download and auto-launch prompts.
- **Data Persistence**: Relational storage in SQLite (the default: one file per solution, no database server) or PostgreSQL, with dynamic schema metadata tables.

---

## Security Model
- **Sessions**: `POST /api/v1/auth/login` returns a bearer token bound to one user and one database. Every schema, data, security and solution endpoint requires it; only the health probes, Swagger UI, sign-in and the database selector are public.
- **Per-session database**: the server keeps no global "active database". Two clients signed in to different databases never affect each other.
- **Roles enforced by the server**: `owner`, `admin` and `user`, plus per-layout permissions (`read_write`, `read_only`, `none`) that also govern record access through the data API.
- **No default accounts**: a database gets its first owner with the credentials chosen when it is created.
- **Secure defaults**: only a signed-in owner creates databases, no other web origin may call the API from a browser, there is no default database password, and the database is not published outside the Docker network.
- **Configuration** (environment variables of the API server): `DB_ENGINE` (`sqlite` or `postgres`), `DATABASE_URL` (required), `SESSION_TTL` (default `12h`), `CORS_ALLOWED_ORIGINS` (default empty: same origin only; list other web origins as `scheme://host:port`), `ALLOW_PUBLIC_DATABASE_CREATION` (default `false`; `true` lets anyone who reaches the server create a database, which a new server does not need, see [First solution](#first-solution)), `FILE4BASE_ADMIN_DATABASE` (deprecated, to be replaced by server accounts: the owners of that database administer the server through the server-wide Server Tools; empty disables them), `FILE4BASE_SUPER_OWNER` (bootstrap super-owners as `database:username`), `FILE4BASE_SETUP_CODE` (the code that creates those reserved databases without a super-owner; random and printed in the server log when unset).

Details: [REST API Reference - Authentication & Authorization](docs/api/API_REFERENCE.md#authentication--authorization).

---

## Operators: Server Deployment & Administration

### 1. Server Deployment (Docker Compose)
A single `docker-compose.yml` deploys the File4Base server stack and selects the
database engine through `DB_ENGINE` in `.env` (`sqlite` by default, or `postgres`):
- **Backend Core API (`file4base-api`)**: Port `8080` (`/healthz`, `/api/v1/*`, `/admin/`, `/fmi/data/*`).
- **File4Base Web Client (`file4base-web`, Nginx)**: Port `3000` (HTTP), and `3443` for HTTPS once a certificate exists. The API creates a local certificate authority on its first start and keeps it in the `file4base-tls` volume: download it from **Server Tools > Domain & SSL/TLS**, install it once per machine, and `https://localhost:3443` is trusted — restarts and renewals do not invalidate it.
- **Database engine**: embedded SQLite (default), one file per solution on the `file4base-sqlite-api-data` volume, with no database server; or `file4base-postgres` (PostgreSQL 16, `DB_ENGINE=postgres`) inside `file4base-net` (never published on the host).

#### Choosing the database engine
A File4Base server runs on **one** of two engines, chosen with `DB_ENGINE`
before its first start:

| `DB_ENGINE` | Engine | Suits |
|---|---|---|
| `sqlite` (default) | Embedded SQLite, one file per solution | Most installs: no database server, no database password, backups are file copies (`server sqlite-backup`) |
| `postgres` | PostgreSQL 16 | Teams that already run PostgreSQL, or need its tooling, replication or connection pooling |

MariaDB is no longer supported as the File4Base database since the release
after 0.24.0 (#296), and a MariaDB install cannot be upgraded in place: on
0.24.x, save each solution with **File > Save a Copy As...** (solution bundle
`.f4p` and data bundle `.f4data`), start the new version on SQLite or
PostgreSQL, and open both files there. Server accounts are not carried over
(see the upgrade notes in [CHANGELOG.md](CHANGELOG.md)).

Every engine serves the same solutions, Data API and clients. Changing
`DB_ENGINE` later does not move existing solutions: the server then opens the
other engine's (empty) store, so pick the engine once and keep it.

#### Installation
The default engine, SQLite, needs no database server and no database password:

```bash
# SQLite (default; creates .env readable by you only)
if [ -e .env ]; then echo ".env exists: kept as is"; else (umask 077 &&
  cp .env.example .env); fi

# Pull published images (or use `docker compose up -d --build` to build locally)
docker compose up -d

# Check server health and open the Web Client
curl http://localhost:8080/healthz
open http://localhost:3000
```

Each solution database is one `<name>.sqlite` file on the
`file4base-sqlite-api-data` named volume. Keep solutions on that named volume:
the server refuses network shares and Docker Desktop bind mounts, where
SQLite's locks do not protect a WAL database. See
[docs/specs/sqlite_engine.md](docs/specs/sqlite_engine.md).

**Upgrading a PostgreSQL install?** SQLite became the default in
the release after 0.24.0. Add `DB_ENGINE=postgres` to `.env` to
keep your engine: an install whose `.env` holds a database password but no
`DB_ENGINE` refuses to start rather than open an empty SQLite server. From
0.23.0 or 0.24.0, stop every server of that version first: the first start copies the server
accounts, grants and schedules of the `file4base_control` database on the
PostgreSQL server into the
control file, once, and marks the database as moved to that file. Keep that
control file (`CONTROL_DB_PATH`, the `data` volume): a server started on
another one refuses to start rather than bring back a stale snapshot;
`FILE4BASE_CONTROL_REIMPORT=1` copies it again, replacing that file's
accounts.

#### PostgreSQL (`DB_ENGINE=postgres`)
For teams that already run PostgreSQL. The stack does not start without a
database password: there is no default one. Generate `.env` once next to
`docker-compose.yml`, and keep it with your backups (the password is needed to
use the database volume):

```bash
if [ -e .env ]; then echo ".env exists: kept as is"; else (umask 077 &&
  cp .env.example .env && echo "DB_ENGINE=postgres" >> .env &&
  echo "POSTGRES_PASSWORD=$(openssl rand -hex 32)" >> .env); fi
docker compose up -d
```

Without `POSTGRES_PASSWORD`, `docker compose up` stops with
`required variable POSTGRES_PASSWORD is missing a value` and says what to set.
**Upgrading an install that never set it?** Its volume was created with
`dev_password`: see the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

On a new Docker volume, PostgreSQL starts with its administrative `postgres`
database and no File4Base solution database. Docker's `POSTGRES_DB` setting
only applies when PostgreSQL initializes an empty data volume: existing volumes
keep their databases and data, which remain available in the database selector.
Do not remove a volume to change this behavior unless you intend to delete its
persisted data.

#### Switching Database Engine (`DB_ENGINE`)
Run one engine at a time (both bind the same API and Web Client ports).
Solutions do not move between engines by copying volumes: export a solution and
its data and import them into the target stack.

#### Connection limits and scaling (many solutions / PgBouncer)
This applies to PostgreSQL. On SQLite a connection is an open
file, not a server connection: there is no server limit to share, and these
settings are ignored.

Each hosted solution has its own SQL database pool, bounded by a server-wide
open-connection budget across all solutions:

- **Default engine limits**: The PostgreSQL 16 Compose stack ships with
  `max_connections=300` (`POSTGRES_MAX_CONNECTIONS` in `.env`).
- **Automatic connection budget**: At startup, `file4base-api` reads the
  engine's `max_connections` and derives a server-wide cap
  (`FILE4BASE_DB_MAX_OPEN_CONNS` overrides it; `FILE4BASE_DB_MAX_OPEN_PER_DB`
  caps any single solution, default `10`), shrinks idle connections per
  solution as more solutions open, and evicts idle connections from the
  least-recently-used solutions when all slots are taken. If every slot
  remains busy past the wait window, the API answers `503 Service Unavailable`
  with a `Retry-After` header so clients can retry cleanly.
- **Sizing rule of thumb**: Because idle solutions no longer hold permanent
  connections, `max_connections` only needs to cover peak *concurrent active*
  queries across the server plus 20–50 connections of headroom for
  `file4base_control`, host CLI commands, and `engine-backup` — not one idle
  slot per hosted solution.
- **PgBouncer (optional, for large or multi-replica PostgreSQL deployments)**:
  Put PgBouncer in front of PostgreSQL with `pool_mode = transaction` and
  `max_prepared_statements = 200` (PgBouncer 1.21+, or append
  `default_query_exec_mode=exec` to PostgreSQL `DATABASE_URL` when using older
  PgBouncer without protocol-level prepared statement caching). Set
  `FILE4BASE_DB_MAX_OPEN_CONNS` to match PgBouncer's `max_client_conn` (minus
  headroom), and point `engine-backup` directly at PostgreSQL rather than
  through transaction-pooled PgBouncer.

#### First solution
Only a signed-in owner can create a database, so a new server, which has no
account yet, creates its first solution with a setup code. Name that solution's
database and its first owner in `.env`; that owner becomes a super-owner, who
administers the server (server-wide Server Tools):

```bash
echo "FILE4BASE_SUPER_OWNER=<database>:<username>" >> .env   # e.g. main:admin
docker compose up -d
# Print the one-time setup code
docker logs file4base-api 2>&1 | grep 'setup code'
```

Then, in the Web Client (http://localhost:3000) or the desktop app, open
**New Database**, set **Database Name** to `<database>` and **User** to
`<username>`, choose a strong password, and enter the setup code when the dialog
asks for it. Through the API, send it as `setup_code` to `POST /api/v1/databases`.

Nothing is opened to the network meanwhile: without the code, nobody can create
that database (`403`), nor any other without signing in (`401`). There is no
setting to turn off afterwards and no further restart; keep
`FILE4BASE_SUPER_OWNER`, which makes that account sign in as a super-owner.
Work on the server itself, through an SSH tunnel
(`ssh -L 3000:localhost:3000 <server>`) or over HTTPS (`:3443`): plain HTTP to
another machine sends the password and the code in clear text.

After that, the owner creates the next solutions while signed in
(**File > New Database...**, or a FileMaker migration). Server accounts (#185)
and the server console's first administrator (below) will replace this step.

#### Server console
The API serves a server console at `/admin/`: http://localhost:3000/admin/
through the Web Client, or http://localhost:8080/admin/ on the API itself.
On a server with no administrator yet, it asks for the setup code, then a name
and a password, and creates the first server administrator (a server account
with `administer_server`):

```bash
# Printed at every start while the server has no administrator
docker logs file4base-api 2>&1 | grep 'setup code'
```

Setup happens once: afterwards the page answers that the server is set up, and
administrators sign in there with their server account. The console is organized
into **Dashboard** (sessions by client type, solutions, engine pool, TLS expiry,
latest backup, and API traffic), **Solutions** (hosted solution list, catalog
inspection/optimization, backups, deletion, and connected clients with
disconnect), **Backups** (schedules, run history, and on-demand snapshots),
**Configuration** (General, TLS & certificates, Send Mail SMTP profiles, and
alert notifications), **Access paths** (REST API, Web Client, Data API aliases,
and reserved OData status), **Administration** (server accounts, roles, per-solution
grants, and access overview), and **Logs & audit** (filterable audit trail with
CSV/JSON export and API log viewer). A code set in `FILE4BASE_SETUP_CODE` is used instead
of the printed one and is never logged; a printed code is valid until the
server restarts. Wrong codes are throttled per client address, but a printed code
is still accepted from a throttled address, so wrong guesses cannot lock you out.
A `FILE4BASE_SETUP_CODE` value never changes, so it is also locked server-wide
after many wrong codes; `create-admin` (below) still works then. Through the
Web Client, every browser has Nginx's address, and so shares one throttle,
unless `FILE4BASE_TRUSTED_PROXIES` names the `file4base-net` subnet
(`.env.example`). As for the first solution, work on the server itself, through
an SSH tunnel, or over HTTPS: plain HTTP to another machine sends the code and
the password in clear text. `create-admin` (below) does the same from the host.

The existing ways of administering the server (`FILE4BASE_SUPER_OWNER`,
`FILE4BASE_ADMIN_DATABASE`, super-owners) keep working until a server
administrator first signs in to the console. That sign-in retires them for
good: their sessions end, they no longer grant anything at any sign-in, and
dropping a database then needs a server administrator. Make sure you can sign
in to the console before you rely on it, then remove both variables from
`.env`; the server logs a warning at each start while one is still set. Until
you do, the names they list stay reserved and protected. Keep backups of
`file4base_control.db` taken after the cutover: restoring one from before it
makes the old ways grant again.

#### Server administrator recovery
A server administrator (a server account with `administer_server`) who lost
their password is recovered from the host, as `fmsadmin resetpw` does on
FileMaker Server. Nothing of this is reachable from the network:

```bash
# Asks for the new password twice, ends the account's open sessions
docker exec -it file4base-api /app/server reset-password <name>
# Also reactivate it, and give it administer_server again
docker exec -it file4base-api /app/server reset-password --enable --grant-admin <name>
# Without a terminal: from standard input, or a generated one printed once,
# which must be changed at the next sign-in
printf '%s\n' "$NEW_PASSWORD" | docker exec -i file4base-api /app/server reset-password --password-stdin <name>
docker exec file4base-api /app/server reset-password --generate <name>
# A server with no administrator yet (unattended install); --generate works
# here too, and that password must also be changed at the first sign-in
docker exec -it file4base-api /app/server create-admin <name>
```

The password is never an argument. The commands write the control store
(`CONTROL_DB_PATH`) while the server runs. Each one is audited there, in the
same transaction as the change, and shows in the console's audit trail as
`Host reset-password` or `Host create-admin` by `host`, kept even when the
trail is cleared; it also writes a `server_access: ... by host` line to the
server log (`docker logs file4base-api`). `create-admin` is refused once the
server has an active administrator.

An administrator who sets someone's password in the console can tick *Must be
changed at the next sign-in* (`must_change_password`). Until its holder
changes it, the console and the File4Base client refuse to sign in with it
(`password_change_required`); the console's sign-in page then asks for a new
password.

#### Web Client and CORS
The Web Client calls the API on the address it was opened from
(`http://<host>:3000`, `https://<host>:3443`, or a reverse proxy in front of
them): its Nginx forwards `/api/`, `/healthz`, and `/.well-known/file4base.json`
to the API, so it needs no CORS setting. The desktop app is not a browser and
needs none either. If you host `file4base-web` on a separate origin from the
API, set `FILE4BASE_WEB_API_URL` or `FILE4BASE_WEB_DISCOVERY_DOMAIN` in `.env`
(served via `/client-config.json`) and list the Web Client's origin in
`CORS_ALLOWED_ORIGINS`, e.g. `CORS_ALLOWED_ORIGINS=https://intranet.example.lan`.

#### Server Discovery & DNS (LAN and Internet)
Clients resolve a server without typing raw IPs and ports manually:
- **Local network (LAN):** On first launch (when no server is saved yet), Desktop and Mobile probe `127.0.0.1:8080`, `file4base.local`, and `file4base` in parallel. Pointing an internal DNS `A` record or mDNS host name (`file4base` / `file4base.local`) to your server makes clients connect automatically.
- **Internet domain pointers:** Users can enter a bare domain (`example.com`) or email-style identifier (`user@example.com`). The client resolves `https://<domain>/.well-known/file4base.json` (served by `file4base-api`, configurable with `FILE4BASE_PUBLIC_URL` and `FILE4BASE_DISCOVERY_NAME`), then RFC 2782 DNS `SRV`/`TXT` records (`_file4base._tcp.<domain>`), and finally `https://file4base.<domain>` / `https://<domain>`.
- See [Server Discovery & DNS Resolution](docs/specs/server_discovery.md) for DNS zone examples, TLS SAN setup, `--dart-define` enterprise builds, and verification commands.

#### Changing the database password
PostgreSQL reads its password only when it initializes an empty data
volume, so editing `.env` alone does not change the password of an existing
database. Change it in the engine first, then update `.env`:

- **PostgreSQL**:
  ```bash
  openssl rand -hex 32    # new password
  docker compose exec postgres psql -U file4base -d postgres -c '\password file4base'
  # Set POSTGRES_PASSWORD=<new password> in .env, then:
  docker compose up -d
  ```

#### Images and versions
Multi-arch images (`linux/amd64`, `linux/arm64`, `linux/arm/v7`) are published on
Docker Hub at
[`cloudresources/file4base-api`](https://hub.docker.com/r/cloudresources/file4base-api) and
[`cloudresources/file4base-web`](https://hub.docker.com/r/cloudresources/file4base-web),
tagged with the root `VERSION` file (and `latest`):

```bash
docker compose pull && docker compose up -d   # run published images
docker compose up -d --build                  # or build from this checkout
```

Set `FILE4BASE_VERSION` (tag) or `FILE4BASE_REGISTRY` (Docker Hub namespace)
in `.env` to run another release or registry.

#### Backups and restore
Database volumes (`file4base-postgres-data`,
`file4base-sqlite-api-data`, `file4base-api-data`, `file4base-tls`) survive
`docker compose down` and image rebuilds; only `docker compose down -v` or
`docker volume rm` deletes them.

- **PostgreSQL (`engine-backup`)**:
  `engine-backup` writes a gzipped whole-server dump (every database, routine,
  trigger, and role) with mode `0600` using `pg_dumpall --clean
  --if-exists`:
  ```bash
  # Back up to ./data/backups/<name>.sql.gz (mounted at /app/data/backups)
  docker exec file4base-api /app/server engine-backup /app/data/backups/<name>.sql.gz
  ```
  Move or copy dumps off the server together with `.env` (and copy `/app/data/file4base_control.db`
  separately with the API stopped, since server accounts, grants, schedules, and
  mail profiles live in the control store rather than the database engine).

  To restore a dump, stop the API, feed the archive into the engine, and start
  the API again:
  ```bash
  # PostgreSQL
  docker compose stop api
  gunzip -c ./data/backups/<name>.sql.gz | docker compose exec -T postgres psql -U file4base -d postgres
  docker compose start api
  ```
  Because engine dumps include account password hashes, keep `.env` matching the
  dump (or update passwords afterwards).
- **SQLite (`sqlite-backup` / `sqlite-restore`)**:
  ```bash
  docker exec file4base-api /app/server sqlite-backup <database> /app/data/backups/<name>.sqlite
  ```

### 2. Standalone Desktop & Mobile Clients
Native builds target macOS (Apple Silicon & Intel), Windows, Linux, Android, and iOS:
- Connects via automatic LAN DNS discovery (`file4base.local`, `file4base`, `127.0.0.1:8080`), Internet domain pointers (`example.com` via `/.well-known/file4base.json` or `_file4base._tcp` DNS `SRV`), `--dart-define=FILE4BASE_DEFAULT_URL`, or a manually configured server URL.
- Desktop builds perform startup preflight checks (connectivity, Docker daemon, database engine status).
- See [docs/specs/server_discovery.md](docs/specs/server_discovery.md) for DNS and auto-discovery setup, and [docs/mobile.md](docs/mobile.md) for Android/iOS build, signing, and simulator testing details.

---

## Developers & Maintainers

- **Contribution & legal rules**: Read [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/LEGAL.md](docs/LEGAL.md) before submitting PRs.
- **Publish multi-arch Docker images**: `./scripts/publish_images.sh`
- **Desktop local dev & packaging**:
  ```bash
  cd client && flutter run -d macos    # or windows, linux
  ./scripts/build_desktop.sh macos     # dist/File4Base-macOS-universal.zip
  ./scripts/build_desktop.sh windows   # dist/File4Base-Windows-x64.zip
  ./scripts/build_desktop.sh linux     # dist/File4Base-Linux-x64.tar.gz
  ```
- **Local database access & tests**: Publish `127.0.0.1:5432` via `docker-compose.override.yml`, verify compose defaults with `./scripts/tests/compose_defaults_test.sh`, and run Go/Flutter tests (`F4B_TEST_ENGINE=postgres|sqlite`). See [CONTRIBUTING.md](CONTRIBUTING.md#development-environment).
- **CI/CD Workflows**: `.github/workflows/code_quality.yml` (`go vet`, ARMv7 build check, SQLite Go suite, compose defaults check, `flutter analyze`), `.github/workflows/desktop_release.yml` (PostgreSQL Go suite, Flutter tests, multi-platform native builds), `.github/workflows/mobile.yml`, and `.github/workflows/deploy_docs.yml`.

---

## Documentation
- **[File4Base User & Operations Manual (v0.24.0)](docs/manual-file4base-0.24.0.md)** — First-time server bootstrap, standard-user provisioning, daily Web Client workflows, screenshots, and basic-usage video walkthrough (supersedes the [v0.19.2 manual](docs/manual-file4base-0.19.2.md)).
- **[Architecture Specification](docs/specs/ARCHITECTURE.md)** & **[Implementation Roadmap](docs/specs/ROADMAP.md)**
- **[REST API Reference](docs/api/API_REFERENCE.md)** & **[API Best Practices & Telemetry](docs/specs/API_BEST_PRACTICES.md)**
- **[Database Abstraction Layer (DBAL)](docs/specs/DBAL_SPECIFICATION.md)** & **[SQLite Engine Spec](docs/specs/sqlite_engine.md)**
- **[Functional Specification](docs/specs/FUNCTIONAL_SPECIFICATION.md)** & **[Dynamic Layout JSON Schema](docs/specs/layout_schema.json)**
- **[Menu Bar & Functional Command Reference](docs/specs/file4base_menu_reference_guide.md)**
- **[Server Tools & MFA Specification](docs/specs/server_tools_and_mfa.md)**
- **[Server Discovery & DNS Resolution](docs/specs/server_discovery.md)** — LAN DNS (`file4base`, `file4base.local`), Internet domain pointers (`/.well-known/file4base.json`, `_file4base._tcp` DNS `SRV`), Web `/client-config.json`, and `--dart-define` builds.
- **[Assisted FileMaker Migration Spec](docs/specs/filemaker_migration.md)** & **[Migration Case Study (`Recipes`)](docs/tutorials/filemaker_migration_guide.md)**
- **[File4Base Mobile Guide](docs/mobile.md)**
