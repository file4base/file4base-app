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

**File4Base** is a powerful open-source low-code relational database and visual layout platform that combines the **rapid visual design of classic desktop database studios** (drag-and-drop layouts, portals, scripts, Kiosk mode, and instant form/list/report views) with the **reliability of a modern cloud-native stack** (decoupled Go REST API, PostgreSQL 16 / MariaDB 11 persistence, multi-user RBAC + TOTP MFA, and Dockerized Web & Native Desktop clients).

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
- **Data Persistence**: Relational storage in PostgreSQL, MariaDB or SQLite (one file per solution, no database server) with dynamic schema metadata tables.


## Repository Documentation
- [Architecture Specification](docs/specs/ARCHITECTURE.md)
- [API Best Practices & Telemetry Specification](docs/specs/API_BEST_PRACTICES.md)
- [REST API Reference](docs/api/API_REFERENCE.md)
- [Implementation Roadmap](docs/specs/ROADMAP.md)
- [Database Abstraction Layer (DBAL) Spec](docs/specs/DBAL_SPECIFICATION.md)
- [Functional Specification (Feature Mapping)](docs/specs/FUNCTIONAL_SPECIFICATION.md)
- [Dynamic Layout JSON Schema](docs/specs/layout_schema.json)
- [Menu Bar & Functional Command Reference](docs/specs/file4base_menu_reference_guide.md)
- [Assisted FileMaker Migration Specification](docs/specs/filemaker_migration.md)
- [FileMaker to File4Base Migration Guide & Case Study (`Recipes`)](docs/tutorials/filemaker_migration_guide.md)
- [File4Base Mobile: Android and iOS, building, signing and testing](docs/mobile.md)


## Security Model
- **Sessions**: `POST /api/v1/auth/login` returns a bearer token bound to one user and one database. Every schema, data, security and solution endpoint requires it; only the health probes, Swagger UI, sign-in and the database selector are public.
- **Per-session database**: the server keeps no global "active database". Two clients signed in to different databases never affect each other.
- **Roles enforced by the server**: `owner`, `admin` and `user`, plus per-layout permissions (`read_write`, `read_only`, `none`) that also govern record access through the data API.
- **No default accounts**: a database gets its first owner with the credentials chosen when it is created.
- **Secure defaults**: only a signed-in owner creates databases, no other web origin may call the API from a browser, there is no default database password, and the database is not published outside the Docker network.
- **Configuration** (environment variables of the API server): `DATABASE_URL` (required), `SESSION_TTL` (default `12h`), `CORS_ALLOWED_ORIGINS` (default empty: same origin only; list other web origins as `scheme://host:port`), `ALLOW_PUBLIC_DATABASE_CREATION` (default `false`; `true` lets anyone who reaches the server create a database, which a new server does not need, see [First solution](#first-solution)), `FILE4BASE_ADMIN_DATABASE` (deprecated, to be replaced by server accounts: the owners of that database administer the server through the server-wide Server Tools; empty disables them), `FILE4BASE_SUPER_OWNER` (bootstrap super-owners as `database:username`), `FILE4BASE_SETUP_CODE` (the code that creates those reserved databases without a super-owner; random and printed in the server log when unset).

Details: [REST API Reference - Authentication & Authorization](docs/api/API_REFERENCE.md#authentication--authorization).

## Execution Modalities

### 1. Server Deployment (Docker Compose)
When launched via Docker Compose, File4Base acts as a full multi-user application server:
- **PostgreSQL 16**: not published on the host. Only the API reaches it, inside the `file4base-net` network (MariaDB: see below). Developers who need it from the host use an override file ([CONTRIBUTING.md](CONTRIBUTING.md#database-access-from-the-host)).
- **Backend Core API (Go)**: Port `8080` (`/healthz`, `/api/v1/schemas`, `/api/v1/data`)
- **File4Base Web Client (Nginx)**: Port `3000` (browser-accessible client), and `3443` for HTTPS once the certificate exists. The API creates a local certificate authority on its first start and keeps it in the `file4base-tls` volume: download it from **Server Tools > Domain & SSL/TLS**, install it once per machine, and `https://localhost:3443` is trusted — restarts and renewals do not invalidate it.

#### Installation
The stack does not start without a database password: there is no default
one. Generate it into `.env` next to `docker-compose.yml` once, and keep `.env`
with your backups (the password is needed to use the database volume):

```bash
# New install only: create .env (readable by you only) from the documented
# settings, with a generated database password (letters and digits only).
# If .env exists it is kept: its password matches the database.
if [ -e .env ]; then echo ".env exists: kept as is"; else (umask 077 &&
  cp .env.example .env && echo "POSTGRES_PASSWORD=$(openssl rand -hex 32)" >> .env); fi

# Start complete File4Base server stack (builds the API and the web client images)
docker compose up -d --build

# Check server health
curl http://localhost:8080/healthz

# Access web application
open http://localhost:3000
```

Without `POSTGRES_PASSWORD`, `docker compose up` stops with
`required variable POSTGRES_PASSWORD is missing a value` and says what to set.
**Upgrading an install that never set it?** Its volume was created with
`dev_password`: see the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

`--build` builds the images from this checkout. Images of 0.22.0 and earlier
(already pulled, or from Docker Hub) still have the old defaults: CORS open to
every origin and a Web Client that calls `127.0.0.1:8080`. Use `--build` until
a release with these defaults is published.

On a new Docker volume, PostgreSQL starts with its administrative `postgres`
database and no File4Base solution database. Docker's `POSTGRES_DB` setting
only applies when PostgreSQL initializes an empty data volume: existing volumes
keep their databases and data, which remain available in the database
selector. Do not remove a volume to change this behavior unless you intend to
delete its persisted data.

#### First solution
Only a signed-in owner can create a database, so a new server, which has no
account yet, creates its first solution with a setup code. Name that solution's
database and its first owner in `.env`; that owner becomes a super-owner, who
administers the server (server-wide Server Tools):

```bash
echo "FILE4BASE_SUPER_OWNER=<database>:<username>" >> .env   # e.g. main:admin
docker compose up -d     # applies it (MariaDB: -f docker-compose.mariadb.yml)
# The setup code (a new random one at each start of the API)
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
administrators sign in there with their server account. The console manages
the server accounts (create, enable or disable, delete, password, server roles),
each account's access to the solutions, and an overview of every account's
access to every solution. A code set in `FILE4BASE_SETUP_CODE` is used instead
of the printed one and is never logged; a printed code is valid until the
server restarts. Wrong codes are throttled per client address, but a printed code is
still accepted from a throttled address, so wrong guesses cannot lock you out.
A `FILE4BASE_SETUP_CODE` value never changes, so it is also locked server-wide
after many wrong codes; `create-admin` (below) still works then. Through the
Web Client, every browser has Nginx's address, and so shares one throttle,
unless `FILE4BASE_TRUSTED_PROXIES` names the `file4base-net` subnet
(`.env.example`). As for the first solution, work on the server itself, through an SSH
tunnel, or over HTTPS: plain HTTP to another machine sends the code and the
password in clear text. `create-admin` (below) does the same from the host.

The existing ways of administering the server (`FILE4BASE_SUPER_OWNER`,
`FILE4BASE_ADMIN_DATABASE`, super-owners) keep working for now.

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
them): its Nginx forwards `/api/` and `/healthz` to the API, so it needs no
CORS setting. The desktop app is not a browser and needs none either.
`CORS_ALLOWED_ORIGINS` is only for other web applications that call the API
from a browser: list their origins, e.g.
`CORS_ALLOWED_ORIGINS=https://intranet.example.lan`.

#### Changing the database password
PostgreSQL reads `POSTGRES_PASSWORD` only when it creates an empty volume, so
editing `.env` alone does not change the password of an existing database.
Change it in PostgreSQL first, then in `.env`:

```bash
openssl rand -hex 32    # the new password
docker compose exec postgres psql -U file4base -d postgres -c '\password file4base'
# Paste it twice, set POSTGRES_PASSWORD=<new password> in .env, then:
docker compose up -d
```

#### Images and versions
The images are published on Docker Hub for `linux/amd64`, `linux/arm64` and
`linux/arm/v7`, so they run on macOS and Windows (Docker Desktop, Intel or Apple
Silicon / ARM), Linux on Intel/AMD or ARM, and Raspberry Pi with a 64-bit or
32-bit OS:
[`cloudresources/file4base-api`](https://hub.docker.com/r/cloudresources/file4base-api) and
[`cloudresources/file4base-web`](https://hub.docker.com/r/cloudresources/file4base-web),
tagged with the version in the root `VERSION` file (and `latest`).

```bash
docker compose pull && docker compose up -d   # run the published images
docker compose up -d --build                  # or build them locally
./scripts/publish_images.sh                   # maintainers: build and push a release
```

Set `FILE4BASE_VERSION` (tag) or `FILE4BASE_REGISTRY` (Docker Hub namespace)
in `.env` to run another release or registry.

#### Data persistence and backups
PostgreSQL stores all its databases in the named Docker volume
`file4base-postgres-data`. It survives `docker compose down` and image rebuilds;
only `docker compose down -v` or `docker volume rm` delete it.

```bash
# Back up every database (and roles) to backups/file4base-postgres-v<version>-<date>.sql.gz
./scripts/backup_postgres.sh backup

# List backups / restore one (asks for confirmation, stops the API meanwhile)
./scripts/backup_postgres.sh list
./scripts/backup_postgres.sh restore backups/<file>.sql.gz
```

#### Whole-server dump with the engine's own tools
`engine-backup` writes one gzip file with every database and every role
(PostgreSQL) or account (MariaDB) on the server. It uses the engine's own dump
tool: `pg_dumpall --clean --if-exists`, or
`mariadb-dump --all-databases --single-transaction --routines --events --triggers`.
It works on both stacks. The file is written under a `.partial` name, renamed
only when the dump has finished, and created with mode `0600`. The command
refuses to overwrite an existing file.

```bash
# 1. Create the dump inside the API container (replace <name>, for example file4base-2026-12-02)
docker exec file4base-api /app/server engine-backup /app/data/backups/<name>.sql.gz

# 2. Copy it out of the container (the target folder must exist)
mkdir -p backups
docker cp file4base-api:/app/data/backups/<name>.sql.gz ./backups/

# 3. Delete the copy that is left on the server
docker exec file4base-api rm /app/data/backups/<name>.sql.gz
```

With `docker-compose.yml`, `/app/data/backups` is bind-mounted to
`./data/backups`, so the dump also appears there; step 3 removes it from that
folder too. The MariaDB stack has no such mount, so steps 2 and 3 are the only
way to get the file out of the container.

**What the dump contains:** every database, every table, routines, events and
triggers, and every PostgreSQL role or MariaDB account with its privileges.
Accounts come with their password hashes. The MariaDB 10.11 client writes a
sandbox comment that MariaDB 11 cannot read; the tool drops that line so the dump
restores on the current image.

**What it does not contain:**
- The control store, `file4base_control.db` in `/app/data`: server accounts,
  grants, schedules, mail profiles, projects and permission tables. It is a
  SQLite file, not part of the database engine, so the dump does not include it.
  Copying it is a manual step for now, with the API stopped.
- The TLS files in `/app/data/tls`.
- Your `.env` file.
- The per-solution backups made from the app (`.f4b.json`, `BackupsDir`).

**What to keep, and where:**
- **The dump file**, in at least one place outside the server. It holds your data
  and the password hashes of every account.
- **Your `.env` from the same install.** A restore brings back the database
  accounts and their passwords as they were when the dump was made, so the
  passwords in `.env` must match them.
- **The control-store file**, copied separately (see above) until the dump covers it.
- **`FILE4BASE_BACKUP_KEY` (planned, not implemented yet).** When the control
  store joins the dump, it will be encrypted with this key. Keep the key outside
  the server and apart from the dump file: without it, the control-store part
  cannot be restored. Nothing needs to be set until that change ships.

**Restore**

PostgreSQL: place the file in `backups/` and run the script. It asks for
confirmation and stops the API while it restores:

```bash
./scripts/backup_postgres.sh restore backups/<name>.sql.gz
```

MariaDB: stop the API, load the dump into the server, start the API again:

```bash
docker compose -f docker-compose.mariadb.yml stop api
gunzip -c backups/<name>.sql.gz | docker exec -i file4base-mariadb sh -c 'exec mariadb -uroot -p"$MARIADB_ROOT_PASSWORD"'
docker compose -f docker-compose.mariadb.yml start api
```

The password is read inside the container from `MARIADB_ROOT_PASSWORD`, so it
never appears in the host's command line. Because the dump includes accounts, a
restore also resets the database passwords to those in effect at dump time. If
`MARIADB_PASSWORD` or `MARIADB_ROOT_PASSWORD` changed after the dump, set them
again with `ALTER USER` after the restore, and keep `.env` matching.

`scripts/backup_postgres.sh` stays in place for now; this change does not replace it.

#### MariaDB instead of PostgreSQL
`docker-compose.mariadb.yml` is the same stack on MariaDB 11: the API runs with
`DB_ENGINE=mariadb` and a MySQL-format DSN, and `deploy/mariadb/init.sql` grants
the API account the privileges it needs to create one database per solution.

```bash
# New install only (an existing .env is kept), as for PostgreSQL
if [ -e .env ]; then echo ".env exists: kept as is"; else (umask 077 &&
  cp .env.example .env && echo "MARIADB_PASSWORD=$(openssl rand -hex 32)" >> .env &&
  echo "MARIADB_ROOT_PASSWORD=$(openssl rand -hex 32)" >> .env); fi
docker compose -f docker-compose.mariadb.yml up -d --build
```

Both passwords are required, and MariaDB is not published on the host either.
To change one on an existing volume, use `ALTER USER` in MariaDB first
(`docker compose -f docker-compose.mariadb.yml exec mariadb mariadb -uroot -p`),
then update `.env`.

It is a separate stack, not an overlay: run one engine at a time (both bind the
same host ports), and note that solutions do not move between engines by
copying volumes — export a solution and its data and import them into the other
stack. The Go test suite runs against both engines in CI
(`F4B_TEST_ENGINE=mariadb`).

#### SQLite instead of PostgreSQL
`docker-compose.sqlite.yml` runs the API alone, with `DB_ENGINE=sqlite`: each
solution database is one file in the API's named volume, with no database
server. Keep it on that volume — the server refuses network shares and Docker
Desktop bind mounts, where SQLite's locks do not protect a database.

```bash
docker compose -f docker-compose.sqlite.yml up -d
docker exec file4base-api /app/server sqlite-backup <database> /app/data/backups/<file>
```

PostgreSQL stays the default engine. See
[docs/specs/sqlite_engine.md](docs/specs/sqlite_engine.md) for the defaults,
the differences (sort order, numbers) and the benchmarks; the Go test suite
runs on SQLite in CI too (`F4B_TEST_ENGINE=sqlite`).

A restore checks the archive before stopping anything and stops at the first
SQL error. Its exit status says what happened: `0` restored (the API is
started again if it was running), `1` nothing was changed, `2` the restore
failed part-way (the databases may be partially restored; the API is left
stopped until a backup is restored again), `3` restored but the API could not
be started. `RESTORE_CONFIRM=restore` skips the confirmation prompt;
`scripts/tests/backup_postgres_test.sh` tests these outcomes.

### 2. Standalone Desktop Client (macOS / Windows / Linux)
The native desktop client runs locally on developer workstations (including Apple Silicon M-series Macs, Windows, and Linux):
- Connects through configurable port (default: `http://localhost:8080`), with interactive Host & Port Settings dialog (accessible by clicking the server status pill in the AppBar).
- Performs generic preflight checks (connectivity, Docker daemon, database engine status).
- Official adaptive light/dark branding icons integrated into macOS `.appiconset`, Windows `app_icon.ico`, and Linux headers.

```bash
# Run locally in development
cd client
flutter run -d macos    # or windows, linux

# Build native release bundles with packaging script
./scripts/build_desktop.sh macos     # outputs dist/File4Base-macOS-universal.zip
./scripts/build_desktop.sh windows   # outputs dist/File4Base-Windows-x64.zip
./scripts/build_desktop.sh linux     # outputs dist/File4Base-Linux-x64.tar.gz
```

### 3. Automated CI/CD Workflows
A GitHub Actions workflow (`.github/workflows/desktop_release.yml`) runs the Go server checks (`go vet` and the test suite against a PostgreSQL service) and the Flutter tests, and automatically compiles and packages native release builds for macOS, Windows, and Linux on every release tag or workflow dispatch.

## Documentation

- **[Complete File4Base v0.19.2 Manual (`docs/manual-file4base-0.19.2.md`)](docs/manual-file4base-0.19.2.md)** — Full User, Visual Designer, Schema & Scripting Engineer, and Server Administrator manual with 20 UI screenshots (`docs/images/manual-0.19.2/`).
- **[REST API & Realtime Reference (`docs/api/API_REFERENCE.md`)](docs/api/API_REFERENCE.md)** — Complete `/api/v1/*` and WebSocket protocol documentation.
- **[Menu Reference Guide (`docs/specs/file4base_menu_reference_guide.md`)](docs/specs/file4base_menu_reference_guide.md)** — Detailed menu bar and shortcut reference.
- **[Server Tools & MFA Specification (`docs/specs/server_tools_and_mfa.md`)](docs/specs/server_tools_and_mfa.md)** — Architecture and operational guide for the 9 Server Tools modules and TOTP 2FA.
