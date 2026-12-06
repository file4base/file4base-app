// #206 — a report shows a field of a related record through its
// relationship, as a layout does, and never a column of the found set that
// has the same name.

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/data_browser/report_view.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

// The orders table has a `name` of its own, which a related `Customers::name`
// must not show.
const _orders = TableModel(id: 't1', name: 'orders', displayName: 'Orders', columns: [
  ColumnModel(id: 'c0', tableId: 't1', name: 'id', displayName: 'ID', fieldType: 'TEXT', isPrimaryKey: true),
  ColumnModel(id: 'c1', tableId: 't1', name: 'name', displayName: 'Name', fieldType: 'TEXT'),
]);

final _layout = LayoutDefinitionModel(
  id: 'l1',
  name: 'Orders Report',
  tableOccurrence: 'ORD__Orders',
  parts: const [
    LayoutPartModel(id: 'header', type: LayoutPartType.header, height: 40),
    LayoutPartModel(id: 'body', type: LayoutPartType.body, height: 24),
  ],
  objects: const [
    LayoutObjectModel(
      id: 'f1',
      type: 'field',
      x: 100,
      y: 40,
      width: 320,
      height: 24,
      fieldBinding: FieldBindingModel(
        fieldName: 'name',
        tableOccurrence: 'ORD_CUS__Customers',
        relationshipId: 'rel1',
      ),
    ),
  ],
);

final _records = [
  {'id': '1', 'name': 'LOCAL ONE'},
  {'id': '2', 'name': 'LOCAL TWO'},
];

Future<void> _pump(WidgetTester tester, {RelatedContext? Function(Map<String, dynamic>)? relatedFor}) {
  return tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: ReportView(
        layout: _layout,
        table: _orders,
        records: _records,
        figures: const {},
        specs: const {},
        formatValue: (column, raw) => raw?.toString() ?? '',
        relatedFor: relatedFor,
      ),
    ),
  ));
}

void main() {
  testWidgets('a related field with no related record is a notice, not the local column', (tester) async {
    await _pump(tester);
    await tester.pump();

    expect(find.text('LOCAL ONE'), findsNothing);
    expect(find.text('LOCAL TWO'), findsNothing);
    expect(find.text('<ORD_CUS__Customers::name>'), findsNWidgets(2));
  });

  testWidgets('a related field is read through its relationship for each body record', (tester) async {
    RelatedContext context(String recordId) => RelatedContext(
          apiClient: ApiClient(baseUrl: 'http://localhost:1'),
          fromTable: 'orders',
          recordId: recordId,
          relationshipsById: const {},
          occurrencesById: const {},
          tablesById: const {},
          formatValue: (col, raw) => raw?.toString() ?? '',
          batched: true,
        );
    await _pump(tester, relatedFor: (record) => context(record['id'] as String));
    await tester.pump();

    expect(find.text('LOCAL ONE'), findsNothing);
    expect(find.text('LOCAL TWO'), findsNothing);
    expect(find.byType(RelatedFieldView), findsNWidgets(2));
    await tester.pumpWidget(const SizedBox());
  });
}
