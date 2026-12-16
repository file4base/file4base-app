import 'dart:async';

import 'package:file4base_client/core/services/solution_storage.dart';
import 'package:flutter/foundation.dart';

/// Status of the auto-save process for display in the status bar.
enum AutoSaveStatus {
  idle, // No pending changes
  dirty, // Has unsaved structural changes (waiting for debounce)
  saving, // Currently writing to disk
  saved, // Successfully persisted
  error, // Write failed
}

/// Callback type: builds MessagePack bytes for the .f4p solution file.
typedef SolutionBytesBuilder = Future<Uint8List> Function();

/// Callback type: writes a .f4p file and returns whether persistence succeeded.
typedef SolutionFileWriter = Future<bool> Function({
  required String filename,
  required Uint8List bytes,
  required StorageDirectoryRef directoryRef,
});

/// AutoSaveService: serialized, debounced auto-save of structural solution data.
///
/// - Structural data (layouts, schemas, tables, occurrences) is saved automatically
///   to the local .f4p file within [debounceDelay] after the last change.
/// - Database row data is NEVER auto-saved; use explicit Export Data instead.
class AutoSaveService {
  AutoSaveService._({SolutionFileWriter? saveWriter})
      : _saveWriter = saveWriter ?? SolutionStorageService.saveSolutionFile;

  @visibleForTesting
  factory AutoSaveService.forTest({SolutionFileWriter? saveWriter}) =>
      AutoSaveService._(saveWriter: saveWriter);

  static final AutoSaveService instance = AutoSaveService._();

  final SolutionFileWriter _saveWriter;

  // ─── Configuration ────────────────────────────────────────────────────────

  SolutionBytesBuilder? _buildSolutionBytes;
  StorageDirectoryRef? _directory;
  String _baseName = 'Untitled';
  Duration _debounceDelay = const Duration(seconds: 3);

  bool _isDirty = false;
  bool _isSaving = false;
  bool _dirtyWhileSaving = false;
  int _sessionGen = 0;
  Completer<bool>? _activeSave;

  /// True if auto-save is configured and a directory is known.
  bool get isConfigured => _buildSolutionBytes != null && _directory != null;

  /// True if there are unsaved changes or the last save failed.
  bool get isDirty => _isDirty;

  /// Configure the service. Call after the user selects a directory or loads a solution.
  void configure({
    required SolutionBytesBuilder buildSolutionBytes,
    required StorageDirectoryRef? directory,
    required String baseName,
    Duration debounceDelay = const Duration(seconds: 3),
  }) {
    _sessionGen++;
    _debounceTimer?.cancel();
    _debounceTimer = null;
    _isDirty = false;
    _dirtyWhileSaving = false;
    _lastError = null;
    _buildSolutionBytes = buildSolutionBytes;
    _directory = directory;
    _baseName = baseName.replaceAll(RegExp(r'\.(f4p|f4b|f4data)$'), '');
    _debounceDelay = debounceDelay;
    _emitStatus(AutoSaveStatus.idle);
  }

  /// Update directory and base name (called after Save As or first save).
  void updateLocation({
    required StorageDirectoryRef directory,
    required String baseName,
  }) {
    _directory = directory;
    _baseName = baseName.replaceAll(RegExp(r'\.(f4p|f4b|f4data)$'), '');
  }

  // ─── Status Stream ────────────────────────────────────────────────────────

  final _statusController = StreamController<AutoSaveStatus>.broadcast();
  Stream<AutoSaveStatus> get statusStream => _statusController.stream;

  AutoSaveStatus _currentStatus = AutoSaveStatus.idle;
  AutoSaveStatus get currentStatus => _currentStatus;

  DateTime? _lastSavedAt;
  DateTime? get lastSavedAt => _lastSavedAt;

  String? _lastError;
  String? get lastError => _lastError;

  void _emitStatus(AutoSaveStatus status) {
    _currentStatus = status;
    if (!_statusController.isClosed) {
      _statusController.add(status);
    }
  }

  // ─── Debounce Timer ──────────────────────────────────────────────────────

  Timer? _debounceTimer;

  /// Mark solution as having unsaved structural changes.
  /// Auto-save fires after [debounceDelay] unless another call resets the timer.
  void markDirty() {
    if (_buildSolutionBytes == null) return;

    _isDirty = true;
    _debounceTimer?.cancel();
    _debounceTimer = null;

    if (_isSaving) {
      _dirtyWhileSaving = true;
      return;
    }

    _emitStatus(AutoSaveStatus.dirty);

    if (_directory == null) {
      // No directory yet — remain dirty until user does Save As
      return;
    }

    final gen = _sessionGen;
    _debounceTimer = Timer(_debounceDelay, () {
      if (gen == _sessionGen) {
        unawaited(_performAutoSave());
      }
    });
  }

  /// Flush any pending dirty state immediately (e.g., on Cmd+S).
  /// Returns true on success, false on error or if nothing can be flushed.
  Future<bool> flushNow() async {
    _debounceTimer?.cancel();
    _debounceTimer = null;

    final inFlight = _activeSave;
    if (inFlight != null) {
      final priorOk = await inFlight.future;
      if (!_isDirty) {
        return priorOk;
      }
    }

    if (!_isDirty &&
        (_currentStatus == AutoSaveStatus.idle ||
            _currentStatus == AutoSaveStatus.saved)) {
      return true;
    }

    if (_directory == null || _buildSolutionBytes == null) {
      return false;
    }

    return _performAutoSave();
  }

  Future<bool> _performAutoSave() async {
    if (_activeSave != null) {
      return _activeSave!.future;
    }
    final builder = _buildSolutionBytes;
    final dir = _directory;
    if (builder == null || dir == null) return false;

    final gen = _sessionGen;
    final fileName = '$_baseName.f4p';
    final completer = Completer<bool>();
    _activeSave = completer;
    _isSaving = true;
    _dirtyWhileSaving = false;
    _emitStatus(AutoSaveStatus.saving);

    var succeeded = false;
    try {
      final bytes = await builder();
      if (gen != _sessionGen) {
        completer.complete(false);
        return false;
      }

      final ok = await _saveWriter(
        filename: fileName,
        bytes: bytes,
        directoryRef: dir,
      );
      if (gen != _sessionGen) {
        completer.complete(false);
        return false;
      }

      if (!ok) {
        _isDirty = true;
        _lastError = 'Failed to save "$fileName"';
        _emitStatus(AutoSaveStatus.error);
        completer.complete(false);
        return false;
      }

      _lastSavedAt = DateTime.now();
      _lastError = null;
      if (_dirtyWhileSaving) {
        _isDirty = true;
        _emitStatus(AutoSaveStatus.dirty);
      } else {
        _isDirty = false;
        _emitStatus(AutoSaveStatus.saved);
      }
      debugPrint('[AutoSave] Saved "$fileName" at $_lastSavedAt');
      succeeded = true;
      completer.complete(true);
      return true;
    } on Object catch (e) {
      if (gen == _sessionGen) {
        _isDirty = true;
        _lastError = e.toString();
        _emitStatus(AutoSaveStatus.error);
      }
      debugPrint('[AutoSave] Error: $e');
      if (!completer.isCompleted) {
        completer.complete(false);
      }
      return false;
    } finally {
      _isSaving = false;
      if (identical(_activeSave, completer)) {
        _activeSave = null;
      }
      if (gen == _sessionGen && _dirtyWhileSaving && _directory != null) {
        _dirtyWhileSaving = false;
        _debounceTimer?.cancel();
        _debounceTimer = Timer(_debounceDelay, () {
          if (gen == _sessionGen) {
            unawaited(_performAutoSave());
          }
        });
      }
      if (!succeeded && !completer.isCompleted) {
        completer.complete(false);
      }
    }
  }

  /// Forgets the solution of a session that ended (signed out, closed or
  /// expired): a pending save is dropped, as the session it would read the
  /// solution through is gone. The service stays usable for the next one.
  void endSession() {
    _sessionGen++;
    _debounceTimer?.cancel();
    _debounceTimer = null;
    _isDirty = false;
    _dirtyWhileSaving = false;
    _lastError = null;
    _buildSolutionBytes = null;
    _directory = null;
    _baseName = 'Untitled';
    _emitStatus(AutoSaveStatus.idle);
  }

  /// Dispose resources. Call when the app is closing.
  void dispose() {
    _sessionGen++;
    _debounceTimer?.cancel();
    unawaited(_statusController.close());
  }
}
