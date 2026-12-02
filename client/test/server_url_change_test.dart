import 'package:file4base_client/main.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

// The sign-in dialog holds the API client while a server address is typed,
// then lists the databases and signs in with it. Changing the address used to
// replace (and close) that client, so the listing failed with "Client is
// already closed" and the dialog showed no database.
void main() {
  test('a new server address is applied to the same, open client', () {
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final client = container.read(apiClientProvider);

    container.read(serverUrlProvider.notifier).setUrl('https://files.example.com/');

    expect(identical(container.read(apiClientProvider), client), isTrue);
    expect(client.baseUrl, 'https://files.example.com');
  });
}
