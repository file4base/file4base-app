#!/bin/sh
set -e

if [ "$(id -u)" = "0" ]; then
    mkdir -p /app/data /app/data/tls /app/data/ca /app/data/backups /app/data/solutions
    chown -R file4base:file4base /app/data 2>/dev/null || true
    exec su-exec file4base:file4base "$@"
fi

exec "$@"
