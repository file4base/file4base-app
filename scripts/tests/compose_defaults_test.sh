#!/usr/bin/env bash
# Checks the secure defaults of both compose stacks (#202) with
# `docker compose config`, which only renders the files: nothing is started
# and no Docker daemon is needed.
#
#   - without passwords (or with only .env.example) the stack refuses to
#     start, naming what to set;
#   - with them, the passwords reach the database and the API's DSN, the
#     database publishes no port, CORS allows no other origin, and public
#     database creation is off, also with the shipped .env.example.
#
# A local .env and the caller's environment are ignored.
#
#   ./scripts/tests/compose_defaults_test.sh
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$(mktemp -d)"
STAGE="${WORK}/stage"
trap 'rm -rf "${WORK}"' EXIT
FAILURES=0

mkdir -p "${STAGE}"
cp "${ROOT}/docker-compose.yml" "${ROOT}/.env.example" "${STAGE}/"
cp -R "${ROOT}/deploy" "${STAGE}/deploy"

fail() {
    echo "FAIL: $*" >&2
    FAILURES=$((FAILURES + 1))
}

# compose DB_ENGINE ENV_FILE ARGS...: docker compose with a clean environment
# against an isolated copy so a local .env is ignored even inside include:.
compose() {
    local engine="$1" env_file="$2"
    shift 2
    env -i PATH="${PATH}" HOME="${HOME}" DB_ENGINE="${engine}" \
        docker compose --project-directory "${STAGE}" --env-file "${env_file}" -f "${STAGE}/docker-compose.yml" "$@"
}

: > "${WORK}/empty.env"
cat > "${WORK}/secrets.env" <<'ENV'
POSTGRES_PASSWORD=0123456789abcdef0123456789abcdef
MARIADB_PASSWORD=fedcba9876543210fedcba9876543210
MARIADB_ROOT_PASSWORD=00112233445566778899aabbccddeeff
ENV
grep -v '^MARIADB_ROOT_PASSWORD=' "${WORK}/secrets.env" > "${WORK}/no-root.env"
grep -v '^MARIADB_PASSWORD=' "${WORK}/secrets.env" > "${WORK}/no-app.env"
# The same, after the shipped example (a later line wins).
for f in secrets no-root no-app; do
    cat "${STAGE}/.env.example" "${WORK}/${f}.env" > "${WORK}/example-${f}.env"
done

# Reads the rendered configuration (JSON) on stdin; argument: the database
# service. Prints each insecure default and fails if there is one.
cat > "${WORK}/check.py" <<'PY'
import json, sys
db, secrets_file = sys.argv[1], sys.argv[2]
secrets = dict(l.strip().split("=", 1) for l in open(secrets_file) if "=" in l)
services = json.load(sys.stdin)["services"]
problems = []
wanted = ["POSTGRES_PASSWORD"] if db == "postgres" else ["MARIADB_PASSWORD", "MARIADB_ROOT_PASSWORD"]
for name in wanted:
    if services[db]["environment"].get(name) != secrets[name]:
        problems.append(f"{db}: {name} is not the value from .env")
dsn = {
    "postgres": f"postgres://file4base:{secrets['POSTGRES_PASSWORD']}@postgres:5432/postgres?sslmode=disable",
    "mariadb": f"file4base:{secrets['MARIADB_PASSWORD']}@tcp(mariadb:3306)/mysql",
}[db]
if services["api"]["environment"].get("DATABASE_URL") != dsn:
    problems.append(f"api: DATABASE_URL is not the expected DSN with {wanted[0]} from .env")
if services[db].get("ports"):
    problems.append(f"{db} publishes {services[db]['ports']}")
expected_cmd = (
    ["postgres", "-c", "max_connections=300"]
    if db == "postgres"
    else ["--max-connections=300"]
)
if services[db].get("command") != expected_cmd:
    problems.append(f"{db}: command is {services[db].get('command')!r}, expected {expected_cmd!r}")
env = services["api"]["environment"]
if env.get("CORS_ALLOWED_ORIGINS") != "":
    problems.append(f"CORS_ALLOWED_ORIGINS defaults to {env.get('CORS_ALLOWED_ORIGINS')!r}")
if env.get("ALLOW_PUBLIC_DATABASE_CREATION") != "false":
    problems.append(f"ALLOW_PUBLIC_DATABASE_CREATION defaults to {env.get('ALLOW_PUBLIC_DATABASE_CREATION')!r}")
for name, value in env.items():
    if "dev_password" in str(value) or "root_password" in str(value):
        problems.append(f"{name} still carries a known password")
for p in problems:
    print(p, file=sys.stderr)
sys.exit(1 if problems else 0)
PY

# Reads the rendered configuration (JSON) on stdin and fails if a port is
# published beyond 127.0.0.1.
# check_refused ENGINE ENV_FILE VARIABLE...
check_refused() {
    local engine="$1" env_file="$2"
    shift 2
    local out
    if out="$(compose "${engine}" "${env_file}" config -q 2>&1)"; then
        fail "${engine} with ${env_file##*/}: starts without ${*:-a password}"
        return
    fi
    # Compose may stop at the first missing variable, so pass one variable
    # per call when several are missing; none only checks the refusal.
    for var in "$@"; do
        if ! grep -q "required variable ${var} is missing a value: set it in .env" <<<"${out}"; then
            fail "${engine}: the error does not say how to set ${var}: ${out}"
        fi
    done
}

# check_defaults ENGINE DB_SERVICE ENV_FILE
check_defaults() {
    local engine="$1" db="$2" env_file="$3" json
    if ! json="$(compose "${engine}" "${env_file}" config --format json 2>&1)"; then
        fail "${engine} with ${env_file##*/}: does not render with the passwords set: ${json}"
        return
    fi
    if ! python3 -I "${WORK}/check.py" "${db}" "${WORK}/secrets.env" <<<"${json}"; then
        fail "${engine} with ${env_file##*/}: insecure default (see above)"
    fi
}

check_refused postgres "${WORK}/empty.env" POSTGRES_PASSWORD
check_refused postgres "${STAGE}/.env.example" POSTGRES_PASSWORD
check_refused mariadb "${WORK}/empty.env"
check_refused mariadb "${WORK}/no-root.env" MARIADB_ROOT_PASSWORD
check_refused mariadb "${WORK}/no-app.env" MARIADB_PASSWORD
check_refused mariadb "${WORK}/example-no-root.env" MARIADB_ROOT_PASSWORD
check_refused mariadb "${WORK}/example-no-app.env" MARIADB_PASSWORD
for env_file in "${WORK}/secrets.env" "${WORK}/example-secrets.env"; do
    check_defaults postgres postgres "${env_file}"
    check_defaults mariadb mariadb "${env_file}"
done

# The SQLite stack has no database server, so no password: it is checked
# against the PostgreSQL stack for every setting they share. Its own
# defaults must be the secure ones too.
cat > "${WORK}/check_sqlite.py" <<'PY'
import json, sys
pg = json.load(open(sys.argv[1]))["services"]["api"]["environment"]
sq = json.load(open(sys.argv[2]))["services"]["api"]["environment"]
shared = [
    "CORS_ALLOWED_ORIGINS", "ALLOW_PUBLIC_DATABASE_CREATION", "FILE4BASE_TRUSTED_PROXIES",
    "FILE4BASE_SETUP_CODE", "FILE4BASE_ADMIN_DATABASE", "FILE4BASE_SUPER_OWNER",
    "FILE4BASE_DATA_API_DATABASES", "FILE4BASE_DATA_API_SESSION_TTL",
    "FILE4BASE_DATA_API_PRODUCT_NAME", "FILE4BASE_DATA_API_PRODUCT_VERSION",
    "FILE4BASE_DATA_API_PRODUCT_BUILD_DATE", "SESSION_TTL",
    "MIGRATION_MAX_UPLOAD_BYTES", "MIGRATION_REQUEST_TIMEOUT",
]
problems = []
for name in shared:
    if name not in sq:
        problems.append(f"sqlite: {name} is missing")
    elif name in pg and sq[name] != pg[name]:
        problems.append(f"sqlite: {name} is {sq[name]!r}, the PostgreSQL stack has {pg[name]!r}")
if sq.get("CORS_ALLOWED_ORIGINS") != "":
    problems.append(f"sqlite: CORS_ALLOWED_ORIGINS defaults to {sq.get('CORS_ALLOWED_ORIGINS')!r}")
if sq.get("ALLOW_PUBLIC_DATABASE_CREATION") != "false":
    problems.append(f"sqlite: ALLOW_PUBLIC_DATABASE_CREATION defaults to {sq.get('ALLOW_PUBLIC_DATABASE_CREATION')!r}")
for p in problems:
    print(p, file=sys.stderr)
sys.exit(1 if problems else 0)
PY

check_sqlite_defaults() {
    local env_file="$1" pg_json sq_json
    pg_json="$(compose postgres "${WORK}/secrets.env" config --format json 2>&1)" || {
        fail "postgres does not render with the passwords set: ${pg_json}"
        return
    }
    if ! sq_json="$(compose sqlite "${env_file}" config --format json 2>&1)"; then
        fail "sqlite with ${env_file##*/}: does not render: ${sq_json}"
        return
    fi
    printf '%s' "${pg_json}" > "${WORK}/pg.json"
    printf '%s' "${sq_json}" > "${WORK}/sq.json"
    if ! python3 -I "${WORK}/check_sqlite.py" "${WORK}/pg.json" "${WORK}/sq.json"; then
        fail "sqlite with ${env_file##*/}: differs from the PostgreSQL stack or defaults insecurely (see above)"
    fi
}
check_sqlite_defaults "${WORK}/empty.env"
check_sqlite_defaults "${STAGE}/.env.example"

# SQLite is the default engine (#296): without DB_ENGINE the stack is the
# SQLite one. It tells the API whether DB_ENGINE was chosen and which server
# passwords .env holds, so that the API refuses to start an empty SQLite
# server for an install whose .env is a PostgreSQL or MariaDB one.
cat > "${WORK}/check_default.py" <<'PY'
import json, sys
want_engine, want_passwords = sys.argv[1], sys.argv[2]
services = json.load(sys.stdin)["services"]
problems = [f"runs a {s} service" for s in ("postgres", "mariadb") if s in services]
env = services["api"]["environment"]
for name, want in (("DB_ENGINE", "sqlite"),
                   ("FILE4BASE_COMPOSE_DB_ENGINE", want_engine),
                   ("FILE4BASE_COMPOSE_SERVER_PASSWORDS", want_passwords)):
    if env.get(name) != want:
        problems.append(f"{name} is {env.get(name)!r}, want {want!r}")
for p in problems:
    print(p, file=sys.stderr)
sys.exit(1 if problems else 0)
PY
# check_default_engine ENGINE ENV_FILE WANT_ENGINE WANT_PASSWORDS
check_default_engine() {
    local engine="$1" env_file="$2" want_engine="$3" want_passwords="$4" json
    if ! json="$(compose "${engine}" "${env_file}" config --format json 2>&1)"; then
        fail "DB_ENGINE='${engine}' with ${env_file##*/}: does not render: ${json}"
        return
    fi
    if ! python3 -I "${WORK}/check_default.py" "${want_engine}" "${want_passwords}" <<<"${json}"; then
        fail "DB_ENGINE='${engine}' with ${env_file##*/}: not the expected SQLite stack (see above)"
    fi
}
check_default_engine "" "${WORK}/empty.env" unset ""
check_default_engine "" "${STAGE}/.env.example" unset ""
check_default_engine "" "${WORK}/secrets.env" unset postgresmariadb
check_default_engine sqlite "${WORK}/secrets.env" sqlite postgresmariadb

if [ "${FAILURES}" -gt 0 ]; then
    echo "${FAILURES} check(s) failed" >&2
    exit 1
fi
echo "compose defaults: all checks passed"
