# Server Discovery & DNS Resolution

**Status:** Implemented  
**Applies to:** File4Base API (`file4base-api`), File4Base Web Client (`file4base-web`), Desktop & Mobile Clients (`client/`)

File4Base clients avoid requiring manual IP-and-port configuration (`127.0.0.1:8080`) on every device by combining **local LAN DNS auto-detection** (`file4base.local`, `file4base`) with **Internet domain pointers** (`/.well-known/file4base.json` and RFC 2782 DNS `SRV` + `TXT` records).

---

## Table of Contents

1. [Resolution Priority & Flow](#1-resolution-priority--flow)
2. [Local Network (LAN) DNS & mDNS](#2-local-network-lan-dns--mdns)
3. [Internet Domain Pointers (`SRV` & `.well-known`)](#3-internet-domain-pointers-srv--well-known)
4. [Web Client Configuration (`/client-config.json`)](#4-web-client-configuration-client-configjson)
5. [Enterprise Pre-Configured Client Builds (`--dart-define`)](#5-enterprise-pre-configured-client-builds---dart-define)
6. [Security Model](#6-security-model)
7. [Verification & Troubleshooting](#7-verification--troubleshooting)

---

## 1. Resolution Priority & Flow

```mermaid
flowchart TD
    Start["Client Startup"] --> WebCheck{"Running in<br/>Web Browser?"}

    WebCheck -- Yes --> WebBuild{"Build-time<br/>FILE4BASE_DEFAULT_URL?"}
    WebBuild -- Yes --> UseWebBuild["Use Configured URL"]
    WebBuild -- No --> WebRuntime["Fetch GET /client-config.json"]
    WebRuntime --> HasServer{"server or<br/>discovery_domain?"}
    HasServer -- server --> UseRuntimeServer["Use server URL"]
    HasServer -- discovery_domain --> ResolveDomain["Resolve Domain Pointer<br/>.well-known -> SRV -> HTTPS"]
    HasServer -- Empty / 404 --> SameOrigin["Use Browser Origin<br/>(Nginx Same-Origin Proxy)"]

    WebCheck -- No --> SavedHosts{"Saved Servers<br/>Present?"}
    SavedHosts -- Yes --> UseSaved["Use Most Recent Saved Server"]
    SavedHosts -- No --> BuildDefault{"Build-time<br/>FILE4BASE_DEFAULT_URL?"}
    BuildDefault -- Yes --> UseBuild["Use Configured URL"]
    BuildDefault -- No --> BuildDomain{"Build-time<br/>FILE4BASE_DISCOVERY_DOMAIN?"}
    BuildDomain -- Yes --> ResolveDomain
    BuildDomain -- No --> LocalProbe["Parallel /healthz Probe:<br/>127.0.0.1:8080, file4base.local, file4base"]
    LocalProbe -- Match Found --> UseLocal["Pre-fill Discovered URL<br/>(Show Source Banner)"]
    LocalProbe -- None Found --> Fallback["Fallback: http://127.0.0.1:8080"]
```

### Priority Order

| Priority | Desktop & Mobile | Web Client (`file4base-web`) |
|---|---|---|
| 1 | Previously signed-in server (`serverHostsProvider`) | `--dart-define=FILE4BASE_DEFAULT_URL` |
| 2 | `--dart-define=FILE4BASE_DEFAULT_URL` | `/client-config.json` (`server` or `discovery_domain`) |
| 3 | `--dart-define=FILE4BASE_DISCOVERY_DOMAIN` | `--dart-define=FILE4BASE_DISCOVERY_DOMAIN` |
| 4 | Parallel LAN probe (`127.0.0.1:8080`, `file4base.local`, `file4base`) | Browser origin (`Uri.base.origin`, same-origin Nginx proxy) |
| 5 | Fallback `http://127.0.0.1:8080` | — |

At any time on Desktop and Mobile, the user can also:
- Type a local hostname (`file4base`, `file4base.local`) or an Internet domain / email (`example.com`, `user@example.com`) directly in the **API Server URL** field on the sign-in screen (or **Server Host & Port Settings**) and press **Enter**, click **Sync**, or click **Discover**.
- Click **Discover** (`Icons.travel_explore`) to scan the LAN (`127.0.0.1:8080`, `file4base.local`, `file4base`) or resolve the entered domain.

---

## 2. Local Network (LAN) DNS & mDNS

When a Desktop or Mobile client opens for the first time with no saved servers, it probes the following candidates in parallel (with a 1.2s timeout) and verifies each response against `/healthz` (`service_id == "file4base-api"`):

1. `http://127.0.0.1:8080`
2. `https://file4base.local`
3. `https://file4base.local:3443`
4. `http://file4base.local:8080`
5. `http://file4base.local`
6. `https://file4base`
7. `http://file4base:8080`
8. `http://file4base`

### Option A: Internal DNS Server (Router, Pi-hole, Unbound, Active Directory)

Create an `A` (and/or `AAAA`) DNS record pointing `file4base` (and optionally `file4base.local` on internal resolvers) to the server's LAN IP address (for example `192.168.1.40`):

```dns
file4base.        IN A 192.168.1.40
file4base.local.  IN A 192.168.1.40
```

- If `file4base-web` listens on standard ports `80`/`443` (or a reverse proxy forwards `80`/`443` to `3000`/`3443`/`8080`), both Desktop/Mobile clients and browsers opening `https://file4base` or `https://file4base.local` work with zero port numbers.
- If Docker Compose uses the default `8080` (API) and `3000`/`3443` (Web Client) mappings, Desktop/Mobile discovery automatically checks `:3443` and `:8080`.

### Option B: mDNS / Bonjour / Avahi (`file4base.local`)

`.local` is reserved by RFC 6762 for multicast DNS (mDNS). If the host machine running File4Base is named `file4base` (for example `hostnamectl set-hostname file4base` on Linux with Avahi running, or `scutil --set LocalHostName file4base` on macOS), devices on the same LAN resolve `file4base.local` automatically without touching the router.

> [!NOTE]
> Because `docker-compose.yml` uses a `bridge` network (`file4base-net`), mDNS announcements must come from the **host OS** (Avahi/Bonjour) or an internal DNS `A` record pointing to the host's LAN IP.

### TLS Certificates for `file4base` / `file4base.local`

When using the File4Base Local CA over HTTPS on the LAN, include the local DNS names in `.env` so the generated leaf certificate covers them:

```dotenv
FILE4BASE_TLS_DOMAIN=file4base.local
FILE4BASE_TLS_SANS=file4base,192.168.1.40
```

Install the Local CA public certificate (from **Server Tools > Domain & SSL/TLS**) on client devices so `https://file4base.local` and `https://file4base.local:3443` are trusted.

---

## 3. Internet Domain Pointers (`SRV` & `.well-known`)

When users enter a bare company domain (e.g. `example.com`) or an email-style address (`alice@example.com`) in File4Base Desktop or Mobile, the client resolves the server in three stages:

1. **HTTPS Discovery Manifest (`/.well-known/file4base.json`)**
2. **DNS `SRV` + `TXT` Records (`_file4base._tcp.<domain>` and `_file4base.<domain>`)**
3. **HTTPS Subdomain & Apex Fallback (`https://file4base.<domain>`, then `https://<domain>`)**

> [!IMPORTANT]
> Domains ending in `.local` are never sent to public DNS-over-HTTPS (DoH) resolvers; they are probed directly on the LAN.

### Method 1: `/.well-known/file4base.json` (Recommended)

Every File4Base API server automatically serves `GET /.well-known/file4base.json`, and `file4base-web` Nginx proxies it at the same path:

```json
{
  "schema_version": 1,
  "service": "file4base-api",
  "server": "https://files.example.com",
  "version": "0.24.0",
  "name": "Example Corp File4Base"
}
```

#### Server Environment Variables

| Variable | Default | Description |
|---|---|---|
| `FILE4BASE_PUBLIC_URL` | *(empty — derived from request)* | Canonical `http://` or `https://` URL advertised in `server` (e.g. `https://files.example.com:8443`). |
| `FILE4BASE_DISCOVERY_NAME` | *(empty — omitted)* | Optional human-readable server label advertised in `name`. |

When `FILE4BASE_PUBLIC_URL` is empty, `file4base-api` derives `server` from the incoming `Host` header and scheme (`r.TLS != nil`, or `X-Forwarded-Proto` **only** when the peer IP belongs to `FILE4BASE_TRUSTED_PROXIES`).

#### Pointing a Main Domain (`example.com`) to Another Host (`files.example.com`)

If your corporate website lives at `https://example.com` and File4Base runs on `https://files.example.com` (or `https://f4b.cloudprovider.net:8443`), serve a static JSON file at `https://example.com/.well-known/file4base.json`:

```json
{
  "schema_version": 1,
  "service": "file4base-api",
  "server": "https://files.example.com",
  "name": "Example Corp"
}
```

**Why `/.well-known/file4base.json` is recommended:**
- Works identically across Desktop, Mobile, and Web clients.
- Respects internal corporate (split-horizon) DNS and HTTP proxies.
- Requires no UDP/53 or public DoH access.

### Method 2: DNS `SRV` + Optional `TXT` Records (RFC 2782)

If you prefer pure DNS pointers without hosting a `.well-known` file on your apex web server, publish an RFC 2782 `SRV` record (and an optional `TXT` metadata record):

```dns
; Point example.com -> files.example.com on TCP port 443
_file4base._tcp.example.com.  300 IN SRV 10 10 443 files.example.com.

; Optional metadata (scheme, path, display name)
_file4base.example.com.       300 IN TXT "v=1;scheme=https;name=Example Corp"
```

#### `TXT` Record Keys

| Key | Default | Description |
|---|---|---|
| `v` | `1` | Discovery metadata format version. |
| `scheme` | `https` | URL scheme (`https` enforced for public remote targets by default). |
| `path` | *(empty)* | Optional base path prefix (must start with `/`, no `..`, query, or fragment). |
| `name` | *(empty)* | Optional human-readable server label shown in the client UI. |

Clients sort `SRV` answers by ascending **priority**, then descending **weight**, construct the target URL, and verify `/healthz` before accepting a candidate.

> [!NOTE]
> Because Dart's standard `dart:io` does not expose raw `SRV`/`TXT` lookup APIs across desktop, mobile, and web, the client queries `SRV` and `TXT` records via DNS-over-HTTPS JSON endpoints (`https://cloudflare-dns.com/dns-query`, `https://dns.google/resolve`). For private/split-horizon internal DNS where public DoH cannot see internal records, use `/.well-known/file4base.json` or an internal `A` record (`file4base` / `file4base.<domain>`).

### Method 3: Conventional HTTPS Fallback

If neither `/.well-known/file4base.json` nor `_file4base._tcp.<domain>` `SRV` records are present, the client checks:

1. `https://file4base.<domain>/healthz`
2. `https://<domain>/healthz`

---

## 4. Web Client Configuration (`/client-config.json`)

By default, the File4Base Web Client (`file4base-web`) calls the API on the **same origin** from which it was loaded (`Uri.base.origin`), because Nginx proxies `/api/`, `/healthz`, `/admin/`, `/fmi/`, and `/.well-known/file4base.json` to `file4base-api:8080`.

When you host the Web Client on a separate origin (for example `https://app.example.com` calling `https://api.example.com`, or resolving `example.com` via DNS):

1. Set the Web container environment variables in `.env`:
   ```dotenv
   FILE4BASE_WEB_API_URL=https://api.example.com
   # Or resolve via /.well-known/file4base.json / DNS SRV:
   # FILE4BASE_WEB_DISCOVERY_DOMAIN=example.com
   ```
2. Allow the Web Client's origin on the API container:
   ```dotenv
   CORS_ALLOWED_ORIGINS=https://app.example.com
   ```

At container startup, `client/docker-entrypoint.d/26-file4base-client-config.sh` writes `/usr/share/nginx/html/client-config.json` (served with `Cache-Control: no-store`).

---

## 5. Enterprise Pre-Configured Client Builds (`--dart-define`)

IT teams packaging custom Desktop or Mobile clients (e.g., for MDM rollout) can bake in a default server URL or discovery domain at build time:

```bash
# Hardcode an explicit server URL
flutter build macos --release --dart-define=FILE4BASE_DEFAULT_URL=https://files.example.com

# Or bake in a domain pointer (resolved dynamically via .well-known / SRV)
flutter build apk --release --dart-define=FILE4BASE_DISCOVERY_DOMAIN=example.com
```

---

## 6. Security Model

- **No silent credential submission:** Auto-discovery only fills or proposes the server address. Passwords, TOTP codes, and saved session tokens are never sent automatically to a newly discovered server.
- **Saved servers take precedence:** Once a user has signed in to a server, Desktop and Mobile clients reuse the most recent saved server on startup instead of scanning the LAN.
- **UI transparency:** Whenever an address was populated by discovery or domain resolution, the sign-in screen displays an explicit info banner stating how it was resolved (e.g. `Resolved example.com via DNS SRV -> https://files.example.com`) so users can verify the target before authenticating.
- **Service fingerprint validation:** `/healthz` probes accept a server **only** when HTTP `200` returns valid JSON identifying `service_id: "file4base-api"` or `app: "File4Base API"`, preventing random LAN web servers or captive portals from being mistaken for File4Base.
- **HTTPS enforcement for remote discovery:** Public `/.well-known/file4base.json` and DNS `SRV` targets must use `https://` (cleartext `http://` is rejected for non-local hosts to prevent downgrade/MITM attacks).
- **No `.local` leakage to DoH:** `.local` hostnames are never queried against public DNS-over-HTTPS resolvers.
- **Trusted proxy check:** `/.well-known/file4base.json` honors `X-Forwarded-Proto` only when `RemoteAddr` belongs to `FILE4BASE_TRUSTED_PROXIES`.

---

## 7. Verification & Troubleshooting

### Verify the API Discovery Endpoint

```bash
curl -fsS http://localhost:8080/.well-known/file4base.json | jq .
```

### Verify via `file4base-web` Nginx Proxy

```bash
curl -fsS http://localhost:3000/.well-known/file4base.json | jq .
curl -fsS http://localhost:3000/client-config.json
```

### Verify Public DNS `SRV` & `TXT` Records

```bash
dig +short SRV _file4base._tcp.example.com
dig +short TXT _file4base.example.com
```

### Verify DNS-over-HTTPS Resolution (Same Query Used by Clients)

```bash
curl -fsS -H 'Accept: application/dns-json' \
  'https://cloudflare-dns.com/dns-query?name=_file4base._tcp.example.com&type=SRV' | jq .
```

### Verify Local LAN DNS (`file4base.local` / `file4base`)

```bash
curl -fsS http://file4base.local:8080/healthz | jq '{app,service_id,version,engine}'
```
