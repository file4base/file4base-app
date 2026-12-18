import 'dart:async';

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:file4base_client/core/api/server_discovery.dart';
import 'package:file4base_client/core/providers/server_discovery_provider.dart';
import 'package:file4base_client/core/providers/server_hosts_provider.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/features/preflight/preflight_dialog.dart';
import 'package:file4base_client/l10n/l10n.dart';
import 'package:file4base_client/main.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

/// Opens [url]: in the same tab on the Web Client, in the system browser
/// elsewhere.
typedef OpenUrl = Future<void> Function(Uri url);

Future<void> _launch(Uri url) async {
  await launchUrl(
    url,
    mode: kIsWeb ? LaunchMode.platformDefault : LaunchMode.externalApplication,
    webOnlyWindowName: kIsWeb ? '_self' : null,
  );
}

/// How the app opens the server console; tests replace it.
final openUrlProvider = Provider<OpenUrl>((ref) => _launch);

/// Whether this is the Web Client, which calls the server it was loaded
/// from and so never asks for a server address; tests replace it.
final isWebClientProvider = Provider<bool>((ref) => kIsWeb);

/// The server console's address, where a new server is set up.
Uri serverConsoleUrl(String serverUrl) =>
    Uri.parse('${serverUrl.trim().replaceAll(RegExp(r'/+$'), '')}/admin/');

enum _Stage { checking, setupRequired, redirecting, signIn, workspace }

/// What the app shows: an anonymous user only ever gets a full-page sign-in
/// (or, while the server has no administrator, the way to its first-run
/// setup); the workspace exists only for a session open on a solution.
class SignInGate extends ConsumerStatefulWidget {
  const SignInGate({super.key});

  @override
  ConsumerState<SignInGate> createState() => _SignInGateState();
}

class _SignInGateState extends ConsumerState<SignInGate> {
  _Stage _stage = _Stage.checking;
  AuthResult? _auth;

  /// Counts the sign-ins, so each one gets a fresh workspace and each
  /// sign-out a fresh sign-in form.
  int _session = 0;

  /// The latest setup check: an older one answering late is ignored.
  int _check = 0;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      unawaited(_bootstrap());
    });
  }

  Future<void> _bootstrap() async {
    await _autoDiscoverIfNeeded();
    if (!mounted) return;
    await PreflightDialog.showIfNeeded(
      context,
      serverUrl: ref.read(serverUrlProvider),
      onProceed: () => unawaited(_checkSetup()),
    );
  }

  Future<void> _autoDiscoverIfNeeded() async {
    if (!ref.read(autoDiscoveryEnabledProvider)) return;
    final discovery = ref.read(serverDiscoveryServiceProvider);
    final isWeb = ref.read(isWebClientProvider);

    try {
      if (isWeb) {
        if (configuredDefaultServerUrl.isNotEmpty) return;
        var found = await discovery.fetchWebRuntimeConfig(ref.read(webOriginProvider));
        if (found == null && configuredDiscoveryDomain.isNotEmpty) {
          found = await discovery.resolveDomain(configuredDiscoveryDomain);
        }
        if (found != null && mounted) {
          ref.read(serverUrlProvider.notifier).setUrl(found.url);
          ref.read(discoveredServerProvider.notifier).current = found;
        }
        return;
      }

      if (ref.read(serverHostsProvider).isNotEmpty || configuredDefaultServerUrl.isNotEmpty) {
        return;
      }

      DiscoveredServer? found;
      if (configuredDiscoveryDomain.isNotEmpty) {
        found = await discovery.resolveDomain(configuredDiscoveryDomain);
      }
      if (found == null) {
        final locals = await discovery.discoverLocalServers();
        if (locals.isNotEmpty) {
          found = locals.first;
        }
      }
      if (found != null && mounted) {
        ref.read(serverUrlProvider.notifier).setUrl(found.url);
        ref.read(discoveredServerProvider.notifier).current = found;
      }
    } on Exception catch (e) {
      debugPrint('Startup server discovery failed: $e');
    }
  }

  /// Asks the server whether it is set up. Not set up: no sign-in, the
  /// console's first-run setup instead. Any other answer, an older server
  /// without the endpoint or one that cannot be reached included, leads to
  /// the sign-in, where the address can be corrected and which the server
  /// still guards. [quiet] keeps the current page while asking.
  Future<void> _checkSetup({bool quiet = false}) async {
    final generation = ++_check;
    if (!quiet) setState(() => _stage = _Stage.checking);
    final client = ref.read(apiClientProvider);
    bool? setUp;
    try {
      setUp = await client.isServerSetUp();
    } on Exception catch (e) {
      debugPrint('Reading whether ${client.baseUrl} is set up failed: $e');
    }
    if (!mounted || generation != _check || _stage == _Stage.workspace) return;
    if (setUp == false) {
      if (ref.read(isWebClientProvider)) {
        setState(() => _stage = _Stage.redirecting);
        await ref.read(openUrlProvider)(serverConsoleUrl(client.baseUrl));
      } else {
        setState(() => _stage = _Stage.setupRequired);
      }
      return;
    }
    if (_stage != _Stage.signIn) setState(() => _stage = _Stage.signIn);
  }

  void _signedIn(AuthResult auth) {
    // The sign-in's fields go away with it: leave no focus on them for the
    // workspace (its menu bar follows the focused field).
    FocusManager.instance.primaryFocus?.unfocus();
    setState(() {
      _auth = auth;
      _session++;
      _stage = _Stage.workspace;
    });
  }

  void _signedOut() {
    if (!mounted) return;
    // Nothing of the workspace stays over the sign-in: close the dialogs it
    // left open (the session can end while one is).
    Navigator.of(context).popUntil((route) => route.isFirst);
    setState(() {
      _auth = null;
      _stage = _Stage.signIn;
    });
  }

  void _retryWith(String url) {
    final normalized = url.trim().replaceAll(RegExp(r'/+$'), '');
    if (normalized.isNotEmpty) {
      ref.read(serverUrlProvider.notifier).setUrl(normalized);
    }
    unawaited(_checkSetup());
  }

  @override
  Widget build(BuildContext context) {
    // A server address typed on the sign-in page is checked as well: a
    // server not set up yet offers its setup, not a sign-in.
    ref.listen<String>(serverUrlProvider, (previous, next) {
      if (previous != next && _stage == _Stage.signIn) {
        unawaited(_checkSetup(quiet: true));
      }
    });
    final l10n = context.l10n;
    final serverUrl = ref.watch(serverUrlProvider);
    switch (_stage) {
      case _Stage.checking:
        return _GatePage(
          key: const Key('gate_checking'),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const CircularProgressIndicator(),
              const SizedBox(height: 16),
              Text(l10n.gateConnecting),
            ],
          ),
        );
      case _Stage.redirecting:
        return _GatePage(
          key: const Key('gate_redirecting'),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const CircularProgressIndicator(),
              const SizedBox(height: 16),
              Text(l10n.setupRedirecting, textAlign: TextAlign.center),
              const SizedBox(height: 8),
              SelectableText(serverConsoleUrl(serverUrl).toString()),
            ],
          ),
        );
      case _Stage.setupRequired:
        return ServerSetupRequiredPage(
          key: const Key('gate_setup_required'),
          serverUrl: serverUrl,
          onOpenConsole: (url) => unawaited(ref.read(openUrlProvider)(url)),
          onRetry: _retryWith,
        );
      case _Stage.signIn:
        final isWeb = ref.read(isWebClientProvider);
        final discovered = ref.watch(discoveredServerProvider);
        return Scaffold(
          key: const Key('gate_sign_in'),
          body: SafeArea(
            child: DatabaseLoginDialog(
              key: ValueKey('sign_in_$_session'),
              apiClient: ref.read(apiClientProvider),
              askServer: !isWeb,
              onSignedIn: _signedIn,
              onServerUrlChanged: (url) {
                ref.read(serverUrlProvider.notifier).setUrl(url);
                final current = ref.read(discoveredServerProvider);
                if (current != null && normalizeServerUrl(current.url) != normalizeServerUrl(url)) {
                  ref.read(discoveredServerProvider.notifier).clear();
                }
              },
              savedServers: isWeb ? const [] : ref.read(serverHostsProvider),
              onForgetServer: (url) => unawaited(ref.read(serverHostsProvider.notifier).forget(url)),
              discoveryService: ref.read(serverDiscoveryServiceProvider),
              discoveredServer: discovered,
            ),
          ),
        );
      case _Stage.workspace:
        return WorkspaceShell(
          key: ValueKey('workspace_$_session'),
          initialAuth: _auth!,
          onSignedOut: _signedOut,
        );
    }
  }
}

class _GatePage extends StatelessWidget {
  const _GatePage({required this.child, super.key});
  final Widget child;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: SafeArea(
        child: Center(
          child: Padding(padding: const EdgeInsets.all(24), child: child),
        ),
      ),
    );
  }
}

/// The desktop and mobile apps' page for a server with no administrator
/// yet: where its console is, a way to open it, and a check again once
/// set up. The server address can be changed here, for an app pointed at
/// the wrong server.
class ServerSetupRequiredPage extends StatefulWidget {
  const ServerSetupRequiredPage({
    required this.serverUrl,
    required this.onOpenConsole,
    required this.onRetry,
    super.key,
  });

  final String serverUrl;
  final ValueChanged<Uri> onOpenConsole;

  /// Called with the server address to check, changed or not.
  final ValueChanged<String> onRetry;

  @override
  State<ServerSetupRequiredPage> createState() => _ServerSetupRequiredPageState();
}

class _ServerSetupRequiredPageState extends State<ServerSetupRequiredPage> {
  late final TextEditingController _url = TextEditingController(text: widget.serverUrl);

  @override
  void dispose() {
    _url.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l10n = context.l10n;
    final theme = Theme.of(context);
    final console = serverConsoleUrl(widget.serverUrl);
    return _GatePage(
      child: SingleChildScrollView(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 520),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Icon(Icons.admin_panel_settings_outlined, size: 56, color: theme.colorScheme.primary),
              const SizedBox(height: 16),
              Text(
                l10n.setupRequiredTitle,
                textAlign: TextAlign.center,
                style: theme.textTheme.titleLarge?.copyWith(fontWeight: FontWeight.bold),
              ),
              const SizedBox(height: 12),
              Text(l10n.setupRequiredBody, textAlign: TextAlign.center),
              const SizedBox(height: 20),
              Text(l10n.setupConsoleLabel, style: theme.textTheme.labelMedium),
              const SizedBox(height: 4),
              SelectableText(
                console.toString(),
                key: const Key('setup_console_url'),
                style: const TextStyle(fontWeight: FontWeight.w600),
              ),
              const SizedBox(height: 16),
              FilledButton.icon(
                key: const Key('setup_open_console'),
                icon: const Icon(Icons.open_in_browser),
                label: Text(l10n.setupOpenConsole),
                onPressed: () => widget.onOpenConsole(console),
              ),
              const SizedBox(height: 24),
              TextField(
                key: const Key('setup_server_url_field'),
                controller: _url,
                decoration: InputDecoration(
                  labelText: l10n.setupServerAddress,
                  border: const OutlineInputBorder(),
                  isDense: true,
                  prefixIcon: const Icon(Icons.dns_outlined, size: 20),
                ),
                onSubmitted: widget.onRetry,
              ),
              const SizedBox(height: 12),
              OutlinedButton.icon(
                key: const Key('setup_check_again'),
                icon: const Icon(Icons.refresh),
                label: Text(l10n.setupCheckAgain),
                onPressed: () => widget.onRetry(_url.text),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
