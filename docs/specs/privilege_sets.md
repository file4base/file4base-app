# Privilege sets

Status: **design, for discussion** (refs #213, #233, #208, #39). Nothing here is
implemented yet unless the text says so.

Decision (maintainer, 2026-11-28, #213 point 2): File4Base models FileMaker's
**privilege set** as an object of its own, shared by the accounts that use it,
rather than expanding each set into per-account permissions at import. An
account points to exactly one set, as in FileMaker; editing a set changes every
account that uses it.

Terms: an **account** is a `sys_users` row of one database (a *database
account* in [server_access_model.md](server_access_model.md)). Server accounts
and their grants are out of scope here: they keep the grant model of that
document, and a server account's mirror row never reads a privilege set for an
access decision.

## 1. Why

Today an account's access is spread over four places, none of which is a
FileMaker privilege set:

| Today | Keyed by | Problem |
|---|---|---|
| `sys_users.role` (`owner`, `admin`, `user`) | account | A FileMaker file can have any number of sets; three roles cannot hold them. A migration maps `[Full Access]` to `owner` and everything else to `user`. |
| `sys_privileges` (`bulk_export`, `bulk_import`, `fmrest`) | role | Coarser than FileMaker's per-set extended privileges: granting `fmrest` to `user` grants it to every account of every set mapped to `user`. |
| `sys_user_permissions` (layout access) | account | N accounts sharing a set need N copies; a later change to the set is N edits. |
| `sys_table_permissions` (record access, create/edit/delete) | account | Same. |

For the FileMaker Data API (#208) the set decides behaviour clients depend on: a
layout without access answers `105`, a read-only set answers *Record access is
denied* on write, a field without access reads `<No Access>` (#233). Those
answers are per set in FileMaker, and the conformance fixtures record them per
set.

## 2. Data model

### 2.1 `sys_privilege_sets`

| Column | Values | Notes |
|---|---|---|
| `id` | UUID | Immutable. Accounts, overrides and solution bundles reference it. |
| `name` | text, unique ignoring case | FileMaker's set name. The three built-in names keep their brackets. |
| `description` | text | |
| `builtin` | `full_access`, `data_entry_only`, `read_only_access`, or empty | Built-in sets are created with every database and cannot be deleted or renamed. `[Full Access]` cannot be edited; see question 9.1 for the other two. |
| `full_access` | bool | True only for `[Full Access]`. Implies everything below and ignores every override. |
| `design` | bool | Manage Database, layouts, scripts, value lists, custom functions, menus. Today's `admin` role. |
| `manage_accounts` | `none`, `limited`, `full` | `limited` manages accounts of sets without `design` or `manage_accounts`; `full` needs `full_access`. FileMaker's *Manage extended privileges* and account management, combined. |
| `records_default` | `none`, `read_only`, `read_write` | Record access for a table without an override. |
| `layouts_default` | `none`, `view_only`, `modifiable` | Layout access for a layout without an override; `modifiable` needs `design`. |
| `layout_records_default` | `view_only`, `modifiable` | FileMaker's *records via this layout*. |
| `value_lists_default` | `none`, `view_only`, `modifiable` | `modifiable` needs `design`. |
| `scripts_default` | `none`, `executable`, `modifiable` | `modifiable` needs `design`. |
| `bulk_export`, `bulk_import` | bool | Today's `sys_privileges` per role. |
| `fmrest`, `fmapp`, `fmwebdirect`, `fmodata`, `fmxdbc` | bool | Extended privileges. Only `fmrest` is enforced (Data API sign-in). `fmapp`/`fmwebdirect` are stored and reported, never enforced, for the reason in [security_model.md](security_model.md#why-there-is-no-privilege-per-access-method). `fmodata` is reserved until OData exists; `fmxdbc` is not supported. |
| `allow_print`, `allow_override_validation`, `change_own_password` | bool | FileMaker's *Other privileges*. Printing is a client courtesy (the server cannot stop a screenshot); the other two are enforced. |
| `idle_disconnect` | bool | Ends idle sessions after the server's idle timeout. |
| `min_password_length` | int, 0 = none | Enforced when an account of this set sets or is given a password. |
| `revision` | int | Incremented by every change to the set or its overrides (3.3). |

### 2.2 Overrides

All keyed by catalog id, never by name, so a table or layout dropped and created
again under the same name does not inherit the old rule. An override naming an
id that no longer exists is ignored and reported `stale` by the read API, as in
the server access model.

| Table | Key | Columns |
|---|---|---|
| `sys_privilege_set_tables` | `(set_id, table_id)` | `view`, `edit`, `delete`: `yes`, `no`, `limited`; `create`: bool; `fields_default`: `modifiable`, `view_only`, `no_access`; `view_calc`, `edit_calc`, `delete_calc`: formulas for `limited` |
| `sys_privilege_set_fields` | `(set_id, field_id)` | `access`: `modifiable`, `view_only`, `no_access` |
| `sys_privilege_set_layouts` | `(set_id, layout_id)` | `layout`: `no_access`, `view_only`, `modifiable`; `records`: `view_only`, `modifiable` |
| `sys_privilege_set_value_lists` | `(set_id, value_list_id)` | `access`: `no_access`, `view_only`, `modifiable` |
| `sys_privilege_set_scripts` | `(set_id, script_id)` | `access`: `no_access`, `executable`, `modifiable`; `full_access`: bool (FileMaker's *Run script with full access privileges*, reserved: `501` until enforced) |

`limited` record access with a calculation (FileMaker's record-level security)
is accepted by the data model but **reserved**: a write setting it answers `501`
until the data layer evaluates it on every read and write path (phase P5). The
migration keeps the formula and reports the set (4.2).

### 2.3 Accounts

`sys_users.privilege_set_id` (UUID, `NOT NULL` once migrated, `ON DELETE
RESTRICT`): a set in use cannot be deleted; the API answers `409` with the
accounts that use it.

`sys_users.role` stays, but it is **derived** from the set and written only by
the server, so that every `RequireRole`, `RequireAdmin` and `RequireOwner`
check, the account stamp and the server access model keep their meaning:

| Set | Derived role |
|---|---|
| `full_access` | `owner` |
| `design` (not full access) | `admin` |
| any other | `user` |

`PUT /security/users/{id}` with a `role` and no `privilege_set_id` keeps working
during the deprecation window: it assigns the built-in or converted set of that
role (5.1).

## 3. Resolution

### 3.1 Order

For an account and one object, the most specific rule wins:

1. `full_access`: everything is allowed; no override is read.
2. Field: field override, then the table override's `fields_default`, then
   `modifiable`.
3. Record operations on a table: the table override, then `records_default`.
4. Layout: the layout override, then `layouts_default`; records through the
   layout: the override's `records`, then `layout_records_default`, never above
   the table's record access.
5. Value lists and scripts: the override, then the default.

There is no union across sets (an account has one set) and no inheritance
between sets.

### 3.2 What changes for the data API

`schema.Service.TableAccess` and `LayoutAccess` are re-implemented on the set.
One behaviour changes on purpose: today a table's access is the *most
permissive layout built on it*; with sets it is the table override or
`records_default`, as FileMaker computes it. Layout access then narrows the
records a request made *through that layout* (Data API) may touch; the
`/api/v1/data/{table}` routes, which name no layout, get the table's access.
The upgrade (5.1) writes table overrides that reproduce today's answers, so no
existing account gains or loses access by upgrading.

Field access (#233) becomes enforceable: `no_access` fields are left out of
`/api/v1` reads and answered `<No Access>` by the Data API; writes to a
`view_only` or `no_access` field are refused (`403` / Data API `201`).

### 3.3 Sessions

The account stamp (`schema.AccountStamp`) gains the set's id and `revision`:
any change to the set, its overrides or the account's assignment revokes the
sessions of every account of that set on their next request, as a role change
does today. Effective access may be cached per session while the stamp matches.

## 4. FileMaker migration

### 4.1 What is read

From Save a Copy as XML (`<PrivilegesCatalog>`, `<PrivilegeSet>`) and, where it
says so, from the Database Design Report:

- one `sys_privilege_sets` row per set, with FileMaker's name and description;
  the three built-in sets map to the built-in rows;
- records, layouts, value lists and scripts: defaults and per-object overrides,
  keyed through the ids the migration already maps (`layoutIDBySource` and its
  table, field, value list and script counterparts);
- extended privileges and *Other privileges*;
- each account's `<PrivilegeSetReference>`, by id, then by name.

This replaces today's per-role mapping: `roleForPrivilegeSet`,
`applyLayoutAccess` and the per-role `fmrest` grant (`fmrestGrants`), with its
"accounts gain it although they did not carry it" report item, go away.

### 4.2 What is reported

- A set using `limited` record access: kept with its formulas, the set's
  affected tables imported as `no` until P5, and the set listed under
  `manual_action_required` (fail-safe: never more access than FileMaker gave).
- Script *full access privileges*: reported, kept as `false` until enforced.
- `fmxdbc`, available menu commands other than *All*/*Editing only*/*Minimum*:
  `unsupported`.
- A set no account uses is still created, as FileMaker keeps it.
- A Database Design Report that lists accounts but not their sets' contents
  creates each set with `records_default = none` and reports it: unknown access
  is no access.

### 4.3 Into an existing database

Migrating into a database that already has sets: a set with the same name is
**not** merged or overwritten; the incoming one is created as `Name (migrated)`
and reported, so an owner's edits are never lost silently.

## 5. Upgrade and compatibility

### 5.1 Existing databases (migration `013_privilege_sets.sql`, applied at sign-in or restore)

1. Create the three built-in sets.
2. `owner` accounts with no rows → `[Full Access]`. Owners with rows are grouped as admins are (item 4), into `Owners 2`, `Owners 3`, …: the `[Full Access]` definition without the `full_access` flag, so the overrides of their rows apply. Their other privileges are their role's, as today.
3. `admin` accounts with no rows → a converted set `Administrators` (`design`,
   `manage_accounts = limited`, `records_default = read_write`, layouts and
   scripts modifiable), with `sys_privileges['admin']`. Admins with rows are grouped as users are (item 4), into `Administrators 2`, `Administrators 3`, … with the same definition, so no admin's answer changes.
4. `user` accounts are grouped by the exact content of their
   `sys_user_permissions` and `sys_table_permissions` rows. Each distinct group
   becomes one set (`Users`, `Users 2`, … in order of the group's oldest
   account), carrying `sys_privileges['user']`, `records_default = read_write`
   and the overrides that reproduce today's answers (3.2). Accounts with no rows
   share `Users`.
5. The old tables are kept read-only for one minor release, then dropped.

The step is idempotent and runs in one transaction per database. It changes no
answer of any endpoint: the test suite runs every existing security test before
and after it.

### 5.2 API

New, under `/api/v1/security`:

| Method and path | Purpose |
|---|---|
| `GET`, `POST /privilege-sets` | List (with the number of accounts using each), create. Admins read; writes as in 6. |
| `GET`, `PATCH`, `DELETE /privilege-sets/{id}` | One set; `DELETE` answers `409` while accounts use it. |
| `POST /privilege-sets/{id}/duplicate` | As FileMaker's Duplicate. |
| `GET`, `PUT /privilege-sets/{id}/tables`, `…/fields`, `…/layouts`, `…/value-lists`, `…/scripts` | Overrides, replaced as a whole per kind. |
| `PUT /users/{id}/privilege-set` | Assign a set to an account. |

Deprecated, answering `Deprecation: true` for one minor release:
`GET`/`PUT /security/privileges` (per role: reads and writes the converted sets
of that role), `GET`/`PUT /security/users/{id}/permissions` (reads the account's
set; a write edits the account's rows, and gives the account a set of its own first when its set is shared (copy on write, 3.2)).

`capabilities` in the sign-in and session responses is computed from the set.

### 5.3 Solution bundles and backups

Bundles gain `privilege_sets` with their overrides, keyed by the ids the bundle
already carries; accounts carry `privilege_set_id`. A bundle written before sets
is read through the conversion of 5.1. `.f4data` files are unaffected.

## 6. Who may change a set

- `[Full Access]`: nobody; it always holds everything.
- A set with `full_access` or `manage_accounts = full`: owners only.
- Any other set: owners, and accounts whose set has `manage_accounts`, except
  that nobody may give a set more than their own (bounded delegation, as in the
  server access model) nor edit their own set.
- The last active account of `[Full Access]` cannot be moved to another set
  (today's last-owner guard).

## 7. Client

File > Manage > Security gains a **Privilege Sets** tab laid out like
FileMaker's: the list with the accounts using each set, and an editor with the
Data Access and Design, Extended Privileges and Other Privileges sections. The
account editor picks a set instead of a role. The current per-account layout and
table grids become the set's overrides.

## 8. Phases

| Phase | Content | Closes |
|---|---|---|
| P1 | Data model, upgrade 5.1, resolution 3 at parity, API 5.2, stamp 3.3, bundles 5.3. Implemented. | |
| P2 | FileMaker migration of sets 4.1–4.3 and bundle export/import of `sys_privilege_sets`. Implemented. | #213 |
| P3 | Manage Security: Privilege Sets tab. | |
| P4 | Field access enforced across `/api/v1` (records, related reads/writes, finds, calculations, `/evaluate`, `ExecuteSQL`, value lists, serials, transfers) and Data API layout metadata `<No Access>`. Remaining Data API record/find/write endpoints follow `#208`. | #233 |
| P5 | `limited` record access by calculation; script full-access privileges. | |

## 9. Open questions

1. Should `[Data Entry Only]` and `[Read-Only Access]` be editable, or fixed as
   in FileMaker, with converted sets for existing databases instead?
2. Is one minor release enough for the deprecated endpoints (5.2)?
3. FileMaker's *available menu commands*: store and report only, or drive the
   client's menus as a courtesy?
