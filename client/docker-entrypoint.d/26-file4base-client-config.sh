#!/bin/sh
# Generate /usr/share/nginx/html/client-config.json from optional runtime
# environment variables so a standalone file4base-web deployment can point to
# a separate API origin or DNS discovery domain without rebuilding the bundle.
set -e

out="/usr/share/nginx/html/client-config.json"
mkdir -p "$(dirname "$out")"

api_url="${FILE4BASE_WEB_API_URL:-}"
discovery_domain="${FILE4BASE_WEB_DISCOVERY_DOMAIN:-}"

valid_server=""
if [ -n "$api_url" ]; then
    # Trim trailing slashes
    trimmed=$(printf '%s' "$api_url" | sed 's:/*$::')
    if printf '%s' "$trimmed" | grep -Eq '^https?://[A-Za-z0-9._:/\[\]-]+$'; then
        valid_server="$trimmed"
    else
        echo "26-file4base-client-config.sh: warning: ignoring invalid FILE4BASE_WEB_API_URL" >&2
    fi
fi

valid_domain=""
if [ -n "$discovery_domain" ]; then
    trimmed_domain=$(printf '%s' "$discovery_domain" | sed 's/\.*$//')
    if printf '%s' "$trimmed_domain" | grep -Eq '^[A-Za-z0-9.-]+$'; then
        valid_domain="$trimmed_domain"
    else
        echo "26-file4base-client-config.sh: warning: ignoring invalid FILE4BASE_WEB_DISCOVERY_DOMAIN" >&2
    fi
fi

if [ -n "$valid_server" ] && [ -n "$valid_domain" ]; then
    printf '{"server":"%s","discovery_domain":"%s"}\n' "$valid_server" "$valid_domain" > "$out"
elif [ -n "$valid_server" ]; then
    printf '{"server":"%s"}\n' "$valid_server" > "$out"
elif [ -n "$valid_domain" ]; then
    printf '{"discovery_domain":"%s"}\n' "$valid_domain" > "$out"
else
    printf '{}\n' > "$out"
fi
