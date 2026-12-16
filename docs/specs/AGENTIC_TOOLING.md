# Agentic Solution Tooling (`#257`)

This specification defines File4Base's git-first, reviewable workflow for AI coding agents managing File4Base solutions cleanly, auditably, and without writing blindly into live databases.

## 1. Design Principles

1. **Text design in Git (`design.json`)**: A solution's schema, table occurrences, relationships, value lists, layouts, and scripts are exported deterministically by `GET /api/v1/solutions/design-report?format=json` (without timestamps or secrets) so two exports of the same design produce zero diff.
2. **Plan before Apply (`design-plan` -> `design-apply`)**: Agents submit candidate `design.json` manifests to `POST /api/v1/solutions/design-plan` (`RequireAdmin`, `RequireFullAccess`) to obtain an ordered diff (`create`, `update`, `delete`, and `destructive` counts) before any mutation occurs.
3. **Destructive guard & Design Lock**: `POST /api/v1/solutions/design-apply` (`RequireOwner`, `RequireDesignUnlocked`, `RequireFullAccess`) refuses any plan containing deletions (`409 Conflict`) unless `allow_delete: true` is explicitly supplied, refuses locked solutions (`403`), and records an audit event in the Server Console.
4. **Clone-first staging (`--clone`)**: Instead of applying edits directly to production data, `f4b-agent apply --clone <staging-db>` clones the schema into an isolated database (`POST /api/v1/solutions/clone`), applies the declarative design there, and lets test suites validate the staged clone before promoting.
5. **No secrets on disk**: `f4b-agent.json` stores only `server_url` and `database`; credentials are read exclusively from environment variables (`F4B_TOKEN` or `F4B_USER`/`F4B_PASSWORD`).

## 2. Solution Workspace Layout (`f4b-agent init`)

```text
my-solution/
  AGENTS.md        # Workspace conventions and guardrails for AI agents
  f4b-agent.json   # Non-secret server URL and database target
  design.json      # Canonical declarative design report (Git-tracked)
  tests/
    smoke.json     # Declarative HTTP / Data API / OData verification assertions
```

## 3. CLI Subcommands (`server/cmd/f4b-agent`)

| Subcommand | Description |
|---|---|
| `f4b-agent init [--dir path] [--url url] [--db name]` | Scaffolds `AGENTS.md`, `f4b-agent.json`, `tests/smoke.json`, and pulls `design.json` when credentials are present. |
| `f4b-agent pull [--dir path] [--file path]` | Fetches `GET /api/v1/solutions/design-report?format=json` and writes formatted `design.json`. |
| `f4b-agent plan [--dir path] [--file path] [--json]` | Calls `POST /api/v1/solutions/design-plan` and displays `+` / `~` / `-` changes. |
| `f4b-agent apply [--dry-run] [--allow-delete] [--clone db]` | Applies `design.json` via `POST /api/v1/solutions/design-apply` (directly or against a freshly created `--clone` staging database). |
| `f4b-agent test [--dir path]` | Runs declarative HTTP test assertions from `tests/*.json` (`expect_status`, `expect_contains`). |

## 4. Scoped Access & MCP Compatibility

- Database accounts used by agents can be restricted via FileMaker-compatible privilege sets (`sys_privilege_sets`) for REST, Data API (`fmrest`), OData (`fmodata`), layouts, tables, fields (`no_access`/`view_only`), and scripts (`executable`/`none`), or isolated using File4Base design lock (`POST /api/v1/solutions/lock-design`).
- Because every step (`pull`, `plan`, `apply`, `test`) is backed by typed JSON REST endpoints and OpenAPI (`openapi.json`), an MCP server wrapper can expose the exact same operations as thin tool bindings without bypassing server authentication, privilege checks, or audit logging.
