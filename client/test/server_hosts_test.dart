import 'dart:convert';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/providers/locale_provider.dart';
import 'package:file4base_client/core/providers/server_hosts_provider.dart';
import 'package:file4base_client/core/services/preferences_storage.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

// The servers signed in to are remembered, as FileMaker Go's Hosts list.
ProviderContainer containerWith(InMemoryPreferencesStore store) {
  final c = ProviderContainer(overrides: [preferencesStoreProvider.overrideWithValue(store)]);
  addTearDown(c.dispose);
  return c;
}

void main() {
  test('servers are kept most recent first, once each, and can be forgotten', () async {
    final store = InMemoryPreferencesStore();
    final c = containerWith(store);
    final hosts = c.read(serverHostsProvider.notifier);

    await hosts.remember('https://a.example.com/', database: 'sales');
    await hosts.remember('https://b.example.com');
    await hosts.remember('https://a.example.com', database: 'stock');
    expect(c.read(serverHostsProvider).map((h) => '${h.url} ${h.database}'),
        ['https://a.example.com stock', 'https://b.example.com ']);

    await hosts.forget('https://b.example.com/');
    expect(c.read(serverHostsProvider).map((h) => h.url), ['https://a.example.com']);

    // Kept in the preferences, without any password.
    final saved = jsonDecode(store.readString(kServerHostsPreferenceKey)!) as List;
    expect(saved, [
      {'url': 'https://a.example.com', 'database': 'stock'},
    ]);
  });

  test('at most ten servers are remembered', () async {
    final c = containerWith(InMemoryPreferencesStore());
    for (var i = 0; i < 12; i++) {
      await c.read(serverHostsProvider.notifier).remember('https://s$i.example.com');
    }
    final urls = c.read(serverHostsProvider).map((h) => h.url).toList();
    expect(urls.length, kMaxServerHosts);
    expect(urls.first, 'https://s11.example.com');
  });

  test('the app starts on the server signed in to last', () {
    final store = InMemoryPreferencesStore({
      kServerHostsPreferenceKey: jsonEncode([
        {'url': 'https://files.example.com', 'database': 'sales'},
      ]),
    });
    expect(containerWith(store).read(serverUrlProvider), 'https://files.example.com');
    expect(containerWith(InMemoryPreferencesStore()).read(serverUrlProvider), 'http://127.0.0.1:8080');
  });

  testWidgets('the sign-in offers the saved servers and opens their last database', (tester) async {
    tester.view.physicalSize = const Size(1440, 900);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    final client = ApiClient(
      httpClient: MockClient((request) async => http.Response(
            request.url.host == 'b.example.com'
                ? '{"databases":["other","stock"],"active":""}'
                : '{"databases":["first"],"active":""}',
            200,
            headers: {'content-type': 'application/json'},
          )),
    );
    final forgotten = <String>[];
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: DatabaseLoginDialog(
          apiClient: client,
          savedServers: const [
            ServerHost(url: 'https://a.example.com'),
            ServerHost(url: 'https://b.example.com', database: 'stock'),
          ],
          onForgetServer: forgotten.add,
        ),
      ),
    ));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('login_saved_servers_button')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('https://b.example.com'));
    await tester.pumpAndSettle();
    expect(find.widgetWithText(TextFormField, 'https://b.example.com'), findsOneWidget);
    expect(find.text('stock'), findsOneWidget);

    await tester.tap(find.byKey(const Key('login_saved_servers_button')));
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('Forget this server').first);
    await tester.pumpAndSettle();
    expect(forgotten, ['https://a.example.com']);
  });
}
