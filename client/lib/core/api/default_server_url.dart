import 'package:flutter/foundation.dart' show kIsWeb;

/// The API address the desktop app uses until the user chooses or discovers
/// another one.
const String desktopDefaultServerUrl = 'http://127.0.0.1:8080';

/// Optional compile-time override for enterprise / MDM client builds:
/// `--dart-define=FILE4BASE_DEFAULT_URL=https://files.example.com`.
const String configuredDefaultServerUrl = String.fromEnvironment('FILE4BASE_DEFAULT_URL');

/// Optional compile-time DNS domain for automatic domain-pointer resolution:
/// `--dart-define=FILE4BASE_DISCOVERY_DOMAIN=example.com`.
const String configuredDiscoveryDomain = String.fromEnvironment('FILE4BASE_DISCOVERY_DOMAIN');

/// Trims whitespace and trailing slashes from a server base URL.
String normalizeServerUrl(String raw) => raw.trim().replaceAll(RegExp(r'/+$'), '');

/// Whether [raw] is a valid `http://` or `https://` server base URL without
/// embedded userinfo, query parameters, or fragments.
bool isValidServerUrl(String raw, {bool requireHttps = false}) {
  final normalized = normalizeServerUrl(raw);
  if (normalized.isEmpty) return false;
  final uri = Uri.tryParse(normalized);
  if (uri == null || !uri.hasScheme || uri.host.isEmpty) return false;
  final scheme = uri.scheme.toLowerCase();
  if (requireHttps) {
    if (scheme != 'https') return false;
  } else if (scheme != 'http' && scheme != 'https') {
    return false;
  }
  if (uri.userInfo.isNotEmpty || uri.hasQuery || uri.hasFragment) return false;
  return true;
}

/// The File4Base Server address a client starts with.
///
/// When `FILE4BASE_DEFAULT_URL` is configured at build time and valid, it takes
/// precedence. Otherwise, the Web Client is served by the Nginx of
/// `file4base-web`, which forwards `/api/` and `/healthz` to the API, so it
/// calls the API on the origin it was loaded from. Same-origin requests need
/// no CORS allowance, and the server grants none by default (#202). The desktop
/// app is not a browser and talks to the API directly.
///
/// [web], [page], and [configuredUrl] exist for tests.
String defaultServerUrl({bool? web, Uri? page, String? configuredUrl}) {
  final configured = normalizeServerUrl(configuredUrl ?? configuredDefaultServerUrl);
  if (configured.isNotEmpty && isValidServerUrl(configured)) {
    return configured;
  }
  if (web ?? kIsWeb) {
    final origin = page ?? Uri.base;
    if (origin.scheme == 'http' || origin.scheme == 'https') {
      return origin.origin;
    }
  }
  return desktopDefaultServerUrl;
}
