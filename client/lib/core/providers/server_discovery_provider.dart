import 'package:file4base_client/core/api/server_discovery.dart';
import 'package:file4base_client/core/system/environment_checker.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

/// Shared server discovery service used on startup and from connection /
/// sign-in dialogs. Tests override this provider with a mocked HTTP client.
final serverDiscoveryServiceProvider = Provider<ServerDiscoveryService>((ref) {
  final service = ServerDiscoveryService();
  ref.onDispose(service.close);
  return service;
});

/// Controls whether SignInGate runs automatic startup discovery.
/// Disabled by default in widget tests (`EnvironmentChecker.isTestMode`) so
/// existing tests stay deterministic and never open real network sockets.
final autoDiscoveryEnabledProvider = Provider<bool>((ref) => !EnvironmentChecker.isTestMode);

/// The Web Client's current page origin (`Uri.base`); tests override this to
/// simulate `http://` or `https://` page origins on the VM test runner.
final webOriginProvider = Provider<Uri>((ref) => Uri.base);

/// Holds metadata about the server resolved automatically on startup or via
/// domain / local-DNS discovery, so the sign-in screen can show where the
/// resolved URL came from.
class DiscoveredServerNotifier extends Notifier<DiscoveredServer?> {
  @override
  DiscoveredServer? build() => null;

  DiscoveredServer? get current => state;

  set current(DiscoveredServer? value) => state = value;

  void clear() => state = null;
}

final discoveredServerProvider =
    NotifierProvider<DiscoveredServerNotifier, DiscoveredServer?>(DiscoveredServerNotifier.new);
