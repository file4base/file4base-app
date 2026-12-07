// A portal several relationships away (#194): the paths the designer offers,
// and the portal config a chosen path becomes. Synthetic data only.

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:flutter_test/flutter_test.dart';

// groups (o1) — members (o2) — items (o3), each joined to the next by one
// relationship.
const _groups = TableModel(id: 't1', name: 'groups', displayName: 'Groups', columns: []);
const _members = TableModel(id: 't2', name: 'members', displayName: 'Members', columns: []);
const _items = TableModel(id: 't3', name: 'items', displayName: 'Items', columns: []);
const _occurrences = {
  'o1': TableOccurrenceModel(id: 'o1', baseTableId: 't1', name: 'groups', xPos: 0, yPos: 0),
  'o2': TableOccurrenceModel(id: 'o2', baseTableId: 't2', name: 'members', xPos: 0, yPos: 0),
  'o3': TableOccurrenceModel(id: 'o3', baseTableId: 't3', name: 'items', xPos: 0, yPos: 0),
};
const _tables = {'t1': _groups, 't2': _members, 't3': _items};
const _chain = [
  RelationshipModel(id: 'a', name: 'groups_members', leftOccurrenceId: 'o1', leftColumnId: 'c1',
      rightOccurrenceId: 'o2', rightColumnId: 'c2'),
  RelationshipModel(id: 'b', name: 'members_items', leftOccurrenceId: 'o2', leftColumnId: 'c3',
      rightOccurrenceId: 'o3', rightColumnId: 'c4'),
];

void main() {
  List<RelatedTarget> far(String from, List<RelationshipModel> rels, {int maxHops = 3}) => reachablePaths(
        fromOccurrence: from,
        relationships: rels,
        occurrencesById: _occurrences,
        tablesById: _tables,
        maxHops: maxHops,
      );

  group('the paths a portal may follow', () {
    test('reach an occurrence two relationships away, by the occurrences in turn', () {
      final targets = far('o1', _chain);
      expect(targets, hasLength(1));
      expect(targets.single.path, ['members', 'items']);
      expect(targets.single.occurrence.id, 'o3');
      expect(targets.single.isAlongPath, isTrue);
    });

    test('are followed from the layout\'s occurrence, by name or by id', () {
      expect(far('groups', _chain).single.path, ['members', 'items']);
      expect(far('o1', _chain).single.path, ['members', 'items']);
    });

    test('run back the other way from the far end', () {
      final targets = far('o3', _chain);
      expect(targets.single.path, ['members', 'groups']);
    });

    test('are not offered for one relationship alone, nor past the limit', () {
      expect(far('o1', _chain, maxHops: 1), isEmpty);
      expect(far('o1', _chain.take(1).toList()), isEmpty);
    });

    test('are not offered where two occurrences are joined by more than one relationship', () {
      const second = RelationshipModel(id: 'c', name: 'members_items_again', leftOccurrenceId: 'o2',
          leftColumnId: 'c5', rightOccurrenceId: 'o3', rightColumnId: 'c6');
      expect(far('o1', [..._chain, second]), isEmpty,
          reason: 'the path could not say which of the two relationships it follows');
    });

    test('are not offered from an occurrence the graph does not have', () {
      expect(far('nowhere', _chain), isEmpty);
    });
  });

  group('the portal config a chosen path becomes', () {
    test('shows no relationship and keeps its path', () {
      final config = const PortalConfigModel()
          .copyWith(clearRelationship: true)
          .copyWith(occurrencePath: const ['members', 'items'], occurrence: 'items');
      expect(config.relationshipId, isNull);
      expect(config.isAlongPath, isTrue);
      expect(config.isBound, isTrue);
      expect(config.toJson()['occurrence_path'], ['members', 'items']);
      expect(config.toJson().containsKey('relationship_id'), isFalse);
    });

    test('choosing a relationship again replaces the path', () {
      final config = const PortalConfigModel()
          .copyWith(occurrencePath: const ['members', 'items'])
          .copyWith(clearRelationship: true)
          .copyWith(relationshipId: 'a', occurrence: 'members');
      expect(config.occurrencePath, isEmpty);
      expect(config.isAlongPath, isFalse);
    });
  });
}
