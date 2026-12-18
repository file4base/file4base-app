# File4Base REST API Reference

Base URL (Default): `http://localhost:8080`

> For enterprise architecture guidelines, OpenTelemetry standards, health check probe rules, and RFC 9457 error formatting, see the [API Best Practices Specification](../specs/API_BEST_PRACTICES.md).

---

## Global Headers & Observability

### Request Headers
- `traceparent` *(optional)*: W3C standard trace context (`00-{trace_id}-{span_id}-01`). Injected automatically by the Web client and desktop clients.
- `tracestate` *(optional)*: W3C vendor state for distributed tracing.
- `X-Trace-ID` *(optional)*: Trace identifier alias.
- `X-File4Base-Entry: script` *(optional, record writes)*: the write is a script step's, not data entry (a script may set a field whose auto-enter options prohibit modification).
- `X-File4Base-Validation: override` *(optional, record writes)*: the person was told the values break validation rules that allow it (*Allow user to override during data entry*) and keeps them; the rules that do not allow it still apply.

### Response Headers
- `traceparent`: W3C trace context matching the active span.
- `X-Trace-ID`: Active trace identifier for correlation in structured logs.
- `X-Content-Type-Options: nosniff`
- `X-Frame-Options: SAMEORIGIN`
- `X-XSS-Protection: 1; mode=block`
- `Strict-Transport-Security: max-age=31536000; includeSubDomains`

### RFC 9457 Problem Details Error Envelope
When an error occurs (HTTP 4xx or 5xx), the response body is encoded as `application/problem+json`:
```json
{
  "type": "https://tools.ietf.org/html/rfc9110#section-15.5.5",
  "title": "Not Found",
  "status": 404,
  "detail": "Table with id 'unknown-id' was not found",
  "instance": "/api/v1/schemas/tables/unknown-id",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736"
}
```

#### `424 Failed Dependency`: `external_unavailable`
A request that reads or writes records through an occurrence of **another solution's table** (§ 18, external occurrences) that cannot be reached there, or does what is not done across solutions yet, is refused, never answered from a table of this solution:
```json
{
  "type": "https://file4base.org/errors/external-unavailable",
  "title": "External Table Unavailable",
  "status": 424,
  "detail": "…",
  "instance": "/api/v1/data/orders/42/related",
  "code": "external_unavailable",
  "reference": "Customers",
  "database": "customers_db",
  "reason": "missing"
}
```
`reference` is the file reference to fix, `database` the solution it is mapped to (empty while unmapped). `reason` says what to do:

| `reason` | Meaning | Remedy |
|---|---|---|
| `not_signed_in` | The session is not signed in to that solution. | Sign in to it: `POST /api/v1/auth/link` (§ 7). |
| `no_access` | The account the session holds there may not read that table. | Grant it read access in that solution, or sign in to it with another account. |
| `schema_mismatch` | The table, or a field read through the occurrence, is no longer in that solution. | Verify or bind the reference again (§ 18). |
| `missing` | The reference is unmapped, the occurrence unbound, the solution not installed, or the request needs what is not done across solutions yet: a find on a related field through one, or from one of their records. `detail` says which. | Map or bind the reference (§ 18); otherwise, not yet available. |

A write the account held there may read but not make (create, edit or delete) answers `403 Forbidden`; its `detail` names the occurrence, the table, the solution, the file reference and the account, and says to ask that solution's administrator for the privilege or to sign in to it with another account.

#### `500 Internal Server Error`: `partial_delete`
A cascading delete that reached another solution deletes that solution's records first, in a transaction of its own, then this solution's. No transaction spans two databases, so when this solution's part fails after another's committed, the answer says what is already done:
```json
{
  "type": "https://file4base.org/errors/partial-delete",
  "title": "Delete Partly Done",
  "status": 500,
  "detail": "…",
  "instance": "/api/v1/data/orders/42",
  "code": "partial_delete",
  "partial": true,
  "committed": ["customers_db"],
  "database": "orders_db"
}
```
`committed` are the solutions whose related records are deleted, `database` the one whose records are still there, without them. Deleting the record again once the cause is fixed finishes the cascade, but the re-run may leave records reachable only through the committed part: those records' parents are already gone, so the re-run no longer finds them.

---

## Authentication & Authorization

Every endpoint requires a session, except the health probes, `GET /.well-known/file4base.json`, Swagger UI, the server console's files (`/admin/`), `POST /api/v1/auth/login`, the console's first-run, sign-in and password change routes (`GET`/`POST /api/v1/server/setup`, `POST /api/v1/server/auth/login`, `POST /api/v1/server/auth/change-password`) and the database selector endpoints used before sign-in (`GET /api/v1/databases`, `POST /api/v1/databases`, `POST /api/v1/databases/switch`).

1. Sign in with `POST /api/v1/auth/login`. The response carries an opaque `token`.
2. Send it on every request: `Authorization: Bearer <token>`.
3. Sign out with `POST /api/v1/auth/logout`.

**A session is bound to one user and one database.** The exception is a *console* session (§ 15, *Server console*), which has no database and is accepted only under `/api/v1/server/`. All schema, data, security and solution endpoints operate on the database the session signed in to. The server has no global "active database": two clients signed in to different databases never affect each other. A request that names another database (`?database=` or `X-Database-Name`) is rejected with `403`.

Sessions live in server memory, expire after `SESSION_TTL` of inactivity (default `12h`) and do not survive a server restart. Changing a user's password or role, deactivating or deleting the user, or dropping the database revokes the affected sessions immediately. Every request also checks that the account is still in the state it signed in with (same password, role and active state, and not deleted), so a session opened by a sign-in that was still in progress during such a change is rejected too. The session used to change one's own password stays valid.

| Status | Meaning |
|---|---|
| `401 Unauthorized` | Missing, invalid, expired or revoked token. Sign in again. |
| `403 Forbidden` | The session's role or layout permissions do not allow the operation. |
| `429 Too Many Requests` | Too many failed password checks in a row for this database + username + client; `Retry-After` gives the seconds to wait. Covers `POST /api/v1/auth/login` and credential-based database drops. |
| `503 Service Unavailable` | Database server or server-wide connection budget is saturated (or the control store/database cannot be reached); `Retry-After` indicates seconds before retrying when connections are busy. |

### Real-time change notifications (`GET /api/v1/realtime`)

A WebSocket that pushes a small event when the records or schema of a database change, so other clients reload. The client sends `{"token":"<bearer>"}` as its first message (a browser cannot set an `Authorization` header on a WebSocket); the server replies `{"type":"welcome","origin":"<id>","database":"<db>"}` and then streams events `{"type":"data"|"schema","resource":"<table or kind>","database":"<db>","origin":"<id>","at":<ms>}`. Events are scoped to the client's database; `origin` is the id of the session that caused the change, so a client ignores its own. The event names what changed, not the changed data — the client reloads what it is showing.

### Roles

| Capability | `owner` | `admin` | `user` |
|---|---|---|---|
| Read the schema catalog (tables, occurrences, relationships, layouts, scripts) | yes | yes | yes (layouts with `none` access are hidden) |
| Create / change / delete tables, fields, occurrences, relationships, scripts; create / delete layouts | yes | yes | no |
| Save an existing layout (`PUT /layouts/{id}`) | yes | yes | only with `read_write` on that layout |
| Record CRUD and Find (`/api/v1/data/{table}`) | yes | yes | according to layout permissions (see below) |
| List / create / update / delete users, set layout permissions | yes | yes, except owner accounts | own password only |
| Export solution, export / import data | yes | yes | no |
| Import solution (may create accounts) | yes | no | no |
| Drop the database | yes | no | no |

### Layout permissions on the data API
Permissions are granted per layout (`read_write`, `read_only`, `none`), while the data API works on tables. For a `user`, the level on a table is the most permissive level across all layouts built on that table. A layout without an explicit permission row counts as `read_write`, and so does a table without layouts. `none` blocks reads and writes; `read_only` blocks inserts, updates and deletes.

### Server configuration

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | *(required)* | Connection to the engine's administrative database. The server does not start without it; there is no built-in DSN or password. |
| `SESSION_TTL` | `12h` | Idle lifetime of a session (Go duration). |
| `CORS_ALLOWED_ORIGINS` | *(empty)* | Comma-separated list of other web origins (`scheme://host:port`) allowed to call the API from a browser. Empty sends no CORS header, so only same-origin pages can read responses; the bundled Web Client calls the API on its own origin through its Nginx and needs no entry, and the desktop app is not a browser. Only an exact `*` allows every origin (logged as a warning); an entry that is not a web origin is ignored with a warning. |
| `FILE4BASE_TRUSTED_PROXIES` | *(empty)* | Comma-separated IPs and CIDR ranges of reverse proxies whose `X-Forwarded-For` / `X-Real-IP` headers may be trusted when resolving the client address (audit log, session list, login throttle). Empty trusts no proxy, so those headers are ignored and the direct TCP peer is recorded — a client cannot forge the address attributed to it. Set it to your reverse proxy's address only. For the bundled Nginx Web Client, use the subnet of `file4base-net` (`docker network inspect file4base-net`), not a broad private range such as `172.16.0.0/12`: a client in that range that reaches port 8080 directly could choose the address recorded for it. |
| `ALLOW_PUBLIC_DATABASE_CREATION` | `false` | `true` lets callers without a session create databases (`POST /api/v1/databases`, `migrate/preflight`, `migrate/apply`) and become their owners; the server logs a warning at startup and after each such creation. When `false`, only a signed-in owner can create databases, and a new server creates its first one with the setup code (README, *First solution*). |
| `MIGRATION_MAX_UPLOAD_BYTES` | `2GiB` | Largest multipart FileMaker migration request (§ 13, `migrate/preflight` and `migrate/apply`) a signed-in admin or owner may send. A byte count, or a number with a `KiB`, `MiB` or `GiB` suffix. Callers without a session are always held to the 64 MiB JSON ceiling. Behind the bundled Nginx Web Client, its `client_max_body_size` for `/api/v1/solutions/migrate/` (2g) must be raised as well. |
| `MIGRATION_REQUEST_TIMEOUT` | `30m` | Time a migration preflight or apply may take, upload included (Go duration). Every other request keeps the 60-second limit. |
| `MIGRATION_UPLOAD_DIR` | system temporary directory | Where an uploaded native database copy is written while it is received. It needs free space for the largest upload; the file is private (`0600`) and removed as soon as it has been read. |
| `FILE4BASE_ADMIN_DATABASE` | *(empty)* | **Deprecated** (logged at startup; no effect after the legacy cutover, § 15, *Server console*). Database whose owners are the server administrators (server-wide Server Tools). Empty disables the server-wide tools unless a super-owner exists (see `FILE4BASE_SUPER_OWNER`). |
| `FILE4BASE_SUPER_OWNER` | *(empty)* | **Deprecated**: no effect after the legacy cutover (§ 15, *Server console*). Bootstrap super-owners as `database:username` (comma-separated for several). These owner accounts sign in with full, server-wide control even before a `super_owner` flag is stored; they can then grant the privilege to other owners via `PUT /api/v1/security/users/{id}/super-owner`. |
| `FILE4BASE_SETUP_CODE` | *(random)* | Setup code that lets a caller without a super-owner session create the reserved databases (`FILE4BASE_ADMIN_DATABASE` and the databases of `FILE4BASE_SUPER_OWNER`) through `POST /api/v1/databases` or `POST /api/v1/solutions/migrate/apply` (`setup_code`; case, spaces and dashes are ignored). At least 16 letters or digits; a shorter value is ignored with a warning. When unset, the server draws a random one at each start and prints it in its log, grouped as `XXXX-XXXX-XXXX-XXXX`, at startup while a reserved database is missing or at the first refused attempt; a code set here is never logged. The same code creates the first server administrator at `/admin/` (`POST /api/v1/server/setup`, § 15): while the server has no active `administer_server` account, a random code is printed at every start, even with no reserved database; it is valid until restart, as wrong codes never replace it. A code set here never changes either, so it is also locked server-wide after many wrong codes (§ 15, *First run*). See *Reserved databases* under `POST /api/v1/databases` (#236). |
| `FILE4BASE_LOGIN_MAX_ATTEMPTS` | `10` | Failed password checks in a row (per database + username + client) before a lockout. `0` disables the limit. |
| `FILE4BASE_LOGIN_WINDOW_SECONDS` | `900` | A gap this long with no failure forgets the earlier ones. |
| `FILE4BASE_LOGIN_LOCKOUT_SECONDS` | `900` | How long a tripped lockout lasts. |
| `FILE4BASE_DATA_API_DATABASES` | *(empty)* | Databases the FileMaker Data API (§ 20) serves, comma-separated, each `database` or `FileMaker name=database`. Empty turns `/fmi/data` off. |
| `FILE4BASE_DATA_API_SESSION_TTL` | `15m` | Idle lifetime of a Data API session (Go duration), FileMaker Server's 15 minutes by default. |
| `FILE4BASE_DATA_API_PRODUCT_NAME` | `File4Base Data API` | The name `productInfo` gives. |
| `FILE4BASE_DATA_API_PRODUCT_VERSION`, `FILE4BASE_DATA_API_PRODUCT_BUILD_DATE` | *(empty)* | The `version` and `buildDate` `productInfo` gives; left out when empty. |
| `FILE4BASE_UNSTORED_FIND_MAX_RECORDS` | `50000` | Most records a find, sort or summary computes an unstored calculation for (#149); more answer `422 Too Many Records to Compute`. |
| `FILE4BASE_UNSTORED_FIND_TIMEOUT` | `30s` | Longest it computes them (Go duration), and never more than three quarters of what is left of the request's own time limit, so a longer value is still answered `422` before the request times out. |
| `FILE4BASE_UNSTORED_FIND_MAX_BYTES` | `16MiB` | Most bytes of computed values bound to one statement. |
| `FILE4BASE_SERVER_SCHEDULER` | `true` | Whether this server process may run the server schedules: backups and maintenance (`/api/v1/server/schedules`, `#188`). They are kept in the control store and run one at a time by one goroutine of the one process holding the scheduler lease in it; another process over the same store runs none, and takes over once the lease lapses (2 minutes without renewal). Set it to `false` on a process that should never run them; their times are read in the time zone of `TZ`. A restore is held off by a backup or maintenance of its solution only in the process running them: with several processes, restore through that one. |
| `FILE4BASE_SERVER_SCHEDULE_TIMEOUT` | `6h` | The longest a server schedule's run may take: a run still going then is stopped and recorded as `failed`, so a run that hangs never holds the other schedules back for longer. A run that ignores being stopped for the life of the lease more lets the lease lapse: the schedules then show as not running (`scheduler_running: false`), and another process can take them over. |
| `FILE4BASE_SERVER_SCHEDULE_LOCK_TIMEOUT` | `1m` | How long a scheduled maintenance waits for a lock on a table before it fails, rather than wait as long as the lock is held: PostgreSQL's `lock_timeout`, set on the maintenance's own connection only; on SQLite, how long its `PRAGMA optimize` may take, which it spends waiting for the writer lock. |
| `FILE4BASE_TRANSFER_SCHEDULER` | `true` | Whether this server process runs due transfer schedules (§ 19). Several processes over the same databases may all leave it on: each occurrence is claimed once. Set it to `false` on a process that should only serve requests. |

---

## 1. Documentation & Swagger UI

### `GET /swagger/`
Interactive Swagger UI embedded directly inside the API service container (`file4base-app-api`), enabling exploration and testing of all API endpoints. (Also accessible via `/swagger` and `/docs`).

### `GET /swagger/openapi.json`
Full OpenAPI 3.0.3 specification in JSON format. Also accessible at `/openapi.json` and `/api/v1/openapi.json`.

---

## 2. System & Health Probes

### `GET /healthz`
IETF draft & diagnostic health check. Returns comprehensive system status, version, uptime, and database connectivity.

#### Response `200 OK`
```json
{
  "status": "pass",
  "version": "0.4.7",
  "release_id": "file4base-api-v0.4.7",
  "service_id": "file4base-api",
  "description": "File4Base API Engine Health",
  "uptime_seconds": 3600,
  "checks": {
    "database": {
      "status": "pass",
      "active_database": "file4base_dev"
    }
  },
  "engine": "postgres",
  "database": "connected",
  "active_database": "file4base_dev"
}
```

### `GET /healthz/liveness` (Alias: `GET /livez`)
Kubernetes / Docker container liveness probe. Indicates if the process is alive. If this fails, the container orchestrator restarts the pod/container.

#### Response `200 OK`
```json
{
  "status": "pass",
  "probe": "liveness"
}
```

### `GET /healthz/readiness` (Alias: `GET /readyz`)
Kubernetes / Docker container readiness probe. Indicates whether the service is ready to accept incoming user traffic. Returns `503 Service Unavailable` during startup, during database disconnections, or when a graceful shutdown signal (SIGTERM/SIGINT) is received.

#### Response `200 OK` (Healthy)
```json
{
  "status": "pass",
  "probe": "readiness",
  "database": "connected"
}
```

#### Response `503 Service Unavailable` (Draining / Unhealthy)
```json
{
  "status": "fail",
  "probe": "readiness",
  "database": "disconnected"
}
```

### `GET /healthz/startup` (Alias: `GET /startupz`)
Kubernetes startup probe. Used for slow-starting containers to protect liveness probes during DB migrations or initialization.

#### Response `200 OK`
```json
{
  "status": "pass",
  "probe": "startup"
}
```

### `GET /.well-known/file4base.json`
Unauthenticated server discovery manifest used by Desktop, Mobile, and Web clients to resolve a domain name to the canonical File4Base API URL. See [Server Discovery & DNS Resolution](../specs/server_discovery.md).

- Configured via `FILE4BASE_PUBLIC_URL` (optional; derived from `Host` and trusted `X-Forwarded-Proto` when unset) and `FILE4BASE_DISCOVERY_NAME` (optional display name).
- Returns `Cache-Control: public, max-age=300`.

#### Response `200 OK`
```json
{
  "schema_version": 1,
  "service": "file4base-api",
  "server": "https://files.example.com",
  "version": "0.24.0",
  "name": "Example Corp File4Base"
}
```


---

## 2. Schema Engine & Metadata Catalog

### `GET /api/v1/schemas/tables`
Retrieves all registered user database tables and their column definitions.

#### Response `200 OK`
```json
[
  {
    "id": "366f22cf-0054-4a84-a8ba-21cc90bbedae",
    "name": "contacts",
    "display_name": "Contacts",
    "description": "",
    "columns": [
      {
        "id": "de9c04e4-03e8-4473-9fa4-9e356f75dc48",
        "table_id": "366f22cf-0054-4a84-a8ba-21cc90bbedae",
        "name": "id",
        "display_name": "ID",
        "field_type": "TEXT",
        "is_nullable": false,
        "is_primary_key": true
      },
      {
        "id": "c1cc6a87-36e6-4182-9a08-5322536fe567",
        "table_id": "366f22cf-0054-4a84-a8ba-21cc90bbedae",
        "name": "first_name",
        "display_name": "First Name",
        "field_type": "TEXT",
        "is_nullable": false,
        "is_primary_key": false,
        "max_repetitions": 1
      }
    ],
    "created_at": "2026-09-23T09:21:47Z",
    "updated_at": "2026-09-23T09:21:47Z"
  }
]
```
A column migrated from FileMaker also carries `source_field_id`, the id FileMaker gave its field (a string of digits), by which another solution's external occurrences find it when their document names it by id only (§ 18). It is set by the migration and by restoring a solution bundle, and absent for a column created here.

### `POST /api/v1/schemas/tables`
Creates a new physical table and registers it in `sys_tables` and `sys_table_occurrences`.

The name (`custom_name`, or `display_name` with spaces turned into underscores) is lower-cased and must start with a letter, contain only letters, digits and underscores, and be at most 63 characters long (the same rule applies to column names). Names starting with `sys_` or `pg_`, and `information_schema`, are reserved. A name already in use is never reused, whether it is a catalog table or another physical table.

#### Request Body
```json
{
  "display_name": "Invoices",
  "custom_name": "invoices"
}
```

#### Response `201 Created`
Returns created `TableMetadata`.

#### Errors
- `409 Conflict`: a table with that name is already registered.
- `422 Unprocessable Entity`: invalid or reserved name, or a name longer than 63 characters.
- `400 Bad Request`: the database refused the table (for example, a physical table outside the catalog already has that name).

---

### `DELETE /api/v1/schemas/tables/{id}`
Permanently drops the physical database table and deletes its catalog records in `sys_tables`, cascading to columns and table occurrences.

#### Response `204 No Content`

---

### `PUT /api/v1/schemas/tables/{id}/rename`
Updates the display name of an existing table.

#### Request Body
```json
{
  "display_name": "Clients"
}
```

#### Response `200 OK`
Returns updated `TableMetadata`.

---

### `POST /api/v1/schemas/tables/{id}/duplicate`
Duplicates a table structure (columns and options, without row data) with an auto-generated unique name (`<name>_copy`, shortened to fit 63 characters). If a column cannot be copied, the incomplete copy is removed and the request fails.

#### Response `201 Created`
Returns duplicated `TableMetadata`.

---

### `POST /api/v1/schemas/tables/{id}/truncate`
Permanently empties all rows and data from the table while preserving its schema structure and columns.

#### Response `204 No Content`

---

### `POST /api/v1/schemas/tables/{id}/columns`
Adds a new column to the specified table, executing physical DDL via the active DBAL dialect.

#### Request Body
```json
{
  "name": "total_amount",
  "display_name": "Total Amount",
  "field_type": "NUMBER",
  "is_nullable": true,
  "max_repetitions": 1
}
```

`max_repetitions` (optional, default `1`) is the field's maximum number of repetitions, from `1` to `32000` as in FileMaker; see [Repeating fields](#repeating-fields). A summary field or the primary key cannot repeat; either, or a value out of range, answers `422 Unprocessable Entity`.

#### Response `201 Created`
Returns created `ColumnMetadata`.

---

### `PUT /api/v1/schemas/tables/{id}/columns/{columnId}`
Updates column metadata and options (display name, auto-enter rules, default values, calculation formulas, and validation rules).

`default_value` holds the field's auto-enter and storage options as a JSON object (written by the Fields dialog), or `null`. It is metadata only: it is never placed in SQL, so the physical column has no `DEFAULT`. Any other value, including SQL expressions, answers `422 Unprocessable Entity`; the same applies to `default_value` when adding a column. The auto-enter keys — stamps, serial number, data, calculated value, looked-up value and prohibit modification — are documented in [docs/specs/auto_enter_options.md](../specs/auto_enter_options.md), and checked against the field's type when saved (`422 Invalid Field Options`). Options saved without `serial_next` keep the field's live next serial value.

#### Request Body
```json
{
  "display_name": "Updated Column Name",
  "default_value": "{\"creation_enabled\":true,\"creation_type\":\"Date\"}",
  "calculation_formula": "{\"formula\":\"UPPER(first_name)\",\"result_type\":\"Text\"}",
  "validation_rules": "{\"not_empty\":true,\"unique\":true}",
  "max_repetitions": 3
}
```

`max_repetitions` is optional; when present it changes the field's maximum number of repetitions (`1` to `32000`). Lowering it, even to `1`, deletes nothing: the repetitions past the new maximum are no longer read or written, a write of the others keeps them, `.f4data` exports and backups carry them, and they come back if it is raised again, as in FileMaker. Changing it for a calculation recomputes the table.

#### Response `200 OK`
Returns updated `ColumnMetadata`.

---

### `DELETE /api/v1/schemas/tables/{id}/columns/{columnId}`
Drops the column from the physical database table and removes it from `sys_columns`. Cannot delete primary key.

#### Response `204 No Content`

---

### `GET /api/v1/schemas/occurrences`
Lists all Table Occurrences in the relationship graph.

### `POST /api/v1/schemas/occurrences`
Creates a new Table Occurrence tied to a base table.
```json
{
  "base_table_id": "table-uuid",
  "name": "CUSTOMERS 2",
  "x_pos": 250,
  "y_pos": 180
}
```

An occurrence of a table of **another solution** names a file reference (by id or name) instead, and optionally the table's name there; it is returned with `external` and no `base_table_id`:
```json
{
  "name": "Order Customers",
  "external": { "file_reference": "Customers", "table": "customers" }
}
```
Response `external`: `file_reference_id`, `file_reference`, `database` (the solution the reference is mapped to, or empty), `table` (empty while unbound). Neither `base_table_id` nor `external`, both, an unknown reference or an invalid table name answer `422 Invalid Table Occurrence`. A relationship side on it gives `left_column_name`/`right_column_name` (in `predicates`) instead of a column id. See § 18.

### `PUT /api/v1/schemas/occurrences/{id}`
Updates an occurrence name and/or its canvas coordinates `(x_pos, y_pos)`; `external_table` changes the table of an external occurrence (empty unbinds it). An occurrence is never turned from local to external or back.
```json
{
  "name": "CUSTOMERS 2",
  "x_pos": 320,
  "y_pos": 220
}
```

### `DELETE /api/v1/schemas/occurrences/{id}`
Deletes a Table Occurrence. Cascades to any relationships connecting to it.

---

### `GET /api/v1/schemas/relationships`
Lists all relationships between Table Occurrences in the relational graph. Each carries `predicates`, every match criterion in order (at least one); the first is also the relationship's own `left_column_id`, `operator` and `right_column_id`. Each side gives the field's name beside its id (`left_column_name`, `right_column_name`).

### `POST /api/v1/schemas/relationships`
Creates a new relationship between two Table Occurrence fields.
```json
{
  "name": "Cust_to_Invoices",
  "left_occurrence_id": "occ-1-uuid",
  "left_column_id": "col-1-uuid",
  "right_occurrence_id": "occ-2-uuid",
  "right_column_id": "col-2-uuid",
  "operator": "=",
  "allow_creation": true,
  "cascade_delete": false,
  "sort_related": "",
  "left_allow_creation": false,
  "left_cascade_delete": false,
  "left_sort_related": ""
}
```

A relationship with several match criteria sends them as `predicates` instead of the single pair; a record is related when it meets every criterion. Operators are `=`, `≠`, `<`, `≤`, `>`, `≥` and `×` (always matches); `<>`, `!=`, `<=`, `>=` and `x` are read as their sign.
```json
{
  "name": "Accounts_to_Later_Visits",
  "left_occurrence_id": "occ-1-uuid",
  "right_occurrence_id": "occ-2-uuid",
  "predicates": [
    {"left_column_id": "col-code-uuid", "operator": "=", "right_column_id": "col-account-code-uuid"},
    {"left_column_id": "col-since-uuid", "operator": "<", "right_column_id": "col-day-uuid"}
  ]
}
```
Each criterion's left field must be in the left occurrence's table and its right field in the right one's. An empty `predicates` list is `422`. See [docs/specs/relationships_and_portals.md](../specs/relationships_and_portals.md#several-match-criteria).

### `PUT /api/v1/schemas/relationships/{id}`
Updates a relationship definition. `predicates`, when present, replaces every match criterion; when absent, the criteria are left as they are and `operator` changes the first one's.
```json
{
  "name": "Cust_to_Invoices",
  "operator": "=",
  "allow_creation": true,
  "cascade_delete": true,
  "sort_related": "",
  "left_cascade_delete": false
}
```
Each option is written only when the request carries it; `""` clears a sort.

### `DELETE /api/v1/schemas/relationships/{id}`
Deletes a relationship definition.

#### What the options mean

As in FileMaker, **each side** of a relationship has its own three options, and each acts on the records of the side it is set on. `allow_creation`, `cascade_delete` and `sort_related` are the **right** side's, which is all a relationship had before; `left_allow_creation`, `left_cascade_delete` and `left_sort_related` are the **left** side's, and act the other way round. All default to off.

| Option | Acts |
| --- | --- |
| `allow_creation` / `left_allow_creation` | `POST /api/v1/data/{table}/{id}/related` from a record of the other side creates a record on this side, with every match field of this side set from that record. Without it on the side the record would be created in, or when a criterion is not `=`, that request answers `403 Creation Not Allowed`. |
| `cascade_delete` / `left_cascade_delete` | `DELETE /api/v1/data/{table}/{id}` on a record of the other side also deletes this side's records that match it, down the whole chain. Only the side whose option is on loses records: a left-side `left_cascade_delete` deletes left records when a right record is deleted, never the reverse. |
| `sort_related` / `left_sort_related` | The order this side's records come back in, read from a record of the other side, when the caller asks for none. `asc` / `desc` mean this side's field of the first criterion in that direction; anything else is read as a sort order of this side's fields (`last_name,-fee_paid`), and a field this side does not have is dropped rather than refused. |

The Specify Relationship dialog shows the options in two columns, one per side, each headed by its occurrence's name, as FileMaker's Edit Relationship dialog does.

Operators are stored as the mathematical signs the relationship graph writes — `=`, `≠`, `<`, `≤`, `>`, `≥` — and the plain spellings (`<>`, `!=`, `<=`, `>=`) are accepted too.

---

## 3. Visual Layouts

### `GET /api/v1/schemas/layouts`
Retrieves all visual layout definitions.

### `POST /api/v1/schemas/layouts`
Creates a visual layout. `table_occurrence_id` may be a table occurrence ID, a table ID or a table name; one that matches nothing answers `400` (the layout is never bound to another table). Without it, the first table occurrence is used.

#### Request Body
```json
{
  "name": "Customers Form",
  "table_occurrence_id": "to-uuid",
  "definition": {
    "theme": "Enlightened",
    "width": 1024,
    "parts": [],
    "objects": []
  }
}
```

### `GET /api/v1/schemas/layouts/{id}`
Retrieves a single layout by ID.

### `PUT /api/v1/schemas/layouts/{id}`
Updates a layout definition and name. A definition without `script_triggers` keeps the stored ones. Only an owner or an admin may switch on a script trigger here — move a disabled one into `on_layout_enter` / `on_layout_exit`, or change the stored list; anyone else answers `403` (the review API is the way to switch them).

### `DELETE /api/v1/schemas/layouts/{id}`
Deletes a layout.

### `GET /api/v1/schemas/script-triggers`
Lists every script trigger of every layout and layout object (#26), ordered by layout name — what File > Manage > Script Triggers shows. A trigger imported from FileMaker arrives with `enabled: false` and `quarantined_by_migration: true`, and no client runs it. Each one carries the problems that keep it from running, in plain words with what to do (`missing_script`, `unresolved_script`, `ambiguous_script` — several scripts have the name it gives —, `script_in_other_file` — its script is in another FileMaker file —, `unbound_parameter`, `find_mode_only`, `unsupported_event`, `object_missing`, `unsupported_object` — set on an object that is not a field —, `no_mode` — FileMaker runs it in no mode —, `event_taken`, `duplicate_id` — its id names another trigger too —), and `can_enable`. File4Base runs, one script per event of a layout or of one of its objects, `OnLayoutEnter`, `OnLayoutExit`, `OnRecordLoad`, `OnRecordCommit`, `OnRecordRevert`, `OnModeEnter` and `OnModeExit` set on a layout, and `OnObjectEnter`, `OnObjectExit`, `OnObjectModify`, `OnObjectValidate` and `OnObjectSave` set on a field; a trigger runs in the modes FileMaker ran it in (`modes`: Browse when absent; Find mode for the object enter/exit/modify and mode events). Every other event is kept, disabled, with `unsupported_event`. Requires admin (owner or admin role).

```json
{
  "triggers": [
    {
      "id": "c1f0…",
      "layout_id": "layout-uuid",
      "layout_name": "Plant Card",
      "scope": "layout",
      "event": "OnLayoutEnter",
      "script_id": "script-uuid",
      "script_name": "Greet",
      "parameter": "Get ( LayoutName )",
      "enabled": false,
      "quarantined_by_migration": true,
      "problems": [],
      "can_enable": true
    }
  ]
}
```

### `PUT /api/v1/schemas/script-triggers`
Enables or disables triggers in bulk: `{"ids": ["…"], "enabled": true}`. All or none, in one transaction: an unknown id answers `404 Script Trigger Not Found`, an id that names more than one trigger answers `409 Script Trigger Id Not Unique`, and enabling a trigger that has a problem (or two of the same event on one layout) answers `409 Script Trigger Cannot Be Enabled` and changes nothing. Enabling an `OnLayoutEnter` / `OnLayoutExit` trigger moves it into the layout's `on_layout_enter` / `on_layout_exit`, where a client runs it, and disabling one moves it back into `script_triggers`, under the same id; every other trigger is switched where it is, in `script_triggers` (`"enabled": true`), which a client runs only when it says so. Enabling clears `quarantined_by_migration`. Two triggers of the same event on one layout, or on one object, cannot both be enabled. Every layout changed gets a new `updated_at`, and the change is announced as a schema change, so the other open clients read their layouts again. Answers `{"updated": 2, "layouts": ["layout-uuid"]}`. Requires admin (owner or admin role) and an unlocked design.

---

## 4. Dynamic Data & Find Mode

> Only user tables registered in the catalog are reachable. System tables (`sys_*`) and any other physical table answer `404 Table Not Found`, for every role. Field names (`sort_by`, record keys, find criteria) must be fields registered for the table; unknown fields answer `400 Unknown Field`.

### `GET /api/v1/data/{table}`
Queries rows with optional pagination and sorting.

#### Query Parameters
- `limit` (integer, default `100`, maximum `1000`; larger values are clamped to `1000`)
- `offset` (integer, default `0`)
- `sort_by` (string, optional)
- `sort_asc` (boolean, default `true`)
- `sort` (string, optional, repeatable) — orders by several fields in turn. Comma-separated or repeated; a leading `-` sorts that field descending. `?sort=company,-fee_paid` orders by Company ascending and breaks ties by Fee Paid descending. It supersedes `sort_by`/`sort_asc`, which stay for callers that only sort by one field. Every field named must be registered for the table; an unknown one answers `400 Unknown Field`. A sort by an unstored calculation computes it for every record first, within the limits of [`POST …/find`](#post-apiv1datatablefind) (`422 Too Many Records to Compute` past them).

CONTAINER fields are returned as base64 strings (standard alphabet, with padding); `POST` and `PUT` accept base64 strings for them and store the decoded bytes, and a value that is not valid base64 answers `400 Invalid Value`.

A calculation field whose result type is `Container` reads like a CONTAINER field: the file its formula answers, as base64, with that file's metadata under `__container_meta` keyed by the calculation's own name. Its column stores only a reference to the container field it answered (`{"table","record","field"}`), never a copy of the file, so the value follows that field; an unstored one is computed on read. Exports write it the same way as a container. A file in a table the caller may not read reads as `null`. See [calculation_formulas.md](../specs/calculation_formulas.md#containers).

**Original texts (#124).** A record migrated from FileMaker can hold values whose source text a typed field cannot keep as written, such as `12-A` in a Number field. The field holds FileMaker's reading of it (`12`), which sorting, finds, summaries and calculations use, and the record carries the text as written under the reserved key `__source_text` (field name → text), present only when it has any:

```json
{ "id": "6d0c…", "amount": "12", "visited": null, "__source_text": { "amount": "12-A", "visited": "soon" } }
```

`GET` (list and record), `POST …/find`, the `PUT` response and related records all carry it, and `POST …/export` writes the original text instead of the value. `__source_text` sent with `POST` or `PUT` is ignored: a client cannot set an original text. Writing a field drops that field's original text; deleting the record, the field or the table deletes theirs. See [`docs/specs/permissive_source_values.md`](../specs/permissive_source_values.md).

### Repeating fields

A field whose `max_repetitions` is above `1` holds that many values. A record carries repetition 1 under the field's own name, exactly as a field that does not repeat, and repetition *n* (from 2) under `"field[n]"`. Only repetitions that hold a value are returned:

```json
{ "id": "6d0c…", "reading": "4", "reading[3]": "7.5", "marker": "up", "marker[2]": "down" }
```

`POST` and `PUT` accept the same keys, with each repetition's value typed as the field's own (a Number repetition takes a number, a Container one base64). A `PUT` changes only the repetitions it names; `null` or `""` empties one. `"field[1]"` is the same as `"field"` (sending both answers `400 Invalid Value`), so `"id[1]"` is the primary key, which a `PUT` ignores like `"id"`; a repetition past the field's maximum, `"field[0]"` or a repetition of a field that does not repeat answers `400 Unknown Field`. Repetition 1 is the field's own column, so finding, sorting, summaries, relationships and validation rules use it; FileMaker also finds a value in any repetition, which File4Base does not yet do. Calculations see every repetition (see [calculation_formulas.md](../specs/calculation_formulas.md#repeating-fields)); a repeating calculation answers one value per repetition.

To read every row, page with `limit=1000` and `sort_by=id` (a stable order), advancing `offset` by the number of rows received, until a page returns fewer than `limit` rows.

---

### `POST /api/v1/data/{table}`
Dynamically inserts a row into any table. Generates a UUID `id` if not provided.

CALCULATION fields are filled in by their formula and are not writable: a value sent for one is ignored. The formula is evaluated by the server when the record is written, and the answer is stored in the field's column, so a calculation field is sorted and found on like any other field. A `PUT` recomputes them from the record as it will be after the update, so changing a field a formula reads updates the result. A formula that cannot be computed for a record (dividing by zero, or text where a number is needed) answers `400 Invalid Value` and nothing is written. See [docs/specs/calculation_formulas.md](../specs/calculation_formulas.md).

The fields' validation rules (`validation_rules`, set in the Fields dialog) are enforced on `POST` (every ruled field) and `PUT` (the fields being changed): not empty, unique, existing value, strict type (`Numeric Only`, `Date`, `4-Digit Year`, `Time of Day`, `Text Only`), range and maximum length, with the custom message when one is set. A broken rule answers `422 Unprocessable Entity` naming the field and the rule in `invalid_params`, and nothing is written. Unique rules are backed by a unique index on PostgreSQL, so concurrent duplicates cannot both succeed; a unique rule cannot be enabled while records already share a value. Data import applies the rules whose timing is "Always", not those for "Only during data entry"; malformed rules are rejected with `422` when saved.

*Validated by calculation* (`calculation_enabled`, `calculation`, `calculation_context`) is a formula that must be true, read in the context occurrence with `Self` the field's value and the record as it is about to be saved; it may call the solution's custom functions. It is checked when the field is modified (a new record's field when it is not empty), or on every save with `calculation_always: true` (FileMaker's *Validate only if field has been modified* turned off). A formula that does not parse, or reads a field the table does not have, is refused with `422` when the rule is saved. A rule set with `allow_override: true` answers with `"overridable": true` in `invalid_params`; the client asks the person, and the same write sent again with `X-File4Base-Validation: override` is saved. Such a rule set is not backed by a unique index, and a migrated *not empty* rule that allows override does not make its column `NOT NULL`.

```json
{
  "title": "Validation Failed",
  "status": 422,
  "detail": "The code has three characters",
  "invalid_params": [{"name": "code", "reason": "calculation", "overridable": true}]
}
```

The fields' **auto-enter options** enter their values on `POST` and `PUT` (stamps, serial numbers, data, calculated and looked-up values); a value the request gives wins. A data-entry write that changes a field whose options prohibit modification answers `422 Prohibited Modification`; a script step sends the header `X-File4Base-Entry: script`, which may set it and decides nothing about privileges. See [docs/specs/auto_enter_options.md](../specs/auto_enter_options.md).

#### Request Body
```json
{
  "first_name": "Alice",
  "email": "alice@example.com"
}
```

---

### `PUT /api/v1/data/{table}/{id}`
Updates an existing record by primary key ID. Auto-enter options apply as for `POST`: modification stamps when a stored, non-global field changes.

---

### `POST /api/v1/data/{table}/{id}/duplicate`
Creates a copy of record `{id}`, as FileMaker's *Duplicate Record*: every stored field is copied, and the auto-enter options enter new values (a new serial number, new stamps), except a looked-up value and a calculated value with *Do not replace*, which are copied. Needs the create privilege. For a record of another solution's occurrence, use the occurrence route (§ 18), which duplicates it in that solution.

#### Response `201 Created`
The new record.

---

### `GET /api/v1/data/{table}/serials/{field}`
### `PUT /api/v1/data/{table}/serials/{field}`
Reads, or sets, the value the next record gets in a serial number field: FileMaker's `GetNextSerialValue` and *Set Next Serial Value*. `GET` needs read access to the table, `PUT` the edit privilege.

#### Request Body (`PUT`)
```json
{"next_value": "INV0100"}
```

#### Response `200 OK`
```json
{"field": "invoice_number", "next_value": "INV0100"}
```

#### Errors
- `422 Not a Serial Number Field` — the field has no serial number option.
- `400 Serial Number Error` — a next value the field cannot take (a number field's next value that is not a whole number, a text with no digit).

---

### `POST /api/v1/data/{table}/relookup`
FileMaker's *Relookup Field Contents*: copies again the looked-up values of the given records whose lookups start from the match field `field`. The records it changes are modified (stamps, calculated values). Needs the edit privilege; at most 10,000 records.

#### Request Body
```json
{"field": "rate_code", "record_ids": ["b1f6…", "c27a…"]}
```

#### Response `200 OK`
`records` are the records it changed, as they are now, for a client to update its found set in place.
```json
{"updated": 1, "records": [{"id": "c27a…", "rate_code": "R2", "rate": 12.5}]}
```

#### Errors
- `400` — no looked-up value of the table starts from `field`.
- `413 Too Many Records` — more than 10,000 `record_ids`.

---

### `DELETE /api/v1/data/{table}/{id}`
Deletes a record by primary key ID.

Every relationship of the table whose **other** side has its delete option set takes that side's matching records with it — `cascade_delete` when this table is the left side, `left_cascade_delete` when it is the right side, either or both for a relationship of the table to itself — and so on down the chain; a ring of such relationships deletes each record once rather than recursing forever. This is schema-defined integrity, so it applies whatever access level the caller has on the related table. The whole cascade is worked out first and then deleted in one transaction: every record goes, or none does. Each related record is deleted only if its match fields still hold the key of a record being deleted: one moved to another record between the two steps is kept.

A cascade that reaches another solution's table through an external occurrence (§ 18) follows that solution's own cascading relationships too, and is refused before anything is deleted when the account held there may not delete one of the tables it reaches there (`403`) or that solution cannot be reached (`424`). See `partial_delete` (§ Errors) for a failure after another solution's part was deleted.

#### Errors
- `404 Record Not Found` — there is no record `{id}`.

---

### `POST /api/v1/data/{table}/find`
Executes File4Base-style Find requests with operator translation.

#### Request Body
```json
{
  "requests": [
    {
      "criteria": [
        {
          "field_name": "first_name",
          "operator": "LIKE",
          "value": "%Ali%"
        }
      ],
      "omit": false
    }
  ],
  "options": {
    "limit": 100,
    "offset": 0
  }
}
```
Supported operators: `=`, `!=`, `>`, `<`, `>=`, `<=`, `LIKE`, `RANGE`, `IS_EMPTY`, `IS_NOT_EMPTY`.

**How several requests combine.** A record is found when it matches **any** request whose `omit` is false, and is then dropped when it matches **any** request whose `omit` is true. So `[{city: "New York"}, {city: "London"}]` finds the records in either city, and adding `{customer_type: "New", omit: true}` drops the new customers from that set. A find made only of omitting requests starts from every record.

`options` takes the same `limit`, `offset`, `sort_by`/`sort_asc` and `sort` as `GET /api/v1/data/{table}`; `sort` is the array form, `[{"field": "company"}, {"field": "fee_paid", "descending": true}]`.

An omitting request drops only the records it matches: a record whose field is empty does not match `fee_paid > 100`, so `{fee_paid: ">100", omit: true}` keeps it, as in FileMaker.

**Unstored calculations (#149).** A criterion or a sort on an unstored calculation of `{table}` is computed, as FileMaker does: the criteria on stored fields narrow the records first, the calculation is computed for those left, as the caller, and the find and sort run over the values, as on a stored field of its result type. `GET /api/v1/data/{table}` sorted by one and `POST …/summary` over one work the same way. At most 50,000 records are computed per request, in at most 30 seconds and 16 MiB of values (`FILE4BASE_UNSTORED_FIND_MAX_RECORDS`, `FILE4BASE_UNSTORED_FIND_TIMEOUT`, `FILE4BASE_UNSTORED_FIND_MAX_BYTES`), and in at most three quarters of what is left of the request's time; each request for a page of a found set computes them again. `POST …/export` computes them once for the whole export, within one set of limits, and finds and sorts every page of the file by those values; each exported cell shows the calculation as evaluated for its record when the page is read, which can differ for a volatile formula such as `Random`. An export whose pages cannot all be read within the request's time is refused with the same `422`.

- `422 Too Many Records to Compute` — the request needs an unstored calculation computed for more records, or for longer, than those limits, or than the request has time left for; the detail names the field and the number of records, and a criterion on a stored field narrows it.
- `422 Unstored Calculation` — a criterion on a related table's unstored calculation (`Lines::Total`).

---

### Importing and exporting records

File4Base reads records out of comma- and tab-separated text, Excel workbooks and XML, and writes a found set back out (#38). See [docs/specs/importing_and_exporting_records.md](../specs/importing_and_exporting_records.md).

The file travels **base64 in the JSON body**, beside the settings, rather than as a separate upload, so one request carries the file and what to do with it. The format is taken from `format`, or guessed from `file_name`.

Moving records in or out in bulk is a privilege an owner can withhold from a role (#39): without it, `import`, `import/preview` and `export` answer `403 Forbidden` whatever the caller's table access is. See [`/api/v1/security/privileges`](#get-apiv1securityprivileges).

### `POST /api/v1/data/{table}/import/preview`

Reads a file and reports what is in it. **Writes nothing**, but needs write access to the table, because it is a step on the way to writing.

#### Request Body
```json
{
  "file_name": "customers.csv",
  "content": "TGFzdCBOYW1lLENpdHkKRHVyYW5kLFBhcmlzCg==",
  "format": "csv",
  "has_header": true,
  "delimiter": ",",
  "sheet": "Customers",
  "record_element": "customer"
}
```
`format` is `csv`, `tsv`, `xlsx` or `xml`. `delimiter` empty means the parser works it out. `sheet` and `record_element` apply to workbooks and XML.

#### Response `200 OK`
```json
{
  "columns": ["Last Name", "City"],
  "sheets": ["Customers", "Notes"],
  "rows": [["Durand", "Paris"]],
  "row_count": 2,
  "truncated": false
}
```
`rows` is at most the first 20, for a preview. `truncated` is true when the file held more rows than the guards allow — the rest were not read, and saying so is the caller's job.

### `POST /api/v1/data/{table}/import`

Brings the records in. Same body, plus `options`:

```json
{
  "options": {
    "action": "add",
    "date_order": "dmy",
    "mappings": [{"column": 0, "field": "last_name"}, {"column": 1, "field": "city"}],
    "match_fields": ["last_name"],
    "add_unmatched": false,
    "perform_auto_enter": true,
    "abort_on_error": false
  }
}
```

- `action` — `add` makes every row a new record; `update_matching` updates the record whose `match_fields` hold the same values, case-insensitively, and adds or passes over the rest according to `add_unmatched`.
- `date_order` — `iso` (default), `dmy` or `mdy`. `03/04/2011` cannot be read without being told.
- `mappings` — which column goes to which field. A column not listed is left out.
- `perform_auto_enter` — FileMaker's *Perform auto-enter options while importing* (default `false`): the fields' auto-enter options enter their values over the imported ones, except a calculated value with *Do not replace*, which keeps an imported value. Prohibit modification never stops an import.
- `abort_on_error` — import nothing when a record would be skipped or a value left out (default `false`, see below).

**Validation skips, as FileMaker's import does (#231).** The rules validated *Always* apply; those validated only during data entry do not. As in FileMaker (*About validating data during import*), a value that breaks a rule checked as it is entered — strict data type, range, maximum length, unique, existing value — is **left out** of its record, which is imported without it, and a record that fails a rule checked on commit — *not empty*, a validation by calculation — is **skipped**. A value its field's type cannot hold (text sent to a number field, an unreadable date) is left out the same way: FileMaker would keep it as typed, which a typed column cannot. A value left out of a new record leaves the field empty, and of an updated record keeps what it held; the auto-enter options and calculations reading it are worked out without it, and a field that must not be empty and lost its value skips the record, as does a new record's field whose column is not nullable. An update writes the fields mapped and validates those; a match field whose value cannot be read, or breaks a rule, skips its row, so that no record is added without its key. With `abort_on_error`, any of these imports nothing and answers `422 Import Failed`, naming the first.

**One transaction.** A row that cannot be stored for another reason takes the whole file with it; nothing is written and the error names the row. Calculation fields are worked out for imported records.

A column sent to a **calculation** or a **summary** field is refused: the first's formula owns its value, the second has none in a record.

#### Response `200 OK`
```json
{
  "rows": 3, "added": 2, "updated": 0, "skipped": 0, "fields": ["last_name", "city"], "truncated": false,
  "skipped_errors": 1, "fields_skipped": 1,
  "problems": [
    {"row": 2, "field": "last_name", "rule": "not_empty", "message": "last_name requires a value", "record_skipped": true},
    {"row": 3, "field": "fee_paid", "rule": "type", "value": "unpaid", "message": "fee_paid is not a number", "record_skipped": false}
  ]
}
```

`skipped` counts the rows passed over without an error (an update's rows matching nothing, or with every match field empty). `skipped_errors` and `fields_skipped` are the two counts of FileMaker's Import Summary: records skipped due to errors, and values left out of the records imported. `problems` lists each in row order: `rule` is `type` for a value the field's type cannot hold, otherwise the rule broken (`not_empty`, `calculation`, `strict_type`, `max_length`, `range`, `unique`, `existing_value`); `value` quotes the text left out, at most 200 characters. A record skipped because a value left out made it fail *not empty* is reported once, with the cause's rule.

#### Errors
- `422 Import Failed` — a bad mapping, a row that could not be stored, or, with `abort_on_error`, a record or value the import would have skipped. The detail names the row.
- `422 Invalid Source File` — the file is not what it claims to be.
- `413 Source File Too Large` — past the 25 MiB, 100 000-row or 256-column guard.

### `POST /api/v1/data/{table}/export`

Writes a found set out and returns the file itself, with `Content-Disposition` and an `X-File4Base-Rows` count.

#### Request Body
```json
{
  "format": "xlsx",
  "name": "Customers",
  "requests": [{"criteria": [{"field_name": "city", "operator": "=", "value": "Paris"}]}],
  "fields": ["last_name", "city"],
  "headings": ["Last Name", "City"],
  "sort": [{"field": "last_name"}]
}
```

`format` is `csv`, `tsv` or `xlsx`; XML is read but not written. A repeating field is written as one cell holding its repetitions separated by the group separator (0x1D), trailing empty ones left out, as FileMaker exports them; `"first_repetition_only": true` writes repetition 1 alone, and `fields` may name one repetition (`"reading[2]"`). An import splits a cell on 0x1D into the repetitions of a repeating field (values past its maximum are dropped); for a field that does not repeat, the separators become line breaks. `requests` takes the same find requests a find does, so what is exported is what was found — empty exports the table. Empty `fields` writes every field by name. A date is written as a date rather than as the timestamp the column holds, and a CSV carries a byte order mark so Excel opens it as UTF-8.

---

### Criteria on a related field

A criterion may name a relationship instead of searching the record's own
field (#46). It then finds the records that have a related record matching it:

```json
{
  "requests": [{"criteria": [
    {"field_name": "company_address", "operator": "LIKE", "value": "%Paris%",
     "relationship_id": "a012b0fa-…", "occurrence": "d97e092c-…"}
  ]}]
}
```

`relationship_id` is the relationship to reach through; `occurrence` names the
side to read and is needed only when the relationship joins a table to itself.
`side` (`left` or `right`) names the end when it joins an **occurrence** to
itself, where `occurrence` alone names the right end, as for
`GET /api/v1/data/{table}/{id}/related`; anything else answers
`400 Invalid Value`.
The criterion takes the same operators as one on an own field and combines with
them, and with the OR and omit semantics of several requests, in the same way.

A record whose match field is empty relates to nothing, so it never matches a
related criterion. The caller must have access to the related table as well:
`POST /api/v1/data/{table}/find` and `/summary` answer `403 Forbidden` when they
do not, and `400 Unknown Field` when the related table has no such field.

When the related side is an occurrence of **another solution's table** (§ 18)
the criterion is run in that solution, as the account the session holds
there, and the records searched are filtered here with the match values it
found; no query joins the two databases, and the records found are those a
related criterion on a local table holding the same records finds. Not signed
in, no access there, or a field that solution does not have answers `424
external_unavailable`. For a relationship whose one criterion (other than `×`)
is `<`, `≤`, `>` or `≥` only the bound is carried back; otherwise at most
10,000 match values are, for the whole find, and a find whose criteria match
related records that hold more in all answers `422 Find Too Broad`.

### `POST /api/v1/data/{table}/evaluate`

Evaluates expressions against a record with the engine that fills the
calculation fields, which is what the Data Viewer runs on (#50). It only
reads: evaluating a formula is all the engine can do, and the caller needs
read access to the table, nothing more.

#### Request Body
```json
{
  "expressions": ["fee_paid * 2", "UPPER(last_name) & \", \" & city"],
  "record_id": "a1b2…",
  "result_type": "Number"
}
```

A script step's formula the client cannot evaluate itself (a custom function,
a related field, any function its own evaluator does not have) comes here
with the script's state, in one request per evaluation:

```json
{
  "expression": "Let ( $total = Doubled ( $n ) ; $total + 1 )",
  "record_id": "a1b2…",
  "variables": {"$n": "6", "$$mode": "draft"},
  "get": {"ScriptParameter": "go", "LayoutName": "Orders", "FoundCount": "12"}
}
```

`variables` are the script's `$` and `$$` variables by name, as text; a
plain decimal (`12`, `-0.5`) reads as a number, anything else (`007`) as
text. `get` answers the `Get ( … )` functions only the client knows, by
selector. Each result then has `variables`: the ones the formula set with
`Let`, by lower-case name, as text, for the script to keep. `values` are the
fields of a record being edited and not committed yet, by name: they are
read in place of the stored ones (calculation fields and unknown names are
ignored), and the stored calculations and the unstored ones the formula
reads are computed from them.

A layout object's conditions (hide, conditional formatting) read `Self` as
the object's value, as FileMaker evaluates them. `self` names, for the
expression at the same index, the field `Self` stands for: a field of the
record, or of an occurrence by name (a related field, read from the
occurrence the expressions are evaluated from), in the repetition the object
shows (1 by default), or, with `text`, the text a text object or a button
shows, which is its `Self` in FileMaker (`{"text": "Open"}`). A `null` entry,
or none, leaves `Self` unknown, and an expression reading it answers with its
`error`. Each result's `expression` is
the one sent.

```json
{
  "expressions": ["Self > 100", "Self = \"Open\""],
  "self": [{"field": "marks", "repetition": 2}, {"text": "Open"}],
  "record_ids": ["a1b2…", "c3d4…"],
  "occurrence": "Customers"
}
```

A portal's rows are evaluated in the record of the layout they are shown on,
as FileMaker evaluates a portal row's conditions and the portal's filter:
from the layout, with the row as the current record of the portal's
occurrence. `context` names the layout's occurrence and record, and the
records evaluated (`record_id`, `record_ids`) are the rows, seen from the
portal's `occurrence`:

```json
{
  "expressions": ["Customers::status = \"late\" and Companies::region = \"north\""],
  "record_ids": ["cu-1…", "cu-2…"],
  "occurrence": "Customers",
  "context": {"occurrence": "Companies", "record_id": "co-1…"}
}
```

A field named alone, and one of the portal's occurrence, read the row; one
of an occurrence reached through the portal's reads the records related to
the row; one of the layout's occurrence reads the layout's record, and any
other is related to the layout's record. This is FileMaker's rule for a
related field in a portal: the portal's record is the start only when the
path from the layout's occurrence to the field's goes through the portal's,
so a field of a join between them (layout → join → portal) reads the first
join record related to the layout's record, on every row. So a field of the layout is never
read back from the row through the relationship, which in a many-to-many
relationship reaches another record. An aggregate (`Count`, `Sum`, `List`,
`Last`, `GetNthRecord`…) of the portal's occurrence itself covers every
record related to the layout's record. Without an `occurrence`, the rows are
seen from their table's own. A portal of the layout's own occurrence (a
self-join) evaluates its row as that occurrence's record. The caller must be
able to read the layout's table as well as the rows' (`403`), and the
layout's occurrence must be one of this solution's tables. The rows of an
occurrence of another solution's table are evaluated through
`POST /api/v1/occurrences/{occurrence}/records/evaluate` (`422` here).

`expression` (singular) is accepted for a caller watching one. Without
`record_id` every field reads as empty, so a formula like `UPPER("ab")` still
answers. `result_type` is `Text` (the default), `Number`, `Date`, `Timestamp`,
`Boolean` or `Container`, and the answer comes back in that shape, exactly as a
calculation field with that result type would store it. A `Container` answer's
`value` is the container (`table`, `record`, `field`, `filename`, `mime_type`,
`sha256`, `size`), its `text` the file's name; a container read as text is its name. At most 50
expressions in one request.

#### Response `200 OK`
```json
{
  "results": [
    {
      "expression": "fee_paid * 2",
      "value": 200,
      "text": "200",
      "result_type": "NUMBER",
      "fields": ["fee_paid"],
      "unknown_fields": [],
      "record_id": "a1b2…"
    },
    {"expression": "fee_paid *", "error": "the formula ends too early (at position 10)"}
  ]
}
```

**One expression that does not parse does not stop the others**: it answers
with its own `error` and the rest still answer, because a viewer shows a list
and a typo in one line must not blank the rest. A field the table does not
have reads as empty — the engine's rule — and is named in `unknown_fields`
rather than being quietly ignored.

#### Errors
- `403 Forbidden`: no access to the table, or to the layout's table of the `context`.
- `404 Not Found`: no such table, or no record with that id; with a `context`, no such layout record (even with `record_ids`, where a row gone answers `null`), an occurrence that is not there, or a portal occurrence of another table.
- `422 Unprocessable Entity`: nothing to evaluate, more than 50 expressions, or a `context` with an `occurrence` of another solution's table.

---

### Saved finds

A saved find is a named set of find requests on one table (#34). The criteria
are stored **as they were typed** (`>100`, `Paris`, `a...b`), not as the
operators they parse into, so a saved find can be opened in Find mode, read and
changed, and is parsed again every time it runs. Running one is `POST
/api/v1/data/{table}/find` with those requests.

The finds of a table are visible to every account that can search it, and the
account that saved one — or any admin — may rename or delete it. A find
restored from a solution file has no owner account, so anyone with access to
the table may change it.

#### `GET /api/v1/saved-finds`
Lists the saved finds. `?table=<name>` limits them to one table; without it the
list holds every table the caller can reach. Also mounted at
`/api/v1/schemas/saved-finds`.

##### Response `200 OK`
```json
[
  {
    "id": "3f2a…",
    "name": "New York or London, not new",
    "table_name": "customers",
    "requests": [
      {"values": {"city": "=New York"}, "omit": false},
      {"values": {"city": "=London"}, "omit": false},
      {"values": {"status": "=New"}, "omit": true}
    ],
    "created_by": "u-0001",
    "created_at": "2026-10-08T09:12:00Z",
    "updated_at": "2026-10-08T09:12:00Z"
  }
]
```

#### `POST /api/v1/saved-finds`
Saves a find. The body is `name`, `table_name` and `requests`.

A criterion on a related field is held under the key
`rel:<relationship id>:<occurrence>:<field>` instead of a plain field name, and
is checked against the related table (#46).

Checked against the catalog before it is stored, so a saved find cannot fail
with "unknown field" the first time someone runs it: the table must exist, every
criterion must name one of its fields, and at least one request must have
something typed in it. A request with nothing in it is dropped rather than
stored, since it would find everything.

- `201 Created`: the find, as `GET` returns it.
- `403 Forbidden`: the caller cannot search that table.
- `409 Conflict`: the table already has a find with that name.
- `422 Unprocessable Entity`: no name, an unknown table or field, or nothing typed.

#### `PUT /api/v1/saved-finds/{id}`
Replaces the name and the requests. The table cannot change: that would be a
different find, and `table_name` in the body is ignored. Requires the account
that saved it, or an admin (`403` otherwise).

#### `DELETE /api/v1/saved-finds/{id}`
Removes the find; the records it finds are not affected. Same rule as `PUT`.
Answers `204 No Content`.

---

### External SQL data sources

Records can be imported from another SQL database rather than a file (#47).
File4Base reads **PostgreSQL**, **MySQL / MariaDB** and **Microsoft SQL
Server** with Go drivers; it is not an ODBC bridge, and the interface says so.

A connection is registered by an owner and **holds no password**: one is given
with the request that reads, or taken from an environment variable of the
server whose name the connection records. An import names a registered source,
never a host of its own.

#### `GET /api/v1/data-sources`
Lists the registered connections and the engines available. Requires the
`owner` or `admin` role.

##### Response `200 OK`
```json
{
  "engines": [
    {"engine": "postgres", "label": "PostgreSQL", "default_port": 5432},
    {"engine": "mysql", "label": "MySQL / MariaDB", "default_port": 3306},
    {"engine": "sqlserver", "label": "Microsoft SQL Server", "default_port": 1433}
  ],
  "sources": [
    {
      "id": "f51c…",
      "name": "Legacy members",
      "engine": "postgres",
      "host": "db.example",
      "port": 5432,
      "database": "legacy",
      "username": "reader",
      "schema": "public",
      "tls": false,
      "password_env": "FILE4BASE_DATASOURCE_LEGACY"
    }
  ]
}
```

#### `POST /api/v1/data-sources`
Registers a connection. Requires the `owner` role: it names a machine the
server will connect to. The body is the source without `id`; `password_env` is
optional and is the **name** of an environment variable, never a password; the
name must start with `FILE4BASE_DATASOURCE_`, so a source cannot read another
secret of the server (the server sends that password to the host the source
names). A stored source or a solution file naming another variable reads no
password from it.

- `201 Created`, `403 Forbidden` for a non-owner, `409 Conflict` for a name
  already taken, `422 Unprocessable Entity` for an unknown engine, a missing
  host or a `password_env` that is not an environment variable name starting
  with `FILE4BASE_DATASOURCE_`.

#### `PUT /api/v1/data-sources/{id}` / `DELETE /api/v1/data-sources/{id}`
Replace or remove a connection. Owner only.

#### `POST /api/v1/data-sources/{id}/tables`
Connects and answers the tables the source holds, so the import dialog can
offer them. This is also how a connection is tested. Requires the `owner` or
`admin` role. The body may carry `{"password": "…"}`, used for this request
only; left out, the source's `password_env` is read.

- `200 OK` with `{"tables": [...]}`.
- `502 Bad Gateway` when the source cannot be reached or refuses the
  credentials, with what the driver said.

#### Importing from a source
`POST /api/v1/data/{table}/import/preview` and `/import` take a `data_source`
instead of `content`:

```json
{
  "data_source": {"id": "f51c…", "table": "legacy_members", "password": "…"},
  "options": {"action": "add", "mappings": [{"column": 0, "field": "full_name"}]}
}
```

`table` reads a whole table; `query` reads a single `SELECT` instead.

- `query` is for **owners** only (`403 Owner Only` otherwise): the source reads
  with the credentials its owner stored, so anyone else with the
  `bulk_import` capability imports one of its tables instead.
- Anything that is not one SELECT answers `422 Unsafe Statement` before a
  connection is opened: a statement must begin with `SELECT` or `WITH`, hold
  no second statement, and contain no write or execution keyword (`INSERT`,
  `UPDATE`, `DELETE`, `MERGE`, `INTO`, `EXEC`, `CREATE`, `DROP`, …) outside
  quoted text, quoted names and comments. Quote a column whose name is one of
  those words.
- PostgreSQL and MySQL/MariaDB sources are read in a **read-only
  transaction**, so the source refuses a write the statement check missed.
  SQL Server's driver has none: give such a source a read-only login.

File4Base never writes to a data source. A source that is not
registered answers `404`, and one that cannot be reached `502`. Everything
else — preview, mapping, coercion, validation, one transaction — is the file
import's, unchanged.

---

### `POST /api/v1/data/{table}/summary`

Works out the figures of a report: what each summary field comes to over the found set, and over each group of it (#32). See [docs/specs/summary_fields_and_reports.md](../specs/summary_fields_and_reports.md).

#### Request Body
```json
{
  "requests": [
    {"criteria": [{"field_name": "city", "operator": "=", "value": "Paris"}], "omit": false}
  ],
  "fields": ["fee_total", "fee_count"],
  "group_by": ["customer_type"]
}
```

- `requests` — the found set, in the same form `POST .../find` takes, so a report totals the records the find returned. Empty summarizes every record of the table.
- `fields` — the summary fields wanted. Empty returns every summary field the table has.
- `group_by` — the break fields, outermost first. Empty returns the grand totals alone. A report asks once per break level, because a sub-summary needs the group at its own level.

#### Response `200 OK`
```json
{
  "count": 16,
  "grand": {"fee_total": "2300", "fee_count": "16"},
  "group_by": ["customer_type"],
  "groups": [
    {"values": {"customer_type": "Continuing"}, "count": 9, "summaries": {"fee_total": "900", "fee_count": "9"}},
    {"values": {"customer_type": "New"}, "count": 7, "summaries": {"fee_total": "1400", "fee_count": "7"}}
  ],
  "summaries": {"fee_total": {"summary_type": "total", "field": "annual_fee", "running": false}}
}
```

Groups come back in the order their break fields sort, so a report reads top to bottom. Figures are decimal text rather than numbers, so nothing is lost through a float (#18); `fraction_of_total` is a share between 0 and 1.

#### Errors
- `422 Invalid Summary Field` — a field named in `fields` is not a summary field, or its definition cannot be used.
- `400 Unknown Field` — a `group_by` field the table does not have.
- `422 Too Many Records to Compute` — a summary over, a break field or a criterion on an unstored calculation needs it computed for more than the limits of `POST …/find` allow (#149).

---

### Summary fields

A **summary field** (`field_type: "SUMMARY"`) works out a figure over a set of records rather than holding a value per record. Its definition goes in `calculation_formula`:

```json
{"summary_type": "total", "field": "annual_fee", "running": false}
```

`summary_type` is one of `total`, `average`, `count`, `minimum`, `maximum`, `standard_deviation`, `fraction_of_total`. The first two and the last two need a field that **stores** numbers — a calculation whose result type is Number counts, unstored or not: an unstored one is computed for the found set first (#149). A summary over another summary, or over itself, is refused with `422`.

The older shape, `{"operation": "SUM", "target_column": "annual_fee"}`, is read as well, so a field defined before summaries were computed works without being set up again.

**A summary field's column is never written.** It has no value in a record, so a value sent for one in `POST` or `PUT` is dropped; an update of summary fields alone changes nothing and answers the record unchanged.

---

### Related records and portals

A layout can show the other side of a relationship: a **related field** (`Companies::company_address` on a Customers layout) and a **portal**, which is the list of related records. Both read these two endpoints. See [docs/specs/relationships_and_portals.md](../specs/relationships_and_portals.md).

### `GET /api/v1/data/{table}/{id}/related`

Returns the records of a related table that match record `{id}` of `{table}`.

#### Query Parameters
- `relationship` (string, **required**) — the relationship to follow. Missing answers `400 Missing Relationship`.
- `occurrence` (string, optional) — the occurrence whose records are wanted, by id or by name. It may be left out unless the relationship joins a table to itself, where there is no other side to infer and leaving it out answers `400`.
- `side` (`left` or `right`, optional) — the end of the relationship whose records are wanted. A relationship that joins an occurrence to itself has the same occurrence at both ends, where `occurrence` alone names the right end: `side=left` reads the left end. Given with `occurrence`, that occurrence must be the end named. Anything else answers `400 Invalid Side`.
- `limit`, `offset`, `sort` — as in `GET /api/v1/data/{table}`. Without `sort` the "Sort records" of the side being read applies: `sort_related` when it is the right side, `left_sort_related` when it is the left side. A `sort` the caller gives is always checked: a field the related table does not have answers `400 Unknown Field`.

The caller needs read access to **both** tables.

An **empty match field relates to nothing**: a record with nothing in its match field answers `200 OK` with `[]`, rather than matching every related record whose own match field is also empty. A text match field holding several lines matches through each of them, on either side (multi-keys).

Records come back in the order they were created when nothing sorts them, and a sort's ties keep that order, as in FileMaker. A sort by an **unstored calculation**, the caller's or the relationship's, is applied once the related records are read: every related record of `{id}` is read, up to 10,000, its calculations computed, and the page taken from the sorted records. See [relationships_and_portals.md](../specs/relationships_and_portals.md#sorting-by-an-unstored-calculation).

#### Errors
- `404 Relationship Not Found` — no such relationship, or it does not reach `{table}`, or the named `occurrence` is not one of its two sides.
- `400 Unknown Field` — a `sort` field the related table does not have.
- `422 Too Many Related Records` — sorted by an unstored calculation, the record has more than 10,000 related records.

#### Response `200 OK`
```json
[
  {"id": "cu-1", "company": "Nordic Vault", "last_name": "Soto"},
  {"id": "cu-2", "company": "Nordic Vault", "last_name": "Alvarez"}
]
```

The body stays the bare array. The `X-More-Records` header says whether related records go on past this page: `true` or `false`, exact, as the server reads one record past the page to tell (#206).

---

### `POST /api/v1/data/{table}/{id}/related`

Creates a record on the other side of a relationship and fills its match field from record `{id}`, which is what typing into the last row of a portal does. Takes the same `relationship`, `occurrence` and `side` query parameters: on a relationship joining an occurrence to itself, `side=left` creates on the left end, with `left_allow_creation`.

The match field belongs to the relationship: a value sent for it in the body is **overwritten** with the parent's, so a request cannot aim the new record at a different parent.

The caller needs read access to `{table}` and the create privilege on the related table (`403` otherwise, for a table of this solution as for another's). When the related table is another solution's (an external occurrence, § 18), the match values are read here and the record is created there as the account the session holds in that solution, which must be allowed to create records there (`403` otherwise, `424` when it cannot be reached).

#### Errors
- `403 Creation Not Allowed` — the side the record would be created in does not allow creation (`allow_creation` for the right side, created from a left record; `left_allow_creation` for the left side, created from a right record); or the relationship matches with something other than `=`, in which case there is no single value to put in the new record's match field.
- `422 No Match Value` — the parent's match field is empty, so a new record would have nothing to be matched by.
- `404 Relationship Not Found` — as above.

#### Response `201 Created`
The created record, as `POST /api/v1/data/{table}` returns it.

---

### `POST /api/v1/data/{table}/related`

The related records of several records of `{table}` in one request: what a list showing a related field or a portal on every row reads, instead of a request per row. Each record gets exactly what `GET /api/v1/data/{table}/{id}/related` gives it, and the server reads them in a fixed number of statements, however many records are asked for.
```json
{ "relationship": "rel-1", "occurrence": "occ-customers", "record_ids": ["co-1", "co-2"], "limit": 1,
  "sort": [{ "field": "last_name" }, { "field": "fee_paid", "descending": true }] }
```
`occurrence`, `side`, `limit` and `offset` as for the single read, and `sort` as its `?sort=last_name,-fee_paid`, the relationship's own order when omitted; at most 100 `record_ids` (`422 Batch Too Large`). Sorted by an unstored calculation, the records asked for may have at most 10,000 related records in all (`422 Too Many Related Records`). The same access is needed.

#### Response `200 OK`
Every record asked for has an entry, empty when nothing is related to it or it does not exist:
```json
{ "records": { "co-1": [{"id": "cu-1", "last_name": "Soto"}], "co-2": [] },
  "more": { "co-1": true, "co-2": false } }
```
`more` says, for each record, whether its related records go on past its page (`limit`, `offset`), exactly as `X-More-Records` does for the single read; a record with nothing related is `false` (#206).

The related side may be an occurrence of another solution's table (§ 18): its records are then read there, as the account the session holds in that solution, and never by a query joining the two databases. Creating a related record there answers `424`.

---

### `POST /api/v1/data/{table}/related-first/update`

Writes the fields of the first record at the end of a path of relationships, the one a related field or a portal row shows, as an update of that record would (#206). The check and the write run in one transaction, so a change made by someone else between the read and the write is never written over: the record is written only if it is still the first at the end of the path the person saw.
```json
{ "context": "occ-customers", "path": ["occ-orders", "occ-lines"], "record_id": "co-1",
  "expect_id": "li-7", "record": { "qty": 3 } }
```
- `context` — the occurrence the record is seen from, the layout's own.
- `path` — the occurrences reached in turn; the last one's record is written.
- `record_id` — the record of the layout's table the path starts from.
- `expect_id` — the record the person saw at the end of the path. It must still be the first there.
- `record` — the fields to write, as `PATCH /api/v1/data/{table}/{id}` takes them. Fields the caller may not edit are refused as for any write.

The caller needs read access to `{table}`, and the write access to the last occurrence's table that a write to a record of it needs. A path that ends in another solution's table answers `422`, since that record is written in its own solution, not here.

#### Errors
- `400 Missing Path`, `400 Missing Record` — `path` is empty, or `record_id` or `expect_id` is missing.
- `403` — no access to a table on the way, or no write access to the one written.
- `409 related_changed` — the record at the end of the path is no longer `expect_id`. The body carries the record now first there as `current`, and nothing is written. The client shows it and asks the person again.
- `409` (a database conflict) — a concurrent change the database refused; retry the request.
- `422 Another Solution's Record` — the path ends in another solution's table.

#### Response `200 OK`
The updated record, as `PATCH /api/v1/data/{table}/{id}` returns it.

---

### Value lists

A **value list** is a named set of values a field can be filled from. It decides what a field *offers*; it does not restrict what may be stored — that is the `existing_value` validation rule, so the two choices stay separate.

A list is either `custom` (values typed in, one per line in `custom_values`) or `field` (the distinct values `source_column_id` already holds, which makes the list grow with the data). A field list is capped at 500 values.

| Method and path | Role | Does |
| --- | --- | --- |
| `GET /api/v1/value-lists` | any session | Lists the value lists, by name. |
| `GET /api/v1/value-lists/{id}/values` | any session | Resolves a list to what it offers right now (see below). For a `field` list this reads the table as the caller, so the answer reflects the data as it is and a table the caller may not read offers nothing. |
| `POST /api/v1/value-lists` | admin | Creates one. |
| `PUT /api/v1/value-lists/{id}` | admin | Replaces its definition. |
| `DELETE /api/v1/value-lists/{id}` | admin | Removes it. Layout fields that pointed at it fall back to a plain edit box; no record data changes. |

The same routes are also mounted under `/api/v1/schemas/value-lists`.

#### Request body
```json
{
  "name": "Customer Types",
  "kind": "custom",
  "custom_values": "New\nContinuing"
}
```
or
```json
{
  "name": "Cities In Use",
  "kind": "field",
  "source_table_id": "…",
  "source_column_id": "…"
}
```

A `field` list may also have the options FileMaker gives such a list. Left out, the list offers the first field's values, sorted by them, from every record, as before.

| Field | Means |
| --- | --- |
| `second_column_id` | A second field of the same table, shown beside the first. Choosing an entry always stores the first field's value. |
| `show_second_only` | Show the second field's value in place of the first's (pop-up menu, drop-down list, checkboxes and radio buttons, including the value a record already holds). Needs a second field. |
| `sort_by` | `first` (default) or `second`: the field the values are sorted by. `second` needs a second field. |
| `related_occurrence_id` | Include only the values of the records related to the current record of this table occurrence, following the relationship graph from it, across as many relationships as the path takes. |
| `source_occurrence_id` | The occurrence of the list's table the related values are read through; required with `related_occurrence_id`, and cleared without it. |
| `source_column_name` | A field of **another solution's table**, by name: the list has no `source_table_id` or `source_column_id`, and `source_occurrence_id` is the external occurrence it is read through (§ 18). Resolving it answers `424 external_unavailable` when that solution cannot be read. |
| `second_column_name` | The second field of a list with `source_column_name`, by name in the same table (`second_column_id` is refused on such a list, `422`). `show_second_only` and `sort_by` apply as above, and `related_occurrence_id` names an occurrence **of this solution** the related values start from (one of another solution's table answers `422`): the match values are read here, the values in that solution. |

```json
{
  "name": "Tasks Of The Project",
  "kind": "field",
  "source_table_id": "…",
  "source_column_id": "…",
  "second_column_id": "…",
  "show_second_only": true,
  "sort_by": "second",
  "related_occurrence_id": "…",
  "source_occurrence_id": "…"
}
```

Resolving answers the values entries store, and the entries themselves with the second field's value of a list that has one:

```json
{
  "values": ["T1", "T3"],
  "items": [{"value": "T1", "second": "Review"}, {"value": "T3", "second": "Write"}],
  "truncated": false
}
```

A `field` list offers each entry once, as FileMaker does: each value once, or with a second field each distinct pair of values once, so a value the second field gives two texts for is offered with each (both store it). A list showing only its second field offers each text once, storing the least value of the records that show it; FileMaker also shows each text once (it does not document which value it stores), so make the second field unique where that matters. A record with nothing in the first field offers nothing. Values are written as their field shows them: a date as `YYYY-MM-DD`, a timestamp in RFC 3339, a number without padding zeros, a Boolean as `true` or `false` (a list showing only its second field stores `false` for a text some records show with each). A container, as the first or the second field, is written as the name of its file, the text FileMaker and a calculation give a container, never as its content; a container whose file name is not known (the data API keeps none for an uploaded file; a migrated file has its own) offers nothing. A `field` list offers at most 500 entries, the first in its sort order, counted after repeats are merged; `truncated` is `true` when there are more.

Values are read as the caller: a table the caller may not read offers nothing (there are no field-level privileges; both fields are of the list's table). A list of related values is resolved for the record it is shown on, `GET /api/v1/value-lists/{id}/values?table=<table name>&record_id=<id>`; without a record, or for a record of a table other than the one the list starts from, it offers nothing. Related records are read as the caller, so a table on the way that they may not read offers nothing.

A list with no name, a `custom` list with no values, or a `field` list without its table and field answers `422 Invalid Field Options`, as does a first or second field that cannot be indexed (an unstored calculation, computed only when it is shown, or a summary field, which has no value in a record: FileMaker's "This field cannot be indexed"; making unstored a calculation a list reads is refused the same way; restoring a solution file keeps such a list with a warning instead), a second field of another table, `show_second_only` or `sort_by: "second"` without a second field, an unknown starting occurrence, or related values read through an occurrence of another table. Deleting the second field leaves the list with its first; deleting either occurrence deletes the list. Two lists cannot share a name (`409 Value List Already Exists`). An id that is not there answers `404 Value List Not Found`.

Value lists are carried in the solution file and matched by name on import, so re-importing the same file updates them instead of making copies; a `field` list has its table, fields and occurrences rewritten to the destination's ids.

A layout's field object says which control it uses and which list fills it:

```json
{
  "field_name": "customer_type",
  "control_style": "radio_button_set",
  "value_list_id": "…"
}
```

`control_style` is `edit_box`, `drop_down_list`, `pop_up_menu`, `checkbox_set` or `radio_button_set`. Everything but `edit_box` needs a value list; without one the field is drawn as an edit box. A `checkbox_set` keeps the chosen values in the field as a newline-separated list.

### Custom functions

*File > Manage > Custom Functions* (see [Custom Functions](../specs/custom_functions.md)). Every signed-in user reads the list, for the calculation editor; a function whose `access` is `full_access` is listed for full access (owner, admin) only. The rest is design: full access, and the design not locked.

| Method | Path | |
| --- | --- | --- |
| `GET` | `/api/v1/custom-functions` | `{"custom_functions": [CustomFunction]}`, in name order |
| `POST` | `/api/v1/custom-functions` | create; `201` with the function |
| `GET` | `/api/v1/custom-functions/{id}` | one |
| `PUT` | `/api/v1/custom-functions/{id}` | change; `?force=true` saves a change that breaks formulas |
| `DELETE` | `/api/v1/custom-functions/{id}` | `204`; `?force=true` deletes one formulas call |
| `GET` | `/api/v1/custom-functions/{id}/usages` | `{"usages": [Usage]}`: the formulas that call it |
| `POST` | `/api/v1/formulas/check` | syntax check of a formula being written (any signed-in user) |

```json
{"id": "…", "name": "Doubled", "parameters": ["n"], "formula": "n * 2", "access": "all"}
```

A name is refused (`422 Invalid Custom Function`) when it is empty, a built-in function's, or another function's (whatever the case); so is a formula that does not parse, calls a function with the wrong number of arguments, or calls itself before any condition could stop it (recursion through `If`, `Case`, `Choose` or the right side of `and`/`or` is allowed, as in FileMaker), and a new name that formulas already read as a field.

**Renaming rewrites the formulas that call it**, as FileMaker does (it refers to custom functions by id): calculation fields, auto-enter calculations, validation formulas, the other custom functions, script steps (their calculation parameters) and layout buttons and triggers (script parameters and step parameters). Only the calls are rewritten; text and comments stay as written. A formula in which the new name would capture a field it reads as a plain word is refused (quote the field as `${name}`). A change of parameters that would break a formula calling it, and deleting a function formulas call, answer `409 Conflict` with those formulas; `?force=true` goes ahead, and the formulas no longer read until they are fixed. A change under which calculation fields would read each other in a ring through the function is refused (`422`). When a formula the rename rewrites was saved by someone else in the meantime, nothing is written and the answer is `412 Changed Meanwhile`: save again.

```json
{
  "title": "Custom Function In Use",
  "status": 409,
  "detail": "3 formulas call Doubled",
  "usages": [
    {"kind": "calculation", "id": "…", "name": "orders::total"},
    {"kind": "script_step", "id": "…", "name": "Totals", "detail": "step 2"}
  ]
}
```

`kind` is `calculation`, `auto_enter`, `validation`, `custom_function`, `script_step` or `layout`.

#### `POST /api/v1/formulas/check`

```json
{"formula": "Doubled ( 1 ; 2 )", "table": "orders", "function": "Margin", "parameters": ["price"]}
```

Answers `200` with `{"valid": false, "message": "…", "position": 0}`, or `{"valid": true, "fields": ["…"], "unknown_fields": ["…"]}`: `unknown_fields` are the fields `table` does not have. `function` and `parameters` check a custom function's own formula: it reads its parameters and may call itself.

---

## 5. Multi-Database Management

### `GET /api/v1/databases`
*Public.* Lists the solution databases on the server (engine-internal databases such as `postgres` are never listed). `active` is the database of the caller's own session, or an empty string when the request carries no session.

#### Response `200 OK`
```json
{
  "databases": [
    "invoices_db",
    "contacts_db"
  ],
  "active": "invoices_db"
}
```

---

### `POST /api/v1/databases`
Creates a new physical database, initializes the system catalog tables (`sys_*`) and provisions its first `owner` account with the credentials in the request. There are no default accounts: `user` and `password` are mandatory. The owner password must have at least 8 characters and cannot be the username or the database name (database names are listed publicly).

Requires an `owner` session by default. Without a session the answer is `401`, and its `detail` says how the operator creates the first solution of a new server (with the setup code of a reserved database, below); a signed-in account that is not an owner gets `403`. *Public* only while `ALLOW_PUBLIC_DATABASE_CREATION=true`, which a new server does not need.

An existing database is never modified: if the name is taken the response is `409 Conflict`.

**Reserved databases (#236).** The owners of `FILE4BASE_ADMIN_DATABASE` and the accounts seeded by `FILE4BASE_SUPER_OWNER` are server administrators, so whoever created those databases first would administer the server. Their names are reserved: only a super-owner session can create them, or a caller who sends the server's setup code in `setup_code` (printed in the server log at startup while a reserved database is missing or at the first refused attempt, or set with `FILE4BASE_SETUP_CODE`). This is how a fresh install creates its first database (README, *First solution*): the New Database dialog asks for the code when the server requires it. With the code, the request needs no session even when `ALLOW_PUBLIC_DATABASE_CREATION=false` (the default); there, a caller without a session gets the `403` below for a reserved name and `401` for any other name, which the code does not open, and the first owner of a database reserved by `FILE4BASE_SUPER_OWNER` (not the admin database) must be one of its seeded usernames (`422` on `user` otherwise), since nobody else could create that account later. Without a super-owner or a valid code the response is `403` with `title` *Reserved Database*, `reserved_database` and `setup_code_required: true`; that check runs before the existence check, so an existing reserved database answers `403` rather than `409` to such a caller. The same rules apply to `POST /api/v1/solutions/migrate/apply` into a new `target_database` (`422` on `owner_user`), and `POST /api/v1/solutions/clone` into a reserved name requires a super-owner.

#### Request Body
```json
{
  "database": "invoices_db",
  "user": "alice",
  "password": "a-strong-password",
  "setup_code": "ABCD-EFGH-IJKL-MNOP"
}
```

`setup_code` is only needed (and only read) for a reserved database.

#### Response `201 Created`
```json
{
  "database": "invoices_db",
  "status": "created",
  "owner_user": "alice",
  "active": ""
}
```

#### Errors
- `403 Forbidden` (*Reserved Database*): a reserved database without a super-owner session or a valid `setup_code`; the detail says when the code is wrong.
- `422 Unprocessable Entity` on `user`: the setup code was given for a database `FILE4BASE_SUPER_OWNER` seeds, and `user` is not one of its seeded usernames.
- `409 Conflict`: a database with that name already exists.
- `422 Unprocessable Entity`: missing database name or owner user, or an owner password that is missing, shorter than 8 characters, or equal to the username or the database name.

---

### `POST /api/v1/databases/switch` *(deprecated)*
*Public.* Kept for backwards compatibility. It no longer switches anything: it only reports whether the database exists (`404` otherwise). To work on another database, sign in to it with `POST /api/v1/auth/login`.

#### Request Body
```json
{
  "database": "invoices_db"
}
```

#### Response `200 OK`
```json
{
  "database": "invoices_db",
  "active": "",
  "status": "available"
}
```

---

### `DELETE /api/v1/databases/{name}`
Drops a database and revokes every session bound to it. The caller must prove ownership of the database being dropped:
- the session is an `owner` session on that same database, **or**
- the request body carries the credentials of one of its owners.

#### Request Body (only when dropping a database other than the session's)
```json
{
  "username": "bob",
  "password": "owner-password-of-that-database"
}
```

#### Response `200 OK`
```json
{
  "database": "old_db",
  "status": "deleted",
  "active": "invoices_db"
}
```

---

## 6. MessagePack Solutions & Database Data Persistence

### `GET /api/v1/solutions/export` and `POST /api/v1/solutions/export`
Packages the design of the session's database into a solution file (`.f4p`, MessagePack): tables with their field options, table occurrences, relationships, layouts, scripts with their steps, and accounts with their role, active state and layout permissions. The format is specified in [`docs/specs/solution_bundle_format.md`](../specs/solution_bundle_format.md).

**No password is ever written**: no account password or hash, no connection password, no remembered sign-in password. The connection part names the database and the account that exported it.

`GET` takes the solution name in `?name=`. `POST` takes a JSON body with client settings that are stored in the file as they are (keys containing `password` are dropped):

```json
{
  "solution_name": "Invoices Pro",
  "file_options": { "auto_login_enabled": false, "startup_layout_name": "Invoices" },
  "page_setup": { "paper": "A4" }
}
```

Requires the `owner` or `admin` role.

#### Response `200 OK`
- `Content-Type: application/x-msgpack`
- Binary MessagePack payload (`.f4p`)

---

### `POST /api/v1/solutions/import`
Merges a solution file into the session's database (owner only). Version `2.0` files, files written by the 1.0 client and solution files exported by 1.0 servers are accepted.

1. The whole file is validated first (structure, names, field options and every internal reference); a file with a dangling reference answers `400` and changes nothing.
2. Existing objects are matched by name (tables, fields, occurrences, layouts and scripts, accounts by username) and every reference is rewritten to the database's own IDs, including the `script_id` of buttons and script triggers in layout definitions.
3. Missing objects are created; matching layouts and scripts are updated; a relationship joining the same occurrences on the same criteria takes the file's options for each side (allow creation, delete related records, sort), counted in `relationships_updated` when they changed; existing tables, fields and accounts are left unchanged. Custom functions are added before the tables, those the database does not have yet (matched by name, whatever its case), counted in `custom_functions_created`; one that does not read, calls one that does not, or is named like a built-in function refuses the file with `400`. Importing the same file twice creates nothing new.
4. Missing accounts are created **disabled**, with a random password nobody knows, keeping their role and layout permissions: an owner enables them and sets their password in Manage Security.
5. If a write fails, everything the import created is removed and every updated layout, script or relationship gets its previous version back; the response is `400` with the reason.
6. A value list is restored as it was saved, even one whose field cannot be indexed (refused when a list is created or updated): a solution file must stay restorable. Such a list offers nothing until its field is stored or changed, and `warnings` says so; the import is not refused for it.

Before decoding, the payload's structure is checked: a collection or string declaring more elements or bytes than the payload holds, nesting deeper than 32 levels or more than 5,000,000 collection entries in total answers `400 Bad Request` and changes nothing (also for `import-data`).

#### Request Body
Binary MessagePack payload (`Content-Type: application/x-msgpack`).

#### Response `200 OK`
```json
{
  "status": "imported",
  "solution_name": "Invoices Pro",
  "tables_created": 2,
  "columns_created": 5,
  "occurrences_created": 1,
  "relationships_created": 1,
  "relationships_updated": 0,
  "layouts_created": 2,
  "layouts_updated": 0,
  "scripts_created": 1,
  "scripts_updated": 0,
  "accounts_created": 1,
  "accounts_pending_password": ["bob"],
  "warnings": ["value list \"Shouts\" was restored as saved but offers no values: \"shout\" cannot be indexed, so a value list cannot take its values from it: it is an unstored calculation, computed only when it is shown; store its result (Field Options > Storage) or choose another field"],
  "tables_count": 2,
  "layouts_count": 2
}
```

---

### `GET /api/v1/solutions/design-report`
Answers what the solution is made of (#49): tables and fields with their
options and validation, the relationships graph, the layouts with the fields
they bind and the scripts they run, the scripts and their steps, value lists,
accounts with their layout permissions, extended privileges, saved finds and
registered data sources. Requires the `owner` or `admin` role.

| Parameter | Meaning |
| --- | --- |
| `format` | `html` (default) — the report to read; `xml` or `json` — the design as text. |
| `solution` | The name to head the report with. Defaults to the session's database. |

**No records and no secrets**, in any format: no password, no password hash,
no stored credential. A data source appears without one because the catalog
holds none either.

The `xml` and `json` forms carry **no timestamp**, so writing the same design
twice produces the same bytes — which is what makes them worth committing. A
`.f4p` file is MessagePack and cannot be diffed; these can. They also carry
each layout's definition exactly as it is stored, so a change to a layout is
visible in the diff. The `html` form is one self-contained page with no script
and nothing to fetch, and shows the moment it was made.

- `200 OK` with `Content-Disposition: attachment; filename="<solution>_design.<ext>"`.
- `403 Forbidden` for a regular user, `422 Unprocessable Entity` for a format
  File4Base does not write.

---

### `POST /api/v1/solutions/design-plan`
Computes a deterministic dry-run diff (`plan.changes` and `plan.summary` with `creates`, `updates`, `deletes`, `destructive`) comparing the active database against a submitted `file4base_design` JSON report (`#257`). Requires `owner` or `admin` with full database access (`RequireFullAccess`). Does not mutate the database.

---

### `POST /api/v1/solutions/design-apply`
Converges the active solution's tables, fields, occurrences, relationships, value lists, layouts, and scripts to match a declarative `file4base_design` JSON report (`#257`). Requires `owner` with `RequireFullAccess`, fails with `403` when design lock is enabled, and returns `409 Conflict` with the computed `plan` if destructive deletions are present without `allow_delete: true`. Supports `"dry_run": true`. See `docs/specs/AGENTIC_TOOLING.md`.

---

### `GET /api/v1/solutions/export-data`
Dumps all records and table rows from the active database into a binary MessagePack data file (`.f4data`). Requires the `owner` or `admin` role and the `bulk_export` privilege (#39).

#### Response `200 OK`
- `Content-Type: application/x-msgpack`
- Binary MessagePack payload (.f4data)

---

### `POST /api/v1/solutions/import-data`
Restores records into the session's database from a MessagePack `.f4data` payload, in **one transaction**. Requires the `owner` or `admin` role and the `bulk_import` privilege (#39).

Only catalog tables receive rows (internal `sys_*` tables never do, even if a catalog row names one), and every field of every record must be a field of its table: otherwise the request answers `400 Bad Request` before any row is written. The first record the database rejects (for example, text in a NUMBER field) rolls back the whole import and is reported with its table and position. A record whose `id` already exists is skipped, not overwritten. Tables of the file that the database does not have are listed in `skipped_tables`.

CONTAINER fields are MessagePack binary values in `.f4data` files, so they are restored byte for byte.

A record of an `.f4data` file may carry the original texts of its values under `__source_text` (field name → text, #124); `export-data` writes them and `import-data` restores them with the record, in the same transaction. Each must name a field of the record's table and be text of at most 64 KiB, or the import answers `400 Bad Request`.

A record also carries its identity under `__record_identity` (#208): `{"record_id": <n>, "mod_id": <n>}`, its FileMaker-style record ID and modification count. `import-data` keeps both when the table has never given that record ID (to any record, deleted ones included) and no other record of the file carries it; otherwise the record gets a new record ID after the table's others, and `record_ids_renumbered` counts it among the records written. A record without `record_id` gets a new one; without `mod_id`, it counts no modification. `record_id` must be a whole number from 1 to 2^62 and `mod_id` one from 0 to 2^62, or the import answers `400 Bad Request`. The stored calculations that read the record ID are computed again for the records given a new one. A server older than 0.23 refuses files that carry the key, as it refuses any key that is not a field. The file also carries, under `record_id_marks`, the highest record ID each table had given, deleted records included (#225): a restore moves the table's allocator at least that far, so the ID of a record deleted before the export is not given to a new record after the restore. A mark must be a whole number from 0 to 2^62, or the import answers `400 Bad Request`; a file without marks restores as before.

#### Request Body
Binary MessagePack payload (`Content-Type: application/x-msgpack`).

#### Response `200 OK`
```json
{
  "status": "restored",
  "database": "invoices_db",
  "tables_restored": 3,
  "records_inserted": 140,
  "records_skipped": 2,
  "records_count": 140,
  "skipped_tables": [],
  "record_ids_renumbered": 0
}
```
`records_count` equals `records_inserted`.

---

## 7. Authentication & Security Management

### `POST /api/v1/auth/login`
*Public.* Authenticates a user against one database and opens a session bound to that database. `database`, `username` and `password` are all required, and the username and password must belong to the same account.

Signing in never initializes a database or creates accounts.

#### Request Body
```json
{
  "username": "alice",
  "password": "a-strong-password",
  "database": "invoices_db"
}
```

#### Response `200 OK`
```json
{
  "status": "ok",
  "database": "invoices_db",
  "user": {
    "id": "u-0001",
    "username": "alice",
    "role": "owner",
    "is_active": true,
    "permissions": []
  },
  "token": "5f1c…64 hex characters",
  "token_type": "Bearer",
  "capabilities": ["bulk_export", "bulk_import"],
  "expires_at": "2026-10-06T20:00:00Z"
}
```

`capabilities` lists the extended privileges the account's role holds (#39), so a client can say what the account may do before trying it. The server enforces them on every request regardless.

When the solution's external occurrences read other solutions (§ 18), the sign-in also tries the **same credentials** in each of them, and in the ones those read in turn, each once (cycles included, at most 16). Each attempt counts against that account's own lockout there, and none can fail the sign-in. The response then lists them in `linked`:
```json
"linked": [
  { "database": "customers_db", "references": ["Customers"], "status": "linked",
    "username": "alice", "token": "…", "expires_at": "2026-10-06T20:00:00Z" },
  { "database": "stock_db", "references": ["Stock"], "status": "refused" }
]
```
`status` is `linked` (an account with those credentials exists there: the session group now reads that solution as that account, with its privileges), `refused` (no such account, or another password), `mfa_required` (that account needs its own code), `throttled` (its lockout is active) or `missing` (the solution is not on this server). For anything but `linked`, sign in to it with `POST /api/v1/auth/link`. `token` is the linked session's own bearer token, which works on that solution directly for as long as the session that signed in lasts: once that one has signed out or expired, the linked token is rejected too, and using it does not extend it. A solution is matched by its exact name (`Sales` and `sales` are two solutions on PostgreSQL). A solution is followed only once it is linked: the design of one the user cannot sign in to is not read.

#### Errors
- `401 Unauthorized`: invalid username or password, deactivated account, or the database has no File4Base catalog.
- `404 Not Found`: the database does not exist.
- `422 Unprocessable Entity`: `database` is missing.

---

### `POST /api/v1/auth/logout`
Revokes the session of the bearer token, and with the session a sign-in opened every session linked to it (`linked`, `POST /api/v1/auth/link`). Response `204 No Content`.

---

### `POST /api/v1/auth/link`
Signs the session in to a solution its external occurrences read (§ 18), with an account **of that solution**: what a client asks for when a read answers `424` with `reason: "not_signed_in"`, or when the sign-in could not link it. A solution a **mapped file reference** names can be signed in to before any occurrence goes through it (to list its tables in Specify Table, or for a `Perform Script` or `Open File` through it), and so can the far solution of a **transfer** (`Import Records`, `Export Records`); `references` lists the file references that name it, empty for a transfer's. The session group then reads that solution as that account, replacing the account it held there. Nothing of the signed-in account carries over: its role and privileges in the other solution are its own.
```json
{ "database": "customers_db", "username": "alice", "password": "…", "totp_code": "123456" }
```
`totp_code` is needed when that account has MFA. The attempt counts against that account's lockout, as `POST /api/v1/auth/login` does.

#### Response `200 OK`
One entry of `linked`, with `status: "linked"`, `username`, `token` and `expires_at`.

#### Errors
- `401 Unauthorized`: wrong credentials, or `"mfa_required": true` when the code is missing or wrong.
- `404 Not A Dependency`: no external occurrence, mapped file reference or transfer of the session group's solutions reaches `database`; `404 Database Not Found`: it is not on this server.
- `409 Conflict`: `database` is the session's own solution, or the group was signed out.
- `422 Unprocessable Entity`: `database` or `username` missing.
- `429 Too Many Requests`: that account's lockout is active (`Retry-After`).

### `DELETE /api/v1/auth/link/{database}`
Signs the session group out of a linked solution. `204 No Content`; `404 Not Linked`.

---

### `GET /api/v1/auth/session`
Returns the user, role, layout permissions, extended privileges and database of the current session.

#### Response `200 OK`
```json
{
  "database": "invoices_db",
  "capabilities": ["bulk_export", "bulk_import"],
  "user": {
    "id": "u-0001",
    "username": "alice",
    "role": "owner",
    "is_active": true,
    "permissions": []
  },
  "linked": [
    { "database": "customers_db", "status": "linked", "username": "alice", "expires_at": "2026-10-06T20:00:00Z" }
  ],
  "expires_at": "2026-10-06T20:00:00Z"
}
```
`linked` lists the solutions the session group is signed in to besides its own (§ 18), without their tokens.

---

### `GET /api/v1/security/users`
Lists the user accounts of the session's database. Requires the `owner` or `admin` role. User accounts are strictly isolated per database.

The `?database=<name>` query parameter and the `X-Database-Name` header are still accepted for compatibility, but they must name the session's own database; any other value answers `403`.

#### Response `200 OK`
```json
[
  {
    "id": "u-0001",
    "username": "alice",
    "role": "owner",
    "is_active": true,
    "mfa_enabled": false,
    "super_owner": false,
    "password_pending": false,
    "created_at": "2026-09-23T10:00:00Z",
    "updated_at": "2026-09-23T10:00:00Z"
  }
]
```

`password_pending` is `true` for an account a solution import or a FileMaker migration created without a usable password (#198). Such an account is created inactive and cannot sign in until a password is set with `PUT /api/v1/security/users/{id}`, which clears the flag; activating it without a password leaves the flag set. It is the way to list, after the migration, the usernames its `import_report.accounts_pending_password` named.

---

### `POST /api/v1/security/users`
Creates a new user account with hashed password (`bcrypt`). Requires the `owner` or `admin` role; only an `owner` can create another `owner`. Only a super-owner can create an account whose name `FILE4BASE_SUPER_OWNER` seeds for this database (`403`), since it would sign in as a super-owner.

#### Request Body
```json
{
  "username": "editor1",
  "password": "secretpassword",
  "role": "user"
}
```

#### Response `201 Created`
```json
{
  "id": "u-0002",
  "username": "editor1",
  "role": "user",
  "created_at": "2026-09-23T10:05:00Z",
  "updated_at": "2026-09-23T10:05:00Z"
}
```

---

### `PUT /api/v1/security/users/{id}`
Updates password, role and/or `is_active` of an existing user account.

- `owner`: any account, except a super-owner account unless the caller is a super-owner.
- `admin`: `admin` and `user` accounts; cannot modify owner accounts nor promote to `owner`.
- `user`: only their own password (role and status must stay unchanged).

Only a super-owner can manage another super-owner account (stored flag, `FILE4BASE_SUPER_OWNER` seed, or owner of the `FILE4BASE_ADMIN_DATABASE`): anyone else gets `403` *only a super-owner can manage a super-owner account* (#209). The same rule applies to `DELETE /api/v1/security/users/{id}` and to the MFA endpoints.

Changing **your own** password requires `current_password`, whatever your role: `403` when it is missing or wrong. Wrong current passwords count against the sign-in throttle of the account (`429` with `Retry-After` once it is locked). Setting the password of another account does not take that account's current password.

The last active owner cannot be demoted or deactivated. When the password, role or status changes, the other sessions of that user are revoked. Setting a password clears `password_pending` (#198); a password of only spaces is refused (`400`). An owner with `password_pending` cannot sign in, so it does not count as the active owner a database must keep. An empty or omitted `role` keeps the stored one.

#### Request Body
```json
{
  "password": "newpassword",
  "current_password": "oldpassword",
  "role": "admin",
  "is_active": true
}
```

`current_password` is read only when the account is the caller's own.

To let an account migrated without a password sign in, send its `password` together with `"is_active": true`.

---

### `DELETE /api/v1/security/users/{id}`
Deletes a user account and revokes its sessions. Requires the `owner` or `admin` role (only an `owner` can delete an owner, only a super-owner can delete a super-owner). You cannot delete your own account nor the only remaining owner account.

---

### `PUT /api/v1/security/users/{id}/super-owner`
After the legacy cutover (§ 15, *Server console*) setting the flag answers `409` (`legacy_super_owner_retired`): server administration is a server account's `administer_server` role. A server administrator can still clear it (`{"super_owner": false}`), which releases the account to its database's owners. Before the cutover:

Grants or revokes the server-wide **super-owner** privilege of an account in the caller's database. A super-owner has full control of every Server Tool of every database, independent of the database they signed in to.

- Only a **super-owner** may call this (`403` otherwise) — never a mere database owner or admin.
- The target must be an **owner** account (`422` otherwise).
- A super-owner **cannot** remove their own privilege (`403`); another super-owner must do it.

The target's existing sessions are revoked so the change takes effect immediately. Bootstrap the first super-owner with the `FILE4BASE_SUPER_OWNER` setting (see the configuration table).

#### Request Body
```json
{ "super_owner": true }
```

#### Response `200 OK`
```json
{ "id": "…", "super_owner": true, "status": "updated" }
```

---

### `GET /api/v1/security/users/{id}/permissions`
Retrieves granular per-layout permissions for a user. Admins can read anyone's; a `user` can only read their own.

#### Response `200 OK`
```json
[
  {
    "layout_id": "layout_1",
    "access_level": "read_write"
  },
  {
    "layout_id": "layout_2",
    "access_level": "read_only"
  }
]
```

---

### `PUT /api/v1/security/users/{id}/permissions`
Replaces the per-layout permissions of a user. Requires the `owner` or `admin` role. `access_level` is one of `read_write`, `read_only`, `none`; every level is stored explicitly (a layout without a row defaults to `read_write`).

#### Request Body
```json
{
  "permissions": [
    {
      "layout_id": "layout_1",
      "access_level": "read_write"
    },
    {
      "layout_id": "layout_2",
      "access_level": "read_only"
    }
  ]
}
```

---

### `GET /api/v1/security/privileges`
Returns the extended privileges each account role holds (#39). Requires the `owner` or `admin` role.

An extended privilege is an **action** the server performs and can therefore refuse. File4Base does not restrict access by client: the desktop client, the Web Client and a direct REST call all speak to this API with the same session token, so the server cannot tell them apart, and a setting that claimed to would restrict nothing. The FileMaker Data API (§ 20) is the exception: it is a separate API with its own sign-in and sessions, which the server refuses to a role without `fmrest`.

A role with nothing stored holds every bulk privilege, so a database created before this table existed is not restricted by upgrading; it does not hold `fmrest`, which is only ever granted. An `owner` always holds every privilege and is reported as such whatever is stored.

#### Response `200 OK`
```json
{
  "capabilities": ["bulk_export", "bulk_import", "fmrest"],
  "privileges": [
    {"role": "owner", "bulk_export": true, "bulk_import": true, "fmrest": true},
    {"role": "admin", "bulk_export": true, "bulk_import": false, "fmrest": false},
    {"role": "user", "bulk_export": false, "bulk_import": false, "fmrest": true}
  ]
}
```

| Capability | Covers |
| --- | --- |
| `bulk_export` | `POST /api/v1/data/{table}/export` and `GET /api/v1/solutions/export-data`. |
| `bulk_import` | `POST /api/v1/data/{table}/import`, `POST /api/v1/data/{table}/import/preview` and `POST /api/v1/solutions/import-data`. |
| `fmrest` | Signing in to the FileMaker Data API, `POST /fmi/data/{version}/databases/{database}/sessions` (§ 20). |

Reading or writing one record at a time is not a bulk privilege: that is governed by the account role and by the per-table and per-layout access levels.

---

### `PUT /api/v1/security/privileges`
Replaces the extended privileges of the roles in the request. Requires the `owner` role: granting a privilege to one's own role would be no restriction at all.

Roles left out of the body keep what they hold. A role in the body is stored as given; a bulk privilege it leaves out is withheld, but a missing `fmrest` keeps the stored value (`null` withdraws it, as `false`), so a client written before `fmrest` existed neither grants nor withdraws it. The `owner` entry is stored fully granted whatever it says, so that an owner cannot lock themselves out of their own database. The change applies to sessions that are already open, on the next request they make; the Data API sessions of a role that no longer holds `fmrest` are ended at once.

#### Request Body
```json
{
  "privileges": [
    {"role": "admin", "bulk_export": true, "bulk_import": false, "fmrest": false},
    {"role": "user", "bulk_export": false, "bulk_import": false, "fmrest": true}
  ]
}
```

#### Response `200 OK`
The same body as `GET /api/v1/security/privileges`.

#### Errors
- `403 Forbidden`: the caller is not an owner.
- `422 Unprocessable Entity`: a role File4Base does not have.

---

## 8. Script Workspace & Automation

### `GET /api/v1/schemas/scripts`
Lists all scripts in the active database, including their complete sequential step hierarchy.

#### Response `200 OK`
```json
[
  {
    "id": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
    "name": "on_invoice_created",
    "context_table": "Invoices",
    "is_active": true,
    "steps": [
      {
        "id": "step-1",
        "script_id": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
        "sequence_idx": 1,
        "step_type": "go_to_layout",
        "params": { "layout_name": "Invoices_Detail" },
        "is_enabled": true
      },
      {
        "id": "step-2",
        "script_id": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
        "sequence_idx": 2,
        "step_type": "set_variable",
        "params": { "variable": "$subtotal", "calc": "Sum(Items.price)" },
        "is_enabled": true
      }
    ]
  }
]
```

---

### `POST /api/v1/schemas/scripts`
Creates a new script with optional initial step instructions.

#### Request Body
```json
{
  "name": "monthly_report_generation",
  "context_table": "Reports",
  "is_active": true,
  "steps": [
    {
      "sequence_idx": 1,
      "step_type": "go_to_layout",
      "params": { "layout_name": "Reports_Summary" },
      "is_enabled": true
    }
  ]
}
```

---

### `GET /api/v1/schemas/scripts/{id}`
Retrieves a single script definition with all associated steps ordered by `sequence_idx`.

---

### `PUT /api/v1/schemas/scripts/{id}`
Updates script metadata and atomically synchronizes the sequential steps list.

#### Request Body
```json
{
  "name": "monthly_report_generation_v2",
  "context_table": "Reports",
  "is_active": true,
  "steps": [
    {
      "sequence_idx": 1,
      "step_type": "go_to_layout",
      "params": { "layout_name": "Reports_Summary" },
      "is_enabled": true
    },
    {
      "sequence_idx": 2,
      "step_type": "commit_records",
      "params": { "validate": true },
      "is_enabled": true
    }
  ]
}
```

---

### `DELETE /api/v1/schemas/scripts/{id}`
Deletes a script and cascades removal of all associated steps.

---

### `POST /api/v1/schemas/scripts/{id}/duplicate`
Clones an existing script and all its steps, appending `_copy` to the name.

---

## 9. Custom Menu Sets (`#52`)

Custom menu sets are stored in `sys_menu_sets` and exposed at `/api/v1/menu-sets` (and `/api/v1/schemas/menu-sets`). Reading menu sets is allowed for any authenticated session so the client can render the menu bar; creating, updating, or deleting a menu set requires the `owner` or `admin` role.

### `GET /api/v1/menu-sets`
Lists all custom menu sets in the active database along with the canonical list of customizable menus (`File`, `Edit`, `View`, `Insert`, `Format`, `Records`, `Requests`, `Scripts`, `Tools`, `Window`) and the menus that may only be extended (`File`).

#### Response `200 OK`
```json
{
  "menus": ["File", "Edit", "View", "Insert", "Format", "Records", "Requests", "Scripts", "Tools", "Window"],
  "extend_only": ["File"],
  "menu_sets": [
    {
      "id": "b1f1c59a-4f32-48d8-9415-31523f6b8e04",
      "name": "Bakery menus",
      "is_default": true,
      "menus": [
        {
          "menu": "Records",
          "mode": "replace",
          "items": [
            {
              "title": "Greet the customer",
              "shortcut": "cmd+shift+G",
              "action": {
                "type": "perform_script",
                "script_id": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
                "script_name": "Greet customer"
              }
            }
          ]
        }
      ],
      "created_at": "2026-10-13T12:00:00Z",
      "updated_at": "2026-10-13T12:00:00Z"
    }
  ]
}
```

### `POST /api/v1/menu-sets`
Creates a custom menu set. Setting `is_default: true` clears the previous default menu set in the same transaction.
- Each menu entry supports `mode`: `"extend"` (append custom items to the standard menu), `"replace"` (replace standard items with the custom item list), or `"hide"` (completely hide the menu from the menu bar; `items` must be omitted or empty).
- `File` may only use `mode: "extend"` (`422` if `replace` or `hide`).
- Shortcuts that shadow mode or quit shortcuts (`Cmd/Ctrl+B`, `F`, `L`, `U`, `Q`) or duplicate another item's shortcut within the same set are rejected (`422`).
- Duplicate menu set names return `409 Conflict`.

### `GET /api/v1/menu-sets/{id}`
Retrieves a single custom menu set by ID.

### `PUT /api/v1/menu-sets/{id}`
Replaces a custom menu set's name, `is_default` flag, and menu definitions.

### `DELETE /api/v1/menu-sets/{id}`
Deletes a custom menu set (`204 No Content`). Layouts referencing the deleted menu set fall back to the solution's default or standard menu bar.

---

## 10. Developer Utilities (`#53`)

Solution metadata, Kiosk Mode / encryption options (`file_options`), and permanent design-lock state are stored in `sys_solution_meta` and mirrored in the API's SQLite control store. Reading metadata is open to any authenticated session; cloning, renaming, or locking a solution's design requires the `owner` role.

### `GET /api/v1/solutions/meta`
Returns the active database name, the solution's logical name (`solution_name`), and whether its design is permanently locked (`design_locked`).

#### Response `200 OK`
```json
{
  "database": "bakery_db",
  "solution_name": "Bakery Suite",
  "design_locked": false,
  "updated_at": "2026-10-13T12:30:00Z"
}
```

### `POST /api/v1/solutions/clone`
*Requires `owner` role.* Creates a new physical database on the server (`target_database`), copies the caller's owner account (or provisions `owner_user` / `owner_password` when supplied), imports the entire design of the active solution (tables, fields, occurrences, relationships, layouts, scripts, value lists, accounts, role privileges, saved finds, data sources, and custom menu sets) with **zero user records**, sets `solution_name`, and optionally locks the clone's design permanently (`lock_design: true`). Cloning into a reserved database (`FILE4BASE_ADMIN_DATABASE` or a database of `FILE4BASE_SUPER_OWNER`) requires a super-owner; anyone else gets `403` *Reserved Database* (#236).

#### Request Body
```json
{
  "target_database": "bakery_prod",
  "solution_name": "Bakery Production",
  "lock_design": true
}
```

#### Response `201 Created`
```json
{
  "status": "cloned",
  "database": "bakery_prod",
  "solution_name": "Bakery Production",
  "design_locked": true,
  "owner_user": "alice",
  "tables_created": 4,
  "columns_created": 18,
  "occurrences_created": 4,
  "relationships_created": 3,
  "layouts_created": 5,
  "scripts_created": 2
}
```

### `POST /api/v1/solutions/rename`
*Requires `owner` role and an unlocked design.* Updates the solution's logical name in `sys_solution_meta` and rewrites any layout or script step parameters referencing the previous solution name.

#### Request Body
```json
{
  "solution_name": "Bakery Suite"
}
```

### `POST /api/v1/solutions/lock-design`
*Requires `owner` role.* Permanently and irreversibly locks the design of the active solution (`{"confirm": true}`). Once locked, all schema, layout, script, value list, menu set, data source, and solution import/rename mutations return `403 Forbidden`, while record CRUD, finds, exports, and authentication remain available.

---

## 11. Structure Clipboard (`#54`)

Enables copying and pasting individual design objects (`table`, `columns`, `layout`, `script`) between solutions as a reviewable JSON clipboard envelope, with pre-paste collision and missing-dependency analysis.

### `POST /api/v1/solutions/clipboard/copy`
Serializes a design object (`kind`: `"table"`, `"columns"`, `"layout"`, or `"script"`) from the active solution into a portable `f4b.structure_clipboard` (`v1`) JSON envelope including name-based hints (`occurrence_name`, `script_names`, `value_list_names`) so references can be remapped by name in the destination solution.

#### Request Body
```json
{
  "kind": "layout",
  "layout_id": "2c8d8b7c-1a2b-4c3d-8e9f-001122334455"
}
```

### `POST /api/v1/solutions/clipboard/preview`
Inspects a `f4b.structure_clipboard` envelope against the destination solution (and optional `target_table_id` when `kind` is `"columns"`), reporting any name collisions (`has_collision`, `collisions`) and missing dependencies (`missing_dependencies` for `table_occurrence`, `field`, `script`, `layout`, and `value_list`).

#### Request Body
```json
{
  "envelope": {
    "format": "f4b.structure_clipboard",
    "version": 1,
    "kind": "layout",
    "layout": { "name": "Invoice Detail", "definition": {} }
  }
}
```

#### Response `200 OK`
```json
{
  "kind": "layout",
  "object_name": "Invoice Detail",
  "has_collision": true,
  "collisions": ["Invoice Detail"],
  "missing_dependencies": [
    {
      "kind": "field",
      "name": "LineItems::Total",
      "detail": "Layout element elem_1 references missing field"
    }
  ]
}
```

### `POST /api/v1/solutions/clipboard/paste`
*Requires `admin` or `owner` role and an unlocked design.* Pastes a `f4b.structure_clipboard` envelope into the destination solution, resolving collisions according to `on_collision` (`"rename"` default or `"replace"`), remapping matching `table_occurrence_id`, `script_id`, and `value_list_id` references by name, and returning a paste report with any remaining `missing_dependencies`.

---

## 12. Project Control Store, Table Permissions & Encrypted Channel

`file4base-api` maintains an embedded SQLite control store (`CONTROL_DB_PATH`, default `./data/file4base_control.db`) that records the relationship between logical projects (`solution_name`), physical databases (`database`), project options (`file_options`, `page_setup`), server accounts, grants, schedules, mail profiles, and per-user **table** and **layout** permissions. It is the same on every engine. All of this metadata is also included in `.f4p` solution bundles (`POST /api/v1/solutions/export` and `POST /api/v1/solutions/import`). The server does not start when the control store cannot be opened: it never falls back to an empty one, which would make a configured server look like a fresh install. `CONTROL_DB_PATH=:memory:` runs with a throwaway store held in memory, for tests.

### Encrypted Payload Channel (`AES-256-GCM`)
Communication between the Web/Desktop client and `file4base-api` supports both HTTPS (`TLS_ENABLED=true`, using `TLS_CERT_FILE`/`TLS_KEY_FILE` or an ephemeral ECDSA P-256 self-signed certificate) and authenticated **AES-256-GCM** envelope encryption (`F4BE\x01` + 12-byte random nonce + ciphertext + 16-byte GCM tag, keyed from `FILE4BASE_CHANNEL_SECRET`):
- Request header `X-File4Base-Encrypted: aes-256-gcm`: the server transparently authenticates and decrypts the incoming request body before routing.
- Request header `Accept-Encryption: aes-256-gcm`: the server seals the outgoing response body in an `F4BE\x01` AES-256-GCM envelope (`Content-Type: application/octet-stream`, `X-File4Base-Encrypted: aes-256-gcm`, `X-Original-Content-Type: <inner-type>`).

### `GET /api/v1/crypto/handshake`
Public endpoint reporting the server's active payload cipher, non-secret 16-hex-character key fingerprint, and TLS listener status.

#### Response `200 OK`
```json
{
  "status": "ok",
  "cipher": "aes-256-gcm",
  "key_fingerprint": "9f86d081884c7d65",
  "tls": false
}
```

### `GET /api/v1/projects`
Public endpoint (also included in `GET /api/v1/databases` under `projects`) listing the project-to-database relationships and options registered in the API's SQLite control store.

#### Response `200 OK`
```json
{
  "engine": "postgres",
  "projects": [
    {
      "database": "crm_prod",
      "name": "Acme CRM",
      "engine": "postgres",
      "design_locked": false,
      "file_options": {},
      "page_setup": {},
      "updated_at": "2026-10-13T13:30:00Z"
    }
  ]
}
```

### `GET /api/v1/solutions/options`
Returns the active project's `solution_name`, `design_locked` flag, `file_options` (including `kiosk_mode`, `encryption_enabled`, `encryption_key_hint`, `cipher`, and startup triggers), and `page_setup` stored in the API's SQLite control store.

### `PUT /api/v1/solutions/options`
*Requires `admin` or `owner` role.* Updates `solution_name`, `file_options` (including Developer Utilities `kiosk_mode` and `encryption_enabled`), and/or `page_setup` for the active project in `sys_solution_meta` and the SQLite control store.

### `GET /api/v1/security/users/{id}/table-permissions`
*Requires `admin` or `owner` role (or the user's own session).* Returns the per-table access and granular modification permissions (`access_level`, `can_create`, `can_edit`, `can_delete`, `can_modify_schema`) for user `{id}`, backed by `sys_table_permissions` and mirrored in the SQLite control store.

#### Response `200 OK`
```json
[
  {
    "id": "8e110c4a-3b9d-41d2-9c8a-123456789abc",
    "user_id": "2a4b6c8d-0e1f-2a3b-4c5d-6e7f8a9b0c1d",
    "table_name": "invoices",
    "access_level": "read_write",
    "can_create": true,
    "can_edit": true,
    "can_delete": false,
    "can_modify_schema": false
  }
]
```

### `PUT /api/v1/security/users/{id}/table-permissions`
*Requires `admin` or `owner` role.* Replaces the per-table access and modification permissions for user `{id}` in both `sys_table_permissions` and the SQLite control store. Enforced on `GET/POST/PUT/DELETE /api/v1/data/{table}`.

---

## 13. Assisted FileMaker Migration (`#26`)

See [`docs/specs/filemaker_migration.md`](../specs/filemaker_migration.md) for the full conversion, trigger-quarantine, and disabled-account contract.

### `POST /api/v1/solutions/migrate/preflight`
*Requires `admin` or `owner` role.* Runs a read-only dry-run conversion of a FileMaker Database Design Report (`<FMPReport>`), Save a Copy as XML (`<FMSaveAsXML>` or `<FMPSaveAsXML>`), or File4Base design XML document and optional `FMPXMLRESULT` record exports, returning a structured `ConversionReport` without modifying any database.

#### Request Body
```json
{
  "solution_name": "HerbariumArchive",
  "design_xml": "<FMPReport type=\"Report\" version=\"19.0\">...</FMPReport>",
  "data_files": {
    "Specimens": "<FMPXMLRESULT>...</FMPXMLRESULT>"
  }
}
```

An optional `fmp12_base64` attachment is decoded using the numeric table and
field identities in the design. `native_date_order` applies only to native
records: `iso` (the default), `dmy`, or `mdy`. An omitted order does not guess
ambiguous slash dates. `FMPXMLRESULT` retains its MDY export convention.
`records_detected`, when present, counts source records identified by the reader;
it is distinct from `records_ready`. Native values that cannot be stored in the
target are reported together without returning partial native rows.

`source_locale` names the locale the FileMaker file writes numbers and dates
in: one of `ca-ES`, `de-AT`, `de-DE`, `en-AU`, `en-GB`, `en-IE`, `en-NZ`,
`en-US`, `es-ES`, `fr-BE`, `fr-FR`, `it-IT`, `nl-BE`, `nl-NL`, `pt-BR`,
`pt-PT` (any other value answers `400`). It sets the decimal separator and,
when `native_date_order` is empty, the date order. With it, permissive Number,
Date, Time and Timestamp values (`12-A`, `(4x2)`, `N/A`, text that is no date,
a duration past 24 hours) are migrated instead of refused: the field gets
FileMaker's reading of the text (`12`, `-42`, or empty when there is none) and
the record keeps the text as written (see `__source_text` in § 4).
`counts.source_text_values` counts them and a `translated` item names their
fields per dataset. Without `source_locale` the migration stays strict and the
refusal says so. A repeating field migrates each repetition on its own,
under `field[n]`; several values in a field that does not repeat stay refused
either way. Only repetition 1 keeps an original text.

Before extracting native `.fmp12` records, the HBAM7 reader compares the
binary's internal table and field catalog (IDs, names and field classes/types)
against the attached design (`#130`). Any missing, extra, renamed or retyped
table or field — or a catalog-less binary — is refused with `rejected` entries
listing each difference, `records_ready: 0`, and `422 Native Data Import
Blocked` on `/apply`.

Populated container fields in native `.fmp12` files are reconstructed from
embedded Section 31 and inline HBAM7 forks (`#125`), choosing the original file
(`FILE`, `PDF `, `FORK`, or the extension-matched media fork) over generated
previews/thumbnails, verifying declared fork lengths, and storing the raw bytes
in the `CONTAINER` column with original filename, MIME type, SHA-256 digest and
byte size persisted in `sys_container_meta` and returned under `__container_meta`
on Data API reads (and carried in `.f4data` bundles). Externally stored
container references (`remote:`, `filemac:`, `filewin:`, `file:`, …) are
resolved against `external_files` (map of relative path to base64 bytes; or
`-external-containers` in `migration-preflight`), or explicitly rejected with
the missing file path. The report counts `container_cells_detected`,
`container_files_reconstructed` and `container_files_missing`. A Binary
(Container) result calculation is migrated as a calculation with result type
`Container`, and a cell left in the file for an unstored calculation of any
type is not read: FileMaker recomputes it, so it is stale. The files FileMaker
kept for a Container calculation are not read either; one that cannot be
converted (an HTML report's calculation reading another table) becomes an
empty container field listed under `manual_action_required`. An HTML report's
*Do not store* option marks a calculation unstored. Timezone and
time-duration behavior still require qualification; an extracted record count
is not an application-equivalence result.

#### External table occurrences
An occurrence of a table of another FileMaker file is migrated unbound (§ 18) and listed both under `manual_action_required` and in `external_occurrences`:
```json
"external_occurrences": [{
  "occurrence": "Order Customers", "data_source": "Customers",
  "paths": ["fmnet:/host.example/Customers", "file:Customers.fmp12"],
  "fields": ["code", "full_name"],
  "suggested_database": "customers_db", "cycle": true
}]
```
`table` is present when the document names it. A field the document names by id only appears in `fields` as `#<id>`, with a `manual_action_required` item listing the ids. `suggested_database` is the one installed solution whose database or solution name matches a path of the data source, when exactly one does; `cycle` (signed-in callers only) is `true` when that solution's own external occurrences lead back to the file being migrated. Nothing is bound: bind each reference after installing both files. `/apply` returns the same report.

#### Uploading a native copy or large `FMPXMLRESULT` exports (`multipart/form-data`)

A JSON request is limited to 64 MiB, base64 included, and is answered with
`413 Migration Request Too Large` above it. A native `.fmp12` copy or large
per-table `FMPXMLRESULT` exports of any production size are sent instead as
`multipart/form-data` to the same endpoint (preflight and apply alike), with
these parts:

| Part | Required | Content |
|---|---|---|
| `request` | yes | The JSON request object above, without `fmp12_base64` (at most 64 MiB). |
| `native` | no | The native database copy, raw bytes (no base64). |
| `design` | no | The design document, raw. Use it instead of `design_xml`, not together with it. |
| `data:<Table>` | no | One `FMPXMLRESULT` / XML record export for `<Table>`, streamed to disk and parsed without the 25 MiB / 100,000-row import limits (up to `2 GiB`, `5,000,000` rows, and `2,048` columns per table; truncated datasets are rejected). Do not repeat a table already sent in `request.data_files`. |

```sh
curl -H "Authorization: Bearer $TOKEN" \
  -F 'request={"source_locale":"fr-FR"};type=application/json' \
  -F 'design=@/private/design.xml' \
  -F 'data:Visits=@/private/Visits.xml' \
  https://file4base.example/api/v1/solutions/migrate/preflight
```

The upload is written to a private temporary file (`MIGRATION_UPLOAD_DIR`) as
it arrives (`native` is read once; `data:<Table>` parts are streamed directly
from disk without building an XML DOM) and removed when the request finishes.
Its total size is limited by `MIGRATION_MAX_UPLOAD_BYTES` (default 2 GiB) for
a signed-in session; without a session (only possible with
`ALLOW_PUBLIC_DATABASE_CREATION`) the 64 MiB JSON ceiling still applies. Above
the limit the answer is `413 Migration Upload Too Large`. A missing `request`
part, an unknown or repeated part, an empty `native` or `data:<Table>` part,
or a table/native copy sent both as a part and in `request` is
`400 Invalid Multipart Request`. The conversion, the report and the `422`
refusals are the same as for the JSON form. Both migration routes may run for
`MIGRATION_REQUEST_TIMEOUT` (default 30 minutes), upload included. Do not wrap
the upload in the payload-encryption channel (`X-File4Base-Encrypted`): the
server holds an encrypted body in memory and caps it at 512 MiB. The File4Base
client sends it unwrapped; serve the API over TLS.

When a native `.fmp12` file renumbers records (or drops FileMaker's `MODID`) or
an XML export has unnumbered rows, `report.counts.records_renumbered` counts
the renumbered records and `report.record_identity_warnings` lists each
affected table with `table`, `source`, `total_records`, `renumbered_records`,
`mod_ids_preserved`, and `detail` before `apply`.

The local command below audits a copy without any upload:

```sh
go run ./cmd/migration-preflight -design /private/design.xml \
  -native /private/source.fmp12 -native-date-order dmy -source-locale fr-FR \
  -report /private/new-migration-report.json
```

Use `-data Table=/path/to/export.xml` (repeatable, with or without `-native`)
to audit `FMPXMLRESULT` files locally.

The report path must be new and is created with mode `0600`; its contents may
contain confidential design information. The command writes that report only,
never connects to a target, and never executes imported behavior. Exit code 2
means the report contains rejections. To apply a large copy, upload it as
described above.

#### Response `200 OK`
```json
{
  "status": "preflight_ok",
  "report": {
    "source_format": "filemaker_ddr_xml",
    "solution_name": "HerbariumArchive",
    "triggers_quarantined": true,
    "accounts_disabled": true,
    "counts": {
      "tables": 2,
      "fields": 7,
      "table_occurrences": 2,
      "relationships": 1,
      "value_lists": 1,
      "layouts": 1,
      "scripts": 1,
      "accounts": 2,
      "records_ready": 2
    },
    "preserved": [],
    "translated": [],
    "unsupported": [],
    "rejected": [],
    "manual_action_required": []
  }
}
```

### `POST /api/v1/solutions/migrate/apply`
*Requires `owner` role and unlocked design.* Converts and atomically imports the FileMaker design XML and optional `FMPXMLRESULT` record datasets into either the active session database or a newly created isolated `target_database` (when `target_database`, `owner_user`, and `owner_password` are supplied). Returns `201 Created` with `status: "migrated"`, `records_inserted`, `import_report` (the solution import's report: created/updated counts, `accounts_pending_password` and `warnings`, as for `POST /api/v1/solutions/import`), and the full `ConversionReport`. The accounts named in `accounts_pending_password` are created inactive with `password_pending: true` (see `GET /api/v1/security/users`). Accepts the same JSON body as preflight, or the same `multipart/form-data` upload for a native copy above 64 MiB (see preflight).

A new `target_database` that is reserved (`FILE4BASE_ADMIN_DATABASE` or a database of `FILE4BASE_SUPER_OWNER`) needs a super-owner session or the server's `setup_code` in the body, as for `POST /api/v1/databases`; otherwise `403` *Reserved Database*. With the code, a seeded database's `owner_user` must be one of its seeded usernames (`422`). Unlike `POST /api/v1/databases`, the code does not lift `ALLOW_PUBLIC_DATABASE_CREATION=false` here (#236).

An explicitly attached native dataset that cannot be read or represented is
refused with `422 Native Data Import Blocked` before any target write. Apply does
not report a schema-only migration as a successful import of that dataset.
An attached XML record dataset with rejected fields/values or a parse failure
also refuses apply before any target write (`422 Data Import Blocked`). A dataset
with unrepresentable cells contributes to `records_detected` but contributes no
ready rows. Permissive Number text, fractions, nonfinite text and ambiguous
localized decimals are not guessed into another value or replaced with blanks;
canonical decimal text retains every digit. Full source Number representation
and explicit number-locale handling remain compatibility work.


A failure anywhere after the first write leaves nothing behind: a newly created `target_database` is dropped, and a merge into the active database is undone from the design recorded before the merge — every design object the migration added is deleted and the recorded design re-imported (#97). `400` with `Migration Schema Import Error` or `Migration Data Import Error` therefore means the solution is as it was; should the restore itself be incomplete, the problem detail says so. An `fmp12_base64` attachment is validated with the request, so invalid base64 is `400` before any database is created (#91), and a design document whose field catalog was not understood — a Save a Copy as XML export taken without *Include details for analysis tools*, or a Database Design Report in a language File4Base does not read — is `422 Invalid FileMaker XML` naming the formats and report languages that are supported, and, for a `<FMSaveAsXML>` document, the export option to re-export with (#87, #100).

---

## 14. Multi-Factor Authentication (TOTP / Google Authenticator)

File4Base supports RFC 6238 Time-Based One-Time Password (TOTP) two-factor authentication compatible with Google Authenticator, Authy, 1Password, and any standard `otpauth://totp/` authenticator app.

When `mfa_enabled` is `true` for an account, `POST /api/v1/auth/login` requires `"totp_code": "123456"` in addition to `username` and `password`. If `totp_code` is omitted when MFA is enabled, `POST /api/v1/auth/login` returns `401 Unauthorized` with `"mfa_required": true`.

### `POST /api/v1/security/users/{id}/mfa/setup`
*Requires `admin` or `owner` role (or the user's own session); only a super-owner for another super-owner's account.* Generates a fresh 160-bit Base32 TOTP secret and `otpauth://totp/` URI for QR code provisioning without enabling enforcement until verified.

### `POST /api/v1/security/users/{id}/mfa/enable`
*Requires `admin` or `owner` role (or the user's own session); only a super-owner for another super-owner's account.* Verifies a 6-digit TOTP code (`{"code": "123456", "secret": "..."}`) and activates MFA (`mfa_enabled = true`) on the account. Each TOTP step is single-use to block replay within the verification window. Self-service re-enrollment over an already-active MFA secret also requires `current_password` and a valid `current_code` from the active secret.

### `POST /api/v1/security/users/{id}/mfa/disable`
*Requires `admin` or `owner` role (or the user's own session); only a super-owner for another super-owner's account.* Disables MFA (`mfa_enabled = false`) and clears the stored TOTP secret for account `{id}`. Self-service deactivation (`{id}` matches the authenticated user while MFA is active) requires `{"current_password": "...", "code": "123456"}` in the JSON body; admins/owners disabling another user's MFA may send an empty body.

---

## 15. Server Tools & Operations (`/api/v1/server/*`)

Powers the top-level **Server Tools** administration console (`ServerToolsDialog`). Two access levels:

- **Database tools** (backups and maintenance): `admin` / `owner` of a database, for **their own database only**. Naming another database returns `403`; another database's backup is reported as `404` (its existence is not disclosed). A server administrator may name any database.
- **Server-wide tools** (containers, TLS, every session, audit log, schedules, notifications, telemetry): **server administrators** only — a **super-owner** (any database; see `FILE4BASE_SUPER_OWNER` and `PUT /api/v1/security/users/{id}/super-owner`), or, for backward compatibility, an owner of the database named by `FILE4BASE_ADMIN_DATABASE`. Without a super-owner and without that variable these routes return `403` (*Server Tools Disabled*). A database role alone never grants them: with `ALLOW_PUBLIC_DATABASE_CREATION=true` anyone can create a database and become its owner.

| Method and path | Role | Summary |
| --- | --- | --- |
| `GET /api/v1/server/access` | any session | Which tools the session may use: `server_admin`, `super_owner`, `database_tools`, `admin_database_configured`, `database`. |
| `GET /api/v1/server/telemetry` | server administrator | Rolling 60-minute API telemetry (`minute_series`, `current_rpm`, `avg_latency_ms`, `p95_latency_ms`, `status_2xx`/`4xx`/`5xx`, `top_endpoints`, Go runtime memory/goroutines, and DB ping latency). |
| `GET /api/v1/server/containers` | server administrator | Health, uptime, `current_version`, `latest_version`, `update_available`, `release_url`, `release_notes`, `update_command`, and resource metrics for `file4base-api`, `file4base-web`, and `file4base-postgres`. |
| `POST /api/v1/server/containers/check-updates` | server administrator | Queries GitHub Releases, GitHub `VERSION`, and Docker Hub tags (`cloudresources/file4base-api`) on demand (or simulates a newer release via `simulate_latest_version`) and returns update availability across all containers. |
| `POST /api/v1/server/containers/update` | server administrator | Creates an automatic `pre_update` point-in-time backup snapshot in `./data/backups/` and prepares/triggers a container stack update (`target_version`, `container`). A snapshot that cannot be made answers `500 Update Failed` and nothing is updated. A console session, which has no database to snapshot, answers `403` (`database_session_required`). |
| `POST /api/v1/server/containers/{name}/restart` | server administrator | Triggers a graceful service reload/connection pool refresh for `{name}` and records an audit event. |
| `GET /api/v1/server/containers/{name}/logs` | server administrator | Returns recent structured log lines for `{name}`. |
| `GET /api/v1/server/backups` | admin / owner (own database) | Lists stored server snapshots (`.f4b.json`) with size, table count, timestamp and `type` (`manual`, `scheduled`, `pre_update`, `pre_restore`, `uploaded`), and for a `scheduled` backup the `schedule_id` that made it. Only each file's header is read. A backup interrupted while being written (`.f4b.json.partial`) is never listed, and is removed when the server starts. |
| `POST /api/v1/server/backups` | admin / owner (own database) | Creates an on-demand server snapshot of the target database's schema, layouts, scripts, value lists, accounts and records. The database's catalog migrations are applied first, so a database nobody has signed in to since an upgrade can be backed up. A part that cannot be read or exported answers `500 Backup Failed` and writes no snapshot. The snapshot is **consistent**: its design and records are read in one read-only repeatable-read transaction, so what users change while it is taken is not in it (on either engine; a change of a table's structure waits for the backup to end). The records are written to disk as they are read, not held in memory, and the file is written under a temporary name reserved for it and renamed once complete and synced (#203). |
| `GET /api/v1/server/backups/{id}/download` | admin / owner (own database) | Downloads a stored backup snapshot (the `.f4b.json`), streamed from disk. A server administrator can also download, or delete, a file whose header cannot be read. |
| `GET /api/v1/server/backups/{id}/download?format=targz` | admin / owner (own database) | The same snapshot as a gzip-compressed tar (`tar xzf` → the `.f4b.json`). |
| `POST /api/v1/server/backups/upload` | admin / owner (own database) | Stores an uploaded backup file (a `.tar.gz` from download, or a raw `.f4b.json`) as a server-side backup that can then be restored. A non-admin's upload is stamped with their own database. |
| `POST /api/v1/server/backups/{id}/restore` | admin / owner (own database) | Restores a stored snapshot into the database its header names, the one access was checked against. A snapshot that cannot be decoded answers `400 Corrupt Backup` before anything changes, and a second restore of the same database while one runs answers `409 Restore In Progress` (as do a backup of that database and the deletion of one of its backups meanwhile), and so does a restore asked for while a backup or a scheduled maintenance of that database is going on (in the same server process). An automatic `pre_restore` backup of the database is taken first (none taken: `500`, nothing restored). The restore stops at its first error, a record it cannot put back included, and answers `500 Restore Failed`: it runs in one transaction, which is rolled back, and the pre-restore backup is deleted. If the commit itself fails, whether it was applied is not known: the pre-restore backup is kept and named. A restore that completes keeps it, so it can be undone, and answers `status: "restored"` with `pre_restore_backup` (its id), `tables_count`, and the counts of tables, fields, layouts, scripts and records restored. A restore runs to its end even if the client disconnects. Accounts are restored as a solution import restores them: an existing account keeps its password, and one deleted since the backup comes back without one (#203). |
| `DELETE /api/v1/server/backups/{id}` | admin / owner (own database) | Deletes a stored backup snapshot. |
| `GET /api/v1/server/tls` | server administrator | Returns the current Web/API domain, HTTPS/HSTS state, TLS mode (`acme`, `custom`, `self_signed`, `http_only`), ACME email/challenge type, and X.509 certificate metadata (`cert_issuer`, `cert_subject`, `cert_sans`, `cert_not_after`, `cert_days_left`, `cert_sha256`). In the default `self_signed` mode the metadata is re-read from disk, so it describes the certificate the stack really serves: `cert_source` is `local_ca`, `ca_available` says whether the authority can be downloaded, and `ca_subject` / `ca_not_after` / `ca_sha256` identify it. No private key is ever part of the response. |
| `PUT /api/v1/server/tls` | server administrator | Updates the domain, HTTPS/HSTS flags, ACME settings, or custom PEM certificate configuration. In `self_signed` mode it reissues the leaf certificate for `domain` plus `extra_sans` (extra host names and IP addresses), signed by the same local authority, so installed trust survives a domain change. |
| `POST /api/v1/server/tls/renew` | server administrator | Reissues the served leaf certificate. In `self_signed` mode the File4Base Local CA is left untouched, so trust installed from its exported certificate keeps working; a `custom` (uploaded) certificate cannot be renewed and returns `409`. |
| `GET /api/v1/server/tls/ca.crt` | server administrator | Downloads the PEM-encoded **public** certificate of the File4Base Local CA (`application/x-x509-ca-cert`, `Content-Disposition: attachment; filename="file4base-local-ca.crt"`), to install once in each machine's trust store. The authority's private key stays on the server and is never served. `404` when no local authority is persisted. |
| `GET /api/v1/server/tls/bundle.pem` | server administrator | Downloads the served leaf certificate followed by the local authority (`application/x-pem-file`, `file4base-chain.pem`), for a reverse proxy that terminates TLS itself. Contains no private key. |
| `GET /api/v1/server/sessions` | server administrator | Lists active authenticated sessions across databases (`session_id`, `username`, `role`, `database`, `created_at`, `expires_at`, `is_current`). |
| `DELETE /api/v1/server/sessions/{id}` | server administrator | Revokes session `{id}` immediately. |
| `GET /api/v1/server/schedules` | server administrator | Lists the server schedules (`#188`, `#204`), by name, as `{"schedules": [...], "time_zone": "Europe/Paris", "scheduler_running": true}`. Each schedule has `id`, `name`, `type` (`backup` or `maintenance`), `databases` (empty: every solution on the server, including those created later), `cron`, `keep` (backups), `operation` (maintenance), `enabled`, `next_run_at` (absent while disabled), `running` (in whichever process), `queued` (a run now waits), `last_run` (the latest run, a skipped occurrence aside, see `…/runs`) and `last_skip` (an occurrence skipped since `last_run`, if any: a skip never hides the failure before it). `cron` is five fields read in the server's time zone (`time_zone`: its IANA name, from `TZ` or else `/etc/localtime`, or its offset from UTC when it has none): a time a change to daylight saving time skips runs once at the end of the gap (02:30, or every quarter of 02:00–02:59, at 03:00 on the night Paris goes from 02:00 to 03:00), and a time a change back repeats runs once, at its first occurrence. Schedules and their history are kept in the control store and survive a restart. `scheduler_running` says whether a server process holds the scheduler lease and so runs them: `false` when every process was started with `FILE4BASE_SERVER_SCHEDULER=false`, when the control store is held in memory (`CONTROL_DB_PATH=:memory:`, for tests: schedules are then not run, since they and their history would be lost at the next start), or when the process running them stopped or is stuck. |
| `POST /api/v1/server/schedules` | server administrator | Creates a schedule: `name` (unique, whatever its case), `type`, `databases`, `cron`, `enabled` (default `true`); for a backup `keep`, the backups of each solution it keeps (1–1000; 7 when left out, but a count given is never replaced: `0` is refused); for a maintenance `operation`, `vacuum_analyze` (default) or `analyze`. `201 Created` with the schedule; `400` for an invalid one (unknown solution, a database that is not a File4Base solution, unread cron or one no date matches, such as `0 2 31 2 *`, a `script` type: scripts need a server-side script engine File4Base does not have, `#204`); `409` for a name in use. |
| `PUT /api/v1/server/schedules/{id}` | server administrator | Changes any of the fields above; those left out are kept. The next run is worked out again from now only when `cron` or `enabled` changes, and then only if the schedule has not run meanwhile (`409` *Schedule Changed*: read it again). A change of anything else, `keep` included, applies from its next run and leaves that run where it is. `404` for an unknown id. |
| `POST /api/v1/server/schedules/{id}/run` | server administrator | Runs the schedule as soon as the scheduler is free, enabled or not, and answers at once: `202 Accepted` with `{"id": "…", "status": "queued"}`. The request is kept in the control store, so the process running the schedules runs it whichever process was asked (within about 20 seconds from another process), and a restart does not lose it. The outcome is its next recorded run (`"trigger": "manual"`), or, when its occurrence comes due before the request is run, the run of that occurrence, which answers it. `409 Conflict` while it is running (in any process) or already waiting, or when no process runs the schedules (`scheduler_running: false`): a request is never accepted to wait for ever. |
| `GET /api/v1/server/schedules/{id}/runs` | server administrator | Its 50 latest runs, newest first: `trigger` (`schedule` or `manual`), `status` (`running`, `success`, `failed` or `skipped`), `started_at`, `finished_at`, `duration_ms`, `size_bytes` (the backups written), `error`, and `details`, what was done with each solution (`backup_id`, `size_bytes`, the older backups `removed`, `error`). |
| `DELETE /api/v1/server/schedules/{id}` | server administrator | Deletes a schedule and its history; the backups it made are kept, and a run now waiting for it is dropped. `204 No Content`; `409` while it is running, in any process. |
| `GET /api/v1/server/audit-logs` | server administrator | Lists security and administrative audit events, newest first, with the host's recovery commands (`Host reset-password`, `Host create-admin`, actor `host`) read from the control store (`503` if it cannot be read). |
| `DELETE /api/v1/server/audit-logs` | server administrator | Rotates/clears the audit log buffer and records a new audit entry. The host's recovery commands are kept. |
| `GET /api/v1/server/maintenance` | admin / owner (own database) | Lists user tables, column counts, live row counts, and catalog health for the target database. On SQLite it also carries `sqlite`: `version`, `version_qualified`, `journal_mode`, `synchronous`, `busy_timeout_ms`, `writer_wait_ms`, `foreign_keys`, `journal_size_limit`, `filesystem`, `filesystem_refused` and `problems` (each setting that differs from the connection contract, see `docs/specs/sqlite_engine.md`). |
| `POST /api/v1/server/maintenance/optimize` | admin / owner (own database) | `operation` `vacuum_analyze` (default) or `analyze`: refreshes the planner statistics, with `VACUUM ANALYZE` or `ANALYZE` on PostgreSQL, and `PRAGMA optimize` on SQLite for either operation (`VACUUM` would rewrite the whole file while holding the writer lock). Returns the duration; a failure is `500` (*Maintenance Failed*), no longer reported as done. Another operation is `400`. |
| `GET /api/v1/server/notifications` | server administrator | Returns SMTP and Webhook alert settings and subscribed `alert_events` with `webhook_secret` masked (`webhook_secret_configured` indicates whether a secret is set). |
| `PUT /api/v1/server/notifications` | server administrator | Saves SMTP and Webhook alert settings and subscribed `alert_events` (preserving the stored `webhook_secret` when omitted or empty, and returning the masked config). |
| `POST /api/v1/server/notifications/test` | server administrator | Dispatches a test alert notification and records an audit event. |
| `GET /api/v1/server/mail-profiles` | server administrator | The SMTP profiles of the **Send Mail** script step (`#133`): `{profiles: [...], password_env_prefix: "FILE4BASE_SMTP_", server_profile_solutions: ["<solution>", ...]}`. See *Send Mail through SMTP* below. |
| `PUT /api/v1/server/mail-profiles` | server administrator | Creates or replaces the profile of `solution` (empty: the server-wide profile). |
| `DELETE /api/v1/server/mail-profiles?solution=<name>` | server administrator | Removes the profile of `solution` (no parameter: the server-wide profile). `204`. |
| `POST /api/v1/server/mail-profiles/test` | server administrator | `{solution, to}`: sends one test message through that profile. |
| `PUT /api/v1/server/mail-profiles/server-access` | server administrator | `{solution, allowed}`: lets a solution send through the server-wide profile, or withdraws it. Off by default. `200 {solution, allowed}`; `404` for an unknown solution. Audited. |
| `GET /api/v1/server/setup` | none | `{"set_up": bool}`: whether an active `administer_server` account exists. `503` when the control store cannot be read. |
| `POST /api/v1/server/setup` | none (setup code) | `{setup_code, name, password}`: creates the first `administer_server` account. See *Server console* below. |
| `POST /api/v1/server/auth/login` | none | `{name, password}`: a console session for a server account with a server role. See *Server console* below. |
| `POST /api/v1/server/auth/change-password` | none (current password) | `{name, password, new_password}`: the holder of an account whose password must be changed sets a new one. `204`. See *Server console* below. |
| `GET /api/v1/server/auth/session` | any session | The session: `kind` (`client` or `console`), `username`, `administer_server`, `expires_at`, `database` (client sessions), `account` (`id`, `name`, `roles`) for a server account. |
| `POST /api/v1/server/auth/logout` | any session | Ends the session. `204`. |
| `GET /api/v1/server/access-model` | super-owner | The roles, grant levels and fields of the access model, each `enforced` or `reserved`. |
| `GET /api/v1/server/accounts` | super-owner | Lists the server accounts (`id`, `name`, `active`, `auth_method`, `roles`, `revision`, `must_change_password`, `updated_at`), paginated (`page`, `page_size` up to 100, `sort` `name`, `-name` or `updated_at`), filtered by `q`, `filter[name]`, `filter[active]` and `filter[role]`. Never a password. `id` is random and never changes; `revision` grows with each security change. |
| `POST /api/v1/server/accounts` | super-owner | `{name, password, active, roles}`: `201` with the account and an `ETag` of its revision. `409` (`name_taken`) when the name exists in any letter case; `422` for a name with `@` or whitespace, over 64 bytes, a password over 72 bytes or an unknown field. A new account has no roles and no grants. |
| `GET /api/v1/server/accounts/{id}` | super-owner | One account. `404` when unknown. |
| `PATCH /api/v1/server/accounts/{id}` | super-owner | `{name, active}`. Renaming keeps the id; disabling ends the account's sessions. |
| `PUT /api/v1/server/accounts/{id}/password` | super-owner | `{password, must_change_password}`. `200` with the account. With `must_change_password: true`, the account's holder must change the password before any session opens (default `false`). |
| `PUT /api/v1/server/accounts/{id}/roles` | super-owner | `{roles}`: replaces the roles. |
| `DELETE /api/v1/server/accounts/{id}` | super-owner | Deletes the account with its roles and grants. `204`. |
| `GET /api/v1/server/accounts/{id}/grants` | super-owner | The account's grants, `*` first; `filter[database]`, `filter[differs_from_default]`. |
| `PUT /api/v1/server/accounts/{id}/grants` | super-owner | `{grants: [...]}`: replaces every grant of the account. |
| `PUT`, `DELETE /api/v1/server/accounts/{id}/grants/{database}` | super-owner | Sets or removes one grant; `{database}` is a registered database or `%2A` for `*`. Writes answer `{account, grants, warnings}`. Removing a grant that does not exist is `404`. |
| `GET /api/v1/server/accounts/{id}/access` | super-owner | The account's effective access on every registered database, with the grant it comes from. |
| `GET /api/v1/server/groups/{id}/grants` | super-owner | Groups are reserved: an empty list. Writes answer `501`. |
| `GET /api/v1/server/databases/{database}/grants` | super-owner | The grants that apply to one database, `*` grants marked `inherited`. |
| `GET /api/v1/server/databases/{database}/access` | super-owner | Who reaches one database and how; `filter[min_level]`. |
| `GET /api/v1/server/access/effective?account={id}&database={db}` | super-owner | One cell, with `sources`: the grants that produced it. Here `database` names the cell; it does not select the request's database. |
| `GET /api/v1/server/access/matrix` | super-owner | Databases × accounts (`accounts=` up to 100 ids), paginated by database and filtered by `q`; each cell has its `level`, paths, export, import, design, `source` and `differs_from_default`. |
| `POST /api/v1/server/grants/batch` | super-owner | `{changes: [{principal, database, grant, revision}]}`; a `null` grant removes it. All or nothing: one failing change refuses the batch with its index (`changes[1].level`). Each account's revision is raised once. Answers `{accounts: [{id, revision}], warnings}`. |

Server accounts are kept in the control store and are separate from the accounts of each database. Names are case-insensitive. Every write is audited under `server_access`, with the account's name, active state, roles and grants before and after; a password change is recorded as `{"changed": "password", "must_change_password": <bool>}`, never its value.

**Roles and grants** (`docs/specs/server_access_model.md`, phase A). The role `administer_server` makes the account a super-owner. `manage_accounts`, `manage_solutions`, `manage_backups`, `configure_access_paths` and `view_monitoring` are reserved: setting one answers `501`. A grant gives an account one `level` on one database, or on every database with the database `*`: `none`, `read_only`, `read_write` or `full`, with `paths.client` (sign-in from the File4Base client), `export`, `import` and `design` (with `read_write` or `full`; `full` implies design, export and import). A grant naming a database replaces the `*` grant there as a whole, `none` included. Without either, the account does not reach the database. Dropping a database removes the grants naming it; `*` grants stay.

**Reserved fields.** `paths.data_api`, `paths.odata`, `run_scripts`, `tables`, `layouts`, group principals, `auth_method` other than `password` and `mfa` are part of the model but not enforced yet. A write that sets one to anything but its default answers `501` with `{type: "https://file4base.org/errors/reserved", code: "reserved", reserved_fields: [...]}` and stores nothing; a field the API does not know answers `422`.

**Revisions.** Every write answers the account's `revision` and an `ETag`; `If-Match: "<revision>"` makes the write conditional (`412` when it changed). Every security change raises the revision: name, active state, password, roles and grants. A batch takes each change's `revision`. Disabling, deleting or removing `administer_server` from the last active administrator answers `409` (`last_administrator`). Only `administer_server` sessions read or write any of these routes. A control-store error answers `503`.

**Signing in.** `POST /api/v1/auth/login` with the database and the account's name. The server account path is taken only when the name, without `@`, is a server account whose grant on that database is not `none` (database names compare exactly); otherwise the database's own accounts answer, as before. Server accounts sign in to SQLite and PostgreSQL databases alike. On that path the server's password is checked, and a disabled account fails as a wrong password does. With the right password, a grant without `paths.client` answers `403` (`access_path_denied`), and then an account whose password must be changed `403` (`password_change_required`): no session opens until its holder changes it in the console. Failures count against one server-wide throttle key per name and address, so locking out a name in one database does not lock out a database account of that name elsewhere. When the control store cannot be read, sign-in answers `503` rather than falling back to the database's accounts.

**What a session may do.** A server-account session takes its access from the resolved grant on every request, not from the database: `full` is the role `owner`, `read_write` with `design` is `admin`, any other level `user`; `read_only` reads records and writes none. `bulk_export` and `bulk_import` come from the grant's `export` and `import`, transfers included, and `fmrest` is never held; the database's privilege sets do not apply. Changing a layout needs `design`. Accounts, privilege sets, data sources, transfer schedules (which run as a database account), solution export, `export-data`, `import-data` and the per-database server tools need `full`. Dropping a database needs `administer_server`, whatever the grant. On the server administration database (`FILE4BASE_ADMIN_DATABASE`), whose owners are server administrators, a `full` grant applies as `read_write` with `design` unless the account holds `administer_server`; the access reads still show the stored grant. `POST /api/v1/auth/login` and `GET /api/v1/auth/session` answer the grant as `access` and `server_account: true`.

The first sign-in keeps a row for the account in the database (`id` `srv-<account id>`). The row is identity only: it holds no password, the neutral role `user` and no super-owner flag, and nothing reads it for an access decision; the role and super-owner flag come from the control store. Manage Security refuses to change, delete, re-permission or reset two-step verification on such a row (`409`, code `server_account_managed`), it never signs in with a password, solution export leaves it out and solution import or FileMaker migration never merges a file account into it. A deleted and recreated account gets a new id, and so a new row.

A session ends on its next request when the account's revision changes or the database is deleted; the check compares the `revision`, which only grows, so undoing a change does not revive a session. A database account of the same name in that database makes sign-in answer `409` (code `name_collision`), and nothing is merged. Granting a server account a database, renaming it, creating a database account, importing a solution or applying a migration answers `warnings`, each `{code: "name_collision", database, detail}`, for every database where the two names meet. Sign-in does not yet open the sessions of other solutions (`linked`), and the Data API does not take server accounts. Where a server account reaches a database, its name is the server account's there: `/auth/link` and automatic linking answer `409` (`name_collision`), the credentials that authorise a drop are not accepted, and the Data API sign-in answers code `212`, rather than sign in the database account of that name. Dropping a database first removes the grants naming it, and answers `503` without dropping it when that fails. Schedules never run as a server account's row.

Stores written by earlier development versions (accounts with `role`, `super_owner`, `all_databases` and a list of databases) are migrated in place at start-up: `super_owner` becomes `administer_server`, and the role becomes a grant on `*` (for `all_databases`) and on each listed database, with `paths.client`, `export` and `import`: `owner` is `full`, `admin` `read_write` with `design`, `user` `read_write`. Each migrated account's revision is raised, so its open sessions end.

**Server console** (`#200`). The server serves a console at `/admin/` (`/admin` redirects there): plain HTML, CSS and JavaScript modules embedded in the API binary, routed by the URL fragment, that call the routes of this section. Every file is answered with `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and `Cross-Origin-Opener-Policy: same-origin`; the page itself with `Cache-Control: no-store`, the other files with `no-cache`. A path that is not one of its files is `404`; directories are never listed. The console keeps its token in the tab's `sessionStorage` and drops it on a `401`. The bundled Nginx Web Client proxies `/admin` and `/admin/` to the API and adds only HSTS there.

- **First run.** `POST /api/v1/server/setup` with `{setup_code, name, password}` creates the first server administrator: an active account with `administer_server` and no grant. `201` with the account and its `ETag`. Once an active `administer_server` account exists, every submission answers `409` (`already_set_up`), checked before the code; the check and the creation are one control-store transaction, so of two concurrent submissions one wins and the other answers `409`. A wrong code answers `403` (`invalid_setup_code`), a name or password the accounts refuse `422` (a name taken in any case `409` `name_taken`), a control store that cannot be read `503`. The code is the one of `FILE4BASE_SETUP_CODE` (§ *Server configuration*); the server prints it in its log at every start while it is not set up (`docker logs file4base-api 2>&1 | grep 'setup code'`), unless it came from `FILE4BASE_SETUP_CODE`. Wrong codes are throttled per client address with the sign-in limits (`FILE4BASE_LOGIN_*`): past them, further wrong codes from that address answer `429` with `Retry-After` and do not count. A random code is still accepted from a throttled address, so wrong codes cannot lock the administrator out, even behind a proxy that `FILE4BASE_TRUSTED_PROXIES` does not name (every client then has the proxy's address); wrong codes never replace it, so the printed code stays valid until restart. A `FILE4BASE_SETUP_CODE` value never changes, so it is throttled per address and server-wide at five times that count, and past either every submission, the right code included, answers `429` until the lockout ends; `create-admin` still works then. A lockout that ends starts a fresh count. Wrong codes given to create a reserved database (`POST /api/v1/databases`) count the same way. A wrong code and the creation are audited under `server_access` (`Set Up Server`), never with the code or the password.
- **Signing in.** `POST /api/v1/server/auth/login` with `{name, password}` signs a server account in to the console, with no database: `200` with `{token, token_type: "Bearer", kind: "console", account: {id, name, roles}, expires_at}`. A wrong name or password, or a disabled account, answers `401`; the right password of an account whose password must be changed `403` (`password_change_required`, audited as a refused `Console Sign-In`), and otherwise, of an account with no server role, `403` (`no_server_role`). Failures share the throttle of the server-account sign-in (one key per name and address; `429` with `Retry-After`), and a control store that cannot be read answers `503`. Audited as `Console Sign-In`. The first sign-in of an active `administer_server` account is also the legacy cutover (below); a control store that cannot record it answers `503`.
- **Changing a password at the next sign-in.** An administrator who sets a password with `must_change_password: true`, or `reset-password --generate` on the host, makes its holder change it before any session opens, on the console or the client path. `POST /api/v1/server/auth/change-password` with `{name, password, new_password}` takes the current password instead of a session, and serves any server account, required to change its password or not: `204` when the new password is set, which clears the requirement and raises the revision, so the console then signs in with it. A wrong name or password, or a disabled account, answers `401` with the sign-in's throttle (`429`); a new password that is empty, over 72 bytes or the current one `422`; an account changed in between `409` (`revision_mismatch`); a control store that cannot be read `503`. Audited as `Change Own Password`, without the password. The FileMaker Data API sign-in is unchanged: it refuses every server account (error `212`).
- **A console session** (kind `console`) is accepted only under `/api/v1/server/`; anywhere else its token is not a session (`401`). It lives `SESSION_TTL` like the others, and its account is checked on every request: a changed revision (2.5), a disabled or deleted account, or one with no server role left ends it (`401`). A change an administrator makes to their own account from the console (password, grants, roles) keeps the session that made it; the account's other sessions end. Every route of this section but `/access`, `/auth/session` and `/auth/logout` needs `administer_server` (`403` otherwise). The console administrator reaches `/backups` (listing with optional `?database=` filter, downloading, restoring, deleting) and `/maintenance`; operations on a specific database (`POST /backups`, `POST /backups/upload`, `GET /maintenance`, `POST /maintenance/optimize`) require a target `database` (omitting it with a console session answers `403` `database_session_required`), while `POST /containers/update` remains bound to a database session.
- **Console operational endpoints (`#200`)** (server administrator, including console sessions):
  - `GET /api/v1/server/solutions`: lists all hosted solution databases with `solution_name`, `engine`, `status` (`open` or `uninitialized`), `catalog_ok`, `design_locked`, `active_sessions`, `backups_count`, and `last_backup_at`.
  - `DELETE /api/v1/server/solutions/{database}`: drops a hosted solution database (`CheckDroppable`, revoking active sessions, removing server grants/project metadata, and auditing `Delete Solution`; refuses protected databases with `400`).
  - `GET /api/v1/server/settings`: returns non-secret server runtime metadata (`version`, `started_at`, `uptime_seconds`, `time_zone`, `db_engine`, `db_open_connections`, `db_connection_limit`, `backups_dir`, `tls_dir`, `scheduler_running`, `legacy_cutover_retired`) and `access_paths` (`rest_api`, `web_client`, `data_api`, `odata`).
- **Legacy cutover** (`docs/specs/server_access_model.md` section 5). Until an active `administer_server` account first signs in to the console, the legacy sources of server administration (`FILE4BASE_SUPER_OWNER`, `FILE4BASE_ADMIN_DATABASE`, stored super-owners) keep working. That sign-in retires them for good, recorded in the control store and audited once as `Retire Legacy Super-Owners`: every database-account session holding super-owner authority ends (`401`), no sign-in (direct or linked) is a super-owner through them any more, owners of `FILE4BASE_ADMIN_DATABASE` lose the server-wide tools (`403`), setting the flag through `PUT /api/v1/security/users/{id}/super-owner` answers `409` (`legacy_super_owner_retired`) while clearing it is still allowed, `DELETE /api/v1/databases/{name}` needs a server-account session holding `administer_server`, on any database (`403` `server_role_required` otherwise, owner credentials included), and the setup code is no longer taken for the reserved database names of `#236`. The protections around the legacy names stay while they are configured, since a control store restored from before the cutover would make them grant again: the reserved names stay reserved (only a server administrator creates them), seeded accounts stay out of their database owners' reach, and a stored super-owner stays protected until a server administrator clears its flag. Where a legacy source would apply and the control store cannot be read, the request answers `503`. The server logs a warning at each start while either variable is still set.

**How server schedules run** (`#188`). One goroutine of one server process runs them, one job at a time: the process holding the scheduler lease in the control store, which it renews every 30 seconds and gives up when it stops; another process over the same store runs none, and takes the lease over once it lapses (2 minutes). Due occurrences run first, then run-now requests, oldest first; a run-now request still waiting when the server stopped is recorded as `skipped` when it starts again, more than five minutes later, not run then. Processes sharing a control store must share a clock: the lease expiry is compared with each process's own time. A schedule's next run is stored with it and is moved to the following occurrence in the same transaction that records the run as started, so an occurrence is never run twice, not even across a restart or by two processes, and never lost without a trace. An occurrence that cannot start within five minutes of its time is recorded as `skipped`, with the reason, and not run late: one the server was not running at (once for the whole outage; a quicker restart still runs it), one the host was suspended over, and one held back by another schedule's long run (a 03:00 maintenance behind a backup that ends at 09:00 does not start at 09:00). An occurrence that comes while the schedule's own run, scheduled or *Run now*, is still going is skipped too when that run succeeds; when it fails, the occurrence runs, if it still can within the five minutes. A server back after a weekend off runs nothing it missed, and starts with the next occurrence. Each run is bounded (`FILE4BASE_SERVER_SCHEDULE_TIMEOUT`), and a maintenance's wait for a table lock too (`FILE4BASE_SERVER_SCHEDULE_LOCK_TIMEOUT`); a run stopped at its bound, or because its process could no longer renew the lease, is recorded as `failed` with the reason. A run the server stopped in the middle of is recorded as `failed` by the next process to take the lease, and only then; an outcome the control store could not record when the run ended is recorded once it answers. A backup schedule writes a `scheduled` backup of each of its solutions, as a manual backup does (one consistent snapshot, `#203`), then deletes the oldest backups **that schedule** made of that solution beyond `keep`, never one written since the run began (another run's); manual, pre-update, pre-restore and uploaded backups are never deleted. A solution being restored is neither backed up nor maintained, and that solution's part of the run fails; no restore starts while a backup or a maintenance of the solution is going on in the same process. With every solution as its target, a database that cannot be reached or checked is reported as a failure of the run, not left out; a named database that is not a File4Base solution fails too. Native engine dumps and off-site copies (`#188`) are not done yet, and script schedules wait for a server-side script engine (`#204`).

### Send Mail through SMTP (`#133`)

The **Send Mail** script step sends through an SMTP profile that a server administrator sets in **Server Tools > Send Mail (SMTP)**: the profile of the script's solution, or else the server-wide one **if a server administrator allowed that solution to use it** (`PUT /api/v1/server/mail-profiles/server-access`; no solution is allowed by default, so a newly created solution cannot send through the server's account). Profiles and allowances live in the control store (`mail_profiles`, `mail_server_profile_grants`); both are removed with the solution.

**A profile never holds its password.** It names an environment variable of the API server, which must start with `FILE4BASE_SMTP_` (`password_env`, e.g. `FILE4BASE_SMTP_PASSWORD`), so a profile cannot read any other server secret. No endpoint answers the password; a profile answers `password_available` (whether that variable is set). The password is never written to a log or to the audit log, and the audit log records how many messages were sent and the FileMaker error, never an address, a subject or a message.

Profile (`PUT` body and each item of `profiles`):

| Field | Meaning |
| --- | --- |
| `solution` | The database the profile is for; empty for the server-wide profile. |
| `host`, `port` | The SMTP server. |
| `security` | `starttls` (default: STARTTLS is required, the message is never sent in clear), `tls` (implicit TLS, port 465) or `none` — `none` with a user name only towards a loopback host. |
| `username`, `password_env` | The account, and the `FILE4BASE_SMTP_*` variable holding its password (PLAIN or LOGIN authentication). Both empty: no authentication. |
| `from_name`, `from_address` | The sender of every message. |
| `reply_to` | The reply-to address, unless the step sets one. |
| `max_per_hour` | Messages one account (database + user name) may send per hour, default `200`. |
| `password_available`, `updated_by`, `updated_at` | Answers only. |

#### `GET /api/v1/mail/status`

Any session. Whether the session's solution can send: `{smtp_configured, scope: "solution"|"server", from_name, from_address, max_per_hour, max_recipients, max_attachment, max_batch}`; `{smtp_configured: false}` without a profile.

#### `POST /api/v1/mail/send`

Any session. Sends through the session's solution profile (or the server's).

```json
{
  "from_name": "Sales",
  "from": "sales@example.com",
  "reply_to": "orders@example.com",
  "attachments": [{"name": "Invoice.pdf", "content_type": "application/pdf", "data": "<base64>"}],
  "messages": [{"to": "a@example.com; b@example.com", "cc": "", "bcc": "", "subject": "Invoice", "message": "Line 1\rLine 2"}]
}
```

- One request carries 1 to 100 `messages` (one e-mail per record: the client sends the records in batches) sharing the sender and the attachments; it weighs at most 32 MiB. One message has at most 50 recipients (To, CC and BCC), a subject and message of 1 MiB, attachments of 20 MiB.
- `from_name`, `from`, `reply_to` are the step's *via SMTP server* options. A `from` of the profile's domain is the sender; one of another domain is not put in `From` (the account could not send as it, and a script must not send as anyone) and becomes the reply-to address unless `reply_to` is set. The envelope sender is always the profile's address. BCC recipients get the message but appear in no header.
- A carriage return, a line feed or a NUL in an address, the sender name, the subject or an attachment name is refused (`400`): no header can be injected. A message's own line breaks (FileMaker's `¶`) become CRLF.
- The hourly quota is reserved, and a missing password detected, before the attachments are decoded; messages are streamed to the SMTP server, each attachment base64-encoded as it is written. Answers `200 {sent: n}`; `409` without a profile the solution may use; `400` for an invalid message (nothing is sent); `413` when too large; `429` with `Retry-After` past the hourly limit (nothing is sent); `502` when the SMTP server refuses, with `sent` (messages sent before) and `filemaker_error` — the FileMaker error of the step: `1501` (authentication failed, or the profile's password variable is not set — nothing is sent), `1502` (connection to the SMTP server failed), `1503` (TLS failed), `1504` (the server offers no STARTTLS though the profile requires it), `1505` (the server offers no supported authentication), `1506` (any other failure, e.g. a refused recipient).


---

## 16. Desktop Client Updates (`GET /api/v1/updates/desktop`)

Updating File4Base has two independent axes, and they are not interchangeable:

- the **container stack** (`file4base-api`, `file4base-web`, the database), updated on the host and covered by `/api/v1/server/containers/*` above — a server administrator's job, because it ends in `docker compose pull && docker compose up -d`;
- the **installed desktop client** (the natively compiled binary from `File4Base-macOS.dmg`, `File4Base-Windows-x64-Setup.exe` or `File4Base-Linux-x64.deb`), which no container pull ever replaces. The Web Client has no second axis: reloading the page *is* its update (`client/web/index.html` polls `version.json`).

This endpoint serves the second axis.

### `GET /api/v1/updates/desktop`

| Query parameter | Required | Meaning |
| --- | --- | --- |
| `platform` | yes | `macos`, `windows` or `linux`. A `GOOS`/`Platform.operatingSystem` spelling is accepted (`darwin`, `win32`, …). Anything else returns `400` with `{"error": "invalid_platform"}`. |
| `client_version` | no | The caller's installed version, which `update_available` is answered against. Omitted, the server's own version stands in. |

**No session required.** A client too old to sign in must still be able to find its own update, and every field mirrors the public GitHub release. Outbound lookups are cached for ten minutes (release metadata and asset list alike), so a fleet of clients polling at once costs one request upstream.

```json
{
  "platform": "macos",
  "client_version": "0.19.2",
  "server_version": "0.19.2",
  "latest_version": "0.20.0",
  "update_available": true,
  "asset_name": "File4Base-macOS.dmg",
  "download_url": "https://github.com/file4base/file4base-app/releases/download/v0.20.0/File4Base-macOS.dmg",
  "sha256": "8f5d1a1c…",
  "size_bytes": 41943040,
  "release_url": "https://github.com/file4base/file4base-app/releases/tag/v0.20.0",
  "release_notes": "…",
  "checked_at": "2026-10-21T09:00:00Z"
}
```

`asset_name`, `download_url`, `sha256` and `size_bytes` appear only when an update is available **and** the release publishes an asset for that platform. The digest comes from the release's own `SHA256SUMS.txt` (generated by `.github/workflows/desktop_release.yml`). The client treats a missing or malformed digest as "not installable in-app" and sends the user to `release_url` instead of running an unverified installer, so a release without that manifest degrades to a manual download rather than to an unchecked one.

Per platform the native installer is preferred and the plain bundle is the fallback: `.dmg` → `.zip` (macOS), `Setup.exe` → `.zip` (Windows), `.deb` → `.tar.gz` (Linux).

### Who is offered the update

The client decides with `client_update_policy` in File Options (`GET`/`PUT /api/v1/solutions/options`), set in **Tools > Developer Utilities...** next to the Kiosk Mode keys:

| Value | Behaviour |
| --- | --- |
| `prompt` (default) | Any signed-in account is offered the update. |
| `admin-only` | Only accounts that can administer the solution are. |
| `off` | Never check. For fleets rolled out by device management. |

**Kiosk Mode overrides all three.** A session in Kiosk lockout is never offered an update: it has no menu bar, no status badges and no developer shortcuts, so it must not be handed a download it cannot authorize either. Those deployments update when an administrator signs in, or through device management.

---

## 17. Transfers Between Solutions (`#96`)

A **transfer definition** is a named, persisted record transfer between two solutions: a source table (optionally narrowed to a found set), a destination table, explicit field mappings, stable match keys, an add/update mode, an unmatched-record policy, a rejected-row policy and a date interpretation.

Definitions are stored in `sys_transfers`, exported in the solution bundle (`transfers`) and listed in the Database Design Report, like any other design object. They are served at `/api/v1/transfers`. Reading one is allowed for any authenticated session, because running a transfer is an operation on records; creating, updating and deleting one requires the `owner` or `admin` role and an unlocked design.

### A transfer never holds a credential

A definition records *what moves where*. It holds no connection string, no account and no password. Who may run it is decided at run time, and a transfer is only ever carried out on authority the caller has actually been given:

- the session the request is made with authorizes **its own** solution — the invariant that a session reaches exactly the database it signed in to is unchanged;
- the other end, when it is another solution, is authorized by **`peer_token`**: a session token obtained by signing in to that solution. A token for any third solution is refused, whatever role it holds there;
- the source account must hold the `bulk_export` privilege and be able to read the source table; the destination account must hold `bulk_import` and have read-write access to the destination table;
- the source is read as the source account: a calculation that reads a related table, and a Container result that refers to a file in one, give nothing of a table that account may not read, as through the data API (an `owner` or `admin` reads every table);
- the peer account must still be in the state its session was opened with, the same check every authenticated request makes, so a revoked or demoted account cannot write through a transfer.

Both ends being the same solution needs no `peer_token`, and offering one is refused as a mistake.

### Where a transfer runs

Execution is **server-side**, through the endpoint below, and it is available to **any API caller holding a session for each end**. The desktop and Web Client reach it from the `Import Records` / `Export Records` script steps (see `docs/specs/script_workspace_spec.md`). A transfer can also run **unattended on a schedule**, run by the server itself as accounts an administrator of each solution designated — see § 19 (`#108`). Scripts are not run on the server: a schedule runs a transfer definition, never a script.

### `GET /api/v1/transfers`
Lists the solution's transfer definitions, by name.

#### Response `200 OK`
```json
[
  {
    "id": "0f1c…",
    "name": "Send answers",
    "source": { "table": "answers" },
    "destination": { "database": "results_db", "table": "project_answers" },
    "found_set": [
      { "criteria": [ { "field_name": "status", "operator": "=", "value": "ready" } ] }
    ],
    "sort": [ { "field": "answer_code" } ],
    "mappings": [
      { "source_field": "answer_code", "destination_field": "code" },
      { "source_field": "respondent",  "destination_field": "respondent" },
      { "source_field": "score_text",  "destination_field": "score" }
    ],
    "match_fields": ["code"],
    "mode": "update_matching",
    "on_unmatched": "add",
    "on_rejected": "abort",
    "date_order": "iso",
    "created_by": "a1b2…",
    "created_at": "2026-11-10T08:00:00Z",
    "updated_at": "2026-11-10T08:00:00Z"
  }
]
```

An **empty `database`** on either end means *the solution holding the definition*, so a definition carried in a solution bundle keeps working in the copy it is restored into.

| Field | Values | Meaning |
| --- | --- | --- |
| `mode` | `update_matching` (default), `add`, `replace_found_set` | `update_matching` finds the destination record whose match fields hold the same values and updates it; this is the mode that makes a transfer replayable. `add` makes every source record a new record, every run. `replace_found_set` is FileMaker's *Replace field contents in found set, in order* (`#191`): the n-th source record is written into the n-th record of the destination found set (the run must name it: without `destination_found_set` the run is refused with `422`, never widened to the whole table), and the source records left once it runs out are added under `on_unmatched: "add"` or passed over under `skip`. It matches on nothing, so `match_fields` is refused. |
| `match_fields` | destination field names | The stable business keys. Required by `update_matching`, refused by `add`. Every one of them must be mapped, so the source always supplies the key it is matched on. |
| `on_unmatched` | `add` (default), `skip` | What happens to a source record that matches no destination record. Consulted by `update_matching` only. |
| `on_rejected` | `abort` (default), `skip` | What happens to a source value the destination field cannot hold or its validation refuses, and to a record the destination's validation skips. See the transaction contract below. |
| `date_order` | `iso` (default), `dmy`, `mdy` | How a date written `03/04/2011` is to be read. There is no way to tell from the value, so the definition says. |
| `perform_auto_enter` | `false` (default), `true` | Whether the destination's auto-enter options run on the records written, as the import option of the same name does. |
| `auto_enter_fields` | destination field names | With `perform_auto_enter`, only these fields' auto-enter options run, as FileMaker's per-field choice in the import field mapping does. Absent (`null`) means every field's; an empty list means no field's, and is stored as such. Refused without `perform_auto_enter`. |
| `match_by_name` | `false` (default), `true` | FileMaker's *matching names* import order (`#191`): at every run, each mapped destination field is paired with the source field of the **same name, whatever its case** (FileMaker field names are unique within a table regardless of case), not with the mapping's `source_field`, which records what the names paired when the transfer was saved. Only the mapped destination fields are written. One no source field is named as is left out of that run and listed in the report's `unpaired`; a match field so left, two source fields a case apart, or no pair at all refuses the run. |

A **stored calculation** can be a match field of `update_matching`, as FileMaker matches on one *for matching only*: its value finds the record, compared by the calculation's result type, and is never written, as the formula owns it, nor listed in the report's `fields`; a record added for a row that matches nothing gets the formula's value. An unstored calculation has no stored value to find a record by and is refused as a match field, and a calculation is never written by any mode.

### `POST /api/v1/transfers`
Creates a definition. Requires `owner`/`admin` and an unlocked design. The body is the object above without `id`, `created_by`, `created_at` and `updated_at`.

A definition is checked for **structure** when it is saved: a name, both tables, at least one mapping, no two source fields sent to one destination field, every match field mapped, and known values for the four policy fields. Responses: `201 Created`; `409 Conflict` when the name is taken (names are unique per solution, because a script step resolves a transfer by name); `422 Unprocessable Content` (`Invalid Transfer`).

The **mapped fields are not** checked when the definition is saved: one end is usually another solution's database, which this server may not be able to reach at that moment, and a definition that could only be saved while the far solution was online would be useless. They are resolved when the transfer runs, against both databases — see below.

### `GET /api/v1/transfers/{idOrName}`
Reads one definition. The path segment is the definition's `id` **or** its `name` (percent-encoded), because a script step names the transfer it runs and a name survives a bundle being restored with fresh ids. `404 Not Found` when neither matches.

### `PUT /api/v1/transfers/{idOrName}`
Replaces a definition. The owner account and the creation time are kept. Requires `owner`/`admin` and an unlocked design.

### `DELETE /api/v1/transfers/{idOrName}`
Removes a definition. `204 No Content`. Requires `owner`/`admin` and an unlocked design.

### `POST /api/v1/transfers/{idOrName}/run`
Runs one definition.

#### Request Body
```json
{ "peer_token": "eyJ…" }
```

`peer_token` is required when the two ends are different solutions and refused when they are the same one. The body may be omitted entirely for a transfer inside one solution.

Two optional fields serve the `Import Records` script step (`#191`):

| Field | Meaning |
| --- | --- |
| `destination_found_set` | Destination record ids, in order: the found set of the window the step runs in. `update_matching` then updates every matching record it holds and only those, in that order, each counted in `updated`, as FileMaker does; `replace_found_set` writes into it in that order. The found set is locked for the run; a record deleted before it keeps its place, and its source row is skipped. Ignored by `add`. |
| `return_record_ids` | Answer `record_ids`, the destination records added or updated, so the window can show them as its found set afterwards. |

The destination is written as the account of the session that reaches it, so an auto-enter of the account name enters that account.

#### Response `200 OK` — the destination was written
```json
{
  "transfer": "Send answers",
  "source_database": "dispatch_db",
  "source_table": "answers",
  "destination_database": "results_db",
  "destination_table": "project_answers",
  "mode": "update_matching",
  "on_unmatched": "add",
  "on_rejected": "skip",
  "rows": 3,
  "added": 3,
  "updated": 0,
  "skipped": 0,
  "skipped_errors": 0,
  "fields_skipped": 1,
  "rejected": [
    {
      "row": 3,
      "source_field": "score_text",
      "destination_field": "score",
      "value": "non renseigné",
      "reason": "score is not a number",
      "rule": "type",
      "record_skipped": false
    }
  ],
  "committed": true,
  "fields": ["code", "respondent", "score"]
}
```

| Count | Meaning |
| --- | --- |
| `rows` | How many records the source found set held. |
| `added` | Records created in the destination. |
| `updated` | Destination records a match key found and updated. |
| `skipped` | Records passed over for want of a match, under `on_unmatched: "skip"`. |
| `skipped_errors` | Records the destination's validation skipped (FileMaker's *records skipped due to errors*). |
| `fields_skipped` | Values left out of the records written (FileMaker's *fields skipped due to errors*). |
| `rejected` | Each record skipped and value left out, with its 1-based position in the source found set, the two fields, the value, the reason, the `rule` (`type` for a value the field's type cannot hold, otherwise the validation rule, as the import's `problems`) and `record_skipped`. |
| `committed` | Whether the destination transaction was committed. |
| `unpaired` | For a `match_by_name` transfer, the destination fields no source field was named as on this run, left out of it. Absent otherwise. |

#### Response `422 Unprocessable Content` — nothing was written

The body is **the same report object**, with `committed: false` and an added `error` string, because that report is exactly what the caller needs in order to act. A caller parses one shape for both outcomes and reads `committed`; the status says the same thing more briefly.

```json
{
  "transfer": "Send answers",
  "rows": 3,
  "added": 0,
  "updated": 0,
  "skipped": 0,
  "rejected": [
    { "row": 3, "source_field": "score_text", "destination_field": "score", "value": "non renseigné", "reason": "score is not a number", "rule": "type", "record_skipped": false }
  ],
  "committed": false,
  "error": "transfer refused: rows the destination cannot hold: 0 record(s) and 1 value(s) were rejected of 3 rows and this transfer aborts on a rejected row, so the destination was left unchanged"
}
```

Other responses are RFC 9457 problem documents, not reports: `400 Bad Request` (no `peer_token` when one is needed, or one offered when it is not), `403 Forbidden` (the peer token is not a session of that solution, the peer account no longer holds the state it signed in with, a missing privilege or table access, or this session is signed in to neither end), `404 Not Found` (no such definition), `503 Service Unavailable` (a solution is not reachable).

### The transaction and retry contract

One transfer writes **one destination table, inside one transaction**. A transfer of parents and children is two definitions run in order, and each commits on its own.

- **A mapping or table that cannot be resolved blocks the run** before a single record moves: a field neither table has, or a destination table that is not in the far solution's catalog, answers `422` with `committed: false` and nothing written. An unresolved target is never guessed at and never partially applied.
- **`on_rejected: "abort"` (the default) refuses the whole transfer** on any rejection: a value the destination field cannot hold or its validation refuses, or a record the validation skips. Every one is reported, the destination is left exactly as it was, and the run can be replayed once the source is corrected. It is the all-or-nothing option, the import's `abort_on_error`.
- **`on_rejected: "skip"` imports as FileMaker does (`#231`)**, the import's default: a value the destination field cannot hold, or that breaks strict data type, range, maximum length, unique or existing value, is left out of its record, which is written without it (a new record's field stays empty, or the record is not written when the column is not nullable; an updated record's keeps what it held); a record failing *not empty* or a validation by calculation is not written. The rest commits in that one transaction, and every rejection is reported. A transfer created for a migrated FileMaker *Import Records* step uses `skip`.
- **A row the destination refuses for another reason** — a database constraint — rolls the transaction back as it does for a manual import, and the run answers `422` with `committed: false`.
- **Retrying is replaying.** A refused run wrote nothing, so the same request can simply be sent again. A *committed* run can be sent again too: with `mode: "update_matching"` and stable match keys, a replay updates the same records instead of duplicating them, so a transfer of parents and then children neither duplicates a parent nor orphans a child. `mode: "add"` is deliberately not replayable — it is for an append-only destination — and the capability parity matrix says so.

Values cross through the same conversion a manual import runs (`data.CoerceImportValue`), so a number keeps its exact decimal, text keeps its spaces and its accents, a date is read in the definition's `date_order`, and a container crosses as the same bytes.

### FileMaker Import Records steps (`#191`)

A FileMaker *Import Records* step that imports from another FileMaker file saves its source fields **by position only** and never names the source table. A migrated step of that kind is kept **disabled**, with `awaiting_transfer: true` in its parameters, until a transfer is created for it. These endpoints, used by the migration review, list those steps, infer their source table and create the transfer once a developer confirms it. All three require `owner`/`admin`; confirming also requires an unlocked design.

#### `GET /api/v1/transfers/import-steps`
```json
{ "steps": [ {
  "step_id": "…", "script_id": "…", "script_name": "Pull ledger", "step_index": 2,
  "source_file": "Ledger", "target_table": "orders", "method": "update", "add_remaining": true,
  "auto_enter_fields": ["stamp"],
  "mappings": [ { "position": 1, "target_field": "code", "match": true }, { "position": 2, "target_field": "total" } ],
  "suggested_database": "ledger", "suggested_by": "database_name", "enabled_in_filemaker": true
} ] }
```
`method` is `add`, `update` or `replace`. `auto_enter_fields` is `["*"]` when FileMaker performs every field's auto-enter options. `suggested_by` says why a solution is suggested: `this_file` (the step imports from its own file), `file_reference` or `database_name`. A step whose file path is computed as the script runs has no `source_file` and no suggestion. `problem` says why a step cannot get a transfer as saved: every field it imports into or matches on was deleted from the target table in FileMaker, or the table was (FileMaker then imports nothing either), a field it imports or matches on was saved without its source position, it matches on no field, or it splits repeating values into separate records. `match_by_name` is set for a step whose fields FileMaker pairs by matching names. A step saved without its target table occurrence imports into the table of the current layout: when a `Go to Layout` to a layout it names comes before it in the script, with no branch, loop, pause, window, `Perform Script` or unrecognised step between them, the migration takes that layout's table as the target, found by the layout's FileMaker id (two layouts can share a name), and sets `target_from_layout`. A layout the migration dropped, saved without its table occurrence, of another file's table, or running a script as it is entered or a record loaded (`OnLayoutEnter`, `OnRecordLoad`, `OnModeEnter`) fixes no target. `enabled_in_filemaker` says whether confirming its transfer enables the step. A step migrated before `#191` (enabled, naming no transfer) is listed too.

#### `POST /api/v1/transfers/import-steps/infer`
```json
{ "source_database": "ledger", "peer_token": "eyJ…", "step_ids": ["…"] }
```
An empty `source_database` is this solution; another one needs a session token of it, as a run does, and only the tables that account may export from are considered. A step's source positions are the source table's fields **in creation order**, which a migrated field keeps as its FileMaker id. A migrated field deleted since keeps its position (`sys_deleted_source_fields` records its FileMaker id), so the positions after it do not shift; a step reading that position fits no table. A table **fits** when it has at least as many fields as the highest position and the type at every imported or match position is the type of the field it goes into (a calculation counts as its result type). FileMaker itself imports a value into a field of another type without converting it (text kept in a number field is flagged as not valid), and imports container data only into a container field: a table is **possible** (`possible`) when it has a live field at every position and no container data meets a field that is not a container, or the other way round. The answer per step is:

- `high`: of the tables that fit, exactly one has field names agreeing with the step's at half of the positions or more (names can single out one of several tables that fit by type; `reason` then says how many others fit by type alone);
- `medium`: exactly one table fits, and the names do not confirm it;
- `low`: no table fits, and exactly one is possible; `reason` lists the pairs whose types differ ("2 amount (TEXT) → total (NUMBER)"). The transfer converts such values, passing over and reporting a record whose value does not convert. A low inference is never confirmed in bulk;
- no `table`: none is possible, several fit and names do not single one out, or several are possible and none fits; `reason` says which, and `candidates` lists every table with its counts (`fields`, `positions`, `types_matched`, `names_matched`, `fits`, `possible`) for a developer to pick from, with `deleted_positions` and `pairs`: per position the step reads, `{ "position": 2, "source_field": "amount", "target_field": "total", "match": false }`, with `deleted` or `missing` when the table has no live field there, `source_type` and `target_type` when the two types differ, and `incompatible` for container data and a field that is not a container. The review shows the pairing of the picked table.

A step matching names (`by_name: true` in the answer) is weighed by name, not position: a table is possible when it has a field named as each target field, whatever the case, with the container rule above; the only possible table is `high` when every pair has the same type, `low` otherwise, and the pairs carry no `position`. The pairing is the one the transfer's run makes: the target field's current name, against every field of the source table, whether it came from FileMaker or not; two source fields a case apart pair neither. A table naming only some of them is left for a developer to pick; its transfer leaves the others out at each run, as FileMaker does. A target field that no longer resolves (deleted or renamed since the migration) leaves the step uninferred, and `reason` names it.

When the source account may not export from some tables, they are left out of `tables` and `candidates`, `tables_hidden` counts them and `reason` says so: uniqueness is then among the visible tables only, and the review leaves such a step out of its bulk confirmation.

When the source is this solution, the step's target table is not offered as its own source. Nothing is written.

#### `POST /api/v1/transfers/import-steps/confirm`
```json
{ "items": [ { "step_id": "…", "source_database": "ledger", "source_table": "entries" } ],
  "peer_tokens": { "ledger": "eyJ…" } }
```
Every source solution, and its session, is checked before anything is created; a refusal there creates nothing. Then, for each item, in one transaction of its own (the step locked, so two confirmations cannot both create one): the transfer is planned from the step (Add → `add`; Update → `update_matching` on the step's match fields; Replace → `replace_found_set`; *add remaining* → `on_unmatched: "add"`; `on_rejected: "skip"`; the step's auto-enter choice), created under a unique name, named in the step, and the step is enabled again **if FileMaker had it enabled**. A source table that lacks a position the step reads, an update step with no match field, an import into a calculation, or a match on an unstored calculation is refused: File4Base never invents a match field. A step matching names gets `match_by_name: true`, each mapping's `source_field` being the field its name pairs with now; a table where no field is named as any target field, none as a match field of an update, or two a case apart is refused, as the transfer could never run against it.

A request with more than one item is a **bulk confirmation**, held on the server to the rule the review shows: each step is inferred again, and only a step inferred with `high` or `medium` confidence over every table, from the table named, without a `problem` and with its target saved in FileMaker (not `target_from_layout`), is created. Any other item answers an `error` ending "confirm the step on its own, with its source table picked", and is created by a request naming it alone. The answer is `{"steps": [{"step_id": "…", "transfer": "Import orders from ledger.entries (Pull ledger, step 2)"}]}`, with `error` instead of `transfer` for a step that could not be created; the others are unaffected.

---

## 18. File References (`#107`)

A **file reference** maps a name to another solution: it is what a `Perform Script` step names when it calls a script of another solution, and what the assisted migration creates for every external FileMaker file a converted `Perform Script` step calls. References are stored in `sys_file_references`, exported in the solution bundle (`file_references`) and listed in the Database Design Report.

A reference holds **no credentials**: a script performed through it runs on a session the user opened in that solution. The mapping is explicit — a reference with no `database` is **unmapped**, which is how the migration creates one, and a step that uses it stops.

Reading and resolving references is allowed for any authenticated session, because running a script needs it; creating, updating and deleting one requires the `owner` or `admin` role and an unlocked design. Every `{idOrName}` accepts the reference's `id` or its `name` (percent-encoded, case-insensitive).

### `GET /api/v1/file-references`
Lists the references, by name.

#### Response `200 OK`
```json
[
  { "id": "7c1e…", "name": "Results", "database": "results_db", "created_at": "…", "updated_at": "…" },
  { "id": "9a04…", "name": "Archive", "database": "", "created_at": "…", "updated_at": "…" }
]
```

### `POST /api/v1/file-references`
Creates a reference. Body: `{ "name": "Results", "database": "results_db", "paths": ["fmnet:/host/Results.fmp12"] }`; `database` may be empty, `paths` (the FileMaker paths of a migrated data source) is optional. `201 Created`; `409 Conflict` when the name is taken (a step resolves by name, so names are unique); `422 Unprocessable Content` when the name is empty or `database` is not a solution database name.

### `GET /api/v1/file-references/{idOrName}`
Reads one reference. `404 Not Found` when there is none.

### `GET /api/v1/file-references/{idOrName}/resolve`
Answers where a `Perform Script` step that names the reference goes, and from where.

#### Response `200 OK`
```json
{ "name": "Results", "database": "results_db", "calling_database": "dispatch_db", "local": false }
```

`calling_database` is the solution this session is signed in to — the one whose script is reaching out. `local` is `true` when the reference names that very solution, in which case the step is an ordinary `Perform Script`.

`404 Not Found` when there is no such reference, and **`409 Conflict` when the reference is unmapped**: the reference exists and is refused because of its state. The client stops the script on either, and never falls back to a script of the calling solution.

### `PUT /api/v1/file-references/{idOrName}`
Renames a reference or maps it to another solution. Body as for `POST`.

### `DELETE /api/v1/file-references/{idOrName}`
Removes a reference. `204 No Content`; `409 File Reference In Use` while table occurrences go through it.

### External table occurrences

An occurrence of a table of another solution goes through a file reference and names the table there (`external`, § 2). The migration creates them **unbound**: the reference unmapped, the table empty when the document does not name it. Binding and verifying read the other solution's catalog — never a record — with a session of that solution, passed as `peer_token` (an `owner` or `admin` session there, as for transfers, § 17): a reference holds no credentials. Without it, `400 Peer Token Required`; a token of another solution, or of a `user`, `403`.

### `POST /api/v1/file-references/{idOrName}/bind`
*Requires `admin` or `owner` role and an unlocked design.* Maps the reference to `database` (or keeps the solution it is mapped to) and resolves the table of every occurrence through it: the table `tables` names for it (by occurrence name, case-insensitive), else the one table of that solution holding every field used through the occurrence, preferring one named like the occurrence. When none or several qualify the occurrence stays unbound and its `candidates` are listed: a table is never guessed. Everything is checked before anything is written: a `tables` key that is not an occurrence through this reference, or a table that does not exist in that solution, answers `422 Unprocessable Content` and leaves the reference and its occurrences as they were; otherwise the mapping and the tables are saved together.
```json
{ "database": "customers_db", "peer_token": "…", "tables": { "Order Customers": "customers" } }
```

#### Response `200 OK`
```json
{
  "file_reference_id": "7c1e…", "file_reference": "Customers", "database": "customers_db",
  "occurrences": [
    { "id": "…", "name": "Order Customers", "table": "customers", "status": "bound", "fields": ["code", "full_name"] },
    { "id": "…", "name": "Invoice Customers", "table": "", "status": "unbound", "fields": ["code"],
      "candidates": ["customers", "customers_archive"], "problems": ["the table of \"Invoice Customers\" in customers_db is not known: choose one of the candidates"] }
  ]
}
```
`status` is `unbound` (unmapped, or the table is not known), `bound` (the table and every field used through the occurrence exist there, and each match field has the type of its local counterpart) or `mismatch` (with `problems`).

A field the migrated document names **by FileMaker id only** is listed in `fields` as its marker `#<id>` (FileMaker writes an empty name when the other file was not reachable as it saved the design). It is found in the other solution's table by the `source_field_id` its migration kept on each column, so a candidate table must have every marker's id; once bound, `resolved` gives the field each marker was found as:
```json
{ "id": "…", "name": "Order Customers", "table": "customers", "status": "bound",
  "fields": ["#1", "#3"], "resolved": { "#1": "code", "#3": "full_name" } }
```
A table without one of the ids is a `mismatch` naming the id, and so is a table where several fields have it (an ambiguity, naming them all: none is picked). The stored marker is kept: the next bind resolves it again. A marker is written only for a field the document names by id alone; a FileMaker field actually named `#4` is a name like any other.

### `POST /api/v1/file-references/{idOrName}/verify`
*Requires `admin` or `owner` role* (`403 Forbidden` otherwise: the report names layouts and fields of both solutions). The same report, without writing anything. Body `{ "peer_token": "…" }`; an unmapped reference needs none (every occurrence is `unbound`).

### Reading records of another solution

A solution reads the records of another solution's table **as the account its session holds there**, with that account's privileges in that solution, never with its own. The sign-in links the solutions it reads with the same credentials, and `POST /api/v1/auth/link` signs in to one that it could not (§ 7); the session and the ones linked to it are a **session group**, signed out together. A linked session whose account changed since (disabled, password or role changed) is signed out of the group, and the next read says `not_signed_in`.

Through an external occurrence:
- **related fields and portals** (`GET /api/v1/data/{table}/{id}/related`, `POST /api/v1/data/{table}/related`) read the other solution's records, the match values being read in this one; every criterion of the relationship applies, as for a local one;
- a **value list** of one of its fields offers that solution's values;
- a **layout** on it browses its records with the routes below;
- an **unstored calculation** reads its fields like those of any related table (`Occurrence::Field`, `Count`, `Sum`, `List`…), the other solution's own unstored calculations being computed there; the field is empty when that solution cannot be read, and `<No Access>` (in `POST /evaluate`) when the account there may not read the table, and the record is read all the same;
- a **find** on one of its fields as a related field finds the records of this solution related to the records it matches there (§ Criteria on a related field).

What cannot be read answers `424 external_unavailable` (§ Errors) with the reason. A find through a relationship from one of its records is not done yet: `424` with `reason: "missing"`.

### Writing records of another solution

Writes are made in that solution, by its data service, as the account the session holds there: with that solution's validation, auto-enter values, stored calculations and the account's record privileges.
- a **layout** or **portal row** on an external occurrence creates, edits and deletes with the routes below;
- **creating a related record** through a relationship into one (`POST /api/v1/data/{table}/{id}/related`) reads the match values here and creates the record there with them (every criterion `=`);
- a **cascading delete** reaching one is planned over every solution first, then deleted one solution, and one transaction, at a time (`DELETE /api/v1/data/{table}/{id}`).

A write the account may not make answers `403` (§ Errors); one into a solution it may not read, or is not signed in to, `424`. The clients of the other solution are told of the change through the realtime channel, as for a write made there.

### `/api/v1/occurrences/{occurrence}/records`

The records of a table occurrence, by id or name: those of a table of this solution as `/api/v1/data/{table}` gives them, those of another solution's table read there. The routes mirror the data API:

| Method and path | As | Another solution's table |
|---|---|---|
| `GET /`, `POST /find`, `POST /summary`, `GET /{id}` | `GET /api/v1/data/{table}`, `/find`, `/summary`, `/{id}` | Read as the group's account there. A find on a related field: `424`. |
| `POST /`, `PUT /{id}`, `PATCH /{id}`, `DELETE /{id}`, `POST /{id}/related` | the same writes (`PATCH` is `PUT`: both change only the fields sent) | Written there as the group's account, with its privileges (above). |
| `GET /{id}/related`, `POST /related` | the related reads | Follow this solution's relationships from that record. |
| `POST /{id}/duplicate`, `GET /serials/{field}`, `PUT /serials/{field}`, `POST /relookup` | the auto-enter routes (§ 4) | Run there as the group's account: the copy gets that solution's serial numbers and stamps. |
| `POST /evaluate` | `POST /api/v1/data/{table}/evaluate`, seen from the occurrence | The rows of a portal on a layout of this solution, given as the `context`: read there as the group's account, the formula evaluated here, the layout's record read as the caller. Without a `context`: `422`. |

An unknown occurrence answers `404 Table Occurrence Not Found`.

### `GET /api/v1/occurrences/{occurrence}/table`
The occurrence's table, with its fields, as `GET /api/v1/schemas/tables` gives one, read from the solution the table is in: what a client lays out and formats another solution's records with. `privileges` says what the session may do with its records: for another solution's table, what the account held there may do, which is what a client enables its record commands by.
```json
{ "id": "…", "name": "customers", "display_name": "Customers", "columns": [ … ],
  "privileges": { "read": true, "create": false, "edit": true, "delete": false } }
``` `424` as above, with `reason: "schema_mismatch"` when the other solution no longer has the table; `404 Table Not Found` for an occurrence of this solution whose table is gone.

### Restoring a solution bundle

References are matched by name. A reference the destination already has **keeps the solution it is mapped to**: restoring a bundle never repoints a script at a different solution.

---

## 19. Transfer Schedules (`#108`)

A **transfer schedule** runs a transfer definition (§ 17) on a cron schedule, with nobody signed in. Schedules are stored in `sys_transfer_schedules` of the solution that holds the transfer, with the history of their runs in `sys_transfer_schedule_runs` (the 50 most recent per schedule). They are run by the File4Base server process itself.

Everything about a schedule is an administrator's: every route below requires the `owner` or `admin` role, and creating, changing or deleting one also requires an unlocked design.

### Whose authority an unattended run uses

There is no session to vouch for a scheduled run, and a transfer definition holds no credentials. So a schedule **names an account in each solution to run as** — `source_account` in the source solution, `destination_account` in the destination — and **stores no password and no token**.

- **When it is created**, everything is proven: the creator is an administrator of the solution holding the schedule; for a far end in another solution, a `peer_token` from an **owner or administrator of that solution** vouches for the account named there (a plain user of it cannot); and both accounts are checked at once — they exist, are active, hold `bulk_export` (source) or `bulk_import` (destination), and reach their table (read access for the source, read-write for the destination). A schedule that could never run is refused, not stored.
- **On every run**, the same checks are made again. An account that has been disabled, deleted, demoted, lost the privilege or the table access refuses the run, which is recorded as `refused` with nothing read or written.
- **The two solutions are pinned.** The schedule keeps the solutions both ends resolved to when it was authorized. If the transfer definition is later changed to read from or write to another solution, the schedule refuses to run rather than carry its authorization over to a solution nobody authorized it for; create it again to authorize the new one.
- A schedule lives in **one of its transfer's own solutions**. A transfer between two other solutions cannot be scheduled here.

Multi-factor authentication does not apply to a scheduled run: the run signs in to nothing. Its authority is the administrators' who designated the accounts, re-checked on every run.

### When it runs

`cron` is a five-field expression in **UTC** — minute, hour, day of month, month, day of week — with `*`, lists (`1,15`), ranges (`1-5`) and steps (`*/15`). Names, a seconds field, `L`, `W` and `#` are not read and are refused when the schedule is saved. When both day fields are restricted, a day matches if either does.

The server looks for due schedules about every 20 seconds. Each due occurrence is **claimed** in the catalog before it runs, so several server processes over the same databases never run the same occurrence twice, and a schedule whose previous run is still going is not started again. A process can be told not to run schedules at all with `FILE4BASE_TRANSFER_SCHEDULER=false`. On shutdown the server stops starting runs and lets the running ones finish within the shutdown deadline.

A run is recorded with one of three statuses:

| Status | Meaning |
|---|---|
| `committed` | The destination transaction was committed. The run carries the transfer's report. |
| `refused` | An account no longer held the authority its end needs, or the transfer now points at a solution the schedule was not authorized for. Nothing was read or written. |
| `failed` | The transfer ran and was refused by its own rules — a rejected row under `on_rejected: "abort"`, an unresolved field, a row the destination would not store. The destination is as it was. The run carries the report, with the rejected rows. |

### `GET /api/v1/transfer-schedules`
Lists the solution's schedules, by name.

```json
[
  {
    "id": "5d2b…",
    "name": "Nightly surveys",
    "transfer_id": "0f1c…",
    "transfer_name": "Send surveys",
    "cron": "0 2 * * *",
    "enabled": true,
    "source_account": "sender",
    "destination_account": "receiver",
    "source_database": "dispatch_db",
    "destination_database": "results_db",
    "created_by": "a1b2…",
    "created_at": "2026-11-10T21:30:00Z",
    "updated_at": "2026-11-10T21:30:00Z",
    "next_run_at": "2026-11-11T02:00:00Z",
    "last_run_at": "2026-11-10T21:31:04Z",
    "last_status": "committed"
  }
]
```

`next_run_at` is absent while the schedule is disabled. `last_error` is present when the last run was `refused` or `failed`.

### `POST /api/v1/transfer-schedules`
Creates a schedule.

```json
{
  "name": "Nightly surveys",
  "transfer": "Send surveys",
  "cron": "0 2 * * *",
  "enabled": true,
  "source_account": "sender",
  "destination_account": "receiver",
  "peer_token": "eyJ…"
}
```

`transfer` is the definition's id or name. `peer_token` is required when the transfer's other end is another solution, and must be a session of an owner or administrator of it; it is used to authorize the schedule and is **never stored**. Responses: `201 Created`; `400 Bad Request` (no `peer_token` when one is needed, or one when it is not); `403 Forbidden` (the peer session is not an administrator of that solution, an account does not exist or cannot do its end's work, or the transfer does not involve this solution); `404 Not Found` (no such transfer); `409 Conflict` (the name is taken); `422 Unprocessable Content` (no name, no accounts, a cron expression that is not read).

### `GET /api/v1/transfer-schedules/{id}`
Reads one schedule.

### `PUT /api/v1/transfer-schedules/{id}`
Changes `name`, `cron` or `enabled` — all optional. The next run is worked out again from now. The transfer and the run-as accounts **cannot** be changed: they are what was authorized, so changing them is creating a different schedule.

### `DELETE /api/v1/transfer-schedules/{id}`
Deletes a schedule and its history. `204 No Content`. Deleting the transfer definition deletes its schedules too.

### `POST /api/v1/transfer-schedules/{id}/run`
Runs a schedule now, exactly as the scheduler would: as its accounts, re-checked, and recorded in its history with `"trigger": "manual"`. It needs no `peer_token` — the schedule's authorization is what runs it.

`200 OK` when the destination was written, `422 Unprocessable Content` when it was not; the body is the recorded run either way. `409 Conflict` when the schedule is already running.

```json
{
  "id": "e81a…",
  "schedule_id": "5d2b…",
  "trigger": "manual",
  "started_at": "2026-11-10T21:31:04.118000Z",
  "finished_at": "2026-11-10T21:31:04.402000Z",
  "status": "committed",
  "report": { "transfer": "Send surveys", "rows": 2, "added": 2, "updated": 0, "skipped": 0, "rejected": [], "committed": true }
}
```

### `GET /api/v1/transfer-schedules/{id}/runs`
The schedule's recorded runs, newest first, in the shape above.

---

## 20. FileMaker Data API (`/fmi/data`, `#208`)

File4Base answers FileMaker clients at FileMaker Server's Data API paths, as FileMaker Server 26 does: same statuses, error codes and messages, key order and number spelling, as recorded by the conformance suite in `server/testdata/dataapi`. `v1`, `v2` and `vLatest` answer alike; any other version answers `400` with `{"response":{}}`, an unknown path Express's `404` page, and a known path with another method `405` (code `1704`). The API is off unless `FILE4BASE_DATA_API_DATABASES` lists the databases it serves, under the names FileMaker clients use.

Access is opt-in twice: the operator serves the database (`FILE4BASE_DATA_API_DATABASES`), and an owner grants the `fmrest` privilege either per role ([`/api/v1/security/privileges`](#get-apiv1securityprivileges)) or per FileMaker privilege set (`sys_privilege_sets`, `#213`, `#233`), FileMaker's *Access via FileMaker Data API* extended privilege. Owners always hold it, as `[Full Access]` holds every extended privilege; other accounts hold it only when granted on their privilege set or fallback role. An account without `fmrest` is refused at sign-in with `401`, code `9` (`Insufficient privileges`). It is checked again on every call, so once it is withdrawn, that set's or role's Data API tokens answer `401`, code `952`; Manage Security also ends those sessions at once. A FileMaker XML migration preserves each `<PrivilegeSetsCatalog>` privilege set, extended privilege, table record access, field access (`read_write`, `read_only`, `no_access`), layout access, value-list access, and script access directly; legacy exports without privilege sets fall back to per-role grants and report a review item when a role already held accounts. A solution file (`POST /api/v1/solutions/import`) restores privilege sets (`SolutionBundle.PrivilegeSets`), resolves name collisions by suffixing `<Name> (migrated)`, and restores per-role grants using the same guardrails. An account with two-step verification cannot sign in to the Data API, which cannot ask for the second factor; turning it on ends the account's Data API sessions at once, and a token whose account has it on is refused on its next call.

Phase P1 serves:

| Endpoint | Notes |
|---|---|
| `GET /fmi/data/{version}/productInfo` | No session. Name, then `buildDate` and `version` when configured, then the date and time formats. |
| `GET /fmi/data/{version}/databases` | No session; Basic credentials are allowed and ignored, any other `Authorization` answers `401` (code `960`). The served databases that exist. |
| `POST /fmi/data/{version}/databases/{database}/sessions` | Basic credentials of a local account of the database; the body is `{}` or `{"fmDataSource":[…]}`, checked but not used yet. `200` with the token in `response.token` and in `X-FM-Data-Access-Token`. The name matches in any case; the session is bound to the name as written. The sign-in throttle of `/api/v1` applies. |
| `DELETE /fmi/data/{version}/databases/{database}/sessions/{token}` | Revokes the session at once. |
| `GET /fmi/data/{version}/validateSession` | `Authorization: Bearer <token>`. Does not extend the session. |

Phase P3 adds the metadata endpoints, and Phase P4 adds record reads and container streaming. Each takes `Authorization: Bearer <token>` and makes the checks every call with a session makes, in FileMaker Server's order.

| Endpoint | Notes |
|---|---|
| `GET /fmi/data/{version}/databases/{database}/layouts` | The layout menu, in its order: `{"name","table"}` per layout (`table` is its table occurrence), `{"name":"-","table"}` per separator, `{"name","isFolder":true,"folderLayoutNames":[…]}` per folder. A layout the account has no access to (`none`) is left out; a folder is listed whatever it holds. Owners and admins see every layout. |
| `GET /fmi/data/{version}/databases/{database}/scripts` | The script menu: `{"name","isFolder":false}` per script and separator (`"-"`), `{"name","folderScriptNames":[…],"isFolder":true}` per folder. |
| `GET /fmi/data/{version}/databases/{database}/layouts/{layout}` | `fieldMetaData` (field objects outside portals), `portalMetaData` (row fields per portal keyed by object name or occurrence name), and `valueLists` (value lists referenced on the layout: custom lists, field-based lists, and related-only value lists when `?recordId=` is supplied, sorted with FileMaker UCA collation). Each entry: `name` (`Occurrence::Field` for a related field), `type`, `displayType`, `result`, `global`, `autoEnter`, `fourDigitYear`, `maxRepeat`, `maxCharacters`, `notEmpty`, `numeric`, `timeOfDay`, `valueList` when the control has one, `repetitionStart`, `repetitionEnd`. A `recordId` query parameter must name a record of the layout's table that the account may read, otherwise `500`, code `101`. |
| `GET /fmi/data/{version}/databases/{database}/layouts/{layout}/metadata` | The first Data API version's description: `metaData`, one entry per field outside the portals with `name`, `type`, `result`, `global` (`"true"`/`"false"`), `valueList`, `repetitions` and `id`; a repeating field is listed once per repetition shown, `Field(2)` with id `12_2`. |
| `GET /fmi/data/{version}/databases/{database}/layouts/{layout}/records` | Paginated record reads with `dataInfo`, `fieldData`, `portalData`, `portalDataInfo`, `recordId`, and `modId`. Supports `_offset`, `_limit`, `sort` (FileMaker UCA multi-level & value-list sorting across local, related, and unstored calculation fields), `portal` (JSON array), `_offset.<portal>`, `_limit.<portal>`, `layout.response`, and `dateformats` (`0`/`1`/`2`). Computes summary fields, outside-portal related fields (following relationship UCA sort), unstored/stored layout calculations (`skip_if_empty` when `alwaysEvaluate="False"`, sub-second timestamps, Time durations, scientific calculation numbers), and masks fields with `no_access` privilege as `"<No Access>"`. |
| `GET /fmi/data/{version}/databases/{database}/layouts/{layout}/records/{recordId}` | Single-record read by FileMaker `recordId`, supporting `portal`, `_offset.<portal>`, `_limit.<portal>`, `layout.response`, and `dateformats` (`0`/`1`/`2`). |
| `POST /fmi/data/{version}/databases/{database}/layouts/{layout}/records` | Creates a record (plus optional related fields, portal creates, `options.entrymode`/`options.prohibitmode`, and `script.prerequest`/`script.presort`/`script` hooks), enforcing record/field privileges (`200`/`201`/`102`) and validation (`500`–`511`, serial `modId`/`recordId` reservation). |
| `PATCH /fmi/data/{version}/databases/{database}/layouts/{layout}/records/{recordId}` | Edits a record, outside-portal related fields, `portalData`, and `deleteRelated` with optional `modId` optimistic concurrency (`306`) and in-flight record locking (`301`). |
| `DELETE /fmi/data/{version}/databases/{database}/layouts/{layout}/records/{recordId}` | Deletes a record with `script.prerequest`/`script.presort`/`script` hooks, privilege checks, and in-flight record locking (`301`). |
| `POST /fmi/data/{version}/databases/{database}/layouts/{layout}/records/{recordId}` | Duplicates a record with `script.prerequest`/`script.presort`/`script` hooks, privilege checks, and in-flight record locking (`301`). |
| `POST /fmi/data/{version}/databases/{database}/layouts/{layout}/_find` | Multi-request Find (OR + `"omit"`, FileMaker text/number/date/time/timestamp/repeating/related/unstored operators, `sort`, `offset`, `limit`, `portal`, `layout.response`, `dateformats`, `script` hooks), enforcing field `<No Access>` (`102`). |
| `PATCH /fmi/data/{version}/databases/{database}/globals` | Sets session-scoped global field values (`globalFields`), validating types and re-evaluating dependent unstored calculations for the active session until logout. |
| `POST /fmi/data/{version}/databases/{database}/layouts/{layout}/records/{recordId}/containers/{field}[/{repetition}]` | Multipart container upload (`upload` field, up to `MaxUploadBytes` = `512 MiB` by default), with `modId` check (`306`), global-container session storage, and per-record in-flight locking (`301` on concurrent write/delete/duplicate/upload). |
| `GET /fmi/data/{version}/databases/{database}/layouts/{layout}/script/{scriptName}` | Executes a FileMaker script (`script.param`, privilege-enforced `104` on missing script, `200`/`scriptError: "104"` on folder name, session `$$` variables, `scriptResult` / `scriptError`, supported FileMaker steps and design functions). |
| `GET /Streaming/MainDB/{token}.{ext}?RCType=EmbeddedRCFileProcessor` | HMAC-signed container streaming URL emitted inside `fieldData` / `portalData` for container fields and container-result calculations. Issues a `302` challenge with `X-FMS-Session-Key` and cookie validation on follow-up `GET` to stream the stored container bytes. |

A layout is named as written in its menu, in any case; an unknown layout, or one the account has no access to, answers `500`, code `105`. The description follows the layout's own definition (`docs/specs/layout_schema.json`): an object that says its portal (`portal`, `""` for none), as a migrated one does, is where it says; any other is in the first portal of its panel whose bounds hold it wholly, as the client draws it. Field options come from the field (`type`, `result` and the validation and auto-enter facts), and `id` from FileMaker's own field id when the field was migrated. Fields marked `no_access` in the active privilege set are excluded from layout metadata and returned as `"<No Access>"` in record reads ([#233](https://github.com/file4base/file4base-app/issues/233)).

A Data API session is a session kind of its own: it is never accepted by `/api/v1`, and an `/api/v1` session is never accepted here. It expires after `FILE4BASE_DATA_API_SESSION_TTL` without a call (`401`, code `952`), and is revoked as soon as its account is deleted, disabled, demoted or given another password. Script execution (`GET .../script/{scriptName}` and `script`/`script.prerequest`/`script.presort` hooks), session globals (`PATCH .../globals`), and per-record write/container-upload locking (`500`, code `301 Record is in use by another user`) are active across `v1`, `v2`, and `vLatest`. Server accounts and accounts with two-step verification cannot sign in yet (`401`, code `212`). Replies carry no CORS or trace headers, and the request log redacts the token of a sign-out path. The bundled Web Client's Nginx proxies `/fmi/data` to the API over its own TLS and keeps it out of its access log; FileMaker clients should use that HTTPS address rather than the API's plain port.

### FileMaker OData v4 (`/fmi/odata/v4`, `#208` phase P13)

When `FILE4BASE_DATA_API_DATABASES` lists exposed databases, File4Base also serves OData v4 at `/fmi/odata/v4/{database}` over HTTP Basic authentication for local database accounts granted the `fmodata` extended privilege (or `owner` role), enforcing `TableAccess`, `TableRights`, and field-level `no_access`/`view_only` restrictions:

| Endpoint | Notes |
|---|---|
| `GET /fmi/odata/v4/{database}` | Service document listing readable entity sets (`@odata.context`, `value`). |
| `GET /fmi/odata/v4/{database}/$metadata` | OData v4 EDMX XML schema for readable tables and non-`no_access` columns. |
| `GET /fmi/odata/v4/{database}/{entitySet}` | Collection read supporting `$select`, `$filter` (`eq`, `ne`, `gt`, `ge`, `lt`, `le`, `and`, `or`, `contains`, `startswith`, `endswith`), `$orderby`, `$top`, `$skip`, and `$count=true`. |
| `GET /fmi/odata/v4/{database}/{entitySet}/$count` | Matching entity count (`text/plain`). |
| `GET /fmi/odata/v4/{database}/{entitySet}({key})` | Single entity by row `id` or numeric `recordId`. |
| `POST /fmi/odata/v4/{database}/{entitySet}` | Create entity (`201 Created`). |
| `PATCH /fmi/odata/v4/{database}/{entitySet}({key})` | Update entity (`200 OK`). |
| `DELETE /fmi/odata/v4/{database}/{entitySet}({key})` | Delete entity (`204 No Content`). |
