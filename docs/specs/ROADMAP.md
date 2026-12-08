# File4Base Implementation Roadmap

> **Capability Parity & Verification Reference:** For the complete domain-by-domain breakdown of UI availability, backend/runtime execution, supported calculation functions, script steps, triggers, and explicit non-goals, see [`CAPABILITY_PARITY_MATRIX.md`](CAPABILITY_PARITY_MATRIX.md) ([#27](https://github.com/file4base/file4base-app/issues/27)).

## Phase 1: Environment, DBAL Scaffolding & Foundation
- [x] Create root `docker-compose.yml` (PostgreSQL 16) and `docker-compose.mariadb.yml` (MariaDB 11); the Go test suite runs against both engines in CI.
- [x] Initialize Go server module (`server/go.mod`) with clean package structure.
- [x] Implement DBAL interface (`internal/dbal`):
  - [x] Agnostic types (`TEXT`, `NUMBER`, `DATE`, `TIMESTAMP`, `BOOLEAN`, `CONTAINER`, `CALCULATION`, `SUMMARY`).
  - [x] Dialect interface for DDL and DML generation.
  - [x] PostgreSQL dialect implementation (`internal/dbal/postgres`).
  - [x] MariaDB dialect implementation (`internal/dbal/mariadb`).
  - [x] Driver factory switching via `DB_ENGINE` configuration.
- [x] Initialize Flutter desktop project skeleton in `client/` (macOS/Linux/Windows).


## Phase 2: Schema Engine & DDL (Backend Go)
- [x] Implement system catalog tables (`sys_tables`, `sys_columns`, `sys_relationships`, `sys_table_occurrences`, `sys_value_lists`, `sys_saved_finds`, `sys_external_sources`, `sys_menu_sets`).
- [x] Implement Go dynamic DDL service:
  - [x] Create Table (generates metadata + executes dynamic DDL on target engine).
  - [x] Add Column / Drop Column (with type mapping per dialect).
  - [x] Define Relationships between occurrences.
- [x] Expose REST API:
  - [x] `GET /api/v1/schemas/tables`
  - [x] `POST /api/v1/schemas/tables`
  - [x] `POST /api/v1/schemas/tables/{id}/columns`
  - [x] `GET /api/v1/schemas/relationships`

## Phase 3: Visual Schema Designer (Flutter Client)
- [x] Build **Manage Database** Dialog in Flutter:
  - [x] **Tables Tab**: Create, edit, and delete tables.
  - [x] **Fields Tab**: Define field types, auto-enter options, and validation rules.
  - [x] **Relationships Graph Tab**: Visual canvas showing table occurrences and draggable link lines connecting keys.
- [x] Wire Flutter Manage Database UI to Go Schema REST API.


## Phase 4: Dynamic CRUD & Query Builder (Find Mode)
- [x] Implement generic dynamic CRUD endpoints in Go:
  - [x] `GET /api/v1/data/{table}` (with AST query filters, sorting, pagination).
  - [x] `POST /api/v1/data/{table}` (insert row with validation check).
  - [x] `PUT /api/v1/data/{table}/{id}` (update row).
  - [x] `DELETE /api/v1/data/{table}/{id}` (delete row with cascade check).
- [x] Implement Find Mode query translator in Go:
  - [x] Translate file4base find operators (`*`, `...`, `=`, `!`, `>`, `<`) into agnostic SQL AST.
- [x] Connect Flutter Grid / List view to generic CRUD endpoints (`DataBrowserWidget`).
- [x] Several find requests, unioned, with omitting requests subtracting, and saved finds: a named set of requests, stored in the catalog, carried in the solution file and run again from the Records or Requests menu ([#34](https://github.com/file4base/file4base-app/issues/34)).
- [x] Multi-field sort orders ([#35](https://github.com/file4base/file4base-app/issues/35)).
- [x] Find on a related field: a criterion on a field of a related record finds the records whose related records match it ([#46](https://github.com/file4base/file4base-app/issues/46), [relationships_and_portals.md](relationships_and_portals.md)).
- [x] Find, sort and summarize by an unstored calculation, computed for the records the stored criteria leave, then found and sorted in the database over the values, up to 50,000 records ([#149](https://github.com/file4base/file4base-app/issues/149), [calculation_formulas.md](calculation_formulas.md#unstored-calculations-and-related-fields)).
- [ ] Find on a related table's unstored calculation.
- [x] Import records from CSV, tab-separated text, Excel workbooks and XML, with field mapping, in one transaction that skips the records and leaves out the values FileMaker would ([#231](https://github.com/file4base/file4base-app/issues/231)); export the found set as CSV, TSV or a workbook ([#38](https://github.com/file4base/file4base-app/issues/38), [docs/specs/importing_and_exporting_records.md](importing_and_exporting_records.md)). Records also import from another SQL database — PostgreSQL, MySQL/MariaDB or SQL Server — through a connection an owner registers, which stores no password ([#47](https://github.com/file4base/file4base-app/issues/47)).

## Phase 5: Dynamic Layout Engine & 4 Execution Modes
- [x] Define JSON layout schema specification (`docs/specs/layout_schema.json`).
- [x] Implement Flutter Mode State Machine:
  - [x] **Browse Mode** (`Cmd+B` / `Ctrl+B`): Form & Grid data viewing and inline editing.
  - [x] **Find Mode** (`Cmd+F` / `Ctrl+F`): Find requests, omit criteria, multi-request OR logic.
  - [x] **Layout Mode** (`Cmd+L` / `Ctrl+L`): Visual drag-and-drop WYSIWYG designer for forms and portals.
    - [x] Multiple selection (Shift-click, marquee), 8-handle resizing, horizontal part divider rail ([#40](https://github.com/file4base/file4base-app/issues/40)).
    - [x] Layout properties: size, background color and picture, OnLayoutEnter / OnLayoutExit script triggers, transition effect.
  - [x] **Preview Mode** (`Cmd+U` / `Ctrl+U`): Print and pagination preview, Page Setup dialog, paper formats, and printable boundaries calculation.
  - [x] **File Options** (`File > File Options...`): Startup credentials, startup layout selection, full-screen/toolbar suppression, and lifecycle script triggers.
- [x] Build Flutter Layout Renderer & Designer:
  - [x] Field inputs (Text, Number, Date, Dropdown/Value Lists, Checkbox).
  - [x] Portals (sub-table for 1:N related records).
  - [x] Drawn objects (line, rectangle, rounded rectangle, oval) with fill and line color/width, text inside shapes and embedded pictures/files (Insert menu).
  - [x] Button actions (single step or Perform Script) and Set Tab Order for Browse/Find keyboard navigation.
  - [x] Parts (Header, Body, Footer, and the sub-summary and grand summary parts a report is made of).
  - [x] Summary fields and grouped reports with subtotals and a grand total ([#32](https://github.com/file4base/file4base-app/issues/32)).
  - [x] The New Layout assistant: form, list, report, labels and blank, with a field picker, layout themes and label stock ([#33](https://github.com/file4base/file4base-app/issues/33)).
  - [x] Merge fields in layout text, with an empty line collapsing ([#33](https://github.com/file4base/file4base-app/issues/33)).
  - [x] Charts: column, bar, line, area, pie and scatter ([#37](https://github.com/file4base/file4base-app/issues/37)).
  - [x] Related fields on a layout, through a named relationship ([#36](https://github.com/file4base/file4base-app/issues/36)).
  - [x] Layout backend REST persistence (`/api/v1/schemas/layouts`).
  - [x] Official branding integration across macOS, Windows, Linux, and File4Base Web Client.

## Security & Multi-User Foundations (prerequisite for Phase 6)
- [x] Session-based API authentication (`POST /api/v1/auth/login` bearer tokens, logout, session introspection).
- [x] Per-session database binding (no server-wide active database).
- [x] API control store (`internal/control`, backed by the protected `file4base_control` database on PostgreSQL or MariaDB) persisting project ↔ database mappings, file options, page setup, server accounts, grants, schedules, mail profiles, and granular per-table (`can_create`, `can_edit`, `can_delete`, `can_modify_schema`) and per-layout access permissions.
- [x] Encrypted payload channel (`F4BE\x01` AES-256-GCM) between the File4Base Web Client / desktop client and the API server (`internal/crypto`), plus configurable API server connection URL in the login dialog (defaulting to `http://127.0.0.1:8080`).
- [x] Server-side enforcement of roles (`owner`, `admin`, `user`) and per-layout / per-table permissions.
- [x] Data API restricted to catalog tables and fields; system tables unreachable.
- [x] Extended privileges: bulk record export and import granted per account role and enforced on every request ([#39](https://github.com/file4base/file4base-app/issues/39), [security_model.md](security_model.md)). Access is not restricted by client, and nothing claims it is. Access to the FileMaker Data API (`fmrest`) is granted the same way, owners only by default ([#208](https://github.com/file4base/file4base-app/issues/208)).
- [x] No default accounts; database creation provisions the first owner explicitly.
- [x] Multi-Factor Authentication (MFA / 2FA) with Google Authenticator (RFC 6238 TOTP QR code setup, Base32 secret, and 6-digit verification at sign-in; [server_tools_and_mfa.md](server_tools_and_mfa.md)).
- [x] Go test suite and `go vet` in CI.
- [x] Sign-in rate limiting and account lockout ([#59](https://github.com/file4base/file4base-app/pull/59)).
- [ ] Sessions shared across server replicas (required for horizontal scaling).

## Tools & Interoperability
- [x] Database Design Report: what the solution is made of, as a page to read, and the design as XML or JSON for version control ([#49](https://github.com/file4base/file4base-app/issues/49), [design_report.md](design_report.md)).
- [x] Data Viewer: the fields of the record in hand and expressions evaluated by the engine that fills the calculation fields ([#50](https://github.com/file4base/file4base-app/issues/50), [data_viewer.md](data_viewer.md)). Variables wait on the script runner.
- [x] Script Debugger: a script run one step at a time against the records on screen, with breakpoints, driving the same runner the layout buttons use ([#51](https://github.com/file4base/file4base-app/issues/51), [script_debugger.md](script_debugger.md)).
- [x] Custom menus defined by the solution ([#52](https://github.com/file4base/file4base-app/issues/52), [custom_menus.md](custom_menus.md)).
- [x] Developer utilities: clone without records, rename, lock the design ([#53](https://github.com/file4base/file4base-app/issues/53), [developer_utilities.md](developer_utilities.md)).
- [x] Copy and paste structure between solutions ([#54](https://github.com/file4base/file4base-app/issues/54), [copy_paste_structure.md](copy_paste_structure.md)).
- [x] Assisted FileMaker migration path: `.fmp12` detection with clear guidance, plus FileMaker DDR / Save as XML and `FMPXMLRESULT` conversion with dry-run preflight report and trigger quarantine ([#26](https://github.com/file4base/file4base-app/issues/26), [filemaker_migration.md](filemaker_migration.md)).
- [ ] FileMaker Data API at `/fmi/data`, answering as FileMaker Server does ([#208](https://github.com/file4base/file4base-app/issues/208), conformance suite in `server/testdata/dataapi`). Done: the conformance suite (P0); routing, envelope, error catalogue, sessions, `productInfo` and `databases` (P1); record identity: FileMaker's record IDs and modification counts, kept by migrations and restores, `Get ( RecordID )`, `Get ( RecordModificationCount )` and writes conditioned on the modification count (P2); metadata: the layout and script menus with their folders and separators, a layout's fields, portals and `valueLists` (`layouts/{layout}`, and `layouts/{layout}/metadata` as the first version answered), from a layout contract the migration keeps faithful (P3); privilege-set `fmrest`, layout access and field-level `<No Access>` masking ([#213](https://github.com/file4base/file4base-app/issues/213), [#233](https://github.com/file4base/file4base-app/issues/233)); record reads (`GET .../records` and `.../records/{recordId}`), portals (`portalData`/`portalDataInfo`), FileMaker UCA sorting, summary fields, calculated layout fields (`skip_if_empty`), and signed `/Streaming/MainDB/...` container streaming (P4). Next: finds, writes, scripts, container uploads.
- [x] Server Tools administration console (`Server Tools` menu): containers & services health/logs/restart, on-demand backups, domain & ACME/custom PEM TLS certificates, live 60-minute API telemetry charts (RPM & latency), connected client sessions, security audit logs, database maintenance (`VACUUM ANALYZE` / `ANALYZE`, `ANALYZE TABLE` on MariaDB), and SMTP/Webhook alerts ([server_tools_and_mfa.md](server_tools_and_mfa.md)).
- [x] Server schedules, as FileMaker Server's Schedules (`#188`, `#204`): backups of some or all solutions with per-schedule retention, and maintenance, run by the server, kept in the control store across restarts, with their next and last runs (status, duration, size, error), run now, and missed occurrences skipped rather than caught up.
- [ ] Native engine dumps (`pg_dump` / `mariadb-dump`) and off-site backup destinations (`#188`).

## Phase 6: Real-Time Sync & Multi-User Collaboration
- [ ] Set up WebSocket hub in Go server.
- [ ] Implement DB event notifications (PostgreSQL `LISTEN/NOTIFY` with fallback to Go pub/sub for MariaDB).
- [ ] Connect Flutter client to WebSockets to refresh layouts and records in real-time.

## Phase 7: Calculation Engine & Script Workspace
- [x] Implement script metadata and ordered step persistence in the system catalog (`sys_scripts`, `sys_script_steps`).
- [x] Build the Script Workspace UI with script listing, create, duplicate, delete, and step editing.
- [x] Add a calculation formula builder to the client for calculation fields.
- [x] Complete the three-panel Script Workspace described in `docs/specs/script_workspace_spec.md`:
  - [x] Scripts Explorer with create, duplicate, and delete actions.
  - [x] Sequential step editor with enabled/disabled steps, reordering, and visual conditional indentation (`If/Else/End If`, `Loop/End Loop`).
  - [x] Contextual parameter inspector with formula constructor.
  - [x] Categorized step catalog for Navigation, Records, Found Sets, Control & Logic, and Integration & Data.
- [x] Formula calculation engine in Go: arithmetic, text joining, logical tests, comparisons and 20 functions, evaluated by the server so both engines agree. Written by hand rather than with Google CEL, whose grammar is not FileMaker's ([#30](https://github.com/file4base/file4base-app/issues/30), [docs/specs/calculation_formulas.md](calculation_formulas.md)).
- [x] Client-side script runner & step-by-step debugger ([#20](https://github.com/file4base/file4base-app/issues/20), [#51](https://github.com/file4base/file4base-app/issues/51)):
  - [x] Stepping through a script with breakpoints, over the client-side runner ([#51](https://github.com/file4base/file4base-app/issues/51)). A step the runner does not take stops the script and says so.
  - [x] Client-side runner for layout buttons: single step actions and Perform Script for record, navigation, found set, Set Field, dialog and URL steps. Control flow (`If`, `Loop`), variables and integration steps stop the script with a message until the server-side script runner is added.
- [x] Custom functions: *File > Manage > Custom Functions* (create, edit, duplicate, delete, access), a rename rewriting the formulas that call it, changes that break formulas refused unless forced; every server-evaluated formula calls them, and script steps and button parameters the client cannot evaluate go to the server with the script's variables ([custom_functions.md](custom_functions.md)).
- [x] Validation by calculation, with *Validate only if field has been modified* and *Allow user to override during data entry*, enforced on commit and migrated from FileMaker ([custom_functions.md](custom_functions.md#4-validation-by-calculation)).
- [ ] Custom functions in layout calculations (hide object, tooltip, conditional formatting, portal filter).
- [ ] Server-side script step runner for unattended control flow (`If`, `Loop`), `$local`/`$$global` variable mutation, and background scheduled scripts (script schedules, `#204`).

