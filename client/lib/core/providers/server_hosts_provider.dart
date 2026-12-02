import 'dart:convert';

import 'package:file4base_client/core/providers/locale_provider.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

/// Preference key of the servers signed in to, most recent first.
const kServerHostsPreferenceKey = 'server_hosts';

/// How many servers are remembered.
const kMaxServerHosts = 10;

/// A server signed in to, as FileMaker Go's Hosts list keeps them: its
/// address and the database last opened there.
class ServerHost {
  const ServerHost({required this.url, this.database = ''});

  factory ServerHost.fromJson(Map<String, dynamic> json) =>
      ServerHost(url: json['url']?.toString() ?? '', database: json['database']?.toString() ?? '');

  final String url;
  final String database;

  Map<String, dynamic> toJson() => {'url': url, if (database.isNotEmpty) 'database': database};
}

/// The servers signed in to, most recent first, kept in the preferences.
/// Never a password or a session: only where to sign in again.
class ServerHostsNotifier extends Notifier<List<ServerHost>> {
  @override
  List<ServerHost> build() {
    final raw = ref.watch(preferencesStoreProvider).readString(kServerHostsPreferenceKey);
    if (raw == null || raw.isEmpty) return const [];
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! List) return const [];
      return [
        for (final item in decoded)
          if (item is Map) ServerHost.fromJson(Map<String, dynamic>.from(item)),
      ].where((h) => h.url.isNotEmpty).toList();
    } on FormatException {
      return const [];
    }
  }

  static String normalize(String url) => url.trim().replaceAll(RegExp(r'/+$'), '');

  /// Puts [url] first, with the database signed in to there.
  Future<void> remember(String url, {String database = ''}) async {
    final key = normalize(url);
    if (key.isEmpty) return;
    final next = [
      ServerHost(url: key, database: database),
      for (final h in state)
        if (normalize(h.url) != key) h,
    ].take(kMaxServerHosts).toList();
    state = next;
    await _save(next);
  }

  /// Removes [url] from the list.
  Future<void> forget(String url) async {
    final key = normalize(url);
    final next = [
      for (final h in state)
        if (normalize(h.url) != key) h,
    ];
    state = next;
    await _save(next);
  }

  Future<void> _save(List<ServerHost> hosts) => ref
      .read(preferencesStoreProvider)
      .writeString(kServerHostsPreferenceKey, jsonEncode([for (final h in hosts) h.toJson()]));
}

final serverHostsProvider = NotifierProvider<ServerHostsNotifier, List<ServerHost>>(ServerHostsNotifier.new);
