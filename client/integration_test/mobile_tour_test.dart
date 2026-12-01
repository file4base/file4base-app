// A tour of File4Base Mobile on a simulator or device, against a running
// File4Base server holding a migrated solution: it signs in, then shows each
// layout asked for in Browse mode, printing `F4B_SHOT <name>` and pausing so
// that a script outside can take a screenshot (scripts/mobile_tour.sh).
//
//   flutter test integration_test/mobile_tour_test.dart -d <device> \
//     --dart-define=F4B_SERVER=http://127.0.0.1:8090 \
//     --dart-define=F4B_DATABASE=... --dart-define=F4B_USER=... \
//     --dart-define=F4B_PASSWORD=... --dart-define=F4B_LAYOUTS=Customers,Orders
//
// Nothing runs without F4B_SERVER, so the tour is skipped elsewhere.
import 'package:file4base_client/main.dart' as app;
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';

const server = String.fromEnvironment('F4B_SERVER');
const database = String.fromEnvironment('F4B_DATABASE');
const user = String.fromEnvironment('F4B_USER');
const password = String.fromEnvironment('F4B_PASSWORD');
const layouts = String.fromEnvironment('F4B_LAYOUTS');
const pauseSeconds = int.fromEnvironment('F4B_SHOT_PAUSE', defaultValue: 3);

/// Pumps for [seconds] without waiting for the app to settle: it keeps
/// timers (realtime, auto-save) that never let it.
Future<void> idle(WidgetTester tester, [double seconds = 1]) async {
  final end = DateTime.now().add(Duration(milliseconds: (seconds * 1000).round()));
  while (DateTime.now().isBefore(end)) {
    await tester.pump(const Duration(milliseconds: 100));
  }
}

Future<void> waitFor(WidgetTester tester, Finder finder, {int seconds = 20}) async {
  for (var i = 0; i < seconds * 10; i++) {
    if (finder.evaluate().isNotEmpty) return;
    await tester.pump(const Duration(milliseconds: 100));
  }
  throw TestFailure('Timed out waiting for $finder');
}

Future<void> shot(WidgetTester tester, String name) async {
  await idle(tester, 1.5);
  // The marker scripts/mobile_tour.sh reads to take the screenshot.
  // ignore: avoid_print
  print('F4B_SHOT $name');
  await idle(tester, pauseSeconds.toDouble());
}

Future<void> replaceText(WidgetTester tester, Finder field, String text) async {
  await tester.tap(field);
  await tester.pump();
  await tester.enterText(field, text);
  await tester.pump();
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('tour of File4Base Mobile', (tester) async {
    app.main();
    await waitFor(tester, find.byKey(const Key('login_api_url_field')));
    await shot(tester, '01-sign-in');

    await replaceText(tester, find.byKey(const Key('login_api_url_field')), server);
    FocusManager.instance.primaryFocus?.unfocus();
    await idle(tester);
    await tester.tap(find.byKey(const Key('login_api_connect_button')));
    await idle(tester, 3);
    await shot(tester, '01b-connected');

    // Pick the database (listed as "Solution (database)" when they differ).
    await tester.tap(find.byType(DropdownButtonFormField<String>).first);
    await idle(tester);
    await tester.tap(find.textContaining(database).last);
    await idle(tester);
    await replaceText(tester, find.widgetWithText(TextFormField, 'Username'), user);
    await replaceText(tester, find.widgetWithText(TextFormField, 'Password'), password);
    FocusManager.instance.primaryFocus?.unfocus();
    await idle(tester);
    await tester.tap(find.text('Connect & Sign In'));
    await idle(tester, 6);
    await shot(tester, '02-signed-in');

    for (final layout in layouts.split(',').where((l) => l.trim().isNotEmpty)) {
      final picker = find.byType(DropdownButton<String>);
      if (picker.evaluate().isEmpty) break;
      await tester.ensureVisible(picker.first);
      await tester.tap(picker.first);
      await idle(tester);
      final item = find.text(layout.trim());
      if (item.evaluate().isEmpty) {
        // Reported to the person running the tour.
        // ignore: avoid_print
        print('F4B_MISSING $layout');
        await tester.tapAt(Offset.zero);
        await idle(tester);
        continue;
      }
      await tester.tap(item.last);
      await idle(tester, 4);
      await shot(tester, 'layout-${layout.trim()}');
    }
  }, skip: server.isEmpty);
}
