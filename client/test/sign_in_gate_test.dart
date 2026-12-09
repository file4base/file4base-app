import 'dart:async';

import 'package:file4base_client/core/system/environment_checker.dart';
import 'package:file4base_client/core/widgets/file4base_menu_bar.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/features/auth/sign_in_gate.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'app_harness.dart';

// An anonymous user sees only a full-page sign-in; the workspace exists only
// once a solution is signed in to; a server not set up yet sends the user to
// its console's first-run setup instead.

void expectNoWorkspace() {
  expect(find.byType(WorkspaceShell), findsNothing);
  expect(find.byType(File4BaseMenuBar), findsNothing);
}

void main() {
  setUp(() => EnvironmentChecker.isTestMode = true);
  tearDown(() => EnvironmentChecker.isTestMode = false);

  test('the console of a server is its /admin/ page', () {
    expect(serverConsoleUrl('http://localhost:3000').toString(), 'http://localhost:3000/admin/');
    expect(serverConsoleUrl('https://files.example.com/').toString(), 'https://files.example.com/admin/');
  });

  testWidgets('Web Client, server not set up: the browser goes to /admin/, no sign-in, no workspace',
      (tester) async {
    final server = FakeServer(setUp: false);
    final opened = await pumpApp(tester, server, web: true, serverUrl: 'http://localhost:3000');
    // The page waits for the browser to leave: it never settles.
    await tester.pump();
    await tester.pump();

    expect(opened, [Uri.parse('http://localhost:3000/admin/')]);
    expect(find.byKey(const Key('gate_redirecting')), findsOneWidget);
    expect(find.byType(DatabaseLoginDialog), findsNothing);
    expectNoWorkspace();
    expect(server.requests, isNot(contains('GET /api/v1/databases')));
  });

  testWidgets('desktop, server not set up: a full page with the console, no sign-in, no workspace',
      (tester) async {
    final server = FakeServer(setUp: false);
    final opened = await pumpApp(tester, server);
    await tester.pumpAndSettle();

    expect(find.byType(ServerSetupRequiredPage), findsOneWidget);
    expect(find.text('This server has not been set up yet'), findsOneWidget);
    expect(find.text('http://127.0.0.1:8080/admin/'), findsOneWidget);
    expect(find.byType(DatabaseLoginDialog), findsNothing);
    expect(find.byType(Dialog), findsNothing);
    expectNoWorkspace();

    await tester.tap(find.byKey(const Key('setup_open_console')));
    await tester.pump();
    expect(opened, [Uri.parse('http://127.0.0.1:8080/admin/')]);

    // Once the administrator exists, checking again offers the sign-in.
    server.setUp = true;
    await tester.tap(find.byKey(const Key('setup_check_again')));
    await tester.pumpAndSettle();
    expect(find.byType(ServerSetupRequiredPage), findsNothing);
    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    expectNoWorkspace();
  });

  testWidgets('server set up, anonymous: only the full-page sign-in, no menu bar, no workspace, no dialog',
      (tester) async {
    await pumpApp(tester, FakeServer());
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('gate_sign_in')), findsOneWidget);
    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    // A page, not a dialog over something else: no route but the home one,
    // no Cancel to dismiss it into an empty workspace.
    expect(find.byType(Dialog), findsNothing);
    expect(find.text('Cancel'), findsNothing);
    expectNoWorkspace();
    // The desktop app asks for its server address.
    expect(find.byKey(const Key('login_api_url_field')), findsOneWidget);
  });

  testWidgets('Web Client, server set up: the sign-in never asks for a server address', (tester) async {
    final server = FakeServer();
    await pumpApp(tester, server, web: true, serverUrl: 'http://localhost:3000');
    await tester.pumpAndSettle();

    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    expect(find.byKey(const Key('login_api_url_field')), findsNothing);
    expect(find.text('API Server URL'), findsNothing);
    expectNoWorkspace();
  });

  testWidgets('a server from before the setup endpoint still gets the sign-in', (tester) async {
    await pumpApp(tester, FakeServer(setUp: null));
    await tester.pumpAndSettle();
    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    expectNoWorkspace();
  });

  testWidgets('signed in: the workspace; signed out: back to the full-page sign-in', (tester) async {
    final server = FakeServer();
    await pumpApp(tester, server);
    await signIn(tester);

    expect(server.requests, contains('POST /api/v1/auth/login'));
    expect(find.byType(WorkspaceShell), findsOneWidget);
    expect(find.byType(File4BaseMenuBar), findsOneWidget);
    expect(find.byType(DatabaseLoginDialog), findsNothing);

    await tester.tap(find.text('File'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Sign Out (Lock Session)'));
    await tester.pump();
    await tester.pump();

    expect(server.requests, contains('POST /api/v1/auth/logout'));
    expect(find.byKey(const Key('gate_sign_in')), findsOneWidget);
    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    expectNoWorkspace();
    // Let the snack bar and the sign-in's reload finish.
    await tester.pumpAndSettle(const Duration(seconds: 3));
  });

  testWidgets('a session the server ends returns to the full-page sign-in', (tester) async {
    final server = FakeServer();
    await pumpApp(tester, server);
    await signIn(tester);
    expect(find.byType(WorkspaceShell), findsOneWidget);

    // A dialog of the workspace is open when the server ends the session.
    final shell = tester.element(find.byType(WorkspaceShell));
    unawaited(showDialog<void>(context: shell, builder: (_) => const AlertDialog(title: Text('left open'))));
    await tester.pumpAndSettle();
    expect(find.text('left open'), findsOneWidget);

    ProviderScope.containerOf(shell).read(sessionExpiredProvider.notifier).notify();
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    expect(find.byType(DatabaseLoginDialog), findsOneWidget);
    expect(find.text('left open'), findsNothing);
    expect(find.byType(Dialog), findsNothing);
    expectNoWorkspace();
    await tester.pumpAndSettle(const Duration(seconds: 5));
  });
}
