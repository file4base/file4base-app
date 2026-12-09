# Server access model: accounts, roles, grants

Status: **design, for discussion** (refs #185, #189, #190, #200, #208). Nothing
here is implemented yet unless the text says so.

**Implementation status.** Phase A accounts, roles and grants, their API
(section 4) and server-account sign-in to a database (3.1) are implemented
(#211). Console sign-in (3.1) and the first run (6.2, step 2) are implemented,
with a first console at `/admin/` (#200, section 7). The legacy cutover
(section 5) is implemented: the first console sign-in of an
`administer_server` account retires `FILE4BASE_SUPER_OWNER`,
`FILE4BASE_ADMIN_DATABASE` and stored super-owners. It replaces the
`Role + AllDatabases + Databases[]` shape of the server accounts in #189/#190
before that shape is released (no released version lets a server account sign
in: #187 landed after 0.22.0).

Terms: a **server account** lives in the control store and can reach several
databases. A **database account** (file account) is a `sys_users` row of one
database, managed in its Manage Security as today. *Database* and *solution*
are the same thing here; the API uses the database name.

## 1. Principles

1. **The control store decides.** Every request of a server-account session is
   checked against the control store. The `sys_users` row that stands for a
   server account in a database (the *mirror row*) is an identity only. No code
   reads it for an access decision, and it holds no role or super-owner value
   of its own (section 2.6).
2. **Server accounts and database accounts are separate**, as Admin Console
   accounts and file accounts are in FileMaker Server. The server-account
   sign-in path applies only where the account reaches the database; anywhere
   else the name is a database account name like any other. A name used by both
   in the same database is never resolved silently: a visible warning when the
   account or grant is created and at FileMaker import, and `409` at sign-in.
3. **Structure now, effect only when enforced.** The grant structure and its
   read paths ship in the API now. A write that sets something the server does
   not enforce yet answers `501`, and `API_REFERENCE.md` marks the field
   "reserved, no effect yet". The API never accepts a restriction it does not
   apply.
4. **Deny by default.** A new account has no roles and no grants. A missing
   grant, a missing field and an unknown value all mean no access. A failed
   control-store read fails closed (`503`), never falls back to another path.
5. **Least privilege.** Server roles give no data access; data grants give no
   server administration. Delegated administrators can only hand out what they
   hold (section 2.2).

## 2. Data model

### 2.1 Server account

| Field | Notes |
|---|---|
| `id` | Random 128-bit id, created with the account, immutable, never reused. All references (grants, mirror rows, sessions, audit) use it. |
| `name` | Unique ignoring case, no `@` or whitespace, at most 64 bytes (the `sys_users.username` limit). Renaming keeps the id. Directory accounts will be `name@domain`. |
| `active` | Disabled accounts fail sign-in exactly like a wrong password. |
| `auth_method` | `password` (bcrypt, as today). `directory` and `oauth` are reserved. |
| `mfa` | TOTP, enforced at every interactive sign-in path once enabled. Reserved in phase A (section 3.5). |
| `roles` | Set of server roles (2.2). |
| `revision` | Integer, incremented by every security change to the account (2.5). |
| `must_change_password` | Set by an administrator's password reset or a generated host recovery: no session opens until the holder changes the password (3.1). *Implemented* (follow-up to #254). |

### 2.2 Server roles

Independent flags, close to FileMaker Server's administrator roles. None of them
gives access to records.

| Role | Covers | Today's equivalent |
|---|---|---|
| `administer_server` | Everything below, plus TLS, configuration, server roles, disconnecting sessions. | super-owner |
| `manage_accounts` | Server accounts and grants, bounded (below). | none |
| `manage_solutions` | Create, open/close, verify, rename, delete databases; maintenance. | owner of the database, for some actions |
| `manage_backups` | Schedules, retention, run, restore over a database. Downloading an archive also needs `full` on that database (an archive holds every table). | backups module |
| `configure_access_paths` | Connector switches (client, Data API, OData), IP allow-list. | none |
| `view_monitoring` | Dashboard, sessions list, telemetry, logs, audit trail (read only). | sessions/telemetry/audit modules |

Rules:

- **Bounded delegation.** A `manage_accounts` holder without `administer_server`
  may only create or change accounts that hold no server role, and cannot
  change their own grants or roles. Every write (single, replace, batch,
  delete) is checked in its transaction by comparing effective access before
  and after: it is refused (`403`, `delegation_exceeded`) if any account would
  end up, on any database, with more than the delegate holds there. Deleting a
  named grant counts (it falls back to `*`, which can be wider), and so does
  `*` itself, which also covers future databases: only a delegate whose own
  `*` is at least as wide may write one. Password, MFA and active resets are
  allowed only on accounts whose effective access is within the delegate's on
  every database and for `*`; otherwise a reset is a takeover of a wider
  account (the #209 pattern).
- Once one exists, the last active `administer_server` account cannot be
  disabled, demoted or deleted (today's last-super-owner guard).
- A database created by a `manage_solutions` holder gives its creator a `full`
  grant on it, nothing more.

### 2.3 Grant

A grant gives one principal access to one database, or to all of them (`*`).

| Field | Values | Default |
|---|---|---|
| `principal` | `{type: account|group, id}` | required |
| `database` | a database name, or `*` | required |
| `level` | `none`, `read_only`, `read_write`, `full` | `none` |
| `paths.client` | bool: File4Base desktop and web client (`/api/v1`) | `false` |
| `paths.data_api` | `off`, `ro`, `rw` (`/fmi/data`, #208) | `off` |
| `paths.odata` | `off`, `ro` | `off` |
| `export` | bool: bulk export (today's `bulk_export`) | `false` |
| `import` | bool: bulk import (today's `bulk_import`) | `false` |
| `run_scripts` | bool: server-side scripts | `false` |
| `design` | bool: schema, layouts, scripts, value lists, menus | `false` |
| `tables` | optional overrides, `{table_id: {access, create, edit, delete}}` | none |
| `layouts` | optional overrides, `{layout_id: access}` | none |

Levels, mapped to what the server already enforces:

| Level | Meaning | Session role it maps to |
|---|---|---|
| `none` | No access. Only useful to override `*` downwards. | no session |
| `read_only` | Read records. | `user`, every table read-only |
| `read_write` | Read, create, edit, delete records, within table overrides. | `user` (`admin` when `design`) |
| `full` | Everything in the database, like a file's full-access account: design, export, import, its database accounts and privilege sets, data sources, clone, lock design. Implies `design`, `export`, `import`; overrides are ignored. | `owner` |

`full` does not include dropping the database: `full` can create a database
owner, so once a server administrator exists (5) a database owner's
credentials no longer suffice, and a drop needs `manage_solutions` or
`administer_server`. Whole-database operations (solution data export and
import, solution export, backup download) need `full`, since they cover every
table and would bypass table overrides.

Validation (`422`):

- `design` requires `read_write` or `full`. Today's admin-guarded routes mix
  design with data writes (truncate, import), so design with `read_only` cannot
  be honoured.
- Overrides only on a grant for a named database (ids are per database), and
  never above the grant's `level`. A later change of `level` caps them at
  evaluation; the read API flags them `capped`.
- Paths do not raise the level: the Data API with `rw` on a `read_only` grant
  is read-only.

Overrides are keyed by the catalog id of the table (`sys_tables.id`) or layout
(`sys_layouts.id`), not by name: a table dropped and re-created under the same
name does not inherit the old rule. Overrides naming an id that no longer exists
are ignored and reported `stale`.

### 2.4 Resolution

For one principal and one database:

1. The grant for that database, if any, **replaces** the `*` grant as a whole.
   There is no field-by-field merge: what an administrator set explicitly for a
   database stays as set when the default changes. The UI pre-fills a new
   override from the default and marks rows that differ.
2. No grant for the database and no `*` grant: `none`.
3. Inside the grant, the most specific rule wins: layout override, then table
   override, then the grant `level`. This is today's
   `TableAccess`/`LayoutAccess` logic with one change: the fallback is the
   grant's level, not `read_write`.

For an account, its own grant and those of its groups are combined by
**union of what each grant permits, evaluated per request**: each grant is
resolved alone for the path, object and operation asked (level, then
overrides, then the path's ceiling, for example `data_api = ro`), and the
request is allowed if any grant allows it. Fields are never merged across
grants: `read_only + data_api rw` from one group and `read_write + data_api off`
from another give no Data API write. There is no explicit deny in this version.

Why union rather than FileMaker's first matching account in the account
order: it is order-free (no hidden ordering to keep right on 36 × 50 cells)
and monotonic (adding a grant never removes access, removing one never adds
any), so "who can reach X" is a plain query. Deny rules make every answer
depend on all other rules; they can be added later as a separate field without
changing existing grants. The cost: a group cannot be narrowed for one member;
give that person account grants and keep them out of the group.

### 2.5 Revision and session stamp

The stamp of a server-account session is
`H(account_id, account.revision, sorted(group_id:group.revision))`, taken from
the same read that verified the password (no sign-in race).

- `account.revision` increments on password, active, MFA, roles, rename, any
  grant of the account, and local group membership changes. Setting or
  clearing `must_change_password` always comes with a password change, so it
  raises the revision too.
- `group.revision` increments on any grant of the group.
- Revisions never go back, so disabling then re-enabling an account, or
  removing then re-adding a database, never revives an old token (#190, 3).
- Deleting an account deletes its grants in the same transaction; a re-created
  account with the same name has a new id.
- Effective access may be cached in the session; it is valid only while the
  stamp matches. Each request therefore costs one indexed read of the
  account's `active` and `revision` (and its groups' revisions).
- A grant change signs the account out of every database. Grant changes are
  rare, and this keeps the rule easy to verify.

### 2.6 Database lifecycle and the mirror row

- **Instance id.** Each registered database gets a random, immutable instance
  id in the control store (`projects`). Named grants and sessions reference
  that id; the API still addresses databases by name and resolves it. A
  database created again under an old name gets a new id, so grants left
  behind by an interrupted drop authorise nothing (today the handler drops the
  database first and ignores the `DeleteProject` error).
- **Drop**: grants for the instance and their overrides are deleted, the
  revisions of the affected principals are incremented, and the database's
  sessions are revoked (#190, 3).
- **Rename**: `POST /solutions/rename` changes the logical name only; the
  database name and instance id, hence the grants, are unchanged.
- **Clone / restore under a new name**: a new instance, no grants copied.
- **`*`** covers databases created later, including by public creation. This is
  intended for administrators and must be visible on the account page.

The mirror row exists because per-database objects need an owner id (saved
finds, record ownership, and later PostgreSQL roles for RLS):

| Column | Mirror row value |
|---|---|
| `id` | `srv-` + the account id (random, same in every database, never derived from the name) |
| `server_account_id` | the account id (new column, `NULL` for database accounts) |
| `username` | the account name, refreshed at sign-in |
| `password_hash` | a non-bcrypt marker; never accepts a password |
| `role`, `super_owner` | neutral constants (`user`, `FALSE`), never read |

`sys_users` is shared with database accounts, so the columns stay; mirror rows
just never use them. Every per-database path refuses mirror rows:
`schema.Authenticate`, `/auth/link`, the credential check before deleting a
database, and `/security/users/{id}` password, role, active, MFA, super-owner,
permissions and delete (`409`, code `server_account_managed`). Server-account
overrides live in the control store, so a database owner cannot widen a server
account's access by editing that database's permission tables.

## 3. Enforcement

### 3.1 Sign-in, client path (`POST /api/v1/auth/login`)

1. Look the name up in the control store. A read error answers `503`.
2. The **server path** is taken only if the name is a server account **and** its
   effective level on the requested database is not `none`. Otherwise the
   database-account path runs as today.
3. Password (and MFA once enforced) is checked against the server account. A
   wrong password answers `401`. The throttle key is name + client IP, server
   wide, not per database.
4. Correct password but `paths.client` false: `403`, code `access_path_denied`
   (only revealed to someone who has the password).
5. A database account of the same name in that database: `409`,
   `name_collision`. The administrator renames one of them.
6. The mirror row is created or refreshed, and the session is bound to it with
   kind `client`, the database, the account id and the stamp.

**Console sign-in** (`POST /api/v1/server/auth/login`, #200): a server
account holding at least one server role signs in without a database and
without any grant. The session has kind `console`, no database and no mirror
row, and is accepted only on `/api/v1/server/*`. This is how an
administrator with no data grant, or the first one on an empty server, works;
the cutover in section 5 requires that this path exists and that the new
administrator has used it once.

*Implemented (#200).* `POST /api/v1/server/auth/login` takes `{name, password}`
and answers `403 no_server_role` for the right password of an account with no
server role. It shares the server-account sign-in's throttle key and its `503`
when the control store cannot be read. The console session is checked on every
request like a client one: a changed stamp, a disabled or deleted account, or
no server role left ends it. A change an administrator makes to their own
account from the console keeps that one session (it is restamped); the
account's other sessions end. The per-database server tools refuse a console
session (`403 database_session_required`). The first console sign-in of an
active `administer_server` account records the cutover (section 5).

*Password change at the next sign-in (implemented, follow-up to #254).* An
administrator's `PUT /accounts/{id}/password` takes `must_change_password`
(default `false`); `reset-password --generate` on the host sets it, a
password typed at the host clears it. With the right password of such an
account, the console sign-in answers `403 password_change_required` before
`no_server_role`, and the client sign-in after `access_path_denied`; a wrong
password still answers `401`. No session opens, so the stamp check needs no
new case: the reset raised the revision and ended the account's sessions,
including the console session of an administrator who sets it on their own
account. The holder changes it with `POST /api/v1/server/auth/change-password`
(`{name, password, new_password}`, no session), which any server account may
use at any time, required to change its password or not, and which shares the sign-in's
throttle and `503`, requires a new password different from the current one,
and in one transaction sets it, clears the requirement and raises the
revision, conditional on the revision read with the checked password. It
answers `204`, and the console signs in again with the new password. The
Data API sign-in (3.3) is unchanged: it refuses every server account with
FileMaker error `212`, so it has nothing to say about a password to change.

### 3.2 Every request

Middleware: the session's stamp against the control store (2.5); then the
route's check against the effective grant for the session's database:

| Check | Source for a server-account session |
|---|---|
| Role guards (`RequireAdmin`, `RequireOwner`) | session role derived from the grant (2.3 table) |
| Record read/write, per table and layout | grant level and overrides (2.4). The `IsAdmin()` shortcuts that skip these checks today (`DataHandler.authorizeAction`, `UpdateLayout`) apply to `full` only: a `design` grant still needs table `delete` to truncate, and changing a layout needs `design`, whatever the layout override says. |
| `RequireCapability(bulk_export|bulk_import)` | grant `export` / `import`, not `sys_privileges` |
| Design routes | `design` or `full` |
| Database accounts, privilege sets, data sources | `full` only, even where the route says `RequireAdmin` |
| Server Tools | the server roles (2.2); `administer_server` stands in for `IsSuperOwner` |

A session's kind is fixed at sign-in, and a route group accepts only its own
kind: a `client` token is refused on `/fmi/data`, a Data API token on
`/api/v1`. This is the binding at sign-in that
[security_model.md](security_model.md#why-there-is-no-privilege-per-access-method)
asks for. It is not a per-client switch: desktop and web client remain one
path, since the server cannot tell them apart (#39).

### 3.3 Data API sessions (#208)

- `POST /fmi/data/{version}/databases/{database}/sessions` with Basic auth.
  Same name resolution as 3.1. The grant must have a level other than `none` and
  `paths.data_api` other than `off`; otherwise the FileMaker-style error for a
  missing privilege, after the password check.
- The token is bound to that one database and to kind `data_api`. It carries no
  `/api/v1` rights and cannot be linked to another database. The 15-minute idle
  expiry and per-session globals from #208 apply.
- Effective record access is the grant's level, then table and layout
  overrides, then the `data_api` ceiling last, so an override cannot reopen
  writes on an `ro` grant. A layout with access `none` is not reachable through
  the API (the layout is the Data API contract). The ceiling also bounds what a
  script run by the request may write.
- `script`, `script.prerequest`, `script.presort` and the execute-script route
  need `run_scripts`. Without it, or before the runner exists, the request fails
  with an error; it never runs without the script.
- Multi-file credentials (#208 P9) open one bound session per database, each
  checked against its own grant.

### 3.4 Other paths and actions

- **OData**: read-only, its own endpoint and kind, `paths.odata = ro`.
- **Export / import**: the existing bulk routes. `export` is not a data-loss
  control: anyone who can read records through the Data API can read them all.
- **Run scripts**: client-side scripts are ordinary API calls and are bounded
  by the grant already; `run_scripts` governs server-side execution only.
- **Design**: also bounded by the database's design lock, as today.
- **Linked sessions (#107)**: automatic and explicit linking
  (`session_links.go`) go through the same name resolution, collision, path
  and throttle checks as 3.1 in the target database. Until server accounts can
  link, a linked sign-in refuses a name that is a server account reaching the
  target database (`name_collision`), instead of authenticating the database
  row of that name.
- **Scheduled transfers and other unattended jobs** run without a request, so
  the middleware never sees them. Until a schedule stores the principal type
  and immutable id and resolves `active`, revision and grant from the control
  store at every run, schedules refuse server-account principals.

### 3.5 Enforced now vs reserved

Phase A is what #189/#190 should ship; the rest answers `501` on write.

| Item | Phase A | Later |
|---|---|---|
| Account `id`, `name`, `active`, `password`, `revision`, `must_change_password` | enforced | |
| Role `administer_server` | enforced | |
| Console sign-in (3.1), legacy cutover (5) | enforced | |
| Other server roles | reserved | with the console sections (#200) |
| Grants for accounts: `level`, `paths.client`, `export`, `import`, `design`, `*` | enforced | |
| Table and layout overrides | reserved | phase B |
| `paths.data_api` other than `off` | reserved | #208 P1 |
| `run_scripts: true` | reserved | #208 P10 |
| `paths.odata` other than `off` | reserved | #208 P13 |
| Group principals | reserved | with directory authentication |
| `auth_method` other than `password` | reserved | |
| MFA on server accounts | enrolment `501`; mirror enrolment `409` | phase B |

## 4. API

All under `/api/v1/server`, RFC 9457 problems as elsewhere. Paths use the
account id; `filter[name]=` finds an account by name. Writes need
`administer_server`, or `manage_accounts` within its bounds; so do reads of
grants. Every write is audited (`server_access`): actor, target, outcome, and
before/after values of an allow-list of fields (name, active, roles, grants).
Credential changes record only which credential changed (password, MFA),
and for a password whether it must be changed at the next sign-in;
passwords, hashes and MFA secrets are never logged or audited.

| Method and path | Purpose |
|---|---|
| `GET /accounts` | List. `page`, `page_size`, `q`, `filter[active]`, `filter[role]`, `filter[group]`, `sort`. |
| `POST /accounts` | Create: `{name, password, active, roles}`. `201` with `warnings`. |
| `GET`, `PATCH`, `DELETE /accounts/{id}` | One account; `PATCH` for `name`, `active`. |
| `PUT /accounts/{id}/password`, `PUT /accounts/{id}/roles` | As named. The password takes `must_change_password`. |
| `GET /accounts/{id}/grants` | The account's own grants (`*` first). `filter[database]`, `filter[differs_from_default]`, `filter[data_api]`, paginated. |
| `PUT /accounts/{id}/grants` | Replace the account's whole grant set atomically (the account page's Save). |
| `PUT`, `DELETE /accounts/{id}/grants/{database}` | One grant; `{database}` is a name or `*` (sent as `%2A`). Deleting a named grant falls back to `*`. |
| `GET`, `PUT /groups/{id}/grants…` | Same shape for groups. Reads answer an empty list; writes `501` until groups exist. |
| `GET /databases/{database}/grants` | Grants naming this database, plus the `*` grants that apply, marked `inherited`. |
| `GET /databases/{database}/access` | Who can reach X: effective access per account, with `filter[min_level]`, `filter[path]`. |
| `GET /accounts/{id}/access` | What can Y do: effective access per database. |
| `GET /access/effective?account={id}&database={db}` | One cell, with `sources`: the grant rows that produced it. |
| `GET /access/matrix` | The overview: databases as rows (paginated), accounts as columns (`accounts=` up to 100), same filters. |
| `POST /grants/batch` | Bulk edit: `{changes: [{principal, database, grant or null}]}`, all or nothing. |
| `GET /access-model` | Levels, paths, roles, and which fields are `enforced` or `reserved`, so clients do not hard-code phase A. |

Shapes:

- Lists: `{data, pagination: {page, page_size, total_count, total_pages}}`
  ([API_BEST_PRACTICES.md](API_BEST_PRACTICES.md) 5.3). Filtering and
  pagination run on the server.
- A grant is the table in 2.3, with `principal` and `database`. Responses add
  `inherited` (read endpoints only) and per-override `capped` / `stale`.
- Account and grant writes take `If-Match: "<revision>"`; a stale revision
  answers `412`, so two administrators editing the overview cannot overwrite
  each other.
- Warnings travel in successful responses:
  `warnings: [{code: "name_collision", database, detail}]`, at account creation,
  rename, grant creation, database account creation, and FileMaker import.
- `501` for reserved values:
  `{type: "https://file4base.org/errors/reserved", title: "Not Implemented", status: 501, code: "reserved", reserved_fields: ["paths.data_api"]}`.
  A reserved field sent at its default value is accepted, so a client can send
  back what it read. Nothing in the request is stored.
- `403` `delegation_exceeded` names the field and database a delegated
  administrator does not hold. `409` `last_administrator`, `name_collision`
  (sign-in only), `server_account_managed`. `422` uses `invalid_params`.
- `GET /api/v1/auth/session` adds the session's effective access, as a
  courtesy for the interface; the server checks every call.

## 5. Migration

**From the unreleased #187/#189/#190 store** (in place, at startup):

| Current | New |
|---|---|
| `name_key` primary key | new random `id`; `name_key` stays a unique index |
| `super_owner` | role `administer_server` |
| `all_databases` | one `*` grant |
| `databases[]` | one grant per database |
| role `owner` | `level: full` + `client` |
| role `admin` | `read_write` + `design` + `client` + `export` + `import` |
| role `user` | `read_write` + `client` + `export` + `import` |
| mirror rows `srv-<hash of name>` | re-keyed to `srv-<id>`, `role`/`super_owner` neutralised, owned objects moved |

Export and import are granted because database roles hold every capability by
default today; a database that withdrew them for a role does not restrict a
server account any more, and the migration log says so.

**Legacy server administration.** Three sources grant server administration today: the stored
`sys_users.super_owner` flag, the `FILE4BASE_SUPER_OWNER` seed, and owners of
`FILE4BASE_ADMIN_DATABASE`, at direct and at linked sign-in.

1. While the cutover has not happened, all three keep working as today, and
   the first-run flow (#200) offers to create an `administer_server` account.
   *Status: implemented, with the cutover below.*
2. **Cutover** is a durable flag in the control store, set once an active
   `administer_server` account exists and has signed in to the console (3.1).
   From then on none of the three sources grants anything, at any sign-in path,
   and every session holding legacy super-owner authority is revoked in the
   same step (the file-account stamp does not change, so the cached
   `SuperOwner` would otherwise survive). The cutover is audited; the server
   logs a warning at each start while either variable is still set;
   `PUT /security/users/{id}/super-owner` answers `409`; dropping a database
   needs a server role (2.3).
3. The variables and the per-database flag are removed in a later minor
   release.

*As built.* The cutover is one row of the control store's `legacy_cutover`
table (the account id and name, and the time), written by the first console
sign-in of an active `administer_server` account, after its password is
checked and in a transaction that checks the account again; creating the
first administrator alone does not write it. A store that cannot record it
refuses that sign-in (`503`), so the cutover is never half done. It never goes
back: nothing in the API or the command line removes it, and a lost
administrator is recovered with `reset-password --grant-admin` (6.2, step 4).
In the same step:
- every database-account session holding super-owner authority (client and
  linked sessions) is revoked, and a session that raced the cutover is ended
  on its next request, since the file account's stamp does not change;
- the step is audited once (`server_access`, `Retire Legacy Super-Owners`,
  with the number of sessions ended) and logged.

From then on, at direct and linked sign-in, none of the three sources sets the
super-owner flag of a session; owners of `FILE4BASE_ADMIN_DATABASE` no longer
reach the server-wide tools; `PUT /security/users/{id}/super-owner` answers
`409 legacy_super_owner_retired` to set the flag, while clearing it is still
allowed; dropping a database needs a server-account session holding
`administer_server`, on any database and with or without a grant on that one,
so a database owner's session or credentials answer
`403 server_role_required`; and the setup code is no longer printed or
accepted for the reserved bootstrap databases (#236).

The cutover stops the grants but keeps the protections around the legacy
names, because a control store restored from before the cutover, or recreated
empty, makes the three sources grant again: whoever held those names in
between would become a server administrator. So while
`FILE4BASE_ADMIN_DATABASE` or `FILE4BASE_SUPER_OWNER` names them, the bootstrap
databases stay reserved (only a server administrator creates them) and the
seeded accounts stay out of their database owners' reach (#209); an account
with the stored flag stays protected until a server administrator clears the
flag. Removing a variable releases its names.
The server reads the row at start, and logs a warning there while
`FILE4BASE_SUPER_OWNER` or `FILE4BASE_ADMIN_DATABASE` is still set. Deciding
whether a legacy source applies reads the store only when one does, and a
store that cannot be read then answers `503`, never grants. The cap of a
`full` grant on `FILE4BASE_ADMIN_DATABASE` (`read_write` with `design` without
`administer_server`) is unchanged.

**From FileMaker** (migration of a file):

| FileMaker | File4Base |
|---|---|
| File account with a privilege set | database account, unchanged |
| Full Access set | `full` |
| Data entry / read-only style sets | `read_write` / `read_only` with table and layout overrides |
| Record, layout access per table and layout | table and layout overrides |
| Value list access | follows layout access (not modelled separately) |
| Script access | `run_scripts` (server side) |
| Extended privileges `fmapp`, `fmwebdirect` | `paths.client` |
| `fmrest` | `paths.data_api` (`rw`, then reduced by the level) |
| `fmodata` | `paths.odata` |
| `fmxdbc` | not supported, reported |
| External (group) accounts | group grants, with a warning that File4Base unions groups where FileMaker took the first match |
| Admin Console administrator roles | server roles |

The table is the vocabulary an administrator uses when moving file accounts
to server grants. The import itself creates database accounts only, and those
have no access-path setting ([security_model.md](security_model.md)): a file
account whose privilege set has neither `fmapp` nor `fmwebdirect` (an
API-only account in FileMaker) is created inactive and reported, rather than
gaining client sign-in. The import also reports a name already used by a
server account that reaches the database (`name_collision`).

## 6. Who does what

This section puts sections 1 to 5 into workflows: who sets up a server, who
builds a solution, who only uses one, who migrates FileMaker files and who
backs up what. The reference is FileMaker Server: the person who administers
the server and the people who work in a file are different accounts, and
nobody ever sees the database engine.

### 6.1 People

| Person | Account | Can | Cannot |
|---|---|---|---|
| **Server administrator** | Server account with `administer_server`. The first one is created at first run (6.2). | Everything in the console: solutions, backups, accounts and grants, access paths, configuration, monitoring. | Read records without a grant. Server roles give no data access (1.5), but an administrator can grant access to themselves, and that grant is audited. |
| **Delegated administrator** | Server account with some of `manage_solutions`, `manage_backups`, `manage_accounts`, `view_monitoring`. | Only the console sections of their roles. | Hand out more than they hold (2.2). |
| **Solution administrator** (the developer of one solution) | A `full` grant on that database and `none` on `*`, or a database account with a Full Access privilege set, as in FileMaker. | Everything inside that solution: design, its database accounts and privilege sets, export and import, the solution export. | See or reach any other solution. The console. Dropping the database, server backups and restores, engine maintenance. |
| **User of an application** | A database account (migrated from FileMaker, or created in Manage Security), or a server account with `read_write` or `read_only` and `client`. | Work in the solution through its layouts and scripts, within its privilege set or grant. | Design. The console. Creating a database (public creation is off by default, #202). |
| **Integration** (another system) | A dedicated account with `paths.data_api` or `paths.odata` and nothing else. | Read or write through that path only, within its level. | Sign in to the client. Phase A reserves these paths (3.5). |

Every new account starts with no roles and no grants (1.4). A person who only
uses an application can therefore not change a setting by mistake: nothing in
their session offers one.

### 6.2 Setting up a server

1. **Install.** No one chooses or types a database engine setting.
   - Compose refuses to start without a database password, and the README
     generates one with one command (#202).
   - The database is never published outside the Docker network.
   - SQLite or PostgreSQL is chosen once, by the compose file or
     `DATABASE_URL`, and never appears in the UI.
2. **First run.**
   1. The server starts with no server administrator and prints a one-time
      setup code in its log.
   2. The console's first page asks for that code, then for a name and a
      password, and creates the first `administer_server` account (#200).
      This is the console's only page that needs no sign-in.
   3. From then on the page only says that the server is already set up. The
      code is no longer printed or accepted.

   **Why a code and not just a password:** without one, whoever reaches a new
   server first becomes its administrator. FileMaker Server avoids this
   because its installer creates the administrator on the machine itself.
   The setup code does the same: only someone with access to the host can
   read the log.

   Rules:
   - **The first administrator is an ordinary account** with
     `administer_server`, not a shared master password. It creates the other
     administrators. At least one active `administer_server` account always
     remains: the last one cannot be deleted, disabled or lose the role
     (`409 last_administrator`).
   - **"Set up" means an administrator exists, not a database.** The #239
     code, printed while a reserved bootstrap database is missing, is replaced
     by this one.
   - **Not set up fails closed.** It means the control store was read and holds
     no `administer_server` account. A control store that cannot be read
     answers `503`, and the server never starts on an empty one in its place
     (#255), which would make a configured server look new.
   - **Setup happens once.** Checking that no administrator exists and
     creating the first one are one control-store transaction. Any other
     submission, a concurrent one with a valid code included, answers that the
     server is already set up.
   - **The setup page is throttled.** It counts failed codes like sign-in
     does. The code (16 letters and digits, `XXXX-XXXX-XXXX-XXXX`) changes at
     every start and after 10 failed attempts, and the new one is printed.
   - **`FILE4BASE_SETUP_CODE`** sets the code instead, for deployments that
     cannot read the log. It is never printed, and it is accepted only while
     the server is not set up.
   - **Existing installs.** An install whose server accounts already include a
     super-owner is set up once they are migrated to `administer_server`
     (section 5). One that uses only `FILE4BASE_SUPER_OWNER` or
     `FILE4BASE_ADMIN_DATABASE` offers setup after upgrading. Those sources keep
     working until the first administrator signs in to the console (section 5,
     cutover).
   - Until the console ships, the #239 setup code plays the same role for the
     reserved bootstrap database names.

   *Implemented (#200):* `GET`/`POST /api/v1/server/setup` and the console's
   setup page. As built:
   - The #239 code is reused rather than replaced: one code per process, printed
     at start while no active administrator exists (and, as before, while a
     reserved bootstrap database is missing), accepted by both. So, until the
     cutover, it is still printed and accepted for a missing reserved database
     after setup; after it, the names stay reserved while configured, but only a
     server administrator creates them (section 5).
   - Wrong codes, on the setup page and for a reserved database, are
     throttled per client address with the sign-in limits
     (`FILE4BASE_LOGIN_*`, 10 in 15 minutes by default); a throttled
     address's further wrong codes are refused without counting. The random
     code has 80 bits and is valid until restart: wrong codes never change
     it, so nobody can make the code the operator has just read stop working,
     and it is accepted even from a throttled address, so wrong codes cannot
     lock the administrator out, even when a proxy collapses every client to
     one address. A `FILE4BASE_SETUP_CODE` value never changes, so it is also
     locked server-wide at five times the per-address limit, refusing even the
     right code until the lockout ends (`create-admin` remains). An ended
     lockout starts a fresh count.
   - "Already set up" is answered before the throttle and the code are checked.
   - The clients ask `GET /api/v1/server/setup` before offering a sign-in. Not
     set up, the Web Client sends the browser to `/admin/`, and the desktop and
     mobile apps show the console's address with a button to open it; neither
     offers a sign-in. Once set up, an anonymous client shows only a full-page
     sign-in, never the workspace.
3. **Day to day.** Administrators sign in to the console with their server
   account. Nobody signs in to a solution to administer the server.
4. **Recovery.** If the only administrator loses their password or second
   factor, a command run inside the container resets it, as `fmsadmin resetpw`
   does on FileMaker Server. It needs access to the host, and nothing is added
   to the web:

   ```
   docker exec -it file4base-api /app/server reset-password <name>
   ```

   - **The password is never an argument**, which would leave it in the shell
     history and in `ps`. The command asks for it twice on a terminal. Without
     one, it reads it from standard input (`--password-stdin`), or prints a
     generated temporary one (`--generate`).
   - **It raises the account's `revision`,** so its open sessions end (2.5).
     A generated password is shown once and must be changed at the next
     sign-in (`must_change_password`, 3.1); a password typed at the host
     clears that requirement.
   - `--enable` reactivates the account, and `--grant-admin` gives it
     `administer_server`, for a server whose administrators were all disabled
     or lost the role. `--clear-mfa`, for a lost second factor, comes with
     two-step verification for server accounts (reserved in phase A, 3.5).
   - **It writes to the control store directly,** in one transaction. It works
     while the server runs, which reads the change on the account's next
     request. It never creates a store: one missing where `CONTROL_DB_PATH`
     points is not the server's.
   - **It is audited** in the control store, in the transaction of the change
     (table `host_events`: time, command, account, what changed in words,
     never the password; the newest 200 are kept), and logged as a
     `server_access: ... by host` line in the server's log (`docker logs`).
     The server's own audit events are kept in its memory; `GET
     /api/v1/server/audit-logs` lists both, newest first, a host event as
     category `server_access`, action `Host reset-password` or
     `Host create-admin`, actor `host`, and answers `503` when the store
     cannot be read rather than hide them. Clearing the trail keeps the host
     events: an administrator recovered from the host must not be able to
     erase the trace of it. The password change the holder then makes in
     the console is audited (`Change Own Password`).
   - `create-admin <name>` creates an `administer_server` account the same way,
     for unattended installs that set up without the page; with `--generate`,
     the password must be changed at the first sign-in. It is refused once
     an administrator exists; use `reset-password --grant-admin` then.

### 6.3 Creating a solution

A `manage_solutions` holder (or `administer_server`) creates it by name only.
There is no engine setting and nothing is downloaded. The creator gets a `full`
grant on it and nothing more (2.2). The administrator then either:

- grants other server accounts access to it, or
- gives a solution administrator `full`, who creates the database accounts and
  privilege sets inside the solution, as in FileMaker.

### 6.4 Migrating FileMaker files

The goal is that a migrated solution behaves for its users as it did in
FileMaker, without anyone redesigning its security:

1. **Who.** A `manage_solutions` holder or `administer_server` runs the
   migration, from the console once it exists, as a FileMaker Server
   administrator uploads a file.
2. **Accounts.** Each file account becomes a database account of that solution,
   and each privilege set an object of its own that the accounts point to
   (#213, #246). Users keep their names and their privilege sets.
3. **Passwords.** FileMaker does not export them, so those accounts arrive
   inactive, "pending a password" (#207). The administrator sets or resets them.
4. **Not carried over yet.** A privilege set that restricts what File4Base
   does not enforce yet (for example record- or field-level access, #233)
   produces a `manual_action_required` item that names its accounts (#252). An
   API-only file account is created inactive and reported (section 5).
5. **Name collisions.** A server account that reaches the database under the
   same name is reported (`name_collision`) and never merged (1.2).
6. **Afterwards.** Moving people from file accounts to server accounts is
   optional. The table in section 5 gives the vocabulary for it. A company that
   keeps its file accounts loses nothing.

### 6.5 Backups and restores

| Action | Who | Where |
|---|---|---|
| Server backups: schedules, retention, run now, every database | `manage_backups` or `administer_server` | Console |
| Restore over a database | `manage_backups` or `administer_server`. The database is closed during the restore. | Console |
| Download a backup archive | `manage_backups`, and also `full` on that database, since an archive holds every table (2.2) | Console |
| Export the solution (design, or design and data) | `full` on that database | Client, for that solution |
| Verify a database, refresh the engine's statistics (today's "Database Maintenance & Optimizer") | `manage_solutions` (2.2), or a maintenance schedule (#243) | Console |
| Export records | The grant's `export`, within the user's access | Client |

Backups stay server work for the same reasons as in FileMaker Server:

- they must work when the solution is closed, damaged or being restored;
- they must work when no solution exists yet;
- they must work while the restore closes the very solution the administrator
  would otherwise be signed into.

A solution administrator therefore exports their solution, but does not run or
restore server backups.

Engine maintenance is server work too. Verifying a database and refreshing
the engine's statistics (`VACUUM ANALYZE`, `ANALYZE TABLE`, `PRAGMA optimize`)
names the engine, which users never see, and FileMaker Pro has no equivalent:
FileMaker Server verifies databases from its Admin Console. These actions
therefore run on a schedule or from the console, and the client's "Database
Maintenance & Optimizer" panel goes once the console has them.

### 6.6 Engines

The access decision is the same on every engine. It is taken from the control
store (1.1), which is SQLite owned by the server whatever engine holds the
solutions. Database-engine roles and row-level security, when they come, are
derived from it and never decide by themselves (open question 6).

Server accounts therefore work on every supported engine. Today's check that
limits their sign-in to PostgreSQL databases (`server_account_login.go`) comes
from the first implementation and is being removed.

## 7. UI notes

Wording follows what a FileMaker administrator expects, in File4Base's own
words and layout: *access level*, *access paths*, *server roles*,
*All solutions (default)*, *database accounts* vs *server accounts*. No
FileMaker screens, labels or help text are copied.

Two mockups show the target, including fields that phase A reserves (3.5):

![Account page: server roles and solution access](../../assets/mockups/access-account-page.png)

![Access overview: accounts against solutions](../../assets/mockups/access-overview.png)

The overview mockup has 6 solutions, so it puts accounts as rows. With about
50 solutions, the console turns it around, as the list below says.

- **Account page**: server roles as checkboxes, then the solution table:
  *All solutions (default)* first, then overrides, a *show all solutions*
  toggle and search. Columns follow 2.3 (*No access / Read only / Read & write
  / Full (owner)*, *Desktop & web client*, *Data API Off/RO/RW*, *OData
  (read)*, *Export*, *Import*, *Run scripts*, *Design*); a row expands to
  tables and optionally layouts. Inherited values in italics.
- **Overview** for about 36 accounts × 50 solutions: solutions as rows,
  accounts as columns; sticky header and first column; compact cells (a level
  code and a Data API dot); filters *differences from default*, *Data API
  only*, account group, search; solutions grouped and collapsible (by the
  solution folders of #200, once they exist).
- **Bulk edit**: select cells, apply a level or path, confirm the number of
  cells changed, one `POST /grants/batch`.
- Reserved fields are disabled with "not enforced yet" (from
  `GET /access-model`); a non-`none` default says it reaches solutions
  created later.

*First console (#200).* `/admin/` has the setup and sign-in pages, the
account list, the account page (roles; the default row and the solution rows
with level, client, export, import and design; reserved columns disabled) and
the overview (solutions as rows, accounts as columns, sticky header and first
column, inherited cells in italics, one cell at a time into a batch of pending
changes saved by one `POST /grants/batch`). Not built yet: table and layout
rows, the *show all solutions* toggle, the overview filters and grouping, and
selecting several cells at once.
The password dialog has *Must be changed at the next sign-in*, checked by
default; the account list and page mark such accounts, and the sign-in page
turns into a password change when the sign-in answers
`password_change_required`.

## 8. Open questions for Mario

1. Whole-row replacement of `*` by a named grant (2.4), or per-field
   inheritance?
2. One revision per account, so any grant change signs the account out
   everywhere: acceptable, or do you want per-database revisions?
3. Directory groups: membership read at sign-in only, or refreshed during the
   session? A change in the directory takes effect at the next sign-in
   otherwise.
4. Should database accounts reach the Data API too (a per-database `data_api`
   capability, as `fmrest` on a file account), or only server accounts, as
   #208 suggests?
5. Linked sessions (#107) for server accounts: link the solutions the account
   reaches without a second password, each under its own grant?
6. Step 4 (PostgreSQL roles and RLS): are the database roles a projection of
   the control-store grants, rebuilt on each revision?
7. Server accounts on SQLite (#199): anything engine-specific left
   once the mirror row carries no role?
