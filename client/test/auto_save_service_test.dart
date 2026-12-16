import 'dart:async';
import 'dart:typed_data';

import 'package:file4base_client/core/services/auto_save_service.dart';
import 'package:file4base_client/core/services/solution_storage.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  const dir = StorageDirectoryRef(displayName: 'TestDir', handleOrPath: '/tmp/test');

  test('AutoSaveService debounces markDirty and saves once', () async {
    var writes = 0;
    final svc = AutoSaveService.forTest(
      saveWriter: ({required filename, required bytes, required directoryRef}) async {
        writes++;
        expect(filename, 'Demo.f4p');
        return true;
      },
    );
    addTearDown(svc.dispose);

    svc.configure(
      buildSolutionBytes: () async => Uint8List.fromList([1, 2, 3]),
      directory: dir,
      baseName: 'Demo.f4p',
      debounceDelay: const Duration(milliseconds: 30),
    );

    svc.markDirty();
    svc.markDirty();
    expect(svc.currentStatus, AutoSaveStatus.dirty);
    expect(writes, 0);

    await Future<void>.delayed(const Duration(milliseconds: 80));
    expect(writes, 1);
    expect(svc.currentStatus, AutoSaveStatus.saved);
    expect(svc.isDirty, isFalse);
    expect(svc.lastSavedAt, isNotNull);
  });

  test('AutoSaveService keeps dirty state when saveWriter returns false', () async {
    final svc = AutoSaveService.forTest(
      saveWriter: ({required filename, required bytes, required directoryRef}) async => false,
    );
    addTearDown(svc.dispose);

    svc.configure(
      buildSolutionBytes: () async => Uint8List.fromList([9]),
      directory: dir,
      baseName: 'Demo',
      debounceDelay: const Duration(milliseconds: 20),
    );

    svc.markDirty();
    final ok = await svc.flushNow();
    expect(ok, isFalse);
    expect(svc.currentStatus, AutoSaveStatus.error);
    expect(svc.isDirty, isTrue);
    expect(svc.lastSavedAt, isNull);
  });

  test('AutoSaveService schedules follow-up save when dirtied mid-save', () async {
    final firstWriteStarted = Completer<void>();
    final allowFirstWrite = Completer<bool>();
    var writes = 0;

    final svc = AutoSaveService.forTest(
      saveWriter: ({required filename, required bytes, required directoryRef}) async {
        writes++;
        if (writes == 1) {
          firstWriteStarted.complete();
          return allowFirstWrite.future;
        }
        return true;
      },
    );
    addTearDown(svc.dispose);

    svc.configure(
      buildSolutionBytes: () async => Uint8List.fromList([1]),
      directory: dir,
      baseName: 'Demo',
      debounceDelay: const Duration(milliseconds: 20),
    );

    svc.markDirty();
    final firstFlush = svc.flushNow();
    await firstWriteStarted.future;
    expect(svc.currentStatus, AutoSaveStatus.saving);

    // Dirtying while an active save runs must queue a second save after completion.
    svc.markDirty();
    allowFirstWrite.complete(true);
    expect(await firstFlush, isTrue);
    expect(svc.isDirty, isTrue);
    expect(svc.currentStatus, AutoSaveStatus.dirty);

    await Future<void>.delayed(const Duration(milliseconds: 60));
    expect(writes, 2);
    expect(svc.isDirty, isFalse);
    expect(svc.currentStatus, AutoSaveStatus.saved);
  });

  test('AutoSaveService endSession isolates in-flight save from previous session', () async {
    final writeGate = Completer<bool>();
    final writeStarted = Completer<void>();

    final svc = AutoSaveService.forTest(
      saveWriter: ({required filename, required bytes, required directoryRef}) async {
        writeStarted.complete();
        return writeGate.future;
      },
    );
    addTearDown(svc.dispose);

    svc.configure(
      buildSolutionBytes: () async => Uint8List.fromList([1]),
      directory: dir,
      baseName: 'OldSession',
      debounceDelay: const Duration(milliseconds: 20),
    );

    svc.markDirty();
    final oldFlush = svc.flushNow();
    await writeStarted.future;

    // Session ends before the write finishes.
    svc.endSession();
    expect(svc.currentStatus, AutoSaveStatus.idle);
    expect(svc.isDirty, isFalse);

    writeGate.complete(true);
    expect(await oldFlush, isFalse);
    expect(svc.currentStatus, AutoSaveStatus.idle);
    expect(svc.lastSavedAt, isNull);
  });
}
