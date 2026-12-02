import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/platform/app_platform.dart';
import 'package:file4base_client/core/widgets/file4base_menu_bar.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/features/preflight/preflight_dialog.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

// File4Base Mobile runs solutions and never designs them, as FileMaker Go.

Future<void> pumpMenuBar(WidgetTester tester, {required bool mobile, Size size = const Size(1440, 1200)}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: File4BaseMenuBar(
          activeMode: OperationalMode.browse,
          onSignOut: () {},
          onModeChanged: (_) {},
          onManageDatabase: () {},
          onOpenRemote: () {},
          onAbout: () {},
          isToolbarVisible: true,
          onToggleToolbar: (_) {},
          mobile: mobile,
        ),
      ),
    ),
  );
  await tester.pump();
}

void main() {
  tearDown(() => debugMobileAppOverride = null);

  test('the tests run as a desktop app, whatever Flutter targets', () {
    expect(isMobileApp, isFalse);
    debugMobileAppOverride = true;
    expect(isMobileApp, isTrue);
  });

  testWidgets('the mobile menus leave out design, server and local files', (tester) async {
    await pumpMenuBar(tester, mobile: true);

    for (final menu in ['File', 'Edit', 'View', 'Records', 'Scripts', 'Window', 'Help']) {
      expect(find.text(menu), findsOneWidget, reason: menu);
    }
    for (final menu in ['Insert', 'Format', 'Tools', 'Server Tools']) {
      expect(find.text(menu), findsNothing, reason: menu);
    }

    await tester.tap(find.text('File'));
    await tester.pumpAndSettle();
    for (final item in ['Open Remote...', 'Change Password...', 'Print...']) {
      expect(find.text(item), findsOneWidget, reason: item);
    }
    for (final item in ['New Database...', 'Open...', 'Save', 'Manage', 'Quit']) {
      expect(find.text(item), findsNothing, reason: item);
    }
    await tester.tapAt(Offset.zero);
    await tester.pumpAndSettle();

    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    expect(find.text('Browse Mode'), findsOneWidget);
    expect(find.text('Layout Mode'), findsNothing);
  });

  testWidgets('the desktop menus keep them', (tester) async {
    await pumpMenuBar(tester, mobile: false);
    for (final menu in ['Insert', 'Format', 'Tools', 'Server Tools']) {
      expect(find.text(menu), findsOneWidget, reason: menu);
    }
    await tester.tap(find.text('View'));
    await tester.pumpAndSettle();
    expect(find.text('Layout Mode'), findsOneWidget);
  });

  testWidgets('the mobile app goes straight to sign-in: no Docker check', (tester) async {
    debugMobileAppOverride = true;
    var proceeded = false;
    await tester.pumpWidget(MaterialApp(home: Builder(builder: (context) {
      return TextButton(
        onPressed: () => PreflightDialog.showIfNeeded(context, onProceed: () => proceeded = true),
        child: const Text('start'),
      );
    })));
    await tester.tap(find.text('start'));
    await tester.pumpAndSettle();
    expect(proceeded, isTrue);
    expect(find.text('System Requirements Check'), findsNothing);
  });

  testWidgets('the mobile sign-in opens a database on a server, never a file or a new one', (tester) async {
    debugMobileAppOverride = true;
    tester.view.physicalSize = const Size(1440, 900);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    final client = ApiClient(
      baseUrl: 'https://files.example.com',
      httpClient: MockClient((request) async => http.Response(
            '{"databases":["invoices_db"],"active":"invoices_db"}',
            200,
            headers: {'content-type': 'application/json'},
          )),
    );
    await tester.pumpWidget(MaterialApp(home: Scaffold(body: DatabaseLoginDialog(apiClient: client))));
    await tester.pumpAndSettle();

    expect(find.text('Select a database on a File4Base server'), findsOneWidget);
    expect(find.text('Load from disk...'), findsNothing);
    expect(find.byTooltip('Create New Database in PostgreSQL'), findsNothing);
    expect(find.text('Connect & Sign In'), findsOneWidget);
  });

  testWidgets('the sign-in scrolls rather than overflow when the keyboard is up', (tester) async {
    // A tablet in landscape with its on-screen keyboard open leaves about
    // 450 logical pixels above the keyboard.
    tester.view.physicalSize = const Size(1280, 450);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    final client = ApiClient(
      baseUrl: 'https://files.example.com',
      httpClient: MockClient((request) async => http.Response('{"databases":[]}', 200,
          headers: {'content-type': 'application/json'})),
    );
    await tester.pumpWidget(MaterialApp(home: Builder(builder: (context) {
      return TextButton(
        onPressed: () => showDialog<void>(context: context, builder: (_) => DatabaseLoginDialog(apiClient: client)),
        child: const Text('open'),
      );
    })));
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    await tester.scrollUntilVisible(find.text('Connect & Sign In'), 100, scrollable: find.byType(Scrollable).last);
    expect(find.text('Connect & Sign In').hitTestable(), findsOneWidget);
  });

  testWidgets('on a phone the mobile menus scroll sideways rather than being cut off', (tester) async {
    await pumpMenuBar(tester, mobile: true, size: const Size(390, 844));
    expect(tester.takeException(), isNull);
    await tester.dragUntilVisible(find.text('Help'), find.byType(SingleChildScrollView), const Offset(-100, 0));
    await tester.pumpAndSettle();
    expect(find.text('Help').hitTestable(), findsOneWidget);
  });
}
