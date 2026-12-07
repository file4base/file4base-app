import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/main.dart' show OperationalMode;
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

// A tooltip that is a calculation shows the text it gives on the record in
// view, evaluated by the server as a hide condition is; a plain tooltip shows
// as written. Synthetic data only.
const _table = TableModel(id: 't1', name: 'contacts', displayName: 'Contacts', columns: [
  ColumnModel(id: 'c0', tableId: 't1', name: 'id', displayName: 'ID', fieldType: 'int', isPrimaryKey: true),
  ColumnModel(id: 'c1', tableId: 't1', name: 'first_name', displayName: 'First name', fieldType: 'varchar'),
  ColumnModel(id: 'c2', tableId: 't1', name: 'amount', displayName: 'Amount', fieldType: 'NUMBER'),
]);

const _calculated = '"Ana" & " (" & amount & ")"';

class _Api extends ApiClient {
  _Api() : super(baseUrl: 'http://localhost:1');

  final evaluations = <({List<String> expressions, List<String> recordIds, String resultType})>[];

  @override
  Future<List<Map<String, dynamic>>> listRows(String table,
          {int limit = 100, int offset = 0, String? sortBy, bool sortAsc = true, List<String>? sort}) async =>
      [
        {'id': '1', 'first_name': 'Ana', 'amount': '500'},
        {'id': '2', 'first_name': 'Bea', 'amount': '7'},
      ];

  @override
  Future<List<Map<String, dynamic>>> listAllRows(String table, {void Function(int fetched)? onProgress}) =>
      listRows(table);

  @override
  Future<List<RelationshipModel>> listRelationships() async => throw Exception('no graph');

  @override
  Future<Map<String, List<EvaluationModel>?>> evaluateForRecords(String table,
      {required List<String> expressions,
      required List<String> recordIds,
      String? occurrence,
      String resultType = 'Text',
      List<ConditionSelf?>? self,
      EvaluationContext? context}) async {
    evaluations.add((expressions: expressions, recordIds: recordIds, resultType: resultType));
    // The calculation's text names the record it was evaluated on.
    return {
      for (final id in recordIds)
        id: [for (final e in expressions) EvaluationModel(expression: e, text: 'record $id')],
    };
  }
}

LayoutDefinitionModel _layout() => const LayoutDefinitionModel(
      id: 'l',
      name: 'L',
      tableOccurrence: 'occ-contacts',
      parts: [LayoutPartModel(id: 'b', type: 'body', height: 80)],
      objects: [
        LayoutObjectModel(
          id: 'name',
          type: 'field',
          x: 10,
          y: 5,
          width: 200,
          height: 24,
          tooltipFormula: _calculated,
          fieldBinding: FieldBindingModel(fieldName: 'first_name'),
        ),
        LayoutObjectModel(
          id: 'amount',
          type: 'field',
          x: 220,
          y: 5,
          width: 120,
          height: 24,
          tooltip: 'Plain tip',
          fieldBinding: FieldBindingModel(fieldName: 'amount'),
        ),
      ],
    );

Future<_Api> _pump(WidgetTester tester) async {
  tester.view.physicalSize = const Size(1400, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  final api = _Api();
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: DataBrowserWidget(table: _table, apiClient: api, mode: OperationalMode.browse, layout: _layout()),
    ),
  ));
  await tester.pumpAndSettle();
  return api;
}

void main() {
  testWidgets('a calculated tooltip shows the text it gives on the record in view', (tester) async {
    final api = await _pump(tester);
    final asked = api.evaluations.where((e) => e.resultType == 'Text' && e.expressions.contains(_calculated));
    expect(asked, isNotEmpty, reason: 'the tooltip calculation is evaluated by the server');
    expect(find.byTooltip('record 1'), findsOneWidget);
  });

  testWidgets('a plain tooltip shows as written, without a calculation', (tester) async {
    final api = await _pump(tester);
    expect(find.byTooltip('Plain tip'), findsOneWidget);
    expect(api.evaluations.any((e) => e.expressions.contains('Plain tip')), isFalse);
  });
}
