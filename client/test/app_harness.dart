import 'dart:convert';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/providers/locale_provider.dart';
import 'package:file4base_client/core/services/preferences_storage.dart';
import 'package:file4base_client/features/auth/sign_in_gate.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

// The app as it starts, on a fake File4Base server, for the tests that go
// through the sign-in (SignInGate) to the workspace.

/// A File4Base server for the app under test.
class FakeServer {
  FakeServer({this.setUp = true});

  /// What `GET /api/v1/server/setup` answers; null answers 404, as a server
  /// from before the endpoint.
  bool? setUp;
  final List<String> requests = [];

  ApiClient client(String baseUrl) => ApiClient(
        baseUrl: baseUrl,
        httpClient: MockClient((request) async {
          requests.add('${request.method} ${request.url.path}');
          http.Response json(Object body, [int status = 200]) =>
              http.Response(jsonEncode(body), status, headers: {'content-type': 'application/json'});
          switch ('${request.method} ${request.url.path}') {
            case 'GET /api/v1/server/setup':
              return setUp == null ? json({'title': 'Not Found'}, 404) : json({'set_up': setUp});
            case 'GET /api/v1/databases':
              return json({'databases': ['test_db'], 'active': 'test_db'});
            case 'POST /api/v1/auth/login':
              return json({
                'status': 'ok',
                'database': 'test_db',
                'token': 'session-token',
                'user': {'id': 'u1', 'username': 'admin', 'role': 'owner'},
              });
            case 'GET /healthz':
              return json({'status': 'pass', 'engine': 'sqlite'});
            case 'POST /api/v1/auth/logout':
              return http.Response('', 204);
          }
          return json({'title': 'Not Found'}, 404);
        }),
      );
}

/// Pumps the app as it starts, on [server] at [serverUrl].
Future<List<Uri>> pumpApp(
  WidgetTester tester,
  FakeServer server, {
  bool web = false,
  String serverUrl = 'http://127.0.0.1:8080',
}) async {
  tester.view.physicalSize = const Size(1440, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  final opened = <Uri>[];
  final client = server.client(serverUrl);
  await tester.pumpWidget(ProviderScope(
    overrides: [
      preferencesStoreProvider.overrideWithValue(InMemoryPreferencesStore()),
      apiClientProvider.overrideWithValue(client),
      isWebClientProvider.overrideWithValue(web),
      openUrlProvider.overrideWithValue((url) async => opened.add(url)),
    ],
    child: const File4BaseApp(),
  ));
  await tester.pump();
  await tester.pump();
  return opened;
}

/// Signs in on the full-page sign-in.
Future<void> signIn(WidgetTester tester) async {
  await tester.pumpAndSettle();
  await tester.enterText(find.widgetWithText(TextFormField, 'Password'), 'secret');
  await tester.tap(find.text('Connect & Sign In'));
  await tester.pump();
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 100));
}
