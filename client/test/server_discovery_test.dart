import 'dart:convert';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:file4base_client/core/api/server_discovery.dart';
import 'package:file4base_client/core/providers/locale_provider.dart';
import 'package:file4base_client/core/providers/server_discovery_provider.dart';
import 'package:file4base_client/core/providers/server_hosts_provider.dart';
import 'package:file4base_client/core/services/preferences_storage.dart';
import 'package:file4base_client/core/system/environment_checker.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/features/auth/sign_in_gate.dart';
import 'package:file4base_client/features/connection/server_connection_dialog.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

http.Response _jsonResponse(Object body, [int status = 200]) =>
    http.Response(jsonEncode(body), status, headers: {'content-type': 'application/json'});

void main() {
  group('URL normalization & build-time configuration', () {
    test('normalizeServerUrl trims whitespace and trailing slashes', () {
      expect(normalizeServerUrl('  https://files.example.com/// '), 'https://files.example.com');
    });

    test('isValidServerUrl checks scheme, host, and disallows userinfo/query', () {
      expect(isValidServerUrl('https://files.example.com:8443'), isTrue);
      expect(isValidServerUrl('http://file4base.local:8080', requireHttps: true), isFalse);
      expect(isValidServerUrl('https://user:pass@files.example.com'), isFalse);
      expect(isValidServerUrl('https://files.example.com?foo=bar'), isFalse);
      expect(isValidServerUrl('ftp://files.example.com'), isFalse);
    });

    test('defaultServerUrl prefers configuredUrl when valid', () {
      expect(
        defaultServerUrl(web: false, configuredUrl: 'https://files.example.com/'),
        'https://files.example.com',
      );
      expect(
        defaultServerUrl(web: true, page: Uri.parse('http://localhost:3000'), configuredUrl: 'https://api.example.com'),
        'https://api.example.com',
      );
      expect(
        defaultServerUrl(web: false, configuredUrl: 'not a url'),
        desktopDefaultServerUrl,
      );
    });
  });

  group('DNS SRV / TXT & domain parsing', () {
    test('extractDomain parses bare domains and email identifiers, rejects URLs/IPs', () {
      final service = ServerDiscoveryService(httpClient: MockClient((_) async => http.Response('', 404)));
      addTearDown(service.close);

      expect(service.extractDomain('Example.COM.'), 'example.com');
      expect(service.extractDomain('alice@acme.co.uk'), 'acme.co.uk');
      expect(service.extractDomain('https://example.com'), isNull);
      expect(service.extractDomain('192.168.1.40'), isNull);
      expect(service.extractDomain('localhost'), isNull);
      expect(service.extractDomain('file4base'), isNull);
    });

    test('isLocalHostname recognizes local single-label and .local names', () {
      final service = ServerDiscoveryService(httpClient: MockClient((_) async => http.Response('', 404)));
      addTearDown(service.close);

      expect(service.isLocalHostname('file4base'), isTrue);
      expect(service.isLocalHostname('file4base.local'), isTrue);
      expect(service.isLocalHostname('nas.local'), isTrue);
      expect(service.isLocalHostname('example.com'), isFalse);
      expect(service.isLocalHostname('localhost'), isFalse);
      expect(service.isLocalHostname('http://file4base.local'), isFalse);
    });

    test('parseSrvAnswerData and sortSrvRecords implement RFC 2782 ordering', () {
      expect(parseSrvAnswerData('0 0 0 .'), isNull);
      expect(parseSrvAnswerData('invalid'), isNull);

      final a = parseSrvAnswerData('20 10 443 backup.example.com.');
      final b = parseSrvAnswerData('10 5 8443 primary-low.example.com.');
      final c = parseSrvAnswerData('10 50 443 primary-high.example.com.');
      expect(a, isNotNull);
      expect(b, isNotNull);
      expect(c, isNotNull);

      final sorted = sortSrvRecords([a!, b!, c!]);
      expect(sorted.map((r) => r.target).toList(), [
        'primary-high.example.com',
        'primary-low.example.com',
        'backup.example.com',
      ]);
    });

    test('parseDiscoveryTxtRecords strips quotes and extracts metadata', () {
      final parsed = parseDiscoveryTxtRecords([
        '"v=1;scheme=https;path=/f4b;name=Acme"',
      ]);
      expect(parsed, {
        'v': '1',
        'scheme': 'https',
        'path': '/f4b',
        'name': 'Acme',
      });
    });
  });

  group('ServerDiscoveryService probing & resolution', () {
    test('probeHealth verifies File4Base identity and rejects foreign 200 responses', () async {
      final service = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'http://file4base.local:8080/healthz') {
            return _jsonResponse({'status': 'pass', 'service_id': 'file4base-api', 'engine': 'sqlite', 'version': '0.24.0'});
          }
          if (request.url.toString() == 'http://127.0.0.1:8080/healthz') {
            return http.Response('<html>Not File4Base</html>', 200);
          }
          return http.Response('not found', 404);
        }),
      );
      addTearDown(service.close);

      expect(await service.probeHealth('http://127.0.0.1:8080'), isNull);
      final ok = await service.probeHealth('http://file4base.local:8080');
      expect(ok, isNotNull);
      expect(ok!.url, 'http://file4base.local:8080');
      expect(ok.engine, 'sqlite');
      expect(ok.version, '0.24.0');
    });

    test('discoverLocalServers returns matches in priority order', () async {
      final service = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'http://file4base.local:8080/healthz' ||
              request.url.toString() == 'https://file4base.local/healthz') {
            return _jsonResponse({'app': 'File4Base API', 'service_id': 'file4base-api', 'engine': 'postgres'});
          }
          return http.Response('', 503);
        }),
      );
      addTearDown(service.close);

      final matches = await service.discoverLocalServers();
      expect(matches.map((m) => m.url).toList(), [
        'https://file4base.local',
        'http://file4base.local:8080',
      ]);
    });

    test('resolveDomain resolves via /.well-known/file4base.json and enforces HTTPS remotely', () async {
      final service = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          switch (request.url.toString()) {
            case 'https://acme.example/.well-known/file4base.json':
              return _jsonResponse({'schema_version': 1, 'server': 'https://files.acme.example:8443', 'name': 'Acme'});
            case 'https://files.acme.example:8443/healthz':
              return _jsonResponse({'service_id': 'file4base-api', 'engine': 'postgres', 'version': '0.24.0'});
            case 'https://insecure.example/.well-known/file4base.json':
              return _jsonResponse({'schema_version': 1, 'server': 'http://files.insecure.example:8080'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(service.close);

      final resolved = await service.resolveDomain('alice@acme.example');
      expect(resolved, isNotNull);
      expect(resolved!.url, 'https://files.acme.example:8443');
      expect(resolved.source, DiscoverySource.wellKnown);
      expect(resolved.name, 'Acme');

      // Public http:// target is rejected unless allowInsecureRemote is true.
      expect(await service.resolveDomain('insecure.example'), isNull);
    });

    test('resolveDomain falls back to DoH DNS SRV + TXT records in priority order', () async {
      final service = ServerDiscoveryService(
        dohEndpoints: const ['https://doh.test/dns-query'],
        httpClient: MockClient((request) async {
          if (request.url.host == 'doh.test') {
            final name = request.url.queryParameters['name'];
            final type = request.url.queryParameters['type'];
            if (name == '_file4base._tcp.srv.example' && type == 'SRV') {
              return _jsonResponse({
                'Status': 0,
                'Answer': [
                  {'data': '20 10 443 secondary.srv.example.'},
                  {'data': '10 20 8443 primary.srv.example.'},
                ],
              });
            }
            if (name == '_file4base.srv.example' && type == 'TXT') {
              return _jsonResponse({
                'Status': 0,
                'Answer': [
                  {'data': '"v=1;scheme=https;path=/f4b;name=SRV Corp"'},
                ],
              });
            }
            return _jsonResponse({'Status': 3});
          }
          if (request.url.toString() == 'https://primary.srv.example:8443/f4b/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'sqlite'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(service.close);

      final resolved = await service.resolveDomain('srv.example');
      expect(resolved, isNotNull);
      expect(resolved!.url, 'https://primary.srv.example:8443/f4b');
      expect(resolved.source, DiscoverySource.dnsSrv);
      expect(resolved.name, 'SRV Corp');
    });

    test('resolveDomain falls back to https://file4base.<domain> then https://<domain>', () async {
      final service = ServerDiscoveryService(
        dohEndpoints: const ['https://doh.test/dns-query'],
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'https://file4base.fallback.example/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'sqlite'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(service.close);

      final resolved = await service.resolveDomain('fallback.example');
      expect(resolved, isNotNull);
      expect(resolved!.url, 'https://file4base.fallback.example');
      expect(resolved.source, DiscoverySource.domainFallback);
    });

    test('resolveDomain probes .local directly without calling DoH', () async {
      final requestedHosts = <String>[];
      final service = ServerDiscoveryService(
        dohEndpoints: const ['https://doh.test/dns-query'],
        httpClient: MockClient((request) async {
          requestedHosts.add(request.url.host);
          if (request.url.toString() == 'http://office.local:8080/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'sqlite'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(service.close);

      final resolved = await service.resolveDomain('office.local');
      expect(resolved, isNotNull);
      expect(resolved!.url, 'http://office.local:8080');
      expect(resolved.source, DiscoverySource.localDns);
      expect(requestedHosts, isNot(contains('doh.test')));
    });

    test('fetchWebRuntimeConfig reads server or resolves discovery_domain', () async {
      final service = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'https://app.example.com/client-config.json') {
            return _jsonResponse({'discovery_domain': 'example.com'});
          }
          if (request.url.toString() == 'https://example.com/.well-known/file4base.json') {
            return _jsonResponse({'server': 'https://api.example.com'});
          }
          if (request.url.toString() == 'https://api.example.com/healthz') {
            return _jsonResponse({'service_id': 'file4base-api'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(service.close);

      final found = await service.fetchWebRuntimeConfig(Uri.parse('https://app.example.com/'));
      expect(found, isNotNull);
      expect(found!.url, 'https://api.example.com');
    });
  });

  group('UI discovery integration', () {
    setUp(() => EnvironmentChecker.isTestMode = true);
    tearDown(() => EnvironmentChecker.isTestMode = false);

    testWidgets('SignInGate auto-detects file4base.local on desktop when no servers are saved', (tester) async {
      tester.view.physicalSize = const Size(1440, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);

      final discovery = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'http://file4base.local:8080/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'sqlite'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(discovery.close);

      final apiClient = ApiClient(
        baseUrl: 'http://127.0.0.1:8080',
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/server/setup') {
            return _jsonResponse({'set_up': true});
          }
          if (request.url.path == '/api/v1/databases') {
            return _jsonResponse({'databases': ['prod_db'], 'active': 'prod_db'});
          }
          return _jsonResponse({'status': 'ok'});
        }),
      );

      await tester.pumpWidget(ProviderScope(
        overrides: [
          preferencesStoreProvider.overrideWithValue(InMemoryPreferencesStore()),
          apiClientProvider.overrideWith((ref) {
            apiClient.updateBaseUrl(ref.read(serverUrlProvider));
            ref.listen<String>(serverUrlProvider, (_, url) => apiClient.updateBaseUrl(url));
            return apiClient;
          }),
          autoDiscoveryEnabledProvider.overrideWithValue(true),
          serverDiscoveryServiceProvider.overrideWithValue(discovery),
        ],
        child: const File4BaseApp(),
      ));
      await tester.pumpAndSettle();

      expect(apiClient.baseUrl, 'http://file4base.local:8080');
      expect(find.byKey(const Key('login_discovery_notice')), findsOneWidget);
      expect(find.textContaining('Detected via local DNS'), findsOneWidget);
    });

    testWidgets('SignInGate skips local scan when a saved server already exists', (tester) async {
      tester.view.physicalSize = const Size(1440, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);

      final prefs = InMemoryPreferencesStore();
      await prefs.writeString(
        kServerHostsPreferenceKey,
        jsonEncode([{'url': 'https://saved.example.com', 'database': 'crm'}]),
      );

      var discoveryCalled = false;
      final discovery = ServerDiscoveryService(
        httpClient: MockClient((_) async {
          discoveryCalled = true;
          return http.Response('', 404);
        }),
      );
      addTearDown(discovery.close);

      final apiClient = ApiClient(
        baseUrl: 'https://saved.example.com',
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/server/setup') {
            return _jsonResponse({'set_up': true});
          }
          if (request.url.path == '/api/v1/databases') {
            return _jsonResponse({'databases': ['crm'], 'active': 'crm'});
          }
          return _jsonResponse({'status': 'ok'});
        }),
      );

      await tester.pumpWidget(ProviderScope(
        overrides: [
          preferencesStoreProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWith((ref) {
            apiClient.updateBaseUrl(ref.read(serverUrlProvider));
            ref.listen<String>(serverUrlProvider, (_, url) => apiClient.updateBaseUrl(url));
            return apiClient;
          }),
          autoDiscoveryEnabledProvider.overrideWithValue(true),
          serverDiscoveryServiceProvider.overrideWithValue(discovery),
        ],
        child: const File4BaseApp(),
      ));
      await tester.pumpAndSettle();

      expect(discoveryCalled, isFalse);
      expect(apiClient.baseUrl, 'https://saved.example.com');
    });

    testWidgets('SignInGate applies Web /client-config.json override when running as Web Client', (tester) async {
      tester.view.physicalSize = const Size(1440, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);

      final discovery = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.path == '/client-config.json') {
            return _jsonResponse({'server': 'https://api.example.com'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(discovery.close);

      final apiClient = ApiClient(
        baseUrl: 'http://localhost:3000',
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/server/setup') {
            return _jsonResponse({'set_up': true});
          }
          if (request.url.path == '/api/v1/databases') {
            return _jsonResponse({'databases': ['web_db'], 'active': 'web_db'});
          }
          return _jsonResponse({'status': 'ok'});
        }),
      );

      await tester.pumpWidget(ProviderScope(
        overrides: [
          preferencesStoreProvider.overrideWithValue(InMemoryPreferencesStore()),
          apiClientProvider.overrideWith((ref) {
            apiClient.updateBaseUrl(ref.read(serverUrlProvider));
            ref.listen<String>(serverUrlProvider, (_, url) => apiClient.updateBaseUrl(url));
            return apiClient;
          }),
          isWebClientProvider.overrideWithValue(true),
          webOriginProvider.overrideWithValue(Uri.parse('https://app.example.com/')),
          autoDiscoveryEnabledProvider.overrideWithValue(true),
          serverDiscoveryServiceProvider.overrideWithValue(discovery),
        ],
        child: const File4BaseApp(),
      ));
      await tester.pumpAndSettle();

      expect(apiClient.baseUrl, 'https://api.example.com');
    });

    testWidgets('DatabaseLoginDialog resolves bare domain pointer on sync without submitting credentials',
        (tester) async {
      tester.view.physicalSize = const Size(1440, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);

      final discovery = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'https://acme.example/.well-known/file4base.json') {
            return _jsonResponse({'server': 'https://f4b.acme.example', 'name': 'Acme'});
          }
          if (request.url.toString() == 'https://f4b.acme.example/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'postgres'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(discovery.close);

      var loginCalled = false;
      final apiClient = ApiClient(
        baseUrl: 'http://127.0.0.1:8080',
        httpClient: MockClient((request) async {
          if (request.url.path == '/api/v1/auth/login') {
            loginCalled = true;
          }
          if (request.url.path == '/api/v1/databases') {
            return _jsonResponse({'databases': ['acme_crm'], 'active': 'acme_crm'});
          }
          return _jsonResponse({'status': 'ok'});
        }),
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: DatabaseLoginDialog(
              apiClient: apiClient,
              discoveryService: discovery,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.enterText(find.byKey(const Key('login_api_url_field')), 'acme.example');
      await tester.tap(find.byKey(const Key('login_api_connect_button')));
      await tester.pumpAndSettle();

      expect(apiClient.baseUrl, 'https://f4b.acme.example');
      expect(find.byKey(const Key('login_discovery_notice')), findsOneWidget);
      expect(find.textContaining('Resolved acme.example via .well-known manifest (Acme)'), findsOneWidget);
      expect(loginCalled, isFalse);
    });

    testWidgets('ServerConnectionDialog Discover fills host and port from local DNS match', (tester) async {
      tester.view.physicalSize = const Size(1440, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);

      final discovery = ServerDiscoveryService(
        httpClient: MockClient((request) async {
          if (request.url.toString() == 'https://file4base.local:3443/healthz') {
            return _jsonResponse({'service_id': 'file4base-api', 'engine': 'sqlite'});
          }
          return http.Response('', 404);
        }),
      );
      addTearDown(discovery.close);

      String? connectedUrl;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ServerConnectionDialog(
              currentUrl: 'http://127.0.0.1:8080',
              discoveryService: discovery,
              onConnect: (url) => connectedUrl = url,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('connection_discover_button')));
      await tester.pumpAndSettle();

      expect(find.textContaining('Detected via local DNS (https://file4base.local:3443)'), findsOneWidget);
      await tester.tap(find.text('Connect'));
      await tester.pumpAndSettle();

      expect(connectedUrl, 'https://file4base.local:3443');
    });
  });
}
