import 'dart:async';
import 'dart:convert';

import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:flutter/foundation.dart' show immutable;
import 'package:http/http.dart' as http;

/// How a File4Base server URL was resolved or discovered.
enum DiscoverySource {
  runtimeConfig,
  buildConfig,
  localhost,
  localDns,
  wellKnown,
  dnsSrv,
  domainFallback,
}

extension DiscoverySourceLabel on DiscoverySource {
  /// Short human-readable label explaining where a discovered server came from.
  String get label {
    switch (this) {
      case DiscoverySource.runtimeConfig:
        return 'Web runtime config';
      case DiscoverySource.buildConfig:
        return 'Configured default';
      case DiscoverySource.localhost:
        return 'Local server';
      case DiscoverySource.localDns:
        return 'Local DNS';
      case DiscoverySource.wellKnown:
        return 'Well-known manifest';
      case DiscoverySource.dnsSrv:
        return 'DNS SRV';
      case DiscoverySource.domainFallback:
        return 'Domain HTTPS';
    }
  }
}

/// A verified File4Base server returned by local or DNS-based discovery.
@immutable
class DiscoveredServer {
  const DiscoveredServer({
    required this.url,
    required this.source,
    this.engine,
    this.version,
    this.name,
    this.queriedDomain,
  });

  final String url;
  final DiscoverySource source;
  final String? engine;
  final String? version;
  final String? name;
  final String? queriedDomain;

  /// Human-readable description suitable for transparency banners.
  String describe() {
    final prefix = switch (source) {
      DiscoverySource.runtimeConfig => 'Loaded from /client-config.json',
      DiscoverySource.buildConfig => 'Configured build default',
      DiscoverySource.localhost => 'Detected local server',
      DiscoverySource.localDns => 'Detected via local DNS',
      DiscoverySource.wellKnown =>
        queriedDomain != null ? 'Resolved $queriedDomain via .well-known manifest' : 'Resolved via .well-known manifest',
      DiscoverySource.dnsSrv =>
        queriedDomain != null ? 'Resolved $queriedDomain via DNS SRV' : 'Resolved via DNS SRV',
      DiscoverySource.domainFallback =>
        queriedDomain != null ? 'Resolved $queriedDomain via HTTPS' : 'Resolved via HTTPS',
    };
    if (name != null && name!.isNotEmpty) {
      return '$prefix ($name)';
    }
    return prefix;
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is DiscoveredServer &&
          runtimeType == other.runtimeType &&
          url == other.url &&
          source == other.source &&
          engine == other.engine &&
          version == other.version &&
          name == other.name &&
          queriedDomain == other.queriedDomain;

  @override
  int get hashCode => Object.hash(url, source, engine, version, name, queriedDomain);
}

/// Parsed RFC 2782 DNS SRV record (`priority weight port target`).
class SrvRecord {
  const SrvRecord({
    required this.priority,
    required this.weight,
    required this.port,
    required this.target,
  });

  final int priority;
  final int weight;
  final int port;
  final String target;
}

final RegExp _domainLabelPattern = RegExp(r'^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$');
final RegExp _ipv4Pattern = RegExp(r'^\d{1,3}(?:\.\d{1,3}){3}$');

/// Parses a single RFC 2782 SRV `data` string such as
/// `"10 5 443 files.example.com."`. Returns `null` when invalid or `"."`
/// (RFC 2782 "service decidedly not available").
SrvRecord? parseSrvAnswerData(String data) {
  final parts = data.trim().split(RegExp(r'\s+'));
  if (parts.length < 4) return null;
  final priority = int.tryParse(parts[0]);
  final weight = int.tryParse(parts[1]);
  final port = int.tryParse(parts[2]);
  if (priority == null || priority < 0 || priority > 65535) return null;
  if (weight == null || weight < 0 || weight > 65535) return null;
  if (port == null || port < 1 || port > 65535) return null;

  var target = parts[3].trim().toLowerCase();
  if (target == '.') return null;
  if (target.endsWith('.')) {
    target = target.substring(0, target.length - 1);
  }
  if (!_isValidDnsName(target)) return null;

  return SrvRecord(priority: priority, weight: weight, port: port, target: target);
}

/// Sorts [records] in place according to RFC 2782 priority (ascending), then
/// weight (descending for deterministic selection).
List<SrvRecord> sortSrvRecords(List<SrvRecord> records) {
  final sorted = List<SrvRecord>.from(records)
    ..sort((a, b) {
      final p = a.priority.compareTo(b.priority);
      if (p != 0) return p;
      return b.weight.compareTo(a.weight);
    });
  return sorted;
}

/// Parses `_file4base.<domain>` TXT record payloads (e.g.
/// `"v=1;scheme=https;path=/f4b;name=Acme"`).
Map<String, String> parseDiscoveryTxtRecords(List<String> rawRecords) {
  final result = <String, String>{};
  for (final raw in rawRecords) {
    // DoH JSON often wraps TXT strings in quotes or splits quoted chunks.
    final unquoted = raw.replaceAll('"', '').trim();
    if (unquoted.isEmpty) continue;
    final tokens = unquoted.contains(';') ? unquoted.split(';') : unquoted.split(RegExp(r'\s+'));
    for (final token in tokens) {
      final idx = token.indexOf('=');
      if (idx <= 0) continue;
      final key = token.substring(0, idx).trim().toLowerCase();
      final value = token.substring(idx + 1).trim();
      if (key.isEmpty || value.isEmpty) continue;
      result.putIfAbsent(key, () => value);
    }
  }
  return result;
}

bool _isValidDnsName(String host) {
  if (host.isEmpty || host.length > 253) return false;
  if (_ipv4Pattern.hasMatch(host)) return false;
  final labels = host.split('.');
  for (final label in labels) {
    if (!_domainLabelPattern.hasMatch(label)) return false;
  }
  return true;
}

bool _isLocalOrLoopbackHost(String host) {
  final lower = host.toLowerCase();
  return lower == 'localhost' ||
      lower == '127.0.0.1' ||
      lower == '::1' ||
      lower == 'file4base' ||
      lower.endsWith('.local');
}

String? _sanitizeOptionalPath(String? rawPath) {
  if (rawPath == null) return null;
  var path = rawPath.trim();
  if (path.isEmpty || path == '/') return '';
  if (!path.startsWith('/')) path = '/$path';
  if (path.contains('..') || path.contains('?') || path.contains('#') || path.contains(RegExp(r'\s'))) {
    return null;
  }
  return path.replaceAll(RegExp(r'/+$'), '');
}

/// Discovers File4Base servers on the local network (`file4base`,
/// `file4base.local`, `127.0.0.1:8080`) and resolves Internet domain pointers via
/// `/.well-known/file4base.json`, `_file4base._tcp` DNS `SRV`/`TXT` records
/// (DNS-over-HTTPS), and HTTPS subdomain fallbacks.
class ServerDiscoveryService {
  ServerDiscoveryService({
    http.Client? httpClient,
    this.probeTimeout = const Duration(milliseconds: 1200),
    this.domainTimeout = const Duration(milliseconds: 2500),
    this.dohEndpoints = defaultDohEndpoints,
    this.allowInsecureRemote = false,
  })  : _client = httpClient ?? http.Client(),
        _ownsClient = httpClient == null;

  /// Default ordered local server candidates probed in parallel.
  static const List<(String url, DiscoverySource source)> defaultLocalCandidates = [
    ('http://127.0.0.1:8080', DiscoverySource.localhost),
    ('https://file4base.local', DiscoverySource.localDns),
    ('https://file4base.local:3443', DiscoverySource.localDns),
    ('http://file4base.local:8080', DiscoverySource.localDns),
    ('http://file4base.local', DiscoverySource.localDns),
    ('https://file4base', DiscoverySource.localDns),
    ('http://file4base:8080', DiscoverySource.localDns),
    ('http://file4base', DiscoverySource.localDns),
  ];

  /// Public DNS-over-HTTPS JSON endpoints used to query `SRV` and `TXT` records
  /// across desktop, mobile, and web builds.
  static const List<String> defaultDohEndpoints = [
    'https://cloudflare-dns.com/dns-query',
    'https://dns.google/resolve',
  ];

  final http.Client _client;
  final bool _ownsClient;
  final Duration probeTimeout;
  final Duration domainTimeout;
  final List<String> dohEndpoints;

  /// Allows `http://` targets returned by remote `.well-known` or DNS `SRV`
  /// discovery. Disabled by default to prevent downgrade / MITM on public networks.
  final bool allowInsecureRemote;

  void close() {
    if (_ownsClient) {
      _client.close();
    }
  }

  /// Extracts a normalized DNS domain from a bare domain (`example.com`) or
  /// email-style identifier (`user@example.com`). Returns `null` for full URLs,
  /// IP literals, `localhost`, or invalid hostnames.
  String? extractDomain(String input) {
    var candidate = input.trim();
    if (candidate.isEmpty) return null;
    if (candidate.contains('://') ||
        candidate.contains('/') ||
        candidate.contains(':') ||
        candidate.contains(RegExp(r'\s'))) {
      return null;
    }
    if (candidate.contains('@')) {
      final parts = candidate.split('@');
      if (parts.length != 2 || parts[0].isEmpty || parts[1].isEmpty) return null;
      candidate = parts[1];
    }
    candidate = candidate.toLowerCase();
    if (candidate.endsWith('.')) {
      candidate = candidate.substring(0, candidate.length - 1);
    }
    if (candidate == 'localhost' || !candidate.contains('.')) return null;
    if (!_isValidDnsName(candidate)) return null;
    return candidate;
  }

  /// Whether [input] is a bare local hostname (`file4base`, `file4base.local`,
  /// `*.local`, or a single-label internal DNS name without scheme/port/path).
  bool isLocalHostname(String input) {
    var candidate = input.trim().toLowerCase();
    if (candidate.isEmpty) return false;
    if (candidate.contains('://') ||
        candidate.contains('/') ||
        candidate.contains(':') ||
        candidate.contains('@') ||
        candidate.contains(RegExp(r'\s'))) {
      return false;
    }
    if (candidate.endsWith('.')) {
      candidate = candidate.substring(0, candidate.length - 1);
    }
    if (candidate == 'localhost' || _ipv4Pattern.hasMatch(candidate)) return false;
    if (candidate.endsWith('.local')) return _isValidDnsName(candidate);
    return !candidate.contains('.') && _domainLabelPattern.hasMatch(candidate);
  }

  /// Probes `<baseUrl>/healthz` and verifies that a real File4Base API server
  /// answered (`service_id == "file4base-api"` or `app == "File4Base API"`).
  Future<DiscoveredServer?> probeHealth(
    String baseUrl, {
    DiscoverySource source = DiscoverySource.localDns,
    String? name,
    String? queriedDomain,
    Duration? timeout,
  }) async {
    final normalized = normalizeServerUrl(baseUrl);
    if (!isValidServerUrl(normalized)) return null;
    final healthUri = Uri.parse('$normalized/healthz');
    try {
      final res = await _client
          .get(healthUri, headers: const {'Accept': 'application/json'})
          .timeout(timeout ?? probeTimeout);
      if (res.statusCode != 200) return null;
      final decoded = jsonDecode(res.body);
      if (decoded is! Map) return null;
      final map = Map<String, dynamic>.from(decoded);
      final serviceId = map['service_id']?.toString();
      final app = map['app']?.toString();
      if (serviceId != 'file4base-api' && app != 'File4Base API') {
        return null;
      }
      return DiscoveredServer(
        url: normalized,
        source: source,
        engine: map['engine']?.toString(),
        version: map['version']?.toString(),
        name: name,
        queriedDomain: queriedDomain,
      );
    } on Exception catch (_) {
      return null;
    }
  }

  /// Probes local server candidates in parallel and returns every verified
  /// File4Base server, preserving priority order and deduplicating URLs.
  Future<List<DiscoveredServer>> discoverLocalServers({
    List<(String url, DiscoverySource source)>? candidates,
  }) async {
    final list = candidates ?? defaultLocalCandidates;
    final results = await Future.wait([
      for (final (url, source) in list) probeHealth(url, source: source),
    ]);
    return _deduplicate(results);
  }

  /// Probes standard HTTP/HTTPS endpoints for a local hostname such as
  /// `file4base` or `file4base.local`.
  Future<List<DiscoveredServer>> probeLocalHost(String hostname) async {
    final clean = hostname.trim().toLowerCase().replaceAll(RegExp(r'\.+$'), '');
    if (clean.isEmpty || !_isValidDnsName(clean)) return const [];
    final candidates = <(String, DiscoverySource)>[
      ('https://$clean', DiscoverySource.localDns),
      ('https://$clean:3443', DiscoverySource.localDns),
      ('http://$clean:8080', DiscoverySource.localDns),
      ('http://$clean', DiscoverySource.localDns),
    ];
    return discoverLocalServers(candidates: candidates);
  }

  /// Resolves an Internet domain pointer (e.g. `example.com` or
  /// `user@example.com`) using:
  /// 1. `https://<domain>/.well-known/file4base.json`
  /// 2. DNS `SRV` `_file4base._tcp.<domain>` (+ optional `TXT` `_file4base.<domain>`)
  /// 3. Fallback `https://file4base.<domain>` then `https://<domain>`
  ///
  /// `.local` domains are probed directly on the LAN and are never sent to
  /// public DNS-over-HTTPS resolvers.
  Future<DiscoveredServer?> resolveDomain(String domainInput) async {
    final domain = extractDomain(domainInput);
    if (domain == null) return null;

    if (domain.endsWith('.local')) {
      final matches = await probeLocalHost(domain);
      return matches.isEmpty ? null : matches.first;
    }

    // 1. /.well-known/file4base.json
    final wellKnownMatch = await _resolveWellKnown(domain);
    if (wellKnownMatch != null) return wellKnownMatch;

    // 2. DNS SRV + TXT via DNS-over-HTTPS
    final srvMatch = await _resolveSrv(domain);
    if (srvMatch != null) return srvMatch;

    // 3. Conventional HTTPS subdomain / apex fallback
    final fallbacks = await Future.wait([
      probeHealth(
        'https://file4base.$domain',
        source: DiscoverySource.domainFallback,
        queriedDomain: domain,
        timeout: domainTimeout,
      ),
      probeHealth(
        'https://$domain',
        source: DiscoverySource.domainFallback,
        queriedDomain: domain,
        timeout: domainTimeout,
      ),
    ]);
    for (final match in fallbacks) {
      if (match != null) return match;
    }
    return null;
  }

  /// Resolves free-form user input when it is a local hostname (`file4base`,
  /// `file4base.local`) or a domain / email pointer (`example.com`,
  /// `user@example.com`). Explicit `http://` or `https://` URLs return `null`
  /// so callers keep them verbatim.
  Future<DiscoveredServer?> resolveUserInput(String input) async {
    final trimmed = input.trim();
    if (trimmed.isEmpty) return null;
    final lower = trimmed.toLowerCase();
    if (lower.startsWith('http://') || lower.startsWith('https://')) {
      return null;
    }
    if (isLocalHostname(trimmed)) {
      final matches = await probeLocalHost(trimmed);
      return matches.isEmpty ? null : matches.first;
    }
    if (extractDomain(trimmed) != null) {
      return resolveDomain(trimmed);
    }
    return null;
  }

  /// Reads `<origin>/client-config.json` for a deployed Web Client. Supports
  /// `{"server": "https://..."}` and/or `{"discovery_domain": "example.com"}`.
  Future<DiscoveredServer?> fetchWebRuntimeConfig(Uri pageOrigin) async {
    if (pageOrigin.scheme != 'http' && pageOrigin.scheme != 'https') return null;
    final uri = Uri.parse('${pageOrigin.origin}/client-config.json');
    try {
      final res = await _client
          .get(uri, headers: const {'Accept': 'application/json'})
          .timeout(probeTimeout);
      if (res.statusCode != 200) return null;
      final decoded = jsonDecode(res.body);
      if (decoded is! Map) return null;
      final map = Map<String, dynamic>.from(decoded);
      final serverRaw = map['server']?.toString() ?? '';
      if (serverRaw.trim().isNotEmpty && isValidServerUrl(serverRaw)) {
        return DiscoveredServer(
          url: normalizeServerUrl(serverRaw),
          source: DiscoverySource.runtimeConfig,
          name: map['name']?.toString(),
        );
      }
      final domainRaw = map['discovery_domain']?.toString() ?? '';
      if (domainRaw.trim().isNotEmpty) {
        return await resolveDomain(domainRaw);
      }
    } on Exception catch (_) {
      return null;
    }
    return null;
  }

  Future<DiscoveredServer?> _resolveWellKnown(String domain) async {
    final uri = Uri.parse('https://$domain/.well-known/file4base.json');
    try {
      final res = await _client
          .get(uri, headers: const {'Accept': 'application/json'})
          .timeout(domainTimeout);
      if (res.statusCode != 200) return null;
      final decoded = jsonDecode(res.body);
      if (decoded is! Map) return null;
      final map = Map<String, dynamic>.from(decoded);
      final serverRaw = map['server']?.toString() ?? '';
      final normalized = normalizeServerUrl(serverRaw);
      if (!isValidServerUrl(normalized)) return null;
      final targetUri = Uri.parse(normalized);
      final requireHttps = !allowInsecureRemote && !_isLocalOrLoopbackHost(targetUri.host);
      if (requireHttps && targetUri.scheme.toLowerCase() != 'https') {
        return null;
      }
      return await probeHealth(
        normalized,
        source: DiscoverySource.wellKnown,
        name: map['name']?.toString(),
        queriedDomain: domain,
        timeout: domainTimeout,
      );
    } on Exception catch (_) {
      return null;
    }
  }

  Future<DiscoveredServer?> _resolveSrv(String domain) async {
    final results = await Future.wait([
      _queryDoh('_file4base._tcp.$domain', 'SRV'),
      _queryDoh('_file4base.$domain', 'TXT'),
    ]);
    final srvAnswers = results[0];
    if (srvAnswers.isEmpty) return null;

    final parsedSrv = <SrvRecord>[];
    for (final ans in srvAnswers) {
      final record = parseSrvAnswerData(ans);
      if (record != null) parsedSrv.add(record);
    }
    if (parsedSrv.isEmpty) return null;

    final txtMeta = parseDiscoveryTxtRecords(results[1]);
    var scheme = (txtMeta['scheme'] ?? 'https').toLowerCase();
    if (scheme != 'http' && scheme != 'https') {
      scheme = 'https';
    }
    final sanitizedPath = _sanitizeOptionalPath(txtMeta['path']) ?? '';
    final serverName = txtMeta['name'];

    for (final srv in sortSrvRecords(parsedSrv)) {
      final targetScheme =
          (!allowInsecureRemote && !_isLocalOrLoopbackHost(srv.target)) ? 'https' : scheme;
      final isDefaultPort =
          (targetScheme == 'https' && srv.port == 443) || (targetScheme == 'http' && srv.port == 80);
      final portPart = isDefaultPort ? '' : ':${srv.port}';
      final candidateUrl = '$targetScheme://${srv.target}$portPart$sanitizedPath';
      final verified = await probeHealth(
        candidateUrl,
        source: DiscoverySource.dnsSrv,
        name: serverName,
        queriedDomain: domain,
        timeout: domainTimeout,
      );
      if (verified != null) return verified;
    }
    return null;
  }

  Future<List<String>> _queryDoh(String name, String recordType) async {
    for (final endpoint in dohEndpoints) {
      final base = Uri.tryParse(endpoint);
      if (base == null) continue;
      final uri = base.replace(
        queryParameters: {
          ...base.queryParameters,
          'name': name,
          'type': recordType,
        },
      );
      try {
        final res = await _client
            .get(uri, headers: const {'Accept': 'application/dns-json'})
            .timeout(domainTimeout);
        if (res.statusCode != 200) continue;
        final decoded = jsonDecode(res.body);
        if (decoded is! Map) continue;
        final map = Map<String, dynamic>.from(decoded);
        final status = map['Status'];
        if (status is num && status != 0) continue;
        final answers = map['Answer'];
        if (answers is! List) continue;
        final data = <String>[];
        for (final entry in answers) {
          if (entry is Map) {
            final value = entry['data']?.toString();
            if (value != null && value.trim().isNotEmpty) {
              data.add(value);
            }
          }
        }
        if (data.isNotEmpty) return data;
      } on Exception catch (_) {
        // Try next DoH endpoint.
      }
    }
    return const [];
  }

  List<DiscoveredServer> _deduplicate(List<DiscoveredServer?> items) {
    final seen = <String>{};
    final out = <DiscoveredServer>[];
    for (final item in items) {
      if (item == null) continue;
      if (seen.add(item.url)) {
        out.add(item);
      }
    }
    return out;
  }
}
