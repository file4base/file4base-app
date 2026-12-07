// #206: occurrences whose names differ only in case or punctuation are
// different occurrences. A step that names one of them is not the layout's
// own occurrence. Synthetic data only.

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

class _Api extends ApiClient {
  _Api() : super(baseUrl: 'http://localhost:1');

  @override
  Future<List<Map<String, dynamic>>> listRows(String table,
          {int limit = 100, int offset = 0, String? sortBy, bool sortAsc = true, List<String>? sort}) async =>
      [
        {'id': '1', 'label': 'Order one'},
      ];

  @override
  Future<List<TableModel>> listTables() async => [_orders];

  // All three share the key ord_orders once normalised.
  @override
  Future<List<TableOccurrenceModel>> listOccurrences() async => const [
        TableOccurrenceModel(id: 'o1', baseTableId: 't1', name: 'ORD__Orders', xPos: 0, yPos: 0),
        TableOccurrenceModel(id: 'o2', baseTableId: 't1', name: 'ORD__orders', xPos: 0, yPos: 0),
        TableOccurrenceModel(id: 'o3', baseTableId: 't1', name: 'ORD_Orders', xPos: 0, yPos: 0),
      ];

  @override
  Future<List<RelationshipModel>> listRelationships() async => const [];
}

void main() {
  testWidgets('a step names the layout occurrence by its exact name; one differing in case or punctuation is another (#206)',
      (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    final key = GlobalKey<DataBrowserWidgetState>();
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: DataBrowserWidget(
          key: key,
          table: _orders,
          apiClient: _Api(),
          mode: OperationalMode.browse,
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
    final state = key.currentState!;
    expect(await state.actionIsOwnOccurrence('ORD__Orders'), isTrue);
    expect(await state.actionIsOwnOccurrence('ORD__orders'), isFalse,
        reason: 'another occurrence: its name differs in case');
    expect(await state.actionIsOwnOccurrence('ORD_Orders'), isFalse,
        reason: 'another occurrence: its name differs in punctuation');
  });
}
