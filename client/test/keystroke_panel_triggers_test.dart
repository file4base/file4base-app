// Keystroke and panel triggers (#195): which keys activate OnObjectKeystroke
// and OnLayoutKeystroke, what text a keystroke carries, and that keystroke
// runs answer in order, each with its own values.

import 'dart:async';

import 'package:file4base_client/features/layout_engine/layout_action_runner.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/features/layout_engine/script_trigger_runtime.dart';
import 'package:flutter_test/flutter_test.dart';

Map<String, dynamic> _trigger(String id, String event, String script) => {
      'id': id,
      'event': event,
      'type': 'perform_script',
      'script_id': script,
      'script_name': script,
      'enabled': true,
    };

void main() {
  group('which keys activate a keystroke trigger', () {
    test('on Windows, Control and Alt combinations do not', () {
      expect(keystrokeActivates(0, macOS: false), isTrue);
      expect(keystrokeActivates(kModifierShift, macOS: false), isTrue);
      expect(keystrokeActivates(kModifierCapsLock, macOS: false), isTrue);
      expect(keystrokeActivates(kModifierControl, macOS: false), isFalse);
      expect(keystrokeActivates(kModifierAlt, macOS: false), isFalse);
      expect(keystrokeActivates(kModifierShift | kModifierControl, macOS: false), isFalse);
    });

    test('on macOS, Command combinations do not, and Control or Alt do', () {
      expect(keystrokeActivates(0, macOS: true), isTrue);
      expect(keystrokeActivates(kModifierShift, macOS: true), isTrue);
      expect(keystrokeActivates(kModifierControl, macOS: true), isTrue);
      expect(keystrokeActivates(kModifierAlt, macOS: true), isTrue);
      expect(keystrokeActivates(kModifierCommand, macOS: true), isFalse);
      expect(keystrokeActivates(kModifierCommand | kModifierShift, macOS: true), isFalse);
    });
  });

  group('the text a keystroke carries', () {
    test('a typed character is what was inserted at the cursor', () {
      expect(insertedText('abc', 'abcX'), 'X');
      expect(insertedText('abc', 'abXc'), 'X');
      expect(insertedText('', 'Q'), 'Q');
    });

    test('a paste over a selection is the pasted text', () {
      expect(insertedText('hello world', 'hello there'), 'there');
    });

    test('a removal inserts nothing', () {
      expect(insertedText('abcd', 'abd'), '');
      expect(insertedText('abc', 'abc'), '');
    });
  });

  group('the event lists', () {
    test('keystroke and size events are known where they run', () {
      expect(kObjectTriggerEvents, contains('OnObjectKeystroke'));
      expect(kListTriggerEvents, contains('OnLayoutKeystroke'));
      expect(kListTriggerEvents, contains('OnLayoutSizeChange'));
    });

    test('a panel switch belongs to panel objects', () {
      expect(kPanelTriggerEvents, contains('OnPanelSwitch'));
      expect(kObjectTriggerEvents, isNot(contains('OnPanelSwitch')));
    });
  });

  group('keystroke runs', () {
    test('each keystroke runs its own script, one after another, with its own values', () async {
      final seen = <String>[];
      final gate = Completer<void>();
      var first = true;
      late ScriptTriggerRuntime runtime;
      runtime = ScriptTriggerRuntime(perform: (t) async {
        seen.add(ScriptTriggerRuntime.currentValues['TriggerKeystroke'] ?? '');
        if (first) {
          first = false;
          await gate.future;
        }
        return const LayoutActionResult.ok();
      });
      final trigger = ButtonActionModel.fromJson(_trigger('k', 'OnLayoutKeystroke', 's'));

      final a = runtime.fireKeystroke(trigger, {'TriggerKeystroke': 'a'});
      final b = runtime.fireKeystroke(trigger, {'TriggerKeystroke': 'b'});
      await Future<void>.delayed(Duration.zero);
      expect(seen, ['a'], reason: 'the second keystroke waits for the first');
      gate.complete();

      expect(await a, isTrue);
      expect(await b, isTrue);
      expect(seen, ['a', 'b']);
    });

    test('a keystroke with no trigger changes nothing', () async {
      final runtime = ScriptTriggerRuntime(perform: (t) async => const LayoutActionResult.ok());
      expect(await runtime.fireKeystroke(null, {'TriggerKeystroke': 'a'}), isTrue);
    });
  });
}
