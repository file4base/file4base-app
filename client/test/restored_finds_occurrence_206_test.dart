// #206: a restored find or sort keeps the table occurrence it was made on.
// A criterion on a related occurrence goes through its relationship, one the
// layout cannot reach is refused, and a sort of another occurrence is left
// out. Synthetic data only.

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/main.dart' show OperationalMode;
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

const _orders = TableModel(id: 't1', name: 'orders', displayName: 'Orders', columns: [
  ColumnModel(id: 'c0', tableId: 't1', name: 'id', displayName: 'ID', fieldType: 'int', isPrimaryKey: true),
  ColumnModel(id: 'c1', tableId: 't1', name: 'label', displayName: 'Label', fieldType: 'varchar'),
]);

const _customers = TableModel(id: 't2', name: 'customers', displayName: 'Customers', columns: [
  ColumnModel(id: 'd0', tableId: 't2', name: 'id', displayName: 'ID', fieldType: 'int', isPrimaryKey: true),
  ColumnModel(id: 'd1', tableId: 't2', name: 'name', displayName: 'Name', fieldType: 'varchar'),
]);

class _Api extends ApiClient {
  _Api() : super(baseUrl: 'http://localhost:1');

  /// The requests of each find the server was asked for.
  final finds = <List<Map<String, dynamic>>>[];

  @override
  Future<List<Map<String, dynamic>>> listRows(String table,
          {int limit = 100, int offset = 0, String? sortBy, bool sortAsc = true, List<String>? sort}) async =>
      [
        {'id': '1', 'label': 'Order one'},
      ];

  @override
  Future<List<TableModel>> listTables() async => [_orders, _customers];

  @override
  Future<List<TableOccurrenceModel>> listOccurrences() async => const [
        TableOccurrenceModel(id: 'o1', baseTableId: 't1', name: 'ORD__Orders', xPos: 0, yPos: 0),
        TableOccurrenceModel(id: 'o2', baseTableId: 't2', name: 'ORD_CUS__Customers', xPos: 0, yPos: 0),
      ];

  @override
  Future<List<RelationshipModel>> listRelationships() async => const [
        RelationshipModel(
            id: 'rel1', name: 'a', leftOccurrenceId: 'o1', leftColumnId: 'x', rightOccurrenceId: 'o2', rightColumnId: 'y'),
      ];

  @override
  Future<List<Map<String, dynamic>>> executeFind(String table, List<Map<String, dynamic>> requests,
      {int limit = 500, int offset = 0, String? sortBy}) async {
    finds.add(requests);
    return [
      {'id': '1', 'label': 'Order one'},
    ];
  }
}

/// The one criterion of the one request the server was asked for.
Map<String, dynamic> _criterionOf(_Api api) =>
    ((api.finds.single.single['criteria']) as List).single as Map<String, dynamic>;

Future<DataBrowserWidgetState> _pump(WidgetTester tester, _Api api) async {
  tester.view.physicalSize = const Size(1400, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  final key = GlobalKey<DataBrowserWidgetState>();
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: DataBrowserWidget(
        key: key,
        table: _orders,
        apiClient: api,
        mode: OperationalMode.browse,
        // A window that can change its mode, as the desktop's does.
        onModeChanged: (_) {},
        layout: const LayoutDefinitionModel(
          id: 'l',
          name: 'L',
          tableOccurrence: 'ORD__Orders',
          parts: [LayoutPartModel(id: 'b', type: 'body', height: 200)],
          objects: [],
        ),
      ),
    ),
  ));
  await tester.pumpAndSettle();
  return key.currentState!;
}

void main() {
  testWidgets('a restored find on a related occurrence goes through its relationship (#206)', (tester) async {
    final api = _Api();
    final state = await _pump(tester, api);
    final found = await state.actionPerformFindEx(requests: [
      {
        'criteria': [
          {'field': 'name', 'table': 'ORD_CUS__Customers', 'value': 'Ann'},
        ],
      },
    ], restore: true);
    expect(found, 1);
    expect(_criterionOf(api), {
      'field_name': 'name',
      'operator': '=',
      'value': 'Ann',
      'relationship_id': 'rel1',
      'occurrence': 'o2',
    });
  });

  testWidgets('a restored find on an occurrence the layout cannot reach is refused, not run on a same-named field (#206)',
      (tester) async {
    final api = _Api();
    final state = await _pump(tester, api);
    final found = await state.actionPerformFindEx(requests: [
      {
        'criteria': [
          {'field': 'label', 'table': 'ORD_ITEM__Items', 'value': 'x'},
        ],
      },
    ], restore: true);
    expect(found, -102);
    expect(api.finds, isEmpty);
  });

  testWidgets('a criterion restored into Find mode is keyed as one typed on the layout (#206)', (tester) async {
    final api = _Api();
    final state = await _pump(tester, api);
    await state.actionEnterFindModeEx(requests: [
      {
        'criteria': [
          {'field': 'name', 'table': 'ORD_CUS__Customers', 'value': 'Ann'},
        ],
      },
    ], restore: true);
    await tester.pumpAndSettle();
    final found = await state.actionPerformFindEx();
    expect(found, 1);
    expect(_criterionOf(api), containsPair('relationship_id', 'rel1'));
    expect(_criterionOf(api), containsPair('occurrence', 'o2'));
  });

  testWidgets('a restored sort of another occurrence is left out, with a notice (#206)', (tester) async {
    final api = _Api();
    final state = await _pump(tester, api);
    await state.actionSortRecords(
      sortOrder: [
        {'field': 'name', 'table': 'ORD_CUS__Customers', 'order': 'ascending'},
      ],
      restore: true,
      dialog: false,
    );
    await tester.pump();
    expect(find.textContaining('is left out'), findsOneWidget);
  });
}
