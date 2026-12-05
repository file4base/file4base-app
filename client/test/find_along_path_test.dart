// Find on a field along a path (#194): the key a criterion along a path is held
// under, and the criterion it becomes for the server.

import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  group('the key of a criterion along a path', () {
    test('reads back what it wrote', () {
      final key = DataBrowserWidgetState.pathCriterionKey('groups', ['members', 'items'], 'label');
      final parsed = DataBrowserWidgetState.parsePathCriterionKey(key);
      expect(parsed, isNotNull);
      expect(parsed!.context, 'groups');
      expect(parsed.path, ['members', 'items']);
      expect(parsed.field, 'label');
    });

    test('keeps a colon and a quote in an occurrence name', () {
      final key = DataBrowserWidgetState.pathCriterionKey('a:b', ['c"d', 'e:f'], 'label');
      final parsed = DataBrowserWidgetState.parsePathCriterionKey(key)!;
      expect(parsed.context, 'a:b');
      expect(parsed.path, ['c"d', 'e:f']);
    });

    test('is not read as a related criterion, nor an own field', () {
      final key = DataBrowserWidgetState.pathCriterionKey('groups', ['members', 'items'], 'label');
      expect(DataBrowserWidgetState.parseRelatedCriterionKey(key), isNull);
      expect(DataBrowserWidgetState.parsePathCriterionKey('label'), isNull);
      expect(DataBrowserWidgetState.parsePathCriterionKey('path:not json'), isNull);
    });
  });

  group('the criterion a path key becomes', () {
    test('names the layout occurrence and the occurrences followed', () {
      final key = DataBrowserWidgetState.pathCriterionKey('groups', ['members', 'items'], 'label');
      final criteria = DataBrowserWidgetState.criteriaFor({key: '==i5'});
      expect(criteria, hasLength(1));
      expect(criteria.single, {
        'field_name': 'label',
        'operator': '==',
        'value': 'i5',
        'occurrence': 'groups',
        'occurrence_path': ['members', 'items'],
      });
    });

    test('leaves the occurrence out when the layout has none', () {
      final key = DataBrowserWidgetState.pathCriterionKey('', ['members', 'items'], 'label');
      final criterion = DataBrowserWidgetState.criteriaFor({key: '=i5'}).single;
      expect(criterion.containsKey('occurrence'), isFalse);
      expect(criterion['occurrence_path'], ['members', 'items']);
      expect(criterion.containsKey('relationship_id'), isFalse);
    });

    test('an empty box is no criterion', () {
      final key = DataBrowserWidgetState.pathCriterionKey('groups', ['members', 'items'], 'label');
      expect(DataBrowserWidgetState.criteriaFor({key: '  '}), isEmpty);
    });

    test('a field of the record in hand is still a plain criterion', () {
      final criteria = DataBrowserWidgetState.criteriaFor({'code': '==g'});
      expect(criteria.single, {'field_name': 'code', 'operator': '==', 'value': 'g'});
    });
  });
}
