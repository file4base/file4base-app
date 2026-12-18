import 'dart:async';
import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:file4base_client/core/api/server_discovery.dart';
import 'package:file4base_client/core/models/solution_models.dart';
import 'package:file4base_client/core/platform/app_platform.dart';
import 'package:file4base_client/core/providers/server_hosts_provider.dart';
import 'package:file4base_client/core/services/solution_storage.dart';
import 'package:file4base_client/features/about/about_dialog.dart';
import 'package:file4base_client/features/solution_manager/new_database_dialog.dart';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';

class DatabaseLoginDialog extends StatefulWidget {

  const DatabaseLoginDialog({
    required this.apiClient, super.key,
    this.onServerUrlChanged,
    this.savedServers = const [],
    this.onForgetServer,
    this.linkDatabase,
    this.usedBy = '',
    this.onSignedIn,
    this.askServer = !kIsWeb,
    this.discoveryService,
    this.discoveredServer,
  });
  final ApiClient apiClient;
  final ValueChanged<String>? onServerUrlChanged;

  /// The servers signed in to before, most recent first, offered to pick
  /// from as FileMaker Go's Hosts list.
  final List<ServerHost> savedServers;

  /// Removes a server from [savedServers].
  final ValueChanged<String>? onForgetServer;

  /// The solution to sign in to for the session [apiClient] holds, when the
  /// dialog opens a solution that one reads through its external
  /// occurrences (#107) rather than signing in.
  final String? linkDatabase;

  /// The solution that reads [linkDatabase], named in the title.
  final String usedBy;

  /// Set when the sign-in is the app's full-page sign-in rather than a
  /// dialog: it is called with the session instead of popping a route, and
  /// there is no Cancel, as there is nothing behind the page to return to.
  final ValueChanged<AuthResult>? onSignedIn;

  /// Whether the API server address is asked for. The Web Client always
  /// calls the server it was loaded from, so it never asks.
  final bool askServer;

  /// Optional discovery service for resolving `file4base.local` and domain
  /// pointers (`example.com`). Created lazily when omitted.
  final ServerDiscoveryService? discoveryService;

  /// Initial discovery metadata when the server URL was auto-detected.
  final DiscoveredServer? discoveredServer;

  /// Asks for an account of [database], a solution [usedBy] reads, and signs
  /// the session in to it. True once it is signed in.
  static Future<bool> showLink(
    BuildContext context,
    ApiClient apiClient, {
    required String database,
    required String usedBy,
  }) async {
    final linked = await showDialog<bool>(
      context: context,
      builder: (ctx) => DatabaseLoginDialog(apiClient: apiClient, linkDatabase: database, usedBy: usedBy),
    );
    return linked ?? false;
  }

  static Future<AuthResult?> show(
    BuildContext context,
    ApiClient apiClient, {
    ValueChanged<String>? onServerUrlChanged,
    List<ServerHost> savedServers = const [],
    ValueChanged<String>? onForgetServer,
    ServerDiscoveryService? discoveryService,
    DiscoveredServer? discoveredServer,
  }) {
    return showDialog<AuthResult>(
      context: context,
      builder: (ctx) => DatabaseLoginDialog(
        apiClient: apiClient,
        onServerUrlChanged: onServerUrlChanged,
        savedServers: savedServers,
        onForgetServer: onForgetServer,
        discoveryService: discoveryService,
        discoveredServer: discoveredServer,
      ),
    );
  }

  @override
  State<DatabaseLoginDialog> createState() => _DatabaseLoginDialogState();
}

class _DatabaseLoginDialogState extends State<DatabaseLoginDialog> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _apiUrlController;
  final _usernameController = TextEditingController(text: 'admin');
  final _passwordController = TextEditingController();
  final _totpController = TextEditingController();
  List<String> _databases = [];

  /// The saved servers, less those forgotten while the dialog is open.
  late List<ServerHost> _savedServers = widget.savedServers;

  /// The database last opened on the server picked from the saved ones.
  String? _preferredDatabase;
  Map<String, String> _projectNamesByDatabase = {};
  String? _selectedDatabase;
  bool _isLoadingDatabases = true;
  bool _isLoggingIn = false;
  bool _isDiscovering = false;
  bool _obscurePassword = true;
  bool _mfaRequired = false;
  String? _errorMessage;
  String? _discoveryNotice;
  late DiscoveredServer? _resolvedInfo = widget.discoveredServer;
  ServerDiscoveryService? _ownedDiscovery;

  ServerDiscoveryService get _discovery =>
      widget.discoveryService ?? (_ownedDiscovery ??= ServerDiscoveryService());

  bool get _linking => widget.linkDatabase != null;

  bool get _embedded => widget.onSignedIn != null && !_linking;

  @override
  void initState() {
    super.initState();
    if (_linking) {
      _apiUrlController = TextEditingController(text: widget.apiClient.baseUrl);
      _usernameController.clear();
      _selectedDatabase = widget.linkDatabase;
      _isLoadingDatabases = false;
      return;
    }
    final initialUrl = widget.apiClient.baseUrl.trim().isNotEmpty
        ? widget.apiClient.baseUrl.trim()
        : defaultServerUrl();
    _apiUrlController = TextEditingController(text: initialUrl);
    if (widget.discoveredServer != null &&
        normalizeServerUrl(widget.discoveredServer!.url) == normalizeServerUrl(initialUrl)) {
      _discoveryNotice = widget.discoveredServer!.describe();
    }
    unawaited(_loadDatabases());
  }

  @override
  void dispose() {
    _ownedDiscovery?.close();
    _apiUrlController.dispose();
    _usernameController.dispose();
    _passwordController.dispose();
    _totpController.dispose();
    super.dispose();
  }

  Future<bool> _resolveInputUrlIfNeeded() async {
    if (!widget.askServer || _linking) return true;
    final raw = _apiUrlController.text.trim();
    if (raw.isEmpty) return true;
    final lower = raw.toLowerCase();
    if (lower.startsWith('http://') || lower.startsWith('https://')) {
      if (_resolvedInfo != null &&
          normalizeServerUrl(_resolvedInfo!.url) != normalizeServerUrl(raw)) {
        _resolvedInfo = null;
        _discoveryNotice = null;
      }
      return true;
    }

    if (!_discovery.isLocalHostname(raw) && _discovery.extractDomain(raw) == null) {
      return true;
    }

    setState(() {
      _isDiscovering = true;
      _errorMessage = null;
      _discoveryNotice = 'Resolving "$raw"...';
    });

    final found = await _discovery.resolveUserInput(raw);
    if (!mounted) return false;

    if (found == null) {
      setState(() {
        _isDiscovering = false;
        _resolvedInfo = null;
        _discoveryNotice = null;
        _errorMessage = 'Could not resolve a File4Base server for "$raw". '
            'Check /.well-known/file4base.json, _file4base._tcp DNS SRV, or local DNS (file4base.local), '
            'or enter a full https:// URL.';
      });
      return false;
    }

    setState(() {
      _isDiscovering = false;
      _apiUrlController.text = found.url;
      _resolvedInfo = found;
      _discoveryNotice = '${found.describe()} -> ${found.url}';
    });
    return true;
  }

  Future<void> _discoverServer() async {
    if (_isDiscovering || _isLoadingDatabases) return;
    final raw = _apiUrlController.text.trim();
    final lower = raw.toLowerCase();
    final isPointerInput = raw.isNotEmpty &&
        !lower.startsWith('http://') &&
        !lower.startsWith('https://') &&
        (_discovery.isLocalHostname(raw) || _discovery.extractDomain(raw) != null);

    if (isPointerInput) {
      await _loadDatabases();
      return;
    }

    setState(() {
      _isDiscovering = true;
      _errorMessage = null;
      _discoveryNotice = 'Scanning for File4Base servers (localhost, file4base.local, file4base)...';
    });

    final matches = await _discovery.discoverLocalServers();
    if (!mounted) return;

    if (matches.isEmpty) {
      setState(() {
        _isDiscovering = false;
        _discoveryNotice = 'No File4Base server detected on localhost, file4base.local, or file4base.';
      });
      return;
    }

    DiscoveredServer? chosen;
    if (matches.length == 1) {
      chosen = matches.first;
    } else {
      chosen = await showDialog<DiscoveredServer>(
        context: context,
        builder: (ctx) => SimpleDialog(
          title: const Text('Detected File4Base Servers'),
          children: [
            for (final server in matches)
              SimpleDialogOption(
                onPressed: () => Navigator.of(ctx).pop(server),
                child: ListTile(
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.dns_outlined),
                  title: Text(server.url, style: const TextStyle(fontWeight: FontWeight.w600)),
                  subtitle: Text(
                    [
                      server.source.label,
                      if (server.engine != null) server.engine!,
                      if (server.version != null) 'v${server.version}',
                    ].join(' · '),
                    style: const TextStyle(fontSize: 12),
                  ),
                ),
              ),
          ],
        ),
      );
    }

    if (!mounted) return;
    if (chosen == null) {
      setState(() => _isDiscovering = false);
      return;
    }

    setState(() {
      _isDiscovering = false;
      _apiUrlController.text = chosen!.url;
      _resolvedInfo = chosen;
      _discoveryNotice = '${chosen.describe()} -> ${chosen.url}';
    });
    await _loadDatabases();
  }

  void _applyApiUrlIfChanged() {
    final raw = _apiUrlController.text.trim();
    final normalized = (raw.isEmpty ? defaultServerUrl() : raw)
        .replaceAll(RegExp(r'/+$'), '');
    if (normalized != widget.apiClient.baseUrl) {
      widget.apiClient.updateBaseUrl(normalized);
      widget.onServerUrlChanged?.call(normalized);
    }
  }

  String? _savedDatabaseFor(String url) {
    final key = ServerHostsNotifier.normalize(url);
    for (final h in _savedServers) {
      if (ServerHostsNotifier.normalize(h.url) == key && h.database.isNotEmpty) return h.database;
    }
    return null;
  }

  /// The servers signed in to before: picking one fills in its address and
  /// lists its databases, the one opened there last selected.
  Widget _savedServersMenu() {
    return PopupMenuButton<ServerHost>(
      key: const Key('login_saved_servers_button'),
      tooltip: 'Saved servers',
      icon: const Icon(Icons.history, size: 20),
      onSelected: (host) {
        _apiUrlController.text = host.url;
        _preferredDatabase = host.database.isEmpty ? null : host.database;
        unawaited(_loadDatabases());
      },
      itemBuilder: (context) => [
        for (final host in _savedServers)
          PopupMenuItem<ServerHost>(
            value: host,
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text(host.url, overflow: TextOverflow.ellipsis),
                      if (host.database.isNotEmpty)
                        Text(host.database, style: const TextStyle(fontSize: 11, color: Colors.grey)),
                    ],
                  ),
                ),
                IconButton(
                  tooltip: 'Forget this server',
                  icon: const Icon(Icons.close, size: 16),
                  onPressed: () {
                    Navigator.of(context).pop();
                    widget.onForgetServer?.call(host.url);
                    setState(() => _savedServers = [
                          for (final h in _savedServers)
                            if (h.url != host.url) h,
                        ]);
                  },
                ),
              ],
            ),
          ),
      ],
    );
  }

  Future<void> _loadDatabases() async {
    final resolved = await _resolveInputUrlIfNeeded();
    if (!resolved || !mounted) {
      if (mounted) {
        setState(() => _isLoadingDatabases = false);
      }
      return;
    }
    _applyApiUrlIfChanged();
    setState(() {
      _isLoadingDatabases = true;
      _errorMessage = null;
    });

    try {
      final res = await widget.apiClient.listDatabases();
      final dbs = (res['databases'] as List<dynamic>?)
              ?.map((e) => e.toString())
              .toList() ??
          [];
      final active = res['active']?.toString();
      final projectMap = <String, String>{};
      final rawProjects = res['projects'] as List<dynamic>?;
      if (rawProjects != null) {
        for (final item in rawProjects) {
          if (item is Map) {
            final dbName = item['database']?.toString() ?? '';
            final projName = item['name']?.toString() ?? '';
            if (dbName.isNotEmpty && projName.isNotEmpty) {
              projectMap[dbName] = projName;
            }
          }
        }
      }

      if (mounted) {
        setState(() {
          _databases = dbs;
          _projectNamesByDatabase = projectMap;
          final preferred = _preferredDatabase ?? _savedDatabaseFor(widget.apiClient.baseUrl);
          if (active != null && dbs.contains(active)) {
            _selectedDatabase = active;
          } else if (preferred != null && dbs.contains(preferred)) {
            _selectedDatabase = preferred;
          } else if (dbs.isNotEmpty) {
            _selectedDatabase = dbs.first;
          } else {
            _selectedDatabase = null;
          }
          if (_usernameController.text.trim().isEmpty) {
            _usernameController.text = 'admin';
          }
          // Never prefill password — always require user entry
          _passwordController.clear();
          _totpController.clear();
          _mfaRequired = false;
          _isLoadingDatabases = false;
        });
      }
    } catch (e) {
      debugPrint('Listing the databases of ${widget.apiClient.baseUrl} failed: $e');
      if (mounted) {
        setState(() {
          _databases = [];
          _projectNamesByDatabase = {};
          _selectedDatabase = null;
          if (_usernameController.text.trim().isEmpty) {
            _usernameController.text = 'admin';
          }
          _passwordController.clear();
          _totpController.clear();
          _mfaRequired = false;
          _isLoadingDatabases = false;
        });
      }
    }
  }

  Future<void> _handleNewDatabase() async {
    _applyApiUrlIfChanged();
    final result = await NewDatabaseDialog.show(context, widget.apiClient);
    if (result != null && mounted) {
      await _loadDatabases();
      setState(() {
        _selectedDatabase = result.databaseName;
        _usernameController.text = result.user;
        _passwordController.text = result.databasePassword;
      });
    }
  }

  /// Solution file chosen with "Load from disk", reported with the sign-in.
  ({String fileName, String solutionName, String database})? _loadedSolution;

  Future<void> _handleLoadFromDisk() async {
    try {
      final picked = await SolutionStorageService.pickFile();
      if (picked == null || !mounted) return;

      setState(() {
        _isLoggingIn = true;
        _errorMessage = null;
      });

      final pkg = SolutionPackage.fromMsgPack(picked.bytes);
      final targetDb = pkg.databaseConnection.database;
      _loadedSolution = (fileName: picked.name, solutionName: pkg.solutionName, database: targetDb);
      await _loadDatabases();
      if (!mounted) return;

      // Solution files carry no password: select the file's database and
      // account, and let the user sign in. Restoring a file into a database
      // that does not exist yet is File > Open Solution.
      setState(() {
        _isLoggingIn = false;
        _passwordController.clear();
        if (pkg.databaseConnection.user.isNotEmpty) {
          _usernameController.text = pkg.databaseConnection.user;
        }
        if (_databases.contains(targetDb)) {
          _selectedDatabase = targetDb;
          _errorMessage = 'Solution "${pkg.solutionName}" loaded. Enter the password to open database "$targetDb".';
        } else {
          _errorMessage = 'Database "$targetDb" of solution "${pkg.solutionName}" does not exist on this server. '
              'Use File > Open Solution to create it from this file.';
        }
      });
    } catch (e) {
      if (mounted) {
        setState(() {
          _isLoggingIn = false;
          _errorMessage = 'Error loading solution from disk: $e';
        });
      }
    }
  }

  Future<void> _handleLogin() async {
    if (!_linking) {
      final resolved = await _resolveInputUrlIfNeeded();
      if (!resolved || !mounted) return;
      _applyApiUrlIfChanged();
    }
    if (!_formKey.currentState!.validate()) return;

    setState(() {
      _isLoggingIn = true;
      _errorMessage = null;
    });

    try {
      final username = _usernameController.text.trim();
      final password = _passwordController.text.trim();
      final totpCode = _totpController.text.trim();
      final database = _selectedDatabase;
      if (database == null || database.isEmpty) {
        setState(() {
          _isLoggingIn = false;
          _errorMessage = 'No databases are available. Select the "+" button to create a database.';
        });
        return;
      }

      if (_linking) {
        await widget.apiClient.linkSolution(
          database: database,
          username: username,
          password: password,
          totpCode: totpCode.isNotEmpty ? totpCode : null,
        );
        if (mounted) Navigator.of(context).pop(true);
        return;
      }

      final auth = await widget.apiClient.login(
        username: username,
        password: password,
        database: database,
        totpCode: totpCode.isNotEmpty ? totpCode : null,
      );

      if (mounted) {
        final loaded = _loadedSolution;
        final registeredProjectName = _projectNamesByDatabase[auth.database];
        final result = loaded != null && loaded.database == auth.database
            ? auth.copyWith(fileName: loaded.fileName, solutionName: loaded.solutionName)
            : (registeredProjectName != null && (auth.solutionName == null || auth.solutionName!.isEmpty)
                ? auth.copyWith(solutionName: registeredProjectName)
                : auth);
        if (_embedded) {
          setState(() => _isLoggingIn = false);
          widget.onSignedIn!(result);
        } else {
          Navigator.of(context).pop(result);
        }
      }
    } catch (e) {
      if (mounted) {
        if (e is ApiException && (e.raw['mfa_required'] == true || e.title == 'MFA Required')) {
          setState(() {
            _isLoggingIn = false;
            _mfaRequired = true;
            _errorMessage = 'Enter the 6-digit code from your Google Authenticator app.';
          });
          return;
        }
        if (_linking && e is ApiException && e.statusCode == 404 && e.title == 'Not A Dependency') {
          setState(() {
            _isLoggingIn = false;
            _errorMessage = 'Nothing in ${widget.usedBy.isEmpty ? 'this solution' : widget.usedBy} reaches '
                '${widget.linkDatabase}. Map a file reference to it in File > Manage > File References, '
                'then sign in.';
          });
          return;
        }
        setState(() {
          _isLoggingIn = false;
          _errorMessage = e.toString().replaceFirst('Exception: ', '').replaceFirst('Authentication failed: ', '');
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_embedded) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 24),
          child: _buildCard(context),
        ),
      );
    }
    return Dialog(
      backgroundColor: Colors.transparent,
      insetPadding: const EdgeInsets.symmetric(horizontal: 20, vertical: 24),
      child: _buildCard(context),
    );
  }

  Widget _buildCard(BuildContext context) {
    return Container(
        width: 460,
        decoration: BoxDecoration(
          color: Theme.of(context).colorScheme.surface,
          borderRadius: BorderRadius.circular(16),
          boxShadow: [
            BoxShadow(
              color: Colors.black.withValues(alpha: 0.35),
              blurRadius: 24,
              offset: const Offset(0, 8),
            ),
          ],
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            // Header
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 16),
              decoration: BoxDecoration(
                color: const Color(0xFF1E88E5).withValues(alpha: 0.1),
                borderRadius: const BorderRadius.vertical(top: Radius.circular(16)),
              ),
              child: Row(
                children: [
                  Container(
                    padding: const EdgeInsets.all(8),
                    decoration: BoxDecoration(
                      color: const Color(0xFF1E88E5).withValues(alpha: 0.2),
                      borderRadius: BorderRadius.circular(8),
                    ),
                    child: const Icon(Icons.storage, color: Color(0xFF1E88E5), size: 24),
                  ),
                  const SizedBox(width: 14),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          _linking
                              ? 'Open ${widget.linkDatabase} (used by ${widget.usedBy})'
                              : 'File4Base Connect & Login',
                          style: const TextStyle(fontSize: 16, fontWeight: FontWeight.bold),
                        ),
                        Text(
                          _linking
                              ? 'Sign in with an account of ${widget.linkDatabase}'
                              : isMobileApp
                                  ? 'Select a database on a File4Base server'
                                  : 'Select Database or Load Solution from Disk',
                          style: const TextStyle(fontSize: 11, color: Colors.grey),
                        ),
                      ],
                    ),
                  ),
                  // The client version loaded in this browser, so a stale
                  // cached build is easy to spot.
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
                    decoration: BoxDecoration(
                      color: const Color(0xFF1E88E5).withValues(alpha: 0.10),
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: Text(
                      'v${AboutFile4BaseDialog.version}',
                      style: const TextStyle(fontSize: 10.5, fontWeight: FontWeight.w700, color: Color(0xFF1565C0)),
                    ),
                  ),
                  if (!_embedded) ...[
                    const SizedBox(width: 8),
                    IconButton(
                      tooltip: 'Cancel',
                      icon: const Icon(Icons.close, size: 20),
                      onPressed: () => Navigator.of(context).pop(),
                    ),
                  ],
                ],
              ),
            ),

            // Form Body: scrolls when the on-screen keyboard of a phone or
            // tablet leaves it too little room.
            Flexible(
              child: SingleChildScrollView(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
                  child: Form(
                    key: _formKey,
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        if (_errorMessage != null)
                          Container(
                            margin: const EdgeInsets.only(bottom: 16),
                            padding: const EdgeInsets.all(10),
                            decoration: BoxDecoration(
                              color: Colors.red.shade900.withValues(alpha: 0.2),
                              border: Border.all(color: Colors.red.shade400),
                              borderRadius: BorderRadius.circular(6),
                            ),
                            child: Row(
                              children: [
                                const Icon(Icons.error_outline, color: Colors.red, size: 20),
                                const SizedBox(width: 8),
                                Expanded(
                                  child: Text(
                                    _errorMessage!,
                                    style: const TextStyle(color: Colors.red, fontSize: 13),
                                  ),
                                ),
                              ],
                            ),
                          ),

                        if (!_linking) ...[
                        if (widget.askServer) ...[
                        // API Server Selector
                        const Text(
                          'API SERVER CONNECTION',
                          style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5),
                        ),
                        const SizedBox(height: 6),
                        Row(
                          children: [
                            Expanded(
                              child: TextFormField(
                                key: const Key('login_api_url_field'),
                                controller: _apiUrlController,
                                decoration: InputDecoration(
                                  labelText: 'API Server URL',
                                  // On a phone or tablet the server is never this device.
                                  hintText: isMobileApp
                                      ? 'example.com or https://files.example.com'
                                      : 'file4base.local, example.com, or http://127.0.0.1:8080',
                                  border: const OutlineInputBorder(),
                                  isDense: true,
                                  prefixIcon: const Icon(Icons.dns_outlined, size: 20),
                                ),
                                onFieldSubmitted: (_) => _loadDatabases(),
                              ),
                            ),
                            if (_savedServers.isNotEmpty) ...[
                              const SizedBox(width: 8),
                              _savedServersMenu(),
                            ],
                            const SizedBox(width: 8),
                            IconButton.outlined(
                              key: const Key('login_discover_button'),
                              tooltip: 'Auto-detect local server or resolve domain DNS',
                              onPressed: (_isDiscovering || _isLoadingDatabases) ? null : _discoverServer,
                              icon: _isDiscovering
                                  ? const SizedBox(
                                      width: 16,
                                      height: 16,
                                      child: CircularProgressIndicator(strokeWidth: 2),
                                    )
                                  : const Icon(Icons.travel_explore, size: 20),
                            ),
                            const SizedBox(width: 8),
                            IconButton.outlined(
                              key: const Key('login_api_connect_button'),
                              tooltip: 'Connect to API Server & Refresh Projects',
                              onPressed: (_isDiscovering || _isLoadingDatabases) ? null : _loadDatabases,
                              icon: const Icon(Icons.sync, size: 20),
                            ),
                          ],
                        ),
                        if (_discoveryNotice != null) ...[
                          const SizedBox(height: 6),
                          Row(
                            children: [
                              Icon(Icons.info_outline, size: 14, color: Theme.of(context).colorScheme.primary),
                              const SizedBox(width: 6),
                              Expanded(
                                child: Text(
                                  _discoveryNotice!,
                                  key: const Key('login_discovery_notice'),
                                  style: TextStyle(
                                    fontSize: 11,
                                    color: Theme.of(context).colorScheme.primary,
                                  ),
                                ),
                              ),
                            ],
                          ),
                        ],

                        const SizedBox(height: 16),
                        ],

                        // Database Selector
                        const Text(
                          'PROJECT / DATABASE',
                          style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5),
                        ),
                        const SizedBox(height: 6),
                        Row(
                          children: [
                            Expanded(
                              child: _isLoadingDatabases
                                  ? const LinearProgressIndicator()
                                  : DropdownButtonFormField<String>(
                                      initialValue: _selectedDatabase,
                                      isExpanded: true,
                                      decoration: InputDecoration(
                                        border: const OutlineInputBorder(),
                                        isDense: true,
                                        prefixIcon: const Icon(Icons.dataset_outlined, size: 20),
                                        hintText: _databases.isEmpty ? 'No databases available' : 'Select a database',
                                      ),
                                      items: _databases.map((db) {
                                        final projectName = _projectNamesByDatabase[db];
                                        final label = (projectName != null && projectName.isNotEmpty && projectName != db)
                                            ? '$projectName ($db)'
                                            : db;
                                        return DropdownMenuItem<String>(
                                          value: db,
                                          child: Text(label, style: const TextStyle(fontWeight: FontWeight.w600)),
                                        );
                                      }).toList(),
                                      onChanged: (val) {
                                        if (val != null) {
                                          setState(() {
                                            _selectedDatabase = val;
                                            // Reset password on database change — always require entering password
                                            _passwordController.clear();
                                          });
                                        }
                                      },
                                    ),
                            ),
                            // File4Base Mobile does not create databases.
                            if (!isMobileApp) ...[
                              const SizedBox(width: 8),
                              IconButton.outlined(
                                tooltip: 'Create New Database in PostgreSQL',
                                onPressed: _handleNewDatabase,
                                icon: const Icon(Icons.add, size: 20),
                              ),
                            ],
                          ],
                        ),

                        const SizedBox(height: 16),
                        ],
                        const Text(
                          'USER CREDENTIALS',
                          style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5),
                        ),
                        const SizedBox(height: 6),
                        TextFormField(
                          controller: _usernameController,
                          decoration: const InputDecoration(
                            labelText: 'Username',
                            hintText: 'admin',
                            helperText: 'Account username (e.g. admin or database owner)',
                            border: OutlineInputBorder(),
                            isDense: true,
                            prefixIcon: Icon(Icons.person_outline, size: 20),
                          ),
                          validator: (v) => (v == null || v.trim().isEmpty) ? 'Username required' : null,
                        ),
                        const SizedBox(height: 12),
                        TextFormField(
                          controller: _passwordController,
                          obscureText: _obscurePassword,
                          decoration: InputDecoration(
                            labelText: 'Password',
                            hintText: 'Enter access password',
                            helperText: 'Database password required for authentication',
                            border: const OutlineInputBorder(),
                            isDense: true,
                            prefixIcon: const Icon(Icons.lock_outline, size: 20),
                            suffixIcon: IconButton(
                              icon: Icon(
                                _obscurePassword ? Icons.visibility_off : Icons.visibility,
                                size: 20,
                              ),
                              onPressed: () => setState(() => _obscurePassword = !_obscurePassword),
                              tooltip: _obscurePassword ? 'Show password' : 'Hide password',
                            ),
                          ),
                          validator: (v) => (v == null || v.trim().isEmpty) ? 'Password is required' : null,
                          onFieldSubmitted: (_) => _handleLogin(),
                        ),
                        if (_mfaRequired) ...[
                          const SizedBox(height: 12),
                          TextFormField(
                            key: const Key('login_totp_code_field'),
                            controller: _totpController,
                            autofocus: true,
                            keyboardType: TextInputType.number,
                            maxLength: 6,
                            decoration: const InputDecoration(
                              labelText: 'Google Authenticator Code (6 digits)',
                              hintText: '123456',
                              counterText: '',
                              helperText: 'Enter the 6-digit verification code from your authenticator app',
                              border: OutlineInputBorder(),
                              isDense: true,
                              prefixIcon: Icon(Icons.phonelink_lock_outlined, size: 20, color: Colors.tealAccent),
                            ),
                            validator: (v) => (_mfaRequired && (v == null || v.trim().length != 6))
                                ? '6-digit MFA code required'
                                : null,
                            onFieldSubmitted: (_) => _handleLogin(),
                          ),
                        ],

                        const SizedBox(height: 12),
                        Container(
                          padding: const EdgeInsets.all(8),
                          decoration: BoxDecoration(
                            color: Colors.blue.withValues(alpha: 0.08),
                            borderRadius: BorderRadius.circular(6),
                          ),
                          child: Row(
                            children: [
                              const Icon(Icons.info_outline, size: 16, color: Color(0xFF1E88E5)),
                              const SizedBox(width: 8),
                              Expanded(
                                child: Text(
                                  _linking
                                      ? '${widget.usedBy} shows records of ${widget.linkDatabase}. '
                                          'They are read with this account and its privileges there.'
                                      : 'Use the database password to sign in if there are no other users. A password is always required.',
                                  style: const TextStyle(fontSize: 11, color: Colors.grey),
                                ),
                              ),
                            ],
                          ),
                        ),

                        const SizedBox(height: 20),

                        // Primary Action: Connect & Log In
                        SizedBox(
                          width: double.infinity,
                          height: 42,
                          child: ElevatedButton.icon(
                            onPressed: _isLoggingIn ? null : _handleLogin,
                            style: ElevatedButton.styleFrom(
                              backgroundColor: const Color(0xFF1E88E5),
                              foregroundColor: Colors.white,
                              shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                            ),
                            icon: _isLoggingIn
                                ? const SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2, color: Colors.white))
                                : const Icon(Icons.login, size: 20),
                            label: Text(
                              _isLoggingIn ? 'Authenticating...' : (_linking ? 'Sign In' : 'Connect & Sign In'),
                              style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 14),
                            ),
                          ),
                        ),

                        const SizedBox(height: 10),

                        // Secondary Actions: Load from disk + Cancel
                        Row(
                          children: [
                            // File4Base Mobile opens solutions on a server only.
                            if (_linking || isMobileApp) const Spacer() else Expanded(
                              child: OutlinedButton.icon(
                                onPressed: _isLoggingIn ? null : _handleLoadFromDisk,
                                style: OutlinedButton.styleFrom(
                                  padding: const EdgeInsets.symmetric(vertical: 10),
                                  shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                                ),
                                icon: const Icon(Icons.folder_open, size: 18),
                                label: const Text(
                                  'Load from disk...',
                                  style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600),
                                ),
                              ),
                            ),
                            if (!_embedded) ...[
                              const SizedBox(width: 8),
                              TextButton(
                                onPressed: () => Navigator.of(context).pop(),
                                style: TextButton.styleFrom(
                                  padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
                                ),
                                child: const Text('Cancel', style: TextStyle(color: Colors.grey)),
                              ),
                            ],
                          ],
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      );
  }
}
