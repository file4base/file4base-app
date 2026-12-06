// #237 — a button in a portal row runs with that row active, as a click in
// a row outside its fields selects it in FileMaker: the row is the active
// portal row and its related record the current record of the portal's
// occurrence, while the layout's record stays the current record. A script
// parameter the server evaluates reads the row; Delete Portal Row, Set
// Field and Go to Related Record act on it; a popover button opens its
// popover in the row.
import 'dart:async';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/main.dart' show OperationalMode;
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

const _projects = TableModel(id: 't-projects', name: 'projects', displayName: 'Projects', columns: [
  ColumnModel(id: 'p0', tableId: 't-projects', name: 'id', displayName: 'ID', fieldType: 'TEXT', isPrimaryKey: true),
  ColumnModel(id: 'p1', tableId: 't-projects', name: 'code', displayName: 'Code', fieldType: 'TEXT'),
  ColumnModel(id: 'p2', tableId: 't-projects', name: 'title', displayName: 'Title', fieldType: 'TEXT'),
]);

const _steps = TableModel(id: 't-steps', name: 'steps', displayName: 'Steps', columns: [
  ColumnModel(id: 's0', tableId: 't-steps', name: 'id', displayName: 'ID', fieldType: 'TEXT', isPrimaryKey: true),
  ColumnModel(id: 's1', tableId: 't-steps', name: 'code', displayName: 'Code', fieldType: 'TEXT'),
  ColumnModel(id: 's2', tableId: 't-steps', name: 'label', displayName: 'Label', fieldType: 'TEXT'),
]);

const _relationship = RelationshipModel(
  id: 'rel-1',
  name: 'projects_steps',
  leftOccurrenceId: 'occ-projects',
  leftColumnId: 'p1',
  rightOccurrenceId: 'occ-steps',
  rightColumnId: 's1',
  allowCreation: true,
);

Map<String, dynamic> _step(int n, String type, [Map<String, dynamic> params = const {}]) =>
    {'id': 's$n', 'sequence_idx': n, 'step_type': type, 'params': params, 'is_enabled': true};

ScriptModel _script(String id, List<Map<String, dynamic>> steps) =>
    ScriptModel.fromJson({'id': id, 'name': id, 'is_active': true, 'steps': steps});

class _Api extends ApiClient {
  _Api([this.scripts = const {}]) : super(baseUrl: 'http://localhost:1');
  final Map<String, ScriptModel> scripts;
  final List<String> ran = [];
  final List<(String, Map<String, dynamic>, bool)> updates = [];
  final List<String> deletes = [];
  final List<({String? recordId, String? occurrence, Map<String, String>? portalRow})> evaluated = [];
  final List<Map<String, dynamic>> projects = [
    {'id': 'p-1', 'code': 'P', 'title': 'Alpha'},
    {'id': 'p-2', 'code': 'Q', 'title': 'Beta'},
  ];
  final List<Map<String, dynamic>> children = [
    {'id': 'r1', 'code': 'P', 'label': 'Plan'},
    {'id': 'r2', 'code': 'P', 'label': 'Build'},
    {'id': 'r3', 'code': 'P', 'label': 'Ship'},
    {'id': 'q1', 'code': 'Q', 'label': 'Draft'},
  ];

  List<Map<String, dynamic>> _related(String id) {
    final code = projects.firstWhere((p) => p['id'] == id)['code'];
    return [for (final r in children.where((c) => c['code'] == code)) Map<String, dynamic>.of(r)];
  }

  @override
  Future<List<RelationshipModel>> listRelationships() async => const [_relationship];

  @override
  Future<List<TableOccurrenceModel>> listOccurrences() async => const [
        TableOccurrenceModel(id: 'occ-projects', baseTableId: 't-projects', name: 'Projects', xPos: 0, yPos: 0),
        TableOccurrenceModel(id: 'occ-steps', baseTableId: 't-steps', name: 'Steps', xPos: 0, yPos: 0),
      ];

  @override
  Future<List<TableModel>> listTables() async => const [_projects, _steps];

  @override
  Future<List<ValueListModel>> listValueLists() async => const [];

  @override
  Future<List<Map<String, dynamic>>> listRows(String table,
          {int limit = 100, int offset = 0, String? sortBy, bool sortAsc = true, List<String>? sort}) async =>
      [for (final r in table == 'steps' ? children : projects) Map<String, dynamic>.of(r)];

  @override
  Future<List<Map<String, dynamic>>> listAllRows(String table, {void Function(int fetched)? onProgress}) =>
      listRows(table);

  @override
  Future<RelatedRowsPage> listRelatedRows(String table, String id,
          {required String relationshipId,
          String? occurrence,
          String? side,
          List<String>? sort,
          int limit = 100,
          int offset = 0}) async {
    if (logging) log.add('related $id');
    return (records: _related(id), more: false);
  }

  @override
  Future<Map<String, RelatedRowsPage>> listRelatedRowsBatch(String table, List<String> ids,
          {required String relationshipId, String? occurrence, String? side, List<String>? sort, int limit = 100}) async =>
      {for (final id in ids) id: (records: _related(id), more: false)};

  /// The server knows `Tag ( text )`; the client does not.
  @override
  Future<List<EvaluationModel>> evaluateExpressions(String table,
      {required List<String> expressions,
      String? recordId,
      String resultType = 'Text',
      Map<String, String>? variables,
      Map<String, Object?>? get,
      Map<String, Object?>? values,
      String? occurrence,
      Map<String, String>? portalRow}) async {
    evaluated.add((recordId: recordId, occurrence: occurrence, portalRow: portalRow));
    final row = children.where((c) => c['id'] == portalRow?['record_id']).firstOrNull;
    return [for (final e in expressions) EvaluationModel(expression: e, text: '${row?['label'] ?? 'first'}!')];
  }

  /// While set, a save waits for it.
  Completer<void>? gate;
  int reads = 0;

  @override
  Future<Map<String, dynamic>> getRow(String table, String id) async {
    reads++;
    return Map<String, dynamic>.of((table == 'steps' ? children : projects).firstWhere((r) => r['id'] == id));
  }

  @override
  Future<Map<String, dynamic>> updateRow(String table, String id, Map<String, dynamic> values,
      {bool script = false, bool overrideValidation = false}) async {
    await gate?.future;
    updates.add((id, Map.of(values), script));
    if (logging) log.add('update $table/$id');
    final list = table == 'projects' ? projects : children;
    final i = list.indexWhere((c) => c['id'] == id);
    list[i] = {...list[i], ...values};
    return Map<String, dynamic>.of(list[i]);
  }

  /// What reached the server, in order, once [logging].
  bool logging = false;
  final List<String> log = [];
  final List<Map<String, dynamic>> created = [];

  @override
  Future<Map<String, dynamic>> createRelatedRow(String table, String id,
      {required String relationshipId, String? occurrence, String? side, Map<String, dynamic> values = const {}}) async {
    final code = projects.firstWhere((p) => p['id'] == id)['code'];
    final row = {'id': 'n${children.length}', 'code': code, ...values};
    children.add(row);
    created.add(values);
    return Map<String, dynamic>.of(row);
  }

  /// Hide conditions, evaluated: each call counted, nothing hidden.
  int hideEvaluations = 0;

  @override
  Future<Map<String, List<EvaluationModel>?>> evaluateForRecords(String table,
      {required List<String> expressions,
      required List<String> recordIds,
      String? occurrence,
      String resultType = 'Text',
      List<ConditionSelf?>? self,
      EvaluationContext? context}) async {
    if (table == 'projects') hideEvaluations++;
    return {
      for (final id in recordIds) id: [for (final e in expressions) EvaluationModel(expression: e, text: '0')],
    };
  }

  @override
  Future<void> deleteRow(String table, String id) async {
    deletes.add('$table/$id');
    (table == 'projects' ? projects : children).removeWhere((c) => c['id'] == id);
  }

  @override
  Future<ScriptModel> getScript(String id, {String? database}) async {
    ran.add(id);
    return scripts[id]!;
  }
}

/// A Projects layout whose portal of steps has, in its row, the label and
/// a button running [action] (a popover button when [popover]).
LayoutDefinitionModel _projectsLayout(Map<String, dynamic>? action,
        {bool popover = false, String? buttonText, List<Map<String, dynamic>> extra = const [], bool creates = false}) =>
    LayoutDefinitionModel.fromJson({
      'id': 'l-projects',
      'name': 'Projects',
      'table_occurrence': 'Projects',
      'objects': [
        {'id': 'f-code', 'type': 'field', 'x': 40, 'y': 20, 'width': 200, 'height': 30, 'field_binding': {'field_name': 'code'}},
        {'id': 'f-title', 'type': 'field', 'x': 260, 'y': 20, 'width': 200, 'height': 30, 'field_binding': {'field_name': 'title'}},
        ...extra,
        {
          'id': 'portal-steps',
          'type': 'portal',
          'name': 'StepsPortal',
          'x': 40,
          'y': 80,
          'width': 400,
          'height': 150,
          'portal_config': PortalConfigModel(relationshipId: 'rel-1', occurrence: 'Steps', allowCreation: creates).toJson(),
        },
        {'id': 'f-label', 'type': 'field', 'x': 50, 'y': 85, 'width': 200, 'height': 24, 'field_binding': {'field_name': 'label'}},
        {
          'id': 'b-row',
          'type': popover ? 'popover_button' : 'button',
          'x': 300,
          'y': 85,
          'width': 60,
          'height': 24,
          'text': buttonText ?? 'Go',
          if (popover) 'default_panel': -1,
          if (action != null) 'action': action,
        },
        if (popover) ...[
          {
            'id': 'pop-back',
            'type': 'rect',
            'x': 500,
            'y': 80,
            'width': 220,
            'height': 60,
            'panel': {'control': 'b-row', 'index': 0},
          },
          {
            'id': 'pop-label',
            'type': 'field',
            'x': 510,
            'y': 90,
            'width': 200,
            'height': 24,
            'panel': {'control': 'b-row', 'index': 0},
            'field_binding': {'field_name': 'label', 'table_occurrence': 'Steps', 'relationship_id': 'rel-1'},
          },
        ],
      ],
    });

final _stepDetail = LayoutDefinitionModel.fromJson({
  'id': 'l-steps',
  'name': 'Step Detail',
  'table_occurrence': 'Steps',
  'objects': [
    {'id': 'f-step-label', 'type': 'field', 'x': 40, 'y': 20, 'width': 200, 'height': 30, 'field_binding': {'field_name': 'label'}},
  ],
});

/// A window that goes to the layouts it knows, as the app's does.
class _Window extends StatefulWidget {
  const _Window({required this.api, required this.layout, required this.browser, super.key});
  final _Api api;
  final LayoutDefinitionModel layout;
  final GlobalKey<DataBrowserWidgetState> browser;

  @override
  State<_Window> createState() => _WindowState();
}

class _WindowState extends State<_Window> {
  late LayoutDefinitionModel layout = widget.layout;

  @override
  Widget build(BuildContext context) => MaterialApp(
        home: Scaffold(
          body: DataBrowserWidget(
            key: widget.browser,
            table: layout.tableOccurrence == 'Steps' ? _steps : _projects,
            apiClient: widget.api,
            mode: OperationalMode.browse,
            layout: layout,
            onGoToLayout: (name) {
              final to = [widget.layout, _stepDetail].where((l) => l.name == name).firstOrNull;
              if (to != null) setState(() => layout = to);
              return to != null;
            },
          ),
        ),
      );
}

Future<DataBrowserWidgetState> _pump(WidgetTester tester, _Api api, LayoutDefinitionModel layout) async {
  tester.view.physicalSize = const Size(1400, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  final key = GlobalKey<DataBrowserWidgetState>();
  await tester.pumpWidget(_Window(key: UniqueKey(), api: api, layout: layout, browser: key));
  await tester.pumpAndSettle();
  return key.currentState!;
}

Finder _button(int row) => find.byKey(ValueKey('portal-button-b-row-$row'));

/// Taps the button of [row] and lets what it runs finish.
Future<void> _press(WidgetTester tester, int row) async {
  await tester.tap(_button(row));
  for (var i = 0; i < 20; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('a row button runs its script with that row active and the layout record current', (tester) async {
    final api = _Api({
      'mark': _script('mark', [
        _step(1, 'Set Field', {
          'field': 'label',
          'field_table': 'Steps',
          'value': 'Get ( ScriptParameter ) & "/" & Get ( ActivePortalRowNumber ) & "/" & Get ( LayoutTableName )',
          'value_is_calculation': true,
        }),
      ]),
    });
    final state = await _pump(tester, api, _projectsLayout({
      'type': 'perform_script',
      'script_id': 'mark',
      'script_name': 'mark',
      'parameter': 'Tag ( Steps::label )',
    }));
    expect(_button(2), findsOneWidget);

    await _press(tester, 2);
    expect(api.ran, ['mark']);
    // The parameter, evaluated by the server on the layout's record with
    // the row as the current record of the portal's occurrence.
    final asked = api.evaluated.single;
    expect(asked.recordId, 'p-1');
    expect(asked.occurrence, 'occ-projects');
    expect(asked.portalRow, {'occurrence': 'occ-steps', 'record_id': 'r2'});
    final (id, values, script) = api.updates.single;
    expect((id, values['label'], script), ('r2', 'Build!/2/Projects', true),
        reason: "Set Field writes the row clicked; Get(LayoutTableName) stays the layout's");
    expect(state.currentRecord?['id'], 'p-1', reason: 'the layout record stays the current one');
    expect(state.actionActivePortalRowNumber, 2);
  });

  testWidgets('a single-step Delete Portal Row button deletes its own row, never the record in hand',
      (tester) async {
    final api = _Api();
    final state = await _pump(
        tester, api, _projectsLayout({'type': 'single_step', 'step_type': 'delete_portal_row', 'params': {'dialog': false}}));
    await _press(tester, 3);
    expect(api.deletes, ['steps/r3']);
    expect(state.currentRecord?['id'], 'p-1');
    expect(_button(3), findsNothing, reason: 'the portal reads its rows again');
  });

  testWidgets('a Delete Portal Row on the second record keeps it current and the found set whole', (tester) async {
    final api = _Api();
    final state = await _pump(
        tester, api, _projectsLayout({'type': 'single_step', 'step_type': 'delete_portal_row', 'params': {'dialog': false}}));
    await state.actionGoToRecord('next');
    await tester.pumpAndSettle();
    expect(state.currentRecord?['id'], 'p-2');
    await _press(tester, 1);
    expect(api.deletes, ['steps/q1']);
    expect(state.currentRecord?['id'], 'p-2', reason: 'the record in hand is read again in place');
    expect(state.actionFoundCount, 2);
    expect(api.reads, greaterThan(0));
  });

  testWidgets('a save already sent ends before the button runs', (tester) async {
    final api = _Api({
      'noop': _script('noop', [_step(1, 'Set Variable', {'name': r'$x', 'value': '1'})]),
    });
    await _pump(tester, api, _projectsLayout({'type': 'perform_script', 'script_id': 'noop', 'script_name': 'noop'}));
    api.gate = Completer<void>();
    await tester.enterText(find.byKey(const ValueKey('portal-cell-r1-label')), 'Plan it');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await tester.pump();
    await tester.tap(_button(1));
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(api.ran, isEmpty, reason: 'the script waits for the save in flight');
    api.gate!.complete();
    await _press(tester, 1);
    expect(api.updates.first.$2['label'], 'Plan it');
    expect(api.ran.first, 'noop');
  });

  testWidgets('what was typed in a row is written before the button runs, and the record is not committed',
      (tester) async {
    final api = _Api({
      'noop': _script('noop', [_step(1, 'Set Variable', {'name': r'$x', 'value': '1'})]),
    });
    await _pump(tester, api, _projectsLayout({'type': 'perform_script', 'script_id': 'noop', 'script_name': 'noop'}));
    await tester.enterText(find.byKey(const ValueKey('portal-cell-r1-label')), 'Plan it');
    await tester.pump();
    expect(api.updates, isEmpty, reason: 'still waiting to be saved');
    await _press(tester, 1);
    final (id, values, script) = api.updates.first;
    expect((id, values['label'], script), ('r1', 'Plan it', false));
    expect(api.ran, ['noop']);
  });

  testWidgets('Go to Related Record from a row shows the related records with that row current', (tester) async {
    final api = _Api();
    final key = GlobalKey<DataBrowserWidgetState>();
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    await tester.pumpWidget(_Window(
      api: api,
      browser: key,
      layout: _projectsLayout({
        'type': 'single_step',
        'step_type': 'go_to_related_record',
        'params': {'related_table': 'Steps', 'layout_name': 'Step Detail', 'show_only_related': true},
      }),
    ));
    await tester.pumpAndSettle();
    await _press(tester, 2);
    final state = key.currentState!;
    expect(state.widget.layout?.name, 'Step Detail');
    expect(state.currentRecord?['id'], 'r2', reason: "the row's related record is made current");
    expect(state.actionFoundCount, 3, reason: 'the records related to the project, not every step');
  });

  testWidgets('Go to Related Record without a row active, and matching the found set', (tester) async {
    final api = _Api();
    final state = await _pump(tester, api, _projectsLayout(null));
    final went = state.actionGoToRelatedRecord(relatedTable: 'Steps', layoutName: 'Step Detail', matchFoundSet: true);
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(await went, 0);
    expect(state.currentRecord?['id'], 'r1', reason: 'the first related record');
    expect(state.actionFoundCount, 4, reason: 'the steps of both projects of the found set');

    // On a layout of another table than the related one: refused, and said.
    final back = await _pump(tester, api, _projectsLayout(null));
    expect(await back.actionGoToRelatedRecord(relatedTable: 'Steps'), 3);
    expect(back.goToRelatedRecordMessage, contains('layout of their table'));
    expect(await back.actionGoToRelatedRecord(relatedTable: 'Nowhere', layoutName: 'Step Detail'), 101);

    // A layout with neither portal nor related field reads the graph then.
    final bare = await _pump(
        tester,
        api,
        LayoutDefinitionModel.fromJson({
          'id': 'l-bare',
          'name': 'Projects',
          'table_occurrence': 'Projects',
          'objects': [
            {'id': 'f-code', 'type': 'field', 'x': 40, 'y': 20, 'width': 200, 'height': 30, 'field_binding': {'field_name': 'code'}},
          ],
        }));
    final bareWent = bare.actionGoToRelatedRecord(relatedTable: 'Steps', layoutName: 'Step Detail');
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(await bareWent, 0);
    expect(bare.currentRecord?['id'], 'r1');
  });

  testWidgets("a popover button in a row opens its popover with that row's related record", (tester) async {
    final api = _Api();
    final state = await _pump(tester, api, _projectsLayout(null, popover: true));
    Finder shown(String rowId) =>
        find.byWidgetPredicate((w) => w is RelatedFieldView && w.object.id == 'pop-label' && w.row?['id'] == rowId);
    expect(find.byWidgetPredicate((w) => w is RelatedFieldView && w.object.id == 'pop-label'), findsNothing);

    await _press(tester, 3);
    expect(shown('r3'), findsOneWidget);
    expect(find.descendant(of: shown('r3'), matching: find.text('Ship')), findsOneWidget);
    expect(state.actionActivePortalRowNumber, 3);

    await _press(tester, 1);
    expect(shown('r1'), findsOneWidget, reason: "another row's button shows that row");
    await _press(tester, 1);
    expect(find.byWidgetPredicate((w) => w is RelatedFieldView && w.object.id == 'pop-label'), findsNothing,
        reason: 'the same row closes it');
  });

  testWidgets('Delete Record from a row button deletes the row, and outside a row the record in hand',
      (tester) async {
    final api = _Api();
    final state = await _pump(
        tester, api, _projectsLayout({'type': 'single_step', 'step_type': 'delete_record', 'params': {'dialog': false}}));
    await _press(tester, 2);
    expect(api.deletes, ['steps/r2'], reason: 'the active row\'s related record, never its parent');
    expect(state.currentRecord?['id'], 'p-1');
    expect(api.projects, hasLength(2));

    // A click on the record outside the portal leaves the row: the record.
    await tester.tap(find.widgetWithText(TextField, 'Alpha'));
    await tester.pumpAndSettle();
    expect(state.actionActivePortalRowNumber, 0);
    await state.actionDeleteRecord(confirm: false);
    await tester.pumpAndSettle();
    expect(api.deletes.last, 'projects/p-1');
  });

  testWidgets('a button without an action does nothing, whatever its label', (tester) async {
    final api = _Api();
    final state = await _pump(tester, api, _projectsLayout(null, buttonText: 'Delete'));
    await _press(tester, 1);
    expect(api.deletes, isEmpty, reason: 'a label is never read as a command');
    expect(state.currentRecord?['id'], 'p-1');
    expect(state.actionActivePortalRowNumber, 1, reason: 'the click still selects the row');
  });

  testWidgets('Go to Related Record in a new window is refused, and the window stays', (tester) async {
    final api = _Api();
    final state = await _pump(
        tester,
        api,
        _projectsLayout({
          'type': 'single_step',
          'step_type': 'go_to_related_record',
          'params': {'related_table': 'Steps', 'layout_name': 'Step Detail', 'new_window': true},
        }));
    await _press(tester, 2);
    expect(state.widget.layout?.name, 'Projects');
    expect(state.currentRecord?['id'], 'p-1');
    expect(await state.actionGoToRelatedRecord(relatedTable: 'Steps', layoutName: 'Step Detail', newWindow: true), 3);
    expect(state.goToRelatedRecordMessage, contains('new window'));
  });

  testWidgets('Go to Related Record commits what was typed in the record before it reads the related records',
      (tester) async {
    final api = _Api();
    await _pump(
        tester,
        api,
        _projectsLayout({
          'type': 'single_step',
          'step_type': 'go_to_related_record',
          'params': {'related_table': 'Steps', 'layout_name': 'Step Detail', 'show_only_related': true},
        }));
    await tester.enterText(find.widgetWithText(TextField, 'Alpha'), 'Gamma');
    await tester.pump();
    api.logging = true;
    await _press(tester, 2);
    expect(api.log.first, 'update projects/p-1', reason: 'the record is committed as it is left');
    expect(api.projects.first['title'], 'Gamma');
  });

  testWidgets('a popover opened from a row closes once another row is active, or its row is deleted',
      (tester) async {
    final api = _Api();
    final state = await _pump(tester, api, _projectsLayout(null, popover: true));
    Finder popover() => find.byWidgetPredicate((w) => w is RelatedFieldView && w.object.id == 'pop-label');
    await _press(tester, 3);
    expect(popover(), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('portal-cell-r1-label')));
    await tester.pumpAndSettle();
    expect(popover(), findsNothing, reason: 'another row is the active one');

    await _press(tester, 2);
    expect(popover(), findsOneWidget);
    expect(await state.actionDeletePortalRow(confirm: false), 0);
    await tester.pumpAndSettle();
    expect(popover(), findsNothing, reason: 'its row is gone');
  });

  testWidgets('a row deleted reads again the related fields and hide conditions outside the portal',
      (tester) async {
    final api = _Api();
    await _pump(
        tester,
        api,
        _projectsLayout({'type': 'single_step', 'step_type': 'delete_portal_row', 'params': {'dialog': false}}, extra: [
          {
            'id': 'f-first',
            'type': 'field',
            'x': 500,
            'y': 300,
            'width': 200,
            'height': 24,
            'field_binding': {'field_name': 'label', 'table_occurrence': 'Steps', 'relationship_id': 'rel-1'},
          },
          {'id': 'r-flag', 'type': 'rect', 'x': 500, 'y': 340, 'width': 20, 'height': 20, 'hide_when': 'Count ( Steps::label ) < 3'},
        ]));
    Finder first(String text) => find.descendant(
        of: find.byWidgetPredicate((w) => w is RelatedFieldView && w.object.id == 'f-first'), matching: find.text(text));
    expect(first('Plan'), findsOneWidget);
    final before = api.hideEvaluations;
    await _press(tester, 1);
    expect(api.deletes, ['steps/r1']);
    expect(first('Build'), findsOneWidget, reason: 'the first related record now');
    expect(api.hideEvaluations, greaterThan(before), reason: 'the hide condition reads the related records');
  });

  testWidgets('the record is read again while a field typed into waits to be saved, keeping what was typed',
      (tester) async {
    final api = _Api();
    final state = await _pump(tester, api, _projectsLayout(null));
    await tester.enterText(find.widgetWithText(TextField, 'Alpha'), 'Gamma');
    await tester.pump();
    api.projects.first['code'] = 'P';
    final reads = api.reads;
    await state.actionRefreshWindow();
    await tester.pump();
    expect(api.reads, reads + 1);
    expect(find.text('Gamma'), findsWidgets, reason: 'what was typed stays');
    await tester.pumpAndSettle(const Duration(seconds: 1));
  });

  testWidgets('a cell its triggers save, and the empty last row, are written before the button runs',
      (tester) async {
    final layout = _projectsLayout({'type': 'perform_script', 'script_id': 'noop', 'script_name': 'noop'}, creates: true);
    final guarded = LayoutDefinitionModel.fromJson({
      ...layout.toJson(),
      'script_triggers': [
        {
          'id': 't-save',
          'event': 'OnObjectSave',
          'type': 'perform_script',
          'script_id': 'saved',
          'script_name': 'saved',
          'enabled': true,
          'object_id': 'f-label',
        },
      ],
    });
    final api = _Api({
      'noop': _script('noop', [_step(1, 'Set Variable', {'name': r'$x', 'value': '1'})]),
      'saved': _script('saved', [_step(1, 'Set Variable', {'name': r'$y', 'value': '1'})]),
    });
    await _pump(tester, api, guarded);
    await tester.tap(find.byKey(const ValueKey('portal-cell-r1-label')));
    await tester.pump();
    await tester.enterText(find.byKey(const ValueKey('portal-cell-r1-label')), 'Plan it');
    await tester.pump(const Duration(seconds: 1));
    expect(api.updates, isEmpty, reason: 'a cell its triggers save waits to be left');
    await _press(tester, 2);
    expect(api.updates.map((u) => (u.$1, u.$2['label'])), contains(('r1', 'Plan it')));
    expect(api.ran, ['saved', 'noop'], reason: 'the cell is left with its triggers, then the button runs');

    await tester.enterText(find.byKey(const ValueKey('portal-new-cell')), 'Review');
    await tester.pump();
    await _press(tester, 1);
    expect(api.created, [
      {'label': 'Review'}
    ], reason: 'the record typed in the empty last row is created');
  });
}
