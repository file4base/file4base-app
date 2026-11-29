# Solution and Data Bundle Format (version 2.0)

File4Base packages a solution's design in a **solution bundle** (`.f4p`; `.f4b` is accepted as a legacy extension) and its records in a **data bundle** (`.f4data`). Both are a single MessagePack map. This document is the contract between the Go server, which produces and restores bundles, and the Flutter client, which reads them and writes the initial bundle of a new database.

Golden fixtures produced by each side are read by the other side's tests:

- `server/internal/schema/testdata/server_solution_v2.f4p`: written by the server, read by the client tests.
- `server/internal/schema/testdata/client_new_database_v2.f4p` and `client_legacy_v1.f4p`: written by the client, imported by the server tests.

## Encoding rules

- Every map key is a snake_case string, at every level.
- Timestamps are RFC 3339 strings in UTC (`2026-10-06T09:00:00.123456Z`), never the MessagePack timestamp extension, in solution bundles.
- Layout definitions and script step parameters are nested maps (the same JSON object the API uses), not strings or byte arrays.
- Optional keys may be absent or nil. Unknown keys are ignored, so later minor versions can add keys.
- **No secret is ever written**: no account password, password hash, connection password or remembered sign-in password.

## Solution bundle

| Key | Type | Notes |
|---|---|---|
| `format` | string | `"file4base_solution"` |
| `version` | string | `"2.0"`. `"1.0"` files written by the client are read with the same keys; their password is ignored. |
| `solution_name` | string | |
| `exported_at` | string | RFC 3339 |
| `database_connection` | map | `engine`, `host`, `port`, `database`, `user`, `ssl_mode`. `user` is the account that saved the file, used to prefill sign-in. No password. |
| `tables` | array of table | |
| `table_occurrences` | array of occurrence | |
| `relationships` | array of relationship | |
| `layouts` | array of layout | |
| `scripts` | array of script | |
| `value_lists` | array of value list | Optional. |
| `users` | array of account | |
| `saved_finds` | array of saved find | Optional. |
| `data_sources` | array of data source | Optional. Connections only; they hold no password. |
| `file_references` | array of file reference | Optional. FileMaker's External Data Sources of type FileMaker: the other solutions the design names. |
| `catalog` | array of menu entry | Optional. The layout and script menus in their order. Absent in files written before the menus were kept, and for a menu listed by name. |
| `privileges` | array of role privileges | Optional. Absent in files written before extended privileges existed, which leaves the destination's own grants untouched. |
| `file_options` | map | Client settings (File Options), opaque to the server. Never contains `default_password`. |
| `page_setup` | map | Client settings (Page Setup), opaque to the server. |

**table**: `id`, `name`, `display_name`, `description`, `columns` (array of column).

**column**: `id`, `name`, `display_name`, `field_type`, `is_nullable`, `is_primary_key`, and the optional strings `default_value` (field options JSON), `calculation_formula`, `validation_rules`, and `max_repetitions` (integer, written only when above 1), and `source_field_id` (optional string of digits: the FileMaker id of the field a migrated column comes from, written only when known; `#107`), and `source_type` (optional: FileMaker's `type/result` of a migrated field kept as another type, `normal/time`, `calculation/time` or `summary/<result>`).

**occurrence**: `id`, `base_table_id`, `name`, `x_pos`, `y_pos`, and `external` (optional). An occurrence of a table of **another solution** (FileMaker's external table occurrence, `#107`) has no `base_table_id` and an `external` map instead: `file_reference` (the name of a file reference of the bundle) and `table` (optional: the table's name in that solution, absent while it is not known). A bundle without external occurrences is encoded exactly as before.

**relationship**: `id`, `name`, `left_occurrence_id`, `left_column_id`, `right_occurrence_id`, `right_column_id`, `operator`, `allow_creation`, `cascade_delete`, `sort_related` (the right side's options), `left_allow_creation`, `left_cascade_delete`, `left_sort_related` (the left side's, each omitted when off or empty, so a file without them opens with none), and `predicates` (optional array of predicate).

A side on an external occurrence has no column id: `left_column_name` or `right_column_name` (optional, after the other keys) names the field of the other solution, and the id is empty. Both are omitted on local sides. A field known only by its FileMaker id is named by the marker `#<id>` there, in `source_column_name` and in formulas and layout definitions; it is resolved against the other solution's `source_field_id` when the reference is bound.

**predicate**: `left_column_id`, `left_column_name` (optional), `operator`, `right_column_id`, `right_column_name` (optional). A relationship with several match criteria lists all of them in order, the first being the relationship's own `left_column_id`, `operator` and `right_column_id`; a single-criterion relationship omits `predicates`, so its encoding is unchanged. Each predicate's columns must belong to its side's occurrence table. See [relationships_and_portals.md](relationships_and_portals.md#several-match-criteria).

**layout**: `id`, `name`, `table_occurrence_id`, `definition` (map; see `layout_schema.json`).

**script**: `id`, `name`, `context_table`, `folder_id` (optional: a folder of the script menu, `catalog`, which places the script on import; read as written only from a file without a script menu), `is_active`, `steps` (array of step).

**menu entry**: `catalog` (`layout` or `script`), `kind` (`layout`, `script`, `folder` or `separator`), `id` (the layout's or script's id, else the entry's own), `name` (a folder's or separator's), `folder_id` (optional: the folder it is in, an earlier folder entry of the same menu), `table_occurrence_id` (optional: a layout menu separator's). The entries of a menu are in its order, a folder before its contents. A layout or script listed by name, after the others, has no entry. On import the entries replace the destination's folders and separators of each menu the file carries; the layouts and scripts of that menu the file does not place are listed after the others, by name.

**step**: `id`, `sequence_idx`, `step_type`, `params` (map), `is_enabled`, `parent_step_id` (optional).

**account**: `id`, `username`, `role` (`owner`, `admin` or `user`), `is_active`, `permissions` (array of `{layout_id, access_level}`, `access_level` being `read_write`, `read_only` or `none`).

**value list**: `id`, `name`, `kind`, `custom_values` (optional), `source_table_id`, `source_column_id` and `second_column_id` (optional, remapped on import), `show_second_only` and `sort_by` (optional), `related_occurrence_id` and `source_occurrence_id` (optional, remapped on import), and `source_column_name` and `second_column_name` (optional). A list taken from a field of another solution's table has no `source_table_id` or `source_column_id`: `source_occurrence_id` is the external occurrence it is read through, `source_column_name` names the field and `second_column_name` its second field, if any.

**file reference**: `name`, `database` (optional: the solution it is mapped to) and `paths` (optional: the FileMaker paths of the data source, kept for the operator who binds it). Matched by name on import; a reference the destination has already mapped is never repointed.

**saved find**: `name`, `table_name`, `requests` (array of `{values, omit}`, `values` being field name to the criterion as typed). Matched by table and name on import; the account that saved it is not carried, so a restored find has no owner.

**data source**: `name`, `engine`, `host`, `port`, `database`, `username`, `schema`, `tls`, `password_env`. No password: the catalog stores none either, so a bundle can be sent to anyone the solution is for. Matched by name on import.

**role privileges**: `role` (`owner`, `admin` or `user`), `bulk_export`, `bulk_import`. Keyed by role, so nothing is remapped. See [security_model.md](security_model.md).

IDs only link objects inside the bundle. They are never assumed to exist in the destination database.

## Restoring a solution bundle

`POST /api/v1/solutions/import` (owner only) merges the bundle into the signed-in database:

1. **Validation first.** The whole bundle is checked before anything is written: structure (see `msgpackguard`), names, field options, and every reference (column to table, occurrence to table, relationship to occurrences and columns, layout to occurrence, step to parent step, permission to layout). A bundle with a dangling reference is rejected with nothing changed.
2. **Matching.** Objects that already exist are matched by name: tables by `name`, columns by table and `name`, occurrences by `name`, layouts and scripts by `id` and then by `name`, accounts by `username` (case-insensitive). Relationships are matched by their two occurrences and their criteria (fields and operators, in order).
3. **Remapping.** Every reference is rewritten to the destination's IDs: occurrence base tables, relationship occurrences and columns, layout occurrences, step parents, permission layouts, and the `script_id` of button actions and script triggers inside layout definitions.
4. **Writing.** Missing tables, columns, occurrences, relationships, scripts and accounts are created; matched layouts and scripts are updated with the bundle's version; existing tables, columns and accounts are left as they are.
5. **Accounts.** A missing account is created **disabled**, with a random password nobody knows, with its role and its layout permissions. An owner enables it and sets its password in Manage Security. An existing account keeps its status, role and password; the file's layout and table permissions can only restrict it: on each layout and table the file names it keeps the stricter of its own access (a layout without a row is `read_write`; a table without a row has the access its layouts give it, with every record privilege) and the file's, and only the record privileges both grant; its permissions elsewhere stay. If the import fails, its permissions are put back exactly as they were, including none. Restoring never widens access: a disabled account stays disabled, and an `owner` account can only be restored by an owner.
6. **Saved finds.** A find is created when the destination's table has none with that name; the fields it searches must exist there. Existing finds are left as they are.
7. **File references and external occurrences.** A file reference is created when the destination has none with that name, before the occurrences that go through it. An external occurrence is matched by name like any other; an existing occurrence with the same name that is local, goes through another reference, or names another table there (when both name one), is a conflict and the import is refused: an occurrence is never silently retargeted. Nothing is bound on import: binding and verifying are separate requests (see [relationships_and_portals.md](relationships_and_portals.md#occurrences-of-another-solutions-table)).
8. **Data sources.** A connection is created when the destination has none with that name. It arrives without a password, so one must be given at import time or in the server's environment before it can be read.
9. **Extended privileges.** The grants in `privileges` replace the destination's, by role; the owner's are always stored fully granted. A bundle without the key changes nothing.
10. **Value lists.** A list is created when the destination has none with that name, else updated, as it was saved. One whose field cannot be indexed (an unstored calculation or a summary field), which defining a list refuses, is still restored, so that a file saved before that check stays restorable; it offers nothing, and the report's `warnings` names it.
11. **Failure.** If any write fails, everything the import created is removed and every layout or script it updated gets its previous version back, and the request fails with the reason.

The response reports what happened: `tables_created`, `columns_created`, `occurrences_created`, `relationships_created`, `layouts_created`, `layouts_updated`, `scripts_created`, `scripts_updated`, `accounts_created`, `saved_finds_created`, `data_sources_created`, `privileges_updated`, `accounts_pending_password` (usernames that need a password before they can sign in) and `warnings` (what was restored as saved but does not work as it is, omitted when empty).

Legacy `1.0` bundles exported by older servers (PascalCase keys and MessagePack timestamps) are converted to this format before validation.

## Data bundle

| Key | Type | Notes |
|---|---|---|
| `format` | string | `"file4base_data"` |
| `version` | string | `"2.0"` (`"1.0"` accepted) |
| `database_name` | string | |
| `exported_at` | timestamp | |
| `tables_data` | map | table name → array of records (field name → value) |
| `record_id_marks` | map, optional | table name → the highest record ID the table had given when the file was written, deleted records included (#225). A restore moves the table's record ID allocator at least that far, never back, so a record ID is not given twice. Files written before it have none, and restore as before: past the highest ID they carry. |

Values keep their type: text is a string, CONTAINER fields are MessagePack **binary** (byte-exact), numbers and booleans are native, dates and timestamps are MessagePack timestamps.

A repeating field's repetition *n* (from 2) is a key `"field[n]"` of the record, typed as the field's own values, so a bundle carries every repetition losslessly. A key past the field's maximum in the destination is refused.

`POST /api/v1/solutions/import-data` restores records in **one transaction**: every table and field is validated first, then all rows are inserted, and the first failing row rolls everything back and is reported with its table and position. A record whose `id` already exists is skipped, not overwritten. Tables of the file that are not in the destination are reported in `skipped_tables`. The response counts `records_inserted` and `records_skipped` (records_count equals records_inserted).

## JSON data API and CONTAINER fields

`GET /api/v1/data/{table}` returns CONTAINER values as base64 strings (standard alphabet, with padding). `POST` and `PUT` accept base64 strings for CONTAINER fields and store the decoded bytes; a value that is not valid base64 is rejected with `400`.
