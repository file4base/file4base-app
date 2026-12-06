// Whether related records go on past a page is what the server says (#206),
// not a guess from the page being full: a page exactly full with nothing after
// it has no more, one or more records after it does, one-away and batched alike.

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:flutter_test/flutter_test.dart';

const _tasks = TableModel(
  id: 'tbl-t',
  name: 'tasks',
  displayName: 'Tasks',
  columns: [
    ColumnModel(
      id: 't-id',
      tableId: 'tbl-t',
      name: 'id',
      displayName: 'id',
      fieldType: 'TEXT',
      isPrimaryKey: true,
    ),
    ColumnModel(
      id: 't-code',
      tableId: 'tbl-t',
      name: 'code',
      displayName: 'code',
      fieldType: 'TEXT',
    ),
  ],
);

const _notes = TableModel(
  id: 'tbl-n',
  name: 'notes',
  displayName: 'Notes',
  columns: [
    ColumnModel(
      id: 'n-task',
      tableId: 'tbl-n',
      name: 'task_code',
      displayName: 'task_code',
      fieldType: 'TEXT',
    ),
  ],
);

const _tasksOccurrence = TableOccurrenceModel(
  id: 'occ-t',
  baseTableId: 'tbl-t',
  name: 'Tasks',
  xPos: 0,
  yPos: 0,
);
const _notesOccurrence = TableOccurrenceModel(
  id: 'occ-n',
  baseTableId: 'tbl-n',
  name: 'Notes',
  xPos: 300,
  yPos: 0,
);

const _taskNotes = RelationshipModel(
  id: 'rel-notes',
  name: 'Task_Notes',
  leftOccurrenceId: 'occ-t',
  leftColumnId: 't-code',
  rightOccurrenceId: 'occ-n',
  rightColumnId: 'n-task',
);

const _notesTarget = RelatedTarget(
  relationship: _taskNotes,
  occurrence: _notesOccurrence,
  table: _notes,
);

/// Answers one-away reads with [limit] records (or fewer when [available] says),
/// and says [serverMore] about them as the server would.
class _MoreApi extends ApiClient {
  _MoreApi({
    this.available = 1000,
    this.serverMore = false,
    this.batchMore = false,
  }) : super(baseUrl: 'http://localhost:1');

  final int available;
  final bool serverMore;
  final bool batchMore;

  @override
  Future<RelatedRowsPage> listRelatedRows(
    String table,
    String id, {
    required String relationshipId,
    String? occurrence,
    String? side,
    List<String>? sort,
    int limit = 100,
    int offset = 0,
  }) async => (
    records: [
      for (var i = 0; i < limit && i < available; i++) {'id': 'n$i'},
    ],
    more: serverMore,
  );

  @override
  Future<Map<String, RelatedRowsPage>> listRelatedRowsBatch(
    String table,
    List<String> ids, {
    required String relationshipId,
    String? occurrence,
    String? side,
    List<String>? sort,
    int limit = 100,
  }) async => {
    for (final id in ids)
      id: (
        records: [
          {'id': '$id-1'},
        ],
        more: batchMore,
      ),
  };
}

RelatedContext _context(ApiClient api, {bool batched = false}) =>
    RelatedContext(
      apiClient: api,
      fromTable: 'tasks',
      recordId: 'task-1',
      relationshipsById: const {'rel-notes': _taskNotes},
      occurrencesById: const {
        'occ-t': _tasksOccurrence,
        'occ-n': _notesOccurrence,
      },
      tablesById: const {'tbl-t': _tasks, 'tbl-n': _notes},
      formatValue: (_, raw) => '${raw ?? ''}',
      batched: batched,
    );

void main() {
  group('a one-away portal says whether more follow its page', () {
    test('a page exactly full, with nothing after it, has no more', () async {
      // A full page of 100 used to read as more: the server knows better.
      final page = await _context(
        _MoreApi(),
      ).rowsPage(_notesTarget, limit: 100);
      expect(page.records, hasLength(100));
      expect(page.more, isFalse);
    });

    test('a page the server says is followed by more says so', () async {
      final page = await _context(
        _MoreApi(serverMore: true),
      ).rowsPage(_notesTarget, limit: 5);
      expect(page.records, hasLength(5));
      expect(page.more, isTrue);
    });

    test('a short page with no more says so', () async {
      final page = await _context(
        _MoreApi(available: 3),
      ).rowsPage(_notesTarget, limit: 100);
      expect(page.records, hasLength(3));
      expect(page.more, isFalse);
    });
  });

  group('a batched portal says whether more follow its page', () {
    test('the server says more for this record', () async {
      final page = await _context(
        _MoreApi(batchMore: true),
        batched: true,
      ).rowsPage(_notesTarget, limit: 100);
      expect(page.records, hasLength(1));
      expect(page.more, isTrue);
    });

    test(
      'the server says no more for this record, though its page is full',
      () async {
        // One related record per record in the batch, and the page holds 1:
        // a full page with nothing after it.
        final page = await _context(
          _MoreApi(batchMore: false),
          batched: true,
        ).rowsPage(_notesTarget, limit: 1);
        expect(page.records, hasLength(1));
        expect(page.more, isFalse);
      },
    );
  });
}
