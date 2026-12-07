import 'dart:convert';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

// The request a field along a path is written with, and the answer that says
// the record there is another one now (#206).
void main() {
  test('a write sends the record in hand, the record seen, the path and the context', () async {
    late Map<String, dynamic> sent;
    late Uri uri;
    final client = ApiClient(
      baseUrl: 'http://api.test',
      httpClient: MockClient((request) async {
        uri = request.url;
        sent = jsonDecode(request.body) as Map<String, dynamic>;
        return http.Response(jsonEncode({'id': '9', 'label': 'South'}), 200,
            headers: {'content-type': 'application/json'});
      }),
    );

    final saved = await client.updateFirstRelatedAlong('orders',
        recordId: '1', expectId: '9', path: ['customers', 'regions'], context: 'ORD__Orders', record: {'label': 'South'});

    expect(uri.path, endsWith('/api/v1/data/orders/related-first/update'));
    expect(sent, {
      'context': 'ORD__Orders',
      'path': ['customers', 'regions'],
      'record_id': '1',
      'expect_id': '9',
      'record': {'label': 'South'},
    });
    expect(saved, {'id': '9', 'label': 'South'});
  });

  test('a record that is no longer first is refused with the record there now, and nothing is saved', () async {
    final client = ApiClient(
      baseUrl: 'http://api.test',
      httpClient: MockClient((request) async => http.Response(
            jsonEncode({
              'type': 'related_changed',
              'title': 'Related Record Changed',
              'status': 409,
              'detail': 'the related record changed since it was read; nothing was saved',
              'current': {'id': '8', 'label': 'West'},
            }),
            409,
            headers: {'content-type': 'application/problem+json'},
          )),
    );

    await expectLater(
      client.updateFirstRelatedAlong('orders',
          recordId: '1', expectId: '9', path: ['customers', 'regions'], record: {'label': 'South'}),
      throwsA(isA<RelatedChangedException>().having((e) => e.current?['id'], 'current id', '8')),
    );
  });

  test('a record that is nothing now is refused with no current record', () async {
    final client = ApiClient(
      baseUrl: 'http://api.test',
      httpClient: MockClient((request) async => http.Response(
            jsonEncode({'type': 'related_changed', 'title': 'Related Record Changed', 'status': 409, 'detail': 'x', 'current': null}),
            409,
            headers: {'content-type': 'application/problem+json'},
          )),
    );

    await expectLater(
      client.updateFirstRelatedAlong('orders',
          recordId: '1', expectId: '9', path: ['customers', 'regions'], record: {'label': 'South'}),
      throwsA(isA<RelatedChangedException>().having((e) => e.current, 'current', isNull)),
    );
  });

  test('another conflict the database refuses is an ApiException, not a changed record', () async {
    final client = ApiClient(
      baseUrl: 'http://api.test',
      httpClient: MockClient((request) async => http.Response(
            jsonEncode({'title': 'Conflict', 'status': 409, 'detail': 'try again'}),
            409,
            headers: {'content-type': 'application/problem+json'},
          )),
    );

    await expectLater(
      client.updateFirstRelatedAlong('orders',
          recordId: '1', expectId: '9', path: ['customers', 'regions'], record: {'label': 'South'}),
      throwsA(isA<ApiException>()),
    );
  });
}
