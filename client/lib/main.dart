import 'dart:async';
import 'dart:math' as math;

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:file4base_client/core/models/file_options_model.dart';
import 'package:file4base_client/core/models/page_setup_model.dart';
import 'package:file4base_client/core/platform/app_platform.dart';
import 'package:file4base_client/core/providers/locale_provider.dart';
import 'package:file4base_client/core/providers/server_hosts_provider.dart';
import 'package:file4base_client/core/providers/zoom_provider.dart';
import 'package:file4base_client/core/services/auto_save_service.dart';
import 'package:file4base_client/core/services/solution_storage.dart';
import 'package:file4base_client/core/system/environment_checker.dart';
import 'package:file4base_client/core/theme/theme_model.dart';
import 'package:file4base_client/core/theme/theme_provider.dart';
import 'package:file4base_client/core/widgets/file4base_menu_bar.dart';
import 'package:file4base_client/core/widgets/file4base_status_sidebar.dart' show File4BaseStatusSidebar, LayoutTool;
import 'package:file4base_client/core/widgets/toolbar_row.dart';
import 'package:file4base_client/features/about/about_dialog.dart';
import 'package:file4base_client/features/auth/database_login_dialog.dart';
import 'package:file4base_client/features/auth/linked_sign_in_notice.dart';
import 'package:file4base_client/features/connection/server_connection_dialog.dart';
import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:file4base_client/features/data_browser/export_records_dialog.dart';
import 'package:file4base_client/features/data_browser/external_access.dart';
import 'package:file4base_client/features/data_browser/external_layout.dart';
import 'package:file4base_client/features/data_browser/saved_finds_dialog.dart';
import 'package:file4base_client/features/data_io/import_records_dialog.dart';
import 'package:file4base_client/features/data_io/manage_data_sources_dialog.dart';
import 'package:file4base_client/features/layout_engine/layout_action_runner.dart';
import 'package:file4base_client/features/layout_engine/layout_designer_widget.dart';
import 'package:file4base_client/features/layout_engine/layout_preview_widget.dart';
import 'package:file4base_client/features/layout_engine/manage_layouts_dialog.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/features/layout_engine/new_layout_assistant.dart';
import 'package:file4base_client/features/layout_engine/view_format_tools.dart';
import 'package:file4base_client/features/preflight/preflight_dialog.dart';
import 'package:file4base_client/features/preferences/preferences_dialog.dart';
import 'package:file4base_client/features/schema_manager/manage_database_dialog.dart';
import 'package:file4base_client/features/schema_manager/manage_file_references_dialog.dart';
import 'package:file4base_client/features/schema_manager/manage_script_triggers_dialog.dart';
import 'package:file4base_client/features/schema_manager/manage_custom_functions_dialog.dart';
import 'package:file4base_client/features/schema_manager/manage_value_lists_dialog.dart';
import 'package:file4base_client/features/script_workspace/script_debugger_dialog.dart';
import 'package:file4base_client/features/script_workspace/script_workspace_dialog.dart';
import 'package:file4base_client/features/security/change_password_dialog.dart';
import 'package:file4base_client/features/security/manage_security_dialog.dart';
import 'package:file4base_client/core/services/desktop_update_service.dart';
import 'package:file4base_client/features/server_tools/client_update_dialog.dart';
import 'package:file4base_client/features/server_tools/server_tools_dialog.dart';
import 'package:file4base_client/features/server_tools/update_available_dialog.dart';
import 'package:file4base_client/features/solution_manager/file_options_dialog.dart';
import 'package:file4base_client/features/solution_manager/new_database_dialog.dart';
import 'package:file4base_client/features/solution_manager/open_solution_dialog.dart';
import 'package:file4base_client/features/solution_manager/page_setup_dialog.dart';
import 'package:file4base_client/features/solution_manager/save_copy_dialog.dart';
import 'package:file4base_client/features/theme_manager/manage_themes_dialog.dart';
import 'package:file4base_client/features/tools/data_viewer_dialog.dart';
import 'package:file4base_client/features/tools/design_report_dialog.dart';
import 'package:file4base_client/features/tools/developer_utilities_dialog.dart';
import 'package:file4base_client/features/tools/manage_custom_menus_dialog.dart';
import 'package:file4base_client/core/realtime/realtime_service.dart';
import 'package:file4base_client/l10n/app_localizations.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

enum OperationalMode {
  browse,
  find,
  layout,
  preview,
}

class ServerUrlNotifier extends Notifier<String> {
  /// The server signed in to last, on the desktop and mobile apps; the Web
  /// Client always calls the server it was loaded from.
  @override
  String build() {
    if (!kIsWeb) {
      final hosts = ref.read(serverHostsProvider);
      if (hosts.isNotEmpty) return hosts.first.url;
    }
    return defaultServerUrl();
  }

  void setUrl(String url) => state = url;
}

final serverUrlProvider =
    NotifierProvider<ServerUrlNotifier, String>(ServerUrlNotifier.new);

/// Counts the times the server rejected the current session (HTTP 401 on a
/// request other than sign-in). The workspace listens to it to lock itself.
class SessionExpiredNotifier extends Notifier<int> {
  @override
  int build() => 0;

  void notify() => state = state + 1;
}

final sessionExpiredProvider =
    NotifierProvider<SessionExpiredNotifier, int>(SessionExpiredNotifier.new);

/// The app's one API client. A new server address is applied to it
/// (`updateBaseUrl`, which ends its session) rather than replacing it: the
/// sign-in dialog holds the client while the address is typed and then signs
/// in with it, so a replaced client was closed under it ("Client is already
/// closed") and the session it opened belonged to a client nothing used.
final apiClientProvider = Provider<ApiClient>((ref) {
  final client = ApiClient(baseUrl: ref.read(serverUrlProvider));
  ref.listen<String>(serverUrlProvider, (_, url) => client.updateBaseUrl(url));
  client.onUnauthorized = () => ref.read(sessionExpiredProvider.notifier).notify();
  ref.onDispose(() {
    client.onUnauthorized = null;
    client.close();
  });
  return client;
});

class OperationalModeNotifier extends Notifier<OperationalMode> {
  @override
  OperationalMode build() => OperationalMode.browse;

  void setMode(OperationalMode mode) => state = mode;
}

final operationalModeProvider =
    NotifierProvider<OperationalModeNotifier, OperationalMode>(
  OperationalModeNotifier.new,
);

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  runApp(const ProviderScope(child: File4BaseApp()));
}

class File4BaseApp extends ConsumerWidget {
  const File4BaseApp({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final activeTheme = ref.watch(appThemeProvider);
    final activeLocale = ref.watch(appLocaleProvider);
    return MaterialApp(
      title: 'File4Base',
      debugShowCheckedModeBanner: false,
      locale: activeLocale,
      supportedLocales: AppLocalizations.supportedLocales,
      localizationsDelegates: AppLocalizations.localizationsDelegates,
      theme: activeTheme.toThemeData(),
      darkTheme: activeTheme.isDark ? activeTheme.toThemeData() : AppThemes.dark.toThemeData(),
      themeMode: activeTheme.isDark ? ThemeMode.dark : ThemeMode.light,
      home: const WorkspaceShell(),
    );
  }
}


class WorkspaceShell extends ConsumerStatefulWidget {
  const WorkspaceShell({super.key});

  @override
  ConsumerState<WorkspaceShell> createState() => _WorkspaceShellState();
}

class _WorkspaceShellState extends ConsumerState<WorkspaceShell> {
  String _serverStatus = 'Checking...';
  String _activeSolutionFileName = 'Untitled.f4p';
  String _activeSolutionName = 'Untitled Solution';

  /// The name a design report is headed with (#49): the solution's, or the
  /// database's when no solution file has named it, rather than the
  /// placeholder "Untitled Solution".
  String? get _reportedSolutionName {
    if (_activeSolutionName.isNotEmpty && _activeSolutionName != 'Untitled Solution') {
      return _activeSolutionName;
    }
    return _activeDatabaseName;
  }
  String _activeDatabaseName = '';
  StorageDirectoryRef? _activeSolutionDirectory;
  List<TableModel> _tables = [];
  TableModel? _selectedTable;
  // The solution's table occurrences, to tell a layout on another
  // solution's table (#107) from a local one.
  List<TableOccurrenceModel> _occurrences = const [];
  // Set while the active layout is on an external occurrence: no local
  // table is selected, and record commands follow what the session's
  // account in the other solution may do, once its table is read.
  TableOccurrenceModel? _externalLayoutOccurrence;
  RecordPrivileges? _externalPrivileges;
  LayoutDefinitionModel? _activeLayout;
  bool _isLoadingTables = false;
  bool _isToolbarVisible = true;
  bool _isPageMarginsVisible = false;
  bool _isFormattingBarVisible = false;
  bool _isTextRulerVisible = false;
  bool _containerUpdateAvailable = false;
  String? _containerLatestVersion;
  String? _containerCurrentVersion;
  String? _containerReleaseNotes;
  String? _containerReleaseUrl;
  // Periodic check so a version published while the app is open is noticed.
  Timer? _updateCheckTimer;
  // The version we have already prompted about, so the notice pops once per
  // new version per session rather than on every poll.
  String? _updatePromptedVersion;
  // Set once the version-check endpoint returns 403 (the account is not a
  // server administrator), so we stop polling it.
  bool _updateCheckForbidden = false;
  // The other update axis: the installed desktop client itself, which no
  // container pull ever replaces. Open to every account, unlike the stack
  // check above, and never shown to a Kiosk end user.
  final DesktopUpdateService _desktopUpdates = DesktopUpdateService();
  DesktopUpdateInfo? _clientUpdate;
  String? _clientUpdatePromptedVersion;
  final GlobalKey<DataBrowserWidgetState> _dataBrowserKey = GlobalKey<DataBrowserWidgetState>();
  final RealtimeService _realtime = RealtimeService();
  StreamSubscription<RealtimeEvent>? _realtimeSub;
  Timer? _schemaReloadDebounce;

  /// The find requests that define the found set, remembered while the data
  /// browser is not on screen so Preview can print the same records (#32).
  List<Map<String, dynamic>> _foundSetRequests = const [];
  final GlobalKey<LayoutDesignerWidgetState> _layoutDesignerKey = GlobalKey<LayoutDesignerWidgetState>();
  LayoutPreviewWidgetState? _previewState;
  int _currentRecordIndex = 0;
  int _totalRecords = 0;
  bool _isFindOmit = false;
  LayoutTool _activeLayoutTool = LayoutTool.pointer;
  double _layoutStrokeWidth = 1.0;
  UserModel? _currentUser;
  List<LayoutModel> _serverLayouts = [];
  Map<String, String> _userPermissions = {};
  /// The expressions the Data Viewer is watching (#50). They outlive the
  /// dialog, so closing it does not lose what was being watched.
  List<String> _watchedExpressions = const [];

  /// The finds saved on the table in hand (#34), as the Records menu lists
  /// them.
  List<SavedFindModel> _savedFinds = const [];
  String? _savedFindsTable;

  /// The custom menu sets defined by the solution (#52).
  List<MenuSetModel> _menuSets = const [];
  bool _hasManualMenuSetOverride = false;
  MenuSetModel? _manualMenuSetOverride;

  /// The set a script installed with Install Menu Set (#267), for this session
  /// only; cleared when the solution opens again.
  String? _installedMenuSetId;

  /// Whether the solution's design has been permanently locked (#53).
  bool _designLocked = false;

  MenuSetModel? get _effectiveMenuSet {
    if (_hasManualMenuSetOverride) {
      if (_manualMenuSetOverride == null) return null;
      return _menuSets
          .where((s) => s.id == _manualMenuSetOverride!.id)
          .firstOrNull;
    }
    final installedId = _installedMenuSetId;
    if (installedId != null) {
      final installed = _menuSets.where((s) => s.id == installedId).firstOrNull;
      if (installed != null) return installed;
    }
    final activeLayoutModel = _serverLayouts
        .where((l) => l.id == _activeLayout?.id)
        .firstOrNull;
    final layoutSetId =
        activeLayoutModel?.definition['menu_set_id'] as String?;
    if (layoutSetId != null && layoutSetId.isNotEmpty) {
      final byLayout =
          _menuSets.where((s) => s.id == layoutSetId).firstOrNull;
      if (byLayout != null) return byLayout;
    }
    return _menuSets.where((s) => s.isDefault).firstOrNull;
  }

  /// What the signed-in account may do beyond reading and writing records:
  /// the capabilities of its role (#39). The server enforces them; these are
  /// held so the interface can say so before a request is refused.
  Set<String> _capabilities = Capability.all.toSet();
  FileOptionsModel _fileOptions = const FileOptionsModel();
  PageSetupModel _pageSetup = const PageSetupModel();

  /// Whether an Admin/Owner is currently simulating non-admin Kiosk Mode from
  /// Tools > Developer Utilities.
  bool _kioskSimulatedByAdmin = false;

  /// Conditional Privilege rule: Kiosk Mode only locks out non-admin accounts
  /// that do not hold [Full Access] (`owner` / `admin`) or layout/script
  /// modification capabilities. Admin accounts open the file normally so they
  /// can continue programming.
  bool get _isKioskForCurrentUser {
    if (_currentUser == null || !_fileOptions.kioskMode) return false;
    if (_currentUser!.isAdmin) return false;
    if (_capabilities.contains('manage_layouts') ||
        _capabilities.contains('manage_scripts')) {
      return false;
    }
    return true;
  }

  /// True when the active session should run in full Kiosk UI lockout (either
  /// because a non-admin account opened a Kiosk solution or an Admin started
  /// Kiosk simulation).
  bool get _isKioskRuntimeActive =>
      _currentUser != null && (_kioskSimulatedByAdmin || _isKioskForCurrentUser);

  @override
  void initState() {
    super.initState();
    // Configure auto-save service with the solution bytes builder
    AutoSaveService.instance.configure(
      buildSolutionBytes: _exportCurrentSolutionBytes,
      directory: null, // will be set when user picks a directory
      baseName: 'Untitled',
    );
    _realtimeSub = _realtime.events.listen(_onRealtimeEvent);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final serverUrl = ref.read(serverUrlProvider);
      unawaited(PreflightDialog.showIfNeeded(context, serverUrl: serverUrl, onProceed: _startAuthSequence));
    });
  }

  /// Runs _syncRealtime after the current frame, once the ApiClient holds the
  /// new token.
  void _syncRealtimeAfterFrame() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _syncRealtime();
    });
  }

  /// Opens or closes the realtime connection to match the sign-in state.
  void _syncRealtime() {
    final client = ref.read(apiClientProvider);
    final token = client.authToken;
    if (_currentUser != null && token != null && token.isNotEmpty) {
      _realtime.connect(api: client, token: token);
    } else {
      _realtime.disconnect();
    }
  }

  /// A change happened in another session: reload what is affected. The client
  /// already skips the events it caused itself (same origin).
  void _onRealtimeEvent(RealtimeEvent ev) {
    if (!mounted) return;
    if (ev.isData) {
      final table = _selectedTable;
      if (table != null && ev.resource.toLowerCase() == table.name.toLowerCase()) {
        _dataBrowserKey.currentState?.reloadFromRemote();
      }
    } else if (ev.isSchema) {
      // Coalesce a burst of schema changes into one reload.
      _schemaReloadDebounce?.cancel();
      _schemaReloadDebounce = Timer(const Duration(milliseconds: 500), () {
        if (mounted && _currentUser != null) {
          unawaited(_loadTables(targetLayoutId: _activeLayout?.id));
        }
      });
    }
  }

  @override
  void dispose() {
    _schemaReloadDebounce?.cancel();
    _updateCheckTimer?.cancel();
    _desktopUpdates.close();
    unawaited(_realtimeSub?.cancel());
    _realtime.dispose();
    AutoSaveService.instance.dispose();
    super.dispose();
  }

  Future<void> _startAuthSequence() async {
    if (EnvironmentChecker.isTestMode) {
      if (mounted) {
        setState(() {
          _currentUser = const UserModel(id: 'test-owner', username: 'admin', role: 'owner');
          _activeDatabaseName = 'test_db';
          _serverStatus = 'Online (Test)';
        });
      }
      return;
    }

    final client = ref.read(apiClientProvider);
    Map<String, dynamic>? health;
    try {
      health = await client.checkHealth();
      if (mounted) {
        setState(() {
          _serverStatus = 'Online (${health?['engine']})';
        });
      }
    } catch (_) {
      if (mounted) {
        setState(() {
          _serverStatus = 'Offline';
        });
      }
    }

    if (!mounted) return;

    final auth = await DatabaseLoginDialog.show(
      context,
      client,
      onServerUrlChanged: (url) => ref.read(serverUrlProvider.notifier).setUrl(url),
      savedServers: ref.read(serverHostsProvider),
      onForgetServer: (url) => unawaited(ref.read(serverHostsProvider.notifier).forget(url)),
    );
    if (auth != null && mounted) {
      unawaited(ref.read(serverHostsProvider.notifier).remember(client.baseUrl, database: auth.database));
      setState(() {
        _currentUser = auth.user;
        _activeDatabaseName = auth.database;
        _syncRealtimeAfterFrame();
        if (auth.fileName != null) {
          _activeSolutionFileName = auth.fileName!;
        }
        if (auth.solutionName != null) {
          _activeSolutionName = auth.solutionName!;
        }
        if (auth.directoryRef != null && auth.directoryRef is StorageDirectoryRef) {
          _activeSolutionDirectory = auth.directoryRef as StorageDirectoryRef;
        }
        final engineName = health?['engine']?.toString().toUpperCase() == 'MARIADB' ? 'MariaDB' : 'PostgreSQL';
        _serverStatus = 'Online ($engineName - ${auth.user.username})';
      });
      await _loadUserPermissions();
      await _loadTables();
      if (mounted) showLinkedSignInNotice(context, client, solutionName: _activeSolutionName);
      _updatePromptedVersion = null;
      _updateCheckForbidden = false;
      unawaited(_checkContainerUpdatesInBackground());
      // The client-update check runs from _loadSolutionMeta instead, once
      // File Options (the Kiosk and policy keys it obeys) are known.
      _startUpdateCheckTimer();
      if (auth.fileName != null) {
        AutoSaveService.instance.configure(
          buildSolutionBytes: _exportCurrentSolutionBytes,
          directory: _activeSolutionDirectory,
          baseName: _activeSolutionFileName,
        );
      }
      AutoSaveService.instance.markDirty();
    } else {
      // User cancelled login or was not authenticated:
      // Keep application strictly locked, clear any tables/records, and do NOT load database data!
      if (mounted) {
        setState(() {
          _currentUser = null;
          _tables = [];
          _selectedTable = null;
          _activeLayout = null;
          _serverLayouts = [];
          _serverStatus = 'Online (Locked)';
        });
      }
    }
  }

  // The "Manage" menu, surfaced at the end of the Server Tools console.
  // Containers is intentionally omitted (it belongs to Server Tools proper).
  List<ServerToolsManagementAction> _serverToolsManagementActions() {
    if (_currentUser == null) return const <ServerToolsManagementAction>[];
    final client = ref.read(apiClientProvider);
    return [
      ServerToolsManagementAction(
        label: 'Database',
        subtitle: 'Tables, fields & relationships',
        icon: Icons.storage_outlined,
        onSelected: () async {
          await ManageDatabaseDialog.show(context);
          unawaited(_loadTables());
        },
      ),
      ServerToolsManagementAction(
        label: 'Security',
        subtitle: 'Accounts & privileges',
        icon: Icons.security_outlined,
        onSelected: () async {
          if (_currentUser!.role == 'user') {
            ScaffoldMessenger.of(context).showSnackBar(
              const SnackBar(
                content: Text('Access Denied: Only Owner or Admin accounts can manage security and user accounts.'),
                backgroundColor: Colors.red,
              ),
            );
            return;
          }
          await ManageSecurityDialog.show(
            context,
            client,
            _currentUser!,
            databaseName: _activeDatabaseName,
            onModified: () async {
              AutoSaveService.instance.markDirty();
            },
          );
          await _loadUserPermissions();
          await _loadTables();
        },
      ),
      ServerToolsManagementAction(
        label: 'Value Lists',
        subtitle: 'Reusable value lists',
        icon: Icons.list_alt_outlined,
        onSelected: () => unawaited(ManageValueListsDialog.show(context)),
      ),
      ServerToolsManagementAction(
        label: 'Custom Functions',
        subtitle: 'Reusable formulas',
        icon: Icons.functions,
        onSelected: () => unawaited(ManageCustomFunctionsDialog.show(context)),
      ),
      ServerToolsManagementAction(
        label: 'File References',
        subtitle: 'Other solutions this one reads',
        icon: Icons.link,
        onSelected: () => unawaited(_handleManageFileReferences()),
      ),
      ServerToolsManagementAction(
        label: 'External Data Sources',
        subtitle: 'Registered connections',
        icon: Icons.cable_outlined,
        onSelected: () => unawaited(ManageDataSourcesDialog.show(
          context,
          apiClient: client,
          canEdit: _currentUser!.role == 'owner',
        )),
      ),
      ServerToolsManagementAction(
        label: 'Layouts',
        subtitle: 'Layout designer',
        icon: Icons.dashboard_customize_outlined,
        onSelected: () => unawaited(_handleManageLayouts()),
      ),
      ServerToolsManagementAction(
        label: 'Scripts',
        subtitle: 'Script workspace',
        icon: Icons.code,
        onSelected: () => unawaited(ScriptWorkspaceDialog.show(
          context,
          client,
          databaseName: _activeDatabaseName,
        )),
      ),
    ];
  }

  Future<void> _checkContainerUpdatesInBackground() async {
    if (_currentUser == null || !_currentUser!.isAdmin || _updateCheckForbidden) {
      return;
    }
    try {
      final client = ref.read(apiClientProvider);
      final data = await client.listServerContainers();
      final updateAvail = data['update_available'] == true;
      final latestVer = data['latest_version']?.toString();
      if (!mounted) return;
      setState(() {
        _containerUpdateAvailable = updateAvail;
        _containerLatestVersion = latestVer;
        _containerCurrentVersion = data['current_version']?.toString();
        _containerReleaseNotes = data['release_notes']?.toString();
        _containerReleaseUrl = data['release_url']?.toString();
      });
      // Proactively notify once per newly-seen version, so the operator does
      // not have to spot the badge.
      if (updateAvail && latestVer != null && latestVer != _updatePromptedVersion) {
        _updatePromptedVersion = latestVer;
        _showUpdateAvailableDialog();
      }
    } on ApiException catch (e) {
      // 403: not a server administrator — stop polling the server-wide tool.
      if (e.statusCode == 403) {
        _updateCheckForbidden = true;
        _updateCheckTimer?.cancel();
        _updateCheckTimer = null;
      }
    } catch (_) {}
  }

  /// Whether this session may be offered an update of the installed client.
  ///
  /// Kiosk Mode wins over any policy: a locked-down session shows no menu bar,
  /// no status badges and no developer shortcuts, so it must not be handed a
  /// download it cannot authorize either. Those deployments update through an
  /// administrator signing in, or through device management.
  bool get _canOfferClientUpdate {
    if (!DesktopUpdateService.isSupported) return false;
    if (_currentUser == null) return false;
    if (_isKioskRuntimeActive) return false;
    switch (_fileOptions.clientUpdatePolicy) {
      case ClientUpdatePolicy.off:
        return false;
      case ClientUpdatePolicy.adminOnly:
        return _currentUser!.isAdmin;
      case ClientUpdatePolicy.prompt:
        return true;
    }
  }

  Future<void> _checkClientUpdateInBackground() async {
    if (!_canOfferClientUpdate) return;
    final info = await _desktopUpdates.check(
      ref.read(apiClientProvider),
      currentVersion: AboutFile4BaseDialog.version,
    );
    if (!mounted || info == null || !info.updateAvailable) return;
    setState(() => _clientUpdate = info);
    // Once per newly-seen version per session, like the stack notice.
    if (info.latestVersion != _clientUpdatePromptedVersion) {
      _clientUpdatePromptedVersion = info.latestVersion;
      _showClientUpdateDialog();
    }
  }

  void _showClientUpdateDialog() {
    final info = _clientUpdate;
    if (!mounted || info == null || !_canOfferClientUpdate) return;
    unawaited(ClientUpdateDialog.show(context, info));
  }

  void _startUpdateCheckTimer() {
    _updateCheckTimer?.cancel();
    if (_updateCheckForbidden) return;
    _updateCheckTimer = Timer.periodic(
      const Duration(minutes: 30),
      (_) {
        unawaited(_checkContainerUpdatesInBackground());
        unawaited(_checkClientUpdateInBackground());
      },
    );
  }

  void _stopUpdateCheckTimer() {
    _updateCheckTimer?.cancel();
    _updateCheckTimer = null;
  }

  void _showUpdateAvailableDialog() {
    if (!mounted || _currentUser == null || !_containerUpdateAvailable) return;
    unawaited(UpdateAvailableDialog.show(
      context,
      ref.read(apiClientProvider),
      currentVersion: _containerCurrentVersion ?? '',
      latestVersion: _containerLatestVersion ?? '',
      releaseNotes: _containerReleaseNotes,
      releaseUrl: _containerReleaseUrl,
      activeDatabase: _activeDatabaseName,
    ));
  }

  /// Locks the workspace after the server rejected the session (expired,
  /// revoked, or the server was restarted). Does nothing when already signed out.
  void _handleSessionExpired() {
    if (!mounted || _currentUser == null) return;
    _realtime.disconnect();
    _stopUpdateCheckTimer();
    setState(() {
      _currentUser = null;
      _kioskSimulatedByAdmin = false;
      _clientUpdate = null;
      _tables = [];
      _selectedTable = null;
      _activeLayout = null;
      _serverLayouts = [];
      _userPermissions = {};
      _serverStatus = 'Online (Locked)';
    });
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(
        content: Text('Your session has expired. Please sign in again.'),
      ),
    );
  }

  void _handleSignOutRealtime() => _realtime.disconnect();

  void _handleSignOut() {
    _handleSignOutRealtime();
    _stopUpdateCheckTimer();
    // Close the server session; the token is forgotten immediately
    unawaited(ref.read(apiClientProvider).logout());
    setState(() {
      _currentUser = null;
      _kioskSimulatedByAdmin = false;
      _clientUpdate = null;
      _tables = [];
      _selectedTable = null;
      _activeLayout = null;
      _serverLayouts = [];
      _serverStatus = 'Online (Locked)';
    });
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(
        content: Text('Signed out. Database access is protected.'),
        duration: Duration(seconds: 2),
      ),
    );
  }

  Future<void> _checkServer() async {
    final client = ref.read(apiClientProvider);
    try {
      final health = await client.checkHealth();
      if (mounted) {
        setState(() {
          _serverStatus = _currentUser != null
              ? 'Online (${health['engine']} - ${_currentUser!.username})'
              : 'Online (${health['engine']} - Locked)';
          if (health['active_database'] != null && _activeDatabaseName.isEmpty) {
            _activeDatabaseName = health['active_database'].toString();
          }
        });
        if (_currentUser != null) {
          unawaited(_loadTables());
        }
      }
    } catch (_) {
      if (mounted) {
        setState(() {
          _serverStatus = 'Offline';
        });
      }
    }
  }

  /// Reads the capabilities of the signed-in account's role, so that
  /// File > Import/Export Records can say what is withheld instead of
  /// letting the request come back refused.
  Future<void> _loadCapabilities() async {
    final client = ref.read(apiClientProvider);
    try {
      final capabilities = await client.sessionCapabilities(database: _activeDatabaseName);
      if (mounted) setState(() => _capabilities = capabilities.toSet());
    } catch (_) {
      // Unknown: let the server answer. It is what enforces them.
      if (mounted) setState(() => _capabilities = Capability.all.toSet());
    }
  }

  /// Tells the user a privilege their role does not hold, naming who can
  /// grant it.
  void _reportMissingCapability(String capability) {
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text('${Capability.label(capability)} is not allowed for your account role. '
            'An owner grants it in File > Manage > Security, under Extended privileges.'),
        backgroundColor: Colors.orange,
      ),
    );
  }

  Future<void> _loadUserPermissions() async {
    if (_currentUser == null) return;
    await _loadCapabilities();
    if (_currentUser!.role == 'owner' || _currentUser!.role == 'admin') {
      if (mounted) setState(() => _userPermissions = {});
      return;
    }
    final client = ref.read(apiClientProvider);
    try {
      final perms = await client.getUserPermissions(_currentUser!.id, database: _activeDatabaseName);
      if (mounted) {
        setState(() {
          _userPermissions = {for (final p in perms) p.layoutId: p.accessLevel};
        });
      }
    } catch (_) {}
  }

  Future<void> _loadTables({String? targetLayoutId}) async {
    if (_currentUser == null) {
      if (mounted) {
        setState(() {
          _tables = [];
          _selectedTable = null;
          _activeLayout = null;
          _serverLayouts = [];
          _isLoadingTables = false;
        });
      }
      return;
    }

    final client = ref.read(apiClientProvider);
    setState(() => _isLoadingTables = true);
    try {
      final tables = await client.listTables();
      var layouts = <LayoutModel>[];
      try {
        layouts = await client.listLayouts();
      } catch (_) {}
      var occurrences = <TableOccurrenceModel>[];
      try {
        occurrences = await client.listOccurrences();
      } catch (_) {}
      _installedMenuSetId = null;
      unawaited(_loadMenuSets());
      unawaited(_loadSolutionMeta());

      // Ensure every table has at least one layout on server, and if its
      // auto-created default Form layout still has 0 field objects after the
      // user added columns in Manage > Database, populate its fields automatically.
      if (tables.isNotEmpty) {
        for (final table in tables) {
          final matchingLayouts = layouts.where((l) {
            final toName = l.definition['table_occurrence']?.toString().toLowerCase();
            return toName == table.name.toLowerCase() ||
                toName == table.displayName.toLowerCase() ||
                l.tableOccurrenceId == table.id ||
                l.name.toLowerCase() == '${table.displayName} form'.toLowerCase() ||
                l.name.toLowerCase() == table.displayName.toLowerCase();
          }).toList();

          final nonPkCols = table.columns
              .where((c) => !c.isPrimaryKey)
              .map((c) => (name: c.name, label: c.displayName))
              .toList();

          if (matchingLayouts.isEmpty) {
            final defaultDef = LayoutDefinitionModel.defaultForTable(
              table.displayName,
              nonPkCols,
            );
            try {
              final created = await client.createLayout(
                '${table.displayName} Form',
                toId: table.id,
                definition: defaultDef.toJson(),
              );
              layouts.add(created);
            } catch (_) {}
          } else if (nonPkCols.isNotEmpty) {
            for (var i = 0; i < layouts.length; i++) {
              final l = layouts[i];
              final isDefaultForm = l.name.toLowerCase() == '${table.displayName} form'.toLowerCase() ||
                  l.name.toLowerCase() == table.displayName.toLowerCase();
              if (!isDefaultForm) continue;
              final rawObjs = l.definition['objects'] as List<dynamic>? ?? const [];
              final hasAnyField = rawObjs.any((o) => o is Map && o['type'] == 'field');
              if (!hasAnyField && rawObjs.length <= 2) {
                final updatedDef = LayoutDefinitionModel.defaultForTable(
                  table.displayName,
                  nonPkCols,
                ).copyWith(id: l.id, name: l.name);
                try {
                  final updated = await client.updateLayout(
                    l.id,
                    l.name,
                    updatedDef.toJson(),
                  );
                  layouts[i] = updated;
                } catch (_) {}
              }
            }
          }
        }
      }

      if (mounted) {
        setState(() {
          _tables = tables;
          _serverLayouts = layouts;
          _occurrences = occurrences;
          _externalLayoutOccurrence = null;
          _externalPrivileges = null;
          _isLoadingTables = false;

          if (layouts.isNotEmpty) {
            LayoutModel? selectedLayoutModel;
            if (targetLayoutId != null) {
              selectedLayoutModel = layouts.where((l) => l.id == targetLayoutId).firstOrNull;
            }
            selectedLayoutModel ??= (_activeLayout != null
                ? layouts.where((l) => l.id == _activeLayout!.id).firstOrNull
                : null);
            if (selectedLayoutModel == null &&
                (_fileOptions.startupLayoutId.isNotEmpty || _fileOptions.startupLayoutName.isNotEmpty)) {
              selectedLayoutModel = layouts
                  .where((l) =>
                      l.id == _fileOptions.startupLayoutId ||
                      l.name == _fileOptions.startupLayoutName)
                  .firstOrNull;
            }
            // Prefer a primary Form layout with editable field objects (e.g.
            // "Customers Form") over Reports, Labels, or Chart Dashboards.
            selectedLayoutModel ??= layouts.where((l) {
              final def = l.definition;
              final view = def['default_view']?.toString() ?? 'form';
              final parts = def['parts'] as List<dynamic>? ?? const [];
              final isReport = parts.any((p) =>
                  p is Map &&
                  (p['type'] == 'subsummary' ||
                      p['type'] == 'leading_grand_summary' ||
                      p['type'] == 'trailing_grand_summary'));
              final objs = def['objects'] as List<dynamic>? ?? const [];
              final hasEditableFields = objs.any((o) => o is Map && o['type'] == 'field');
              return view == 'form' &&
                  !isReport &&
                  hasEditableFields &&
                  l.name.toLowerCase().contains('customers form');
            }).firstOrNull;
            selectedLayoutModel ??= layouts.where((l) {
              final def = l.definition;
              final view = def['default_view']?.toString() ?? 'form';
              final parts = def['parts'] as List<dynamic>? ?? const [];
              final isReport = parts.any((p) =>
                  p is Map &&
                  (p['type'] == 'subsummary' ||
                      p['type'] == 'leading_grand_summary' ||
                      p['type'] == 'trailing_grand_summary'));
              final objs = def['objects'] as List<dynamic>? ?? const [];
              final hasEditableFields = objs.any((o) => o is Map && o['type'] == 'field');
              return view == 'form' && !isReport && hasEditableFields;
            }).firstOrNull;
            selectedLayoutModel ??= layouts.first;

            _applyLayout(selectedLayoutModel, tables);
          } else if (tables.isNotEmpty) {
            _selectedTable = tables.first;
            unawaited(_loadSavedFinds());
            _activeLayout = LayoutDefinitionModel.defaultForTable(
              _selectedTable!.displayName,
              _selectedTable!.columns.map((c) => (name: c.name, label: c.displayName)).toList(),
            );
          } else {
            _selectedTable = null;
            _activeLayout = null;
          }
        });
        // Structural state updated from server — mark dirty for auto-save
        AutoSaveService.instance.markDirty();
      }
    } catch (_) {
      if (mounted) setState(() => _isLoadingTables = false);
    }
  }

  /// Whether a record command is enabled: always on a layout of this
  /// solution, and on one of another solution's table when the account the
  /// session holds there may (#107).
  bool _recordCommand(bool Function(RecordPrivileges privileges) allowed) =>
      _externalLayoutOccurrence == null || allowed(_externalPrivileges ?? const RecordPrivileges());

  void _applyLayout(LayoutModel layoutModel, [List<TableModel>? tablesList]) {
    final tables = tablesList ?? _tables;
    // A layout on another solution's table is never bound to a local
    // table: Browse, New and Delete would act on that table's records.
    final external = externalOccurrenceOfLayout(layoutModel, _occurrences);
    _externalLayoutOccurrence = external;
    _externalPrivileges = null;
    if (external != null) {
      _selectedTable = null;
      try {
        _activeLayout = LayoutDefinitionModel.fromJson(layoutModel.definition).copyWith(
          id: layoutModel.id,
          name: layoutModel.name,
        );
      } catch (_) {
        _activeLayout = null;
      }
      return;
    }
    final toName = layoutModel.definition['table_occurrence']?.toString().toLowerCase();
    TableModel? matchTable;
    // The layout's occurrence says which table it shows, before a name in
    // its definition: an occurrence may be named like another table.
    final occurrence = _occurrences.where((o) => o.id == layoutModel.tableOccurrenceId).firstOrNull;
    final baseTableId = occurrence?.baseTableId;
    if (baseTableId != null && baseTableId.isNotEmpty) {
      matchTable = tables.where((t) => t.id == baseTableId).firstOrNull;
    }
    if (toName != null) {
      matchTable ??= tables.where((t) =>
          t.displayName.toLowerCase() == toName ||
          t.name.toLowerCase() == toName).firstOrNull;
    }
    matchTable ??= tables.where((t) => t.id == layoutModel.tableOccurrenceId).firstOrNull;
    matchTable ??= tables.where((t) =>
        layoutModel.name.toLowerCase().contains(t.displayName.toLowerCase()) ||
        layoutModel.name.toLowerCase().contains(t.name.toLowerCase())).firstOrNull;
    matchTable ??= (_selectedTable != null && tables.any((t) => t.id == _selectedTable!.id))
        ? _selectedTable
        : (tables.isNotEmpty ? tables.first : null);

    _selectedTable = matchTable;
    if (matchTable?.name != _savedFindsTable) unawaited(_loadSavedFinds());

    try {
      final definition = LayoutDefinitionModel.fromJson(layoutModel.definition);
      _activeLayout = definition.copyWith(
        id: layoutModel.id,
        name: layoutModel.name,
        // A migrated layout names its occurrence beside its definition only.
        // Fields along a path, and related fields, are read from it: from
        // the table's first occurrence, a layout on another occurrence of
        // the same table would show the records that one reaches.
        tableOccurrence: definition.tableOccurrence.trim().isEmpty ? occurrence?.name : null,
      );
    } catch (_) {
      if (matchTable != null) {
        _activeLayout = LayoutDefinitionModel.defaultForTable(
          matchTable.displayName,
          matchTable.columns.map((c) => (name: c.name, label: c.displayName)).toList(),
        ).copyWith(id: layoutModel.id, name: layoutModel.name);
      }
    }
  }

  void _selectLayout(LayoutModel layout) {
    setState(() {
      _hasManualMenuSetOverride = false;
      _manualMenuSetOverride = null;
      _applyLayout(layout);
    });
  }

  Future<void> _loadMenuSets() async {
    if (_currentUser == null) return;
    try {
      final listing = await ref.read(apiClientProvider).listMenuSets();
      if (!mounted) return;
      setState(() => _menuSets = listing.menuSets);
    } catch (_) {
      if (mounted) setState(() => _menuSets = const []);
    }
  }

  /// Installs the menu set a script names (#267): the one the menu bar shows
  /// for this session and, with [fileDefault], the solution's default, saved
  /// on the server. False when no set has that name or the server refuses it.
  Future<bool> _installMenuSet({required String name, required bool fileDefault}) async {
    final set = _menuSets.where((s) => s.name == name).firstOrNull;
    if (set == null) return false;
    if (fileDefault && !set.isDefault) {
      try {
        await ref.read(apiClientProvider).updateMenuSet(
              set.id,
              name: set.name,
              menus: set.menus,
              isDefault: true,
            );
        await _loadMenuSets();
      } catch (_) {
        return false;
      }
    }
    if (!mounted) return false;
    setState(() {
      _hasManualMenuSetOverride = false;
      _manualMenuSetOverride = null;
      _installedMenuSetId = set.id;
    });
    return true;
  }

  Future<void> _loadSolutionMeta() async {
    if (_currentUser == null) return;
    try {
      final meta = await ref.read(apiClientProvider).getSolutionMeta();
      if (!mounted) return;
      setState(() {
        _designLocked = meta.designLocked;
        if (meta.solutionName.isNotEmpty) {
          _activeSolutionName = meta.solutionName;
        }
        if (meta.fileOptions != null && meta.fileOptions!.isNotEmpty) {
          _fileOptions = FileOptionsModel.fromJson(meta.fileOptions!);
          if (_fileOptions.hideAllToolbars || _isKioskForCurrentUser) {
            _isToolbarVisible = false;
          }
        }
        if (meta.pageSetup != null && meta.pageSetup!.isNotEmpty) {
          _pageSetup = PageSetupModel.fromJson(meta.pageSetup!);
        }
      });
      if (_isKioskRuntimeActive) {
        ref.read(operationalModeProvider.notifier).setMode(OperationalMode.browse);
        _navigateToKioskHomeLayout();
      }
    } catch (_) {
      if (mounted) setState(() => _designLocked = false);
    }
    // Only now is it known whether this session is a Kiosk one and what the
    // solution's update policy is, so this is the earliest point at which an
    // update may be offered.
    unawaited(_checkClientUpdateInBackground());
  }

  /// Navigates to the Primary / Home layout configured for Kiosk Mode (or the
  /// solution's startup layout / first layout).
  void _navigateToKioskHomeLayout([List<LayoutModel>? layoutsList]) {
    final layouts = layoutsList ?? _serverLayouts;
    if (layouts.isEmpty) return;

    LayoutModel? home;
    if (_fileOptions.kioskPrimaryLayoutId.isNotEmpty) {
      home = layouts
          .where((l) => l.id == _fileOptions.kioskPrimaryLayoutId)
          .firstOrNull;
    }
    if (home == null && _fileOptions.kioskPrimaryLayoutName.isNotEmpty) {
      final targetName = _fileOptions.kioskPrimaryLayoutName.toLowerCase();
      home = layouts
          .where((l) => l.name.toLowerCase() == targetName)
          .firstOrNull;
    }
    if (home == null && _fileOptions.startupLayoutId.isNotEmpty) {
      home = layouts
          .where((l) =>
              l.id == _fileOptions.startupLayoutId ||
              l.name.toLowerCase() ==
                  _fileOptions.startupLayoutId.toLowerCase())
          .firstOrNull;
    }
    home ??= layouts
        .where((l) {
          final n = l.name.toLowerCase();
          return n.contains('home') ||
              n.contains('menu') ||
              n.contains('inicio') ||
              n.contains('welcome');
        })
        .firstOrNull;
    home ??= layouts.first;

    _selectLayout(home);
    if (ref.read(operationalModeProvider) != OperationalMode.browse) {
      ref.read(operationalModeProvider.notifier).setMode(OperationalMode.browse);
    }
  }

  void _enterKioskSimulation() {
    if (!mounted) return;
    setState(() {
      _kioskSimulatedByAdmin = true;
    });
    _navigateToKioskHomeLayout();
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: const Text(
          'Kiosk Mode Simulation active (Non-Admin lockout). Press Esc or click the top-right badge to return to Developer view.',
        ),
        backgroundColor: Colors.teal.shade800,
        duration: const Duration(seconds: 4),
      ),
    );
  }

  void _exitKioskSimulation() {
    if (!mounted || !_kioskSimulatedByAdmin) return;
    setState(() {
      _kioskSimulatedByAdmin = false;
    });
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: const Text(
          'Exited Kiosk Mode simulation. Admin menus and toolbars restored.',
        ),
        backgroundColor: Colors.blueGrey.shade800,
        duration: const Duration(seconds: 2),
      ),
    );
  }

  void _handleAdjustWindow(String windowMode) {
    final normalized = windowMode.toLowerCase();
    if (normalized == 'restore' || normalized == 'resize_to_fit') {
      ref.read(zoomProvider.notifier).resetZoom();
    } else if (normalized == 'maximize') {
      ref.read(zoomProvider.notifier).setZoom(1.0);
    }
    if (mounted && !_isKioskRuntimeActive) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('Adjust Window [$windowMode] applied.'),
          duration: const Duration(seconds: 1),
        ),
      );
    }
  }

  Future<void> _handleDeveloperUtilities() async {
    if (_currentUser == null) {
      unawaited(_startAuthSequence());
      return;
    }
    if (_currentUser!.role != 'owner') {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('Developer Utilities require an account with the Owner role.'),
        ),
      );
      return;
    }
    final client = ref.read(apiClientProvider);
    var initialMeta = SolutionMetaModel(
      database: _activeDatabaseName,
      solutionName: _reportedSolutionName ?? _activeDatabaseName,
      designLocked: _designLocked,
      fileOptions: _fileOptions.toJson(),
      pageSetup: _pageSetup.toJson(),
    );
    try {
      initialMeta = await client.getSolutionMeta();
    } catch (_) {}
    if (!mounted) return;
    await DeveloperUtilitiesDialog.show(
      context,
      apiClient: client,
      initialMeta: initialMeta,
      layouts: _serverLayouts,
      onLayoutsUpdated: () => _loadTables(targetLayoutId: _activeLayout?.id),
      onSimulateKiosk: _enterKioskSimulation,
      onMetaChanged: (updated) {
        if (!mounted) return;
        setState(() {
          _designLocked = updated.designLocked;
          if (updated.solutionName.isNotEmpty) {
            _activeSolutionName = updated.solutionName;
          }
          if (updated.fileOptions != null && updated.fileOptions!.isNotEmpty) {
            _fileOptions = FileOptionsModel.fromJson(updated.fileOptions!);
          }
        });
        if (updated.designLocked &&
            ref.read(operationalModeProvider) == OperationalMode.layout) {
          ref.read(operationalModeProvider.notifier).setMode(OperationalMode.browse);
        }
        unawaited(_loadTables(targetLayoutId: _activeLayout?.id));
      },
      onKioskModeChanged: (kioskEnabled) {
        if (!mounted) return;
        // Conditional Privilege: Only hide toolbars automatically if the
        // current user is a non-admin account affected by Kiosk Mode.
        if (kioskEnabled && _isKioskForCurrentUser) {
          setState(() => _isToolbarVisible = false);
        }
      },
    );
  }

  Future<void> _runCustomMenuItem(CustomMenuItemModel item) async {
    final host = _dataBrowserKey.currentState;
    if (host == null) return;
    final action = ButtonActionModel.fromJson(item.action);
    final client = ref.read(apiClientProvider);
    final result = await LayoutActionRunner(
      apiClient: client,
      host: host,
      peerTokenProvider: (solution) => ExternalAccess.of(client).peerToken(context, solution),
    ).run(action);
    if (!result.completed && mounted && result.message != null) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(result.message!),
          backgroundColor: Colors.orange.shade800,
        ),
      );
    }
  }

  /// File > Manage > File References (#107). The record in hand is
  /// committed first, as FileMaker commits it before a Manage dialog. When
  /// a reference changed, the layouts are read again, unless a record is
  /// still uncommitted (its commit was refused): reading again would throw
  /// it away, and the views through the references read again on their own.
  Future<void> _handleManageFileReferences() async {
    final role = _currentUser?.role;
    final browser = _dataBrowserKey.currentState;
    if (browser != null) await browser.commitRecord();
    if (!mounted) return;
    final changed = await ManageFileReferencesDialog.show(
      context,
      apiClient: ref.read(apiClientProvider),
      canEdit: role == 'owner' || role == 'admin',
      solutionName: _activeSolutionName,
    );
    if (!changed || !mounted) return;
    if (_dataBrowserKey.currentState?.hasUncommittedRecord ?? false) return;
    unawaited(_loadTables(targetLayoutId: _activeLayout?.id));
  }

  /// File > Manage > Script Triggers (#26), on every layout's triggers or
  /// on [layoutId]'s (from Layout Setup). The record in hand is committed
  /// and the layout being designed saved first, so that reading the
  /// switched triggers again loses nothing. Closing on a trigger's script or
  /// object opens it.
  Future<void> _handleManageScriptTriggers({String? layoutId}) async {
    final role = _currentUser?.role;
    final browser = _dataBrowserKey.currentState;
    if (browser != null) await browser.commitRecord();
    final designer = _layoutDesignerKey.currentState;
    if (designer != null) await designer.commitAndSave();
    if (!mounted) return;
    final client = ref.read(apiClientProvider);
    final result = await ManageScriptTriggersDialog.show(
      context,
      apiClient: client,
      solutionName: _activeSolutionName,
      canEdit: role == 'owner' || role == 'admin',
      initialLayoutId: layoutId,
    );
    if (!mounted) return;
    if (result.changed) await _refreshLayoutTriggers(result.changedLayouts);
    if (!mounted) return;
    final script = result.openScript;
    final target = result.openLayout;
    if (script != null) {
      await ScriptWorkspaceDialog.show(context, client,
          databaseName: _activeDatabaseName, initialScriptId: script.scriptId);
    } else if (target != null) {
      final layout = _serverLayouts.where((l) => l.id == target.layoutId).firstOrNull;
      if (layout == null) return;
      if (_activeLayout?.id != layout.id) _selectLayout(layout);
      await _changeMode(OperationalMode.layout);
      final objectId = target.objectId;
      if (objectId != null) {
        WidgetsBinding.instance.addPostFrameCallback((_) => _layoutDesignerKey.currentState?.selectObject(objectId));
      }
    }
  }

  /// Reads again the layouts whose triggers were switched (#26), and takes
  /// only their triggers into the layout on screen: the window is not
  /// rebuilt, its record stays, and its OnLayoutEnter does not run again.
  Future<void> _refreshLayoutTriggers(Set<String> layoutIds) async {
    final client = ref.read(apiClientProvider);
    final fresh = <String, LayoutModel>{};
    for (final id in layoutIds) {
      try {
        fresh[id] = await client.getLayout(id);
      } on Object catch (_) {
        // Read with the next full reload.
      }
    }
    if (!mounted || fresh.isEmpty) return;
    final active = _activeLayout;
    final activeFresh = active == null ? null : fresh[active.id];
    LayoutDefinitionModel? updated;
    if (active != null && activeFresh != null) {
      final def = LayoutDefinitionModel.fromJson(activeFresh.definition);
      updated = active.copyWith(
        onLayoutEnter: def.onLayoutEnter,
        clearOnLayoutEnter: def.onLayoutEnter == null,
        onLayoutExit: def.onLayoutExit,
        clearOnLayoutExit: def.onLayoutExit == null,
        scriptTriggers: def.scriptTriggers,
      );
    }
    setState(() {
      _serverLayouts = [for (final l in _serverLayouts) fresh[l.id] ?? l];
      if (updated != null) _activeLayout = updated;
    });
    if (updated != null) _layoutDesignerKey.currentState?.adoptScriptTriggers(updated);
  }

  Future<void> _handleManageLayouts() async {
    final currentModel = _serverLayouts.where((l) => l.id == _activeLayout?.id).firstOrNull ??
        (_serverLayouts.isNotEmpty ? _serverLayouts.first : null);

    await ManageLayoutsDialog.show(
      context,
      layouts: _serverLayouts,
      tables: _tables,
      activeLayout: currentModel,
      onSelectLayout: _selectLayout,
      onLayoutsChanged: () => _loadTables(targetLayoutId: _activeLayout?.id),
    );
  }

  Future<void> _handleNewLayout() async {
    if (_tables.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('Please create a table first before creating a layout.')),
      );
      return;
    }

    // The assistant asks what kind of layout, which fields and in which order,
    // and builds that rather than another copy of the standard form (#33).
    final chosen = await NewLayoutAssistant.show(
      context,
      tables: _tables,
      initialTable: _selectedTable ?? _tables.first,
    );
    if (chosen == null || !mounted) return;

    final client = ref.read(apiClientProvider);
    final def = chosen.blueprint.build();

    try {
      final created = await client.createLayout(
        def.name,
        toId: chosen.table.id,
        definition: def.toJson(),
      );
      await _loadTables(targetLayoutId: created.id);
      unawaited(_changeMode(OperationalMode.layout));
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Created layout "${created.name}" in Layout Mode'),
            backgroundColor: Colors.green.shade700,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('Failed to create layout: $e'), backgroundColor: Colors.red),
        );
      }
    }
  }

  Future<void> _handleRenameActiveLayout() async {
    if (_activeLayout == null) return;
    final nameCtrl = TextEditingController(text: _activeLayout!.name);

    final newName = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Row(
          children: [
            Icon(Icons.edit, color: Color(0xFF1E88E5)),
            SizedBox(width: 8),
            Text('Rename Current Layout'),
          ],
        ),
        content: SizedBox(
          width: 360,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              const Text('Enter new layout name:', style: TextStyle(fontSize: 13)),
              const SizedBox(height: 8),
              TextField(
                controller: nameCtrl,
                autofocus: true,
                decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
                onSubmitted: (v) => Navigator.of(ctx).pop(v.trim()),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(), child: const Text('Cancel')),
          FilledButton(onPressed: () => Navigator.of(ctx).pop(nameCtrl.text.trim()), child: const Text('Rename')),
        ],
      ),
    );

    if (newName != null && newName.isNotEmpty && newName != _activeLayout!.name) {
      final client = ref.read(apiClientProvider);
      try {
        final updatedDef = _activeLayout!.copyWith(name: newName).toJson();
        await client.updateLayout(_activeLayout!.id, newName, updatedDef);
        await _loadTables(targetLayoutId: _activeLayout!.id);
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text('Layout renamed to "$newName"'),
              backgroundColor: Colors.green.shade700,
            ),
          );
        }
      } catch (e) {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text('Failed to rename layout: $e'), backgroundColor: Colors.red),
          );
        }
      }
    }
  }

  Future<void> _changeMode(OperationalMode newMode) async {
    if (_currentUser == null) {
      unawaited(_startAuthSequence());
      return;
    }

    final currentMode = ref.read(operationalModeProvider);
    if (currentMode == newMode) return;

    // If leaving Layout Mode, ensure any pending modifications are committed and saved
    if (currentMode == OperationalMode.layout) {
      final designer = _layoutDesignerKey.currentState;
      if (designer != null) {
        try {
          final savedLayout = await designer.commitAndSave();
          if (mounted) {
            setState(() {
              _activeLayout = savedLayout;
            });
          }
        } catch (_) {}
      }
    }

    if (newMode == OperationalMode.layout && _isKioskRuntimeActive) {
      return;
    }

    // File4Base Mobile runs solutions and never designs them, as FileMaker Go.
    if (newMode == OperationalMode.layout && isMobileApp) {
      return;
    }

    if (newMode == OperationalMode.layout && _designLocked) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: const Text('Design Locked: This solution’s design has been permanently locked and cannot be edited.'),
            backgroundColor: Colors.orange.shade800,
          ),
        );
      }
      return;
    }

    if (newMode == OperationalMode.layout && _currentUser != null && _currentUser!.role == 'user') {
      final activeId = _activeLayout?.id ?? '';
      final perm = _userPermissions[activeId] ?? 'read_write';
      if (perm == 'read_only' || perm == 'none') {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text('Access Restricted: User "${_currentUser!.username}" has $perm access to this layout. Layout editing is disabled.'),
              backgroundColor: Colors.orange.shade800,
            ),
          );
        }
        return;
      }
    }
    // The layout's OnModeExit trigger, or its active field's triggers, may
    // keep the window in the mode it is in (#26).
    final browser = _dataBrowserKey.currentState;
    if (browser != null && currentMode != OperationalMode.layout && !await browser.confirmModeExit(newMode)) return;
    if (!mounted) return;
    ref.read(operationalModeProvider.notifier).setMode(newMode);
  }

  Future<void> _handleNewDatabase() async {
    final client = ref.read(apiClientProvider);
    final result = await NewDatabaseDialog.show(context, client);
    if (result != null && mounted) {
      try {
        final auth = await client.login(
          username: result.user,
          password: result.databasePassword,
          database: result.databaseName,
        );
        if (mounted) {
          setState(() {
            _currentUser = auth.user;
            _activeDatabaseName = auth.database;
            _syncRealtimeAfterFrame();
            _activeSolutionFileName = result.fileName;
            _activeSolutionName = result.package.solutionName;
            _activeSolutionDirectory = result.directoryRef;
            _serverStatus = 'Online (PostgreSQL - ${auth.user.username})';
          });
          await _loadUserPermissions();
        }
      } catch (_) {
        if (mounted) {
          setState(() {
            _currentUser = UserModel(id: 'owner', username: result.user, role: 'owner');
            _activeSolutionFileName = result.fileName;
            _activeSolutionName = result.package.solutionName;
            _activeDatabaseName = result.databaseName;
            _activeSolutionDirectory = result.directoryRef;
          });
        }
      }
      await _loadTables();
      AutoSaveService.instance.configure(
        buildSolutionBytes: _exportCurrentSolutionBytes,
        directory: result.directoryRef,
        baseName: result.fileName,
      );
      AutoSaveService.instance.markDirty();
      if (mounted) {
        final locText = result.directoryRef != null ? ' to "${result.directoryRef!.displayName}"' : '';
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Created solution "${result.package.solutionName}" ($locText) with active database "${result.databaseName}". Initial owner: "${result.user}".'),
            backgroundColor: Colors.green.shade700,
          ),
        );
      }
    }
  }

  Future<void> _handleOpenSolution({int initialTab = 0}) async {
    final client = ref.read(apiClientProvider);
    final result = await OpenSolutionDialog.show(context, client, initialTab: initialTab);
    if (result == null || !mounted) return;

    setState(() {
      _activeDatabaseName = result.databaseName;
      _currentUser = result.user;
      _syncRealtimeAfterFrame();
      if (result.fileName != null) {
        _activeSolutionFileName = result.fileName!;
      }
      if (result.solutionName != null) {
        _activeSolutionName = result.solutionName!;
      }
      _serverStatus = 'Online (PostgreSQL - ${result.user.username})';
    });

    String? startupTargetLayoutId;
    if (result.package != null) {
      _fileOptions = result.package!.fileOptions;
      _pageSetup = result.package!.pageSetup;
      if (_fileOptions.hideAllToolbars) {
        _isToolbarVisible = false;
      }
      if (_fileOptions.switchLayoutOnOpen && _fileOptions.startupLayoutId.isNotEmpty) {
        startupTargetLayoutId = _fileOptions.startupLayoutId;
      }
    }

    await _loadUserPermissions();
    await _loadTables(targetLayoutId: startupTargetLayoutId);
    AutoSaveService.instance.markDirty();
    if (mounted) showLinkedSignInNotice(context, client, solutionName: _activeSolutionName);

    if (mounted) {
      final originDesc = result.type == OpenSolutionType.serverDatabase ? 'server database' : 'local file "${result.fileName}"';
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('Opened $originDesc: "${result.databaseName}" as user "${result.user.username}".'),
          backgroundColor: Colors.green.shade700,
        ),
      );
    }
  }

  /// The solution file of the open database, written by the server so that
  /// it always matches what File > Open restores (scripts, relationships,
  /// field options and accounts included; never passwords).
  Future<Uint8List> _exportCurrentSolutionBytes() async {
    final client = ref.read(apiClientProvider);
    return client.exportSolution(
      solutionName: _activeSolutionName,
      fileOptions: _fileOptions.toJson(),
      pageSetup: _pageSetup.toJson(),
    );
  }

  /// Explicit Save (Cmd+S): flushes auto-save immediately and shows a
  /// warning dialog explaining that database row data is NOT included.
  Future<void> _handleSave() async {
    final mode = ref.read(operationalModeProvider);
    if (mode == OperationalMode.layout) {
      await _layoutDesignerKey.currentState?.saveLayout();
    }

    if (_activeSolutionFileName == 'Untitled.f4p') {
      await _handleSaveAs();
      return;
    }

    // Flush the debounce timer — write to disk right now
    final flushed = await AutoSaveService.instance.flushNow();

    if (!mounted) return;

    // Show informational dialog about what is/isn't saved
    await showDialog<void>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Row(
          children: [
            Icon(Icons.save_outlined, color: Color(0xFF1E88E5)),
            SizedBox(width: 10),
            Text('Solution Saved'),
          ],
        ),
        content: SizedBox(
          width: 420,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              // Success row
              Container(
                padding: const EdgeInsets.all(10),
                decoration: BoxDecoration(
                  color: flushed ? Colors.green.shade900.withValues(alpha: 0.25) : Colors.orange.shade900.withValues(alpha: 0.25),
                  borderRadius: BorderRadius.circular(6),
                  border: Border.all(color: flushed ? Colors.green.shade600 : Colors.orange.shade600, width: 0.8),
                ),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(flushed ? Icons.check_circle_outline : Icons.warning_amber_outlined,
                        color: flushed ? Colors.green : Colors.orange, size: 20),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            flushed ? '"$_activeSolutionFileName" saved' : 'Could not write to disk',
                            style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 13),
                          ),
                          const SizedBox(height: 2),
                          Text(
                            flushed
                                ? 'Layouts, schemas, tables, and occurrences are saved.'
                                : 'Check that the save folder is still accessible.',
                            style: const TextStyle(fontSize: 12, color: Colors.grey),
                          ),
                        ],
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 12),
              // Warning row
              Container(
                padding: const EdgeInsets.all(10),
                decoration: BoxDecoration(
                  color: Colors.amber.shade900.withValues(alpha: 0.2),
                  borderRadius: BorderRadius.circular(6),
                  border: Border.all(color: Colors.amber.shade600, width: 0.8),
                ),
                child: const Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(Icons.table_rows_outlined, color: Colors.amber, size: 20),
                    SizedBox(width: 10),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            'Database rows NOT included',
                            style: TextStyle(fontWeight: FontWeight.bold, fontSize: 13, color: Colors.amber),
                          ),
                          SizedBox(height: 2),
                          Text(
                            'Record data (rows) is never auto-saved. To save a data snapshot, use File → Export Data...',
                            style: TextStyle(fontSize: 12, color: Colors.grey),
                          ),
                        ],
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(),
            child: const Text('OK'),
          ),
          ElevatedButton.icon(
            onPressed: () {
              Navigator.of(ctx).pop();
              unawaited(_handleExportData());
            },
            style: ElevatedButton.styleFrom(
              backgroundColor: const Color(0xFF1E88E5),
              foregroundColor: Colors.white,
            ),
            icon: const Icon(Icons.file_download_outlined, size: 16),
            label: const Text('Export Data Now'),
          ),
        ],
      ),
    );
  }

  Future<void> _handleSaveAs() async {
    final initialName = _activeSolutionFileName.replaceAll(RegExp(r'\.(f4p|f4b|f4data)$'), '');
    final ctrl = TextEditingController(text: initialName == 'Untitled' ? 'MySolution' : initialName);
    var pickedDir = _activeSolutionDirectory ?? SolutionStorageService.defaultDirectory;

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (context, setDlgState) {
          return AlertDialog(
            title: const Row(
              children: [
                Icon(Icons.save_as_outlined, color: Color(0xFF1E88E5)),
                SizedBox(width: 8),
                Text('Save Solution As...'),
              ],
            ),
            content: SizedBox(
              width: 480,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  const Text('DESTINATION FOLDER ON HARD DRIVE', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5)),
                  const SizedBox(height: 6),
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                    decoration: BoxDecoration(
                      border: Border.all(color: pickedDir != null ? const Color(0xFF1E88E5) : Colors.grey.shade700),
                      borderRadius: BorderRadius.circular(6),
                      color: pickedDir != null ? const Color(0xFF1E88E5).withValues(alpha: 0.08) : Colors.black12,
                    ),
                    child: Row(
                      children: [
                        Icon(pickedDir != null ? Icons.folder : Icons.folder_open, color: pickedDir != null ? const Color(0xFF1E88E5) : Colors.grey, size: 20),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            pickedDir?.displayName ?? 'No folder selected (will prompt on save)',
                            style: TextStyle(
                              fontSize: 13,
                              fontWeight: pickedDir != null ? FontWeight.bold : FontWeight.normal,
                              color: pickedDir != null ? Colors.white : Colors.grey,
                            ),
                            overflow: TextOverflow.ellipsis,
                          ),
                        ),
                        OutlinedButton(
                          onPressed: () async {
                            final dir = await SolutionStorageService.pickDirectory();
                            if (dir != null) {
                              setDlgState(() => pickedDir = dir);
                            }
                          },
                          child: Text(pickedDir == null ? 'Choose Folder...' : 'Change...'),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(height: 16),
                  const Text('SOLUTION FILE BASE NAME', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5)),
                  const SizedBox(height: 6),
                  TextField(
                    controller: ctrl,
                    autofocus: true,
                    decoration: const InputDecoration(
                      labelText: 'Base File Name',
                      helperText: 'Saves <name>.f4p (layouts/config). Use File → Export Data... to save database rows.',
                      border: OutlineInputBorder(),
                      isDense: true,
                      prefixIcon: Icon(Icons.file_present_outlined, size: 20),
                    ),
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Cancel')),
              ElevatedButton(
                onPressed: () {
                  if (ctrl.text.trim().isNotEmpty) {
                    Navigator.of(ctx).pop(true);
                  }
                },
                child: const Text('Save Solution File'),
              ),
            ],
          );
        },
      ),
    );

    if (confirmed == true && ctrl.text.trim().isNotEmpty) {
      final baseName = ctrl.text.trim().replaceAll(RegExp(r'\.(f4p|f4b|f4data)$'), '');
      setState(() {
        _activeSolutionFileName = '$baseName.f4p';
        _activeSolutionName = baseName;
        _activeSolutionDirectory = pickedDir;
      });
      if (pickedDir != null) {
        SolutionStorageService.setDefaultDirectory(pickedDir);
        AutoSaveService.instance.updateLocation(
          directory: pickedDir!,
          baseName: baseName,
        );
      }
      await _handleSave();
    }
  }

  void _handleSaveCopyAs() {
    final client = ref.read(apiClientProvider);
    unawaited(SaveCopyDialog.show(
      context,
      apiClient: client,
      activeSolutionName: _activeSolutionName,
      activeDatabaseName: _activeDatabaseName,
      onExportSolution: _exportCurrentSolutionBytes,
    ));
  }

  /// Export database row data (.f4data) explicitly — never auto-saved.
  Future<void> _handleExportData() async {
    final client = ref.read(apiClientProvider);
    try {
      final bytes = await client.exportDatabaseData();
      final baseName = _activeSolutionName.replaceAll(RegExp(r'\.(f4p|f4b|f4data)$'), '');
      final filename = '${baseName}_data.f4data';

      // Save to the active/default solution directory, or prompt and remember it
      var targetDir = _activeSolutionDirectory ?? SolutionStorageService.defaultDirectory;
      if (targetDir == null) {
        targetDir = await SolutionStorageService.pickDirectory();
        if (targetDir != null && mounted) {
          setState(() => _activeSolutionDirectory = targetDir);
        }
      }
      await SolutionStorageService.saveFile(
        filename: filename,
        bytes: bytes,
        directoryRef: targetDir,
      );

      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Database data exported as "$filename" in MessagePack format.'),
            backgroundColor: Colors.green.shade700,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Export failed: $e'),
            backgroundColor: Colors.red,
          ),
        );
      }
    }
  }

  /// Import database row data (.f4data) into the active database.
  Future<void> _handleImportData() async {
    final client = ref.read(apiClientProvider);
    try {
      final file = await SolutionStorageService.pickFile(
        allowedExtensions: ['f4data'],
      );
      if (file == null) return;
      final res = await client.importDatabaseData(file.bytes);
      final inserted = res['records_inserted'] ?? res['records_count'] ?? 0;
      final tablesRestored = res['tables_restored'] ?? 0;
      _dataBrowserKey.currentState?.fetchRecords();
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Imported $inserted record(s) across $tablesRestored table(s) from "${file.name}".'),
            backgroundColor: Colors.green.shade700,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Data import failed: $e'),
            backgroundColor: Colors.red,
          ),
        );
      }
    }
  }

  void _openServerConnectionDialog() {
    final currentUrl = ref.read(serverUrlProvider);
    unawaited(ServerConnectionDialog.show(
      context,
      currentUrl: currentUrl,
      onConnect: (newUrl) {
        ref.read(serverUrlProvider.notifier).setUrl(newUrl);
        unawaited(_checkServer());
      },
    ));
  }

  void _handlePreferences() {
    final currentUrl = ref.read(serverUrlProvider);
    unawaited(PreferencesDialog.show(
      context,
      currentServerUrl: currentUrl,
      onOpenServerSettings: _openServerConnectionDialog,
    ));
  }

  Future<void> _handleFileOptions() async {
    final client = ref.read(apiClientProvider);
    final updated = await FileOptionsDialog.show(
      context,
      initialOptions: _fileOptions,
      layouts: _serverLayouts,
      currentUser: _currentUser,
      apiClient: client,
    );
    if (updated != null && mounted) {
      setState(() {
        _fileOptions = updated;
        if (updated.hideAllToolbars) {
          _isToolbarVisible = false;
        }
      });
      unawaited(
        client
            .updateSolutionOptions(
              solutionName: _activeSolutionName,
              fileOptions: _fileOptions.toJson(),
              pageSetup: _pageSetup.toJson(),
            )
            .catchError((_) => SolutionMetaModel(
                  database: _activeDatabaseName,
                  solutionName: _activeSolutionName,
                )),
      );
      AutoSaveService.instance.markDirty();
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('File options updated successfully.'),
          backgroundColor: Colors.green,
        ),
      );
    }
  }

  Future<void> _handlePageSetup() async {
    final client = ref.read(apiClientProvider);
    final updated = await PageSetupDialog.show(
      context,
      initialPageSetup: _pageSetup,
    );
    if (updated != null && mounted) {
      setState(() {
        _pageSetup = updated;
      });
      unawaited(
        client
            .updateSolutionOptions(
              solutionName: _activeSolutionName,
              fileOptions: _fileOptions.toJson(),
              pageSetup: _pageSetup.toJson(),
            )
            .catchError((_) => SolutionMetaModel(
                  database: _activeDatabaseName,
                  solutionName: _activeSolutionName,
                )),
      );
      AutoSaveService.instance.markDirty();
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('Page setup saved: ${updated.paperSizeName} (${updated.isLandscape ? "Landscape" : "Portrait"}) via ${updated.printer}.'),
          backgroundColor: Colors.green,
        ),
      );
    }
  }

  Future<void> _handleChangePassword() async {
    if (_currentUser == null) {
      unawaited(_startAuthSequence());
      return;
    }
    final client = ref.read(apiClientProvider);
    final changed = await ChangePasswordDialog.show(
      context,
      apiClient: client,
      currentUser: _currentUser!,
      databaseName: _activeDatabaseName,
    );
    if (changed == true && mounted) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('Password for "${_currentUser!.username}" updated successfully.'),
          backgroundColor: Colors.green.shade700,
        ),
      );
    }
  }

  Future<void> _handleExportRecords() async {
    if (_currentUser == null) {
      unawaited(_startAuthSequence());
      return;
    }
    if (!_capabilities.contains(Capability.bulkExport)) {
      _reportMissingCapability(Capability.bulkExport);
      return;
    }
    if (_tables.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('No tables available to export.'),
          backgroundColor: Colors.orange,
        ),
      );
      return;
    }
    final client = ref.read(apiClientProvider);
    await ExportRecordsDialog.show(
      context,
      apiClient: client,
      tables: _tables,
      initialTable: _selectedTable,
      // So the export can be of the found set rather than the table (#38).
      findRequests: _foundSetRequests,
      foundCount: _totalRecords,
    );
  }

  // ─── Saved finds (#34) ─────────────────────────────────────────────────────

  /// Reads the finds saved on the table in hand. A server without them, or a
  /// table nobody has saved a find on, simply gives an empty menu.
  Future<void> _loadSavedFinds() async {
    final table = _selectedTable;
    if (table == null || _currentUser == null) {
      _savedFindsTable = null;
      if (mounted && _savedFinds.isNotEmpty) setState(() => _savedFinds = const []);
      return;
    }
    _savedFindsTable = table.name;
    try {
      final finds = await ref.read(apiClientProvider).listSavedFinds(table: table.name);
      // Another table may have been chosen while this was in flight.
      if (mounted && _savedFindsTable == table.name) setState(() => _savedFinds = finds);
    } catch (_) {
      if (mounted) setState(() => _savedFinds = const []);
    }
  }

  /// Records > Saved Finds > Save Current Find...: names the requests Find
  /// mode holds now and stores them.
  Future<void> _handleSaveCurrentFind() async {
    final table = _selectedTable;
    final browser = _dataBrowserKey.currentState;
    if (table == null || browser == null) return;

    final requests = browser.currentFindRequests();
    if (requests.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('Type the criteria to save in Find mode first.'),
          backgroundColor: Colors.orange,
        ),
      );
      return;
    }

    final name = await SaveFindDialog.show(
      context,
      tableLabel: table.displayName,
      existing: _savedFinds,
      requests: requests,
    );
    if (name == null || !mounted) return;

    try {
      await ref.read(apiClientProvider).createSavedFind(
            name: name,
            table: table.name,
            requests: requests,
          );
      await _loadSavedFinds();
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('Saved the find "$name". It is in Records > Saved Finds.'),
          backgroundColor: Colors.green.shade700,
        ),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(e.toString().replaceFirst('Exception: ', '')),
          backgroundColor: Colors.red.shade700,
        ),
      );
    }
  }

  /// Runs a saved find: its requests go into Find mode and the find is
  /// performed, so the found set and the boxes agree.
  Future<void> _handleRunSavedFind(SavedFindModel find) async {
    final browser = _dataBrowserKey.currentState;
    if (browser == null) return;
    await browser.runSavedFind(find);
  }

  Future<void> _handleManageSavedFinds() async {
    final table = _selectedTable;
    if (table == null) return;
    final changed = await ManageSavedFindsDialog.show(
      context,
      apiClient: ref.read(apiClientProvider),
      tableLabel: table.displayName,
      finds: _savedFinds,
    );
    if (changed) await _loadSavedFinds();
  }

  /// File > Import Records > External SQL Data Source...: reads the records
  /// out of another SQL database instead of a file (#47).
  Future<void> _handleImportFromDataSource() =>
      _handleImportRecords(source: ImportSourceKind.external);

  /// File > Import Records: brings records in from a CSV, a tab-separated
  /// file, an Excel workbook or XML (#38).
  Future<void> _handleImportRecords({ImportSourceKind source = ImportSourceKind.file}) async {
    if (_currentUser == null) {
      unawaited(_startAuthSequence());
      return;
    }
    if (!_capabilities.contains(Capability.bulkImport)) {
      _reportMissingCapability(Capability.bulkImport);
      return;
    }
    final table = _selectedTable;
    if (table == null) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(
          content: Text('Choose the table to import into first.'),
          backgroundColor: Colors.orange,
        ),
      );
      return;
    }

    final client = ref.read(apiClientProvider);
    final report = await ImportRecordsDialog.show(
      context,
      table: table,
      apiClient: client,
      initialSource: source,
      canReadWithStatement: _currentUser?.isOwner ?? false,
    );
    if (report == null || !mounted) return;

    // The found set is now out of date, so the records are read again.
    _dataBrowserKey.currentState?.fetchRecords();
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text('Imported ${report.added} added, ${report.updated} updated '
            'from ${report.rows} row(s).'),
        backgroundColor: Colors.green.shade700,
      ),
    );
  }

  /// File > Print: prints the page shown in Preview mode (switching to it
  /// first), as a PDF of the Page Setup paper size.
  Future<void> _handlePrint() async {
    if (ref.read(operationalModeProvider) != OperationalMode.preview) {
      unawaited(_changeMode(OperationalMode.preview));
    }
    // Wait for the preview to load its records and lay out the sheet.
    for (var i = 0; i < 50 && (_previewState == null || !_previewState!.isReady); i++) {
      await Future<void>.delayed(const Duration(milliseconds: 100));
    }
    await _previewState?.printPages(allRecords: false);
  }

  Future<void> _handleQuit() async {
    // 1. If currently in Layout mode, commit pending layout changes
    final mode = ref.read(operationalModeProvider);
    if (mode == OperationalMode.layout) {
      try {
        await _layoutDesignerKey.currentState?.saveLayout();
      } catch (_) {}
    }

    // 2. If authenticated and dirty/active, flush auto-save to disk
    try {
      await AutoSaveService.instance.flushNow();
    } catch (_) {}

    // 3. Confirm exit if needed, or close immediately
    if (!mounted) return;
    final shouldQuit = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Row(
          children: [
            Icon(Icons.exit_to_app, color: Colors.redAccent),
            SizedBox(width: 8),
            Text('Quit File4Base'),
          ],
        ),
        content: const Text(
          'All changes have been saved. Are you sure you want to close the application?',
          style: TextStyle(fontSize: 14),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: Colors.redAccent),
            onPressed: () => Navigator.of(ctx).pop(true),
            child: const Text('Quit'),
          ),
        ],
      ),
    );

    if (shouldQuit == true) {
      SolutionStorageService.triggerQuit();
    }
  }

  // ─── View & Format Menu Helpers ────────────────────────────────────────────

  LayoutObjectStyle _currentActiveStyle(OperationalMode mode) {
    if (mode == OperationalMode.layout) {
      return _layoutDesignerKey.currentState?.activeStyle ??
          const LayoutObjectStyle();
    }
    return _dataBrowserKey.currentState?.activeStyle ??
        const LayoutObjectStyle();
  }

  String? _currentTargetLabel(OperationalMode mode) {
    if (mode == OperationalMode.layout) {
      return _layoutDesignerKey.currentState?.activeTargetLabel;
    }
    final activeField = _dataBrowserKey.currentState?.activeFieldName;
    if (activeField != null) return '::$activeField';
    final obj = _dataBrowserKey.currentState?.activeFieldObject;
    if (obj != null) {
      return obj.type == 'field'
          ? '::${obj.fieldBinding?.fieldName ?? 'field'}'
          : (obj.text.isNotEmpty ? obj.text : obj.type);
    }
    return null;
  }

  void _applyActiveStyle(OperationalMode mode, LayoutObjectStyle newStyle) {
    if (mode == OperationalMode.layout) {
      _layoutDesignerKey.currentState?.applyStyle(newStyle);
      setState(() {});
      return;
    }
    final browser = _dataBrowserKey.currentState;
    final activeObj = browser?.activeFieldObject;
    if (activeObj != null) {
      _applyBrowseObjectStyle(activeObj.id, newStyle);
    }
  }

  void _applyBrowseObjectStyle(String objectId, LayoutObjectStyle newStyle) {
    final layout = _activeLayout;
    if (layout == null) return;
    final updated = layout.copyWith(
      objects: layout.objects
          .map((o) => o.id == objectId ? o.copyWith(style: newStyle) : o)
          .toList(),
    );
    setState(() => _activeLayout = updated);
    AutoSaveService.instance.markDirty();
    if (!updated.id.startsWith('layout_')) {
      final client = ref.read(apiClientProvider);
      final toId = _selectedTable?.id ?? '';
      unawaited(
        client
            .updateLayout(
              updated.id,
              updated.name,
              updated.toJson(),
            )
            .catchError((_) => LayoutModel(
                  id: updated.id,
                  name: updated.name,
                  tableOccurrenceId: toId,
                  definition: updated.toJson(),
                )),
      );
    }
  }

  Future<void> _openTextFormatModal(OperationalMode mode) async {
    final next = await FormatDialogs.showTextFormatDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
      targetName: _currentTargetLabel(mode),
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  Future<void> _openNumberFormatModal(OperationalMode mode) async {
    final next = await FormatDialogs.showNumberFormatDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  Future<void> _openDateFormatModal(OperationalMode mode) async {
    final next = await FormatDialogs.showDateFormatDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  Future<void> _openTimeFormatModal(OperationalMode mode) async {
    final next = await FormatDialogs.showTimeFormatDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
      includeDate: false,
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  Future<void> _openTimestampFormatModal(OperationalMode mode) async {
    final next = await FormatDialogs.showTimeFormatDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
      includeDate: true,
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  Future<void> _openConditionalFormatModal(OperationalMode mode) async {
    final designer = mode == OperationalMode.layout ? _layoutDesignerKey.currentState : null;
    final next = await FormatDialogs.showConditionalFormattingDialog(
      context,
      initialStyle: _currentActiveStyle(mode),
      targetName: _currentTargetLabel(mode),
      editFormula: designer?.editCalculation,
    );
    if (next != null && mounted) _applyActiveStyle(mode, next);
  }

  @override
  Widget build(BuildContext context) {
    final mode = ref.watch(operationalModeProvider);
    final isKiosk = _isKioskRuntimeActive;
    ref.listen<int>(sessionExpiredProvider, (previous, next) => _handleSessionExpired());

    return CallbackShortcuts(
      bindings: {
        if (_kioskSimulatedByAdmin)
          const SingleActivator(LogicalKeyboardKey.escape): _exitKioskSimulation,
        const SingleActivator(LogicalKeyboardKey.keyB, meta: true): () => _changeMode(OperationalMode.browse),
        const SingleActivator(LogicalKeyboardKey.keyF, meta: true): () => _changeMode(OperationalMode.find),
        if (!isKiosk)
          const SingleActivator(LogicalKeyboardKey.keyL, meta: true): () => _changeMode(OperationalMode.layout),
        const SingleActivator(LogicalKeyboardKey.keyU, meta: true): () => _changeMode(OperationalMode.preview),
        if (!isKiosk) ...{
          const SingleActivator(LogicalKeyboardKey.keyS, meta: true): _handleSave,
          const SingleActivator(LogicalKeyboardKey.keyS, meta: true, shift: true): _handleSaveAs,
          const SingleActivator(LogicalKeyboardKey.keyO, meta: true): _handleOpenSolution,
          const SingleActivator(LogicalKeyboardKey.keyN, meta: true): _handleNewDatabase,
          const SingleActivator(LogicalKeyboardKey.keyP, meta: true, shift: true): _handlePageSetup,
          const SingleActivator(LogicalKeyboardKey.comma, meta: true): _handlePreferences,
          const SingleActivator(LogicalKeyboardKey.comma, control: true): _handlePreferences,
        },
        const SingleActivator(LogicalKeyboardKey.keyQ, meta: true): _handleQuit,
        const SingleActivator(LogicalKeyboardKey.keyQ, control: true): _handleQuit,
        const SingleActivator(LogicalKeyboardKey.equal, meta: true): () => ref.read(zoomProvider.notifier).zoomIn(),
        const SingleActivator(LogicalKeyboardKey.equal, control: true): () => ref.read(zoomProvider.notifier).zoomIn(),
        const SingleActivator(LogicalKeyboardKey.add, meta: true): () => ref.read(zoomProvider.notifier).zoomIn(),
        const SingleActivator(LogicalKeyboardKey.add, control: true): () => ref.read(zoomProvider.notifier).zoomIn(),
        const SingleActivator(LogicalKeyboardKey.minus, meta: true): () => ref.read(zoomProvider.notifier).zoomOut(),
        const SingleActivator(LogicalKeyboardKey.minus, control: true): () => ref.read(zoomProvider.notifier).zoomOut(),
        const SingleActivator(LogicalKeyboardKey.digit0, meta: true): () => ref.read(zoomProvider.notifier).resetZoom(),
        const SingleActivator(LogicalKeyboardKey.digit0, control: true): () => ref.read(zoomProvider.notifier).resetZoom(),
      },
      child: Focus(
        autofocus: true,
        child: Scaffold(
          body: SafeArea(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (!isKiosk)
                  File4BaseMenuBar(
                    activeMode: mode,
                    isAuthenticated: _currentUser != null,
                    onSignIn: _startAuthSequence,
                    onSignOut: _handleSignOut,
                    onModeChanged: _changeMode,
                    mobile: isMobileApp,
                  onManageDatabase: () async {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    await ManageDatabaseDialog.show(context);
                    unawaited(_loadTables());
                  },
                  onManageLayouts: () {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    unawaited(_handleManageLayouts());
                  },
                  onManageSecurity: () async {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    if (_currentUser!.role == 'user') {
                      ScaffoldMessenger.of(context).showSnackBar(
                        const SnackBar(
                          content: Text('Access Denied: Only Owner or Admin accounts can manage security and user accounts.'),
                          backgroundColor: Colors.red,
                        ),
                      );
                      return;
                    }
                    final client = ref.read(apiClientProvider);
                    await ManageSecurityDialog.show(
                      context,
                      client,
                      _currentUser!,
                      databaseName: _activeDatabaseName,
                      onModified: () async {
                        AutoSaveService.instance.markDirty();
                      },
                    );
                    await _loadUserPermissions();
                    await _loadTables();
                  },
                  onManageScripts: () async {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    final client = ref.read(apiClientProvider);
                    await ScriptWorkspaceDialog.show(
                      context,
                      client,
                      databaseName: _activeDatabaseName,
                    );
                  },
                  onScriptWorkspace: () async {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    final client = ref.read(apiClientProvider);
                    await ScriptWorkspaceDialog.show(
                      context,
                      client,
                      databaseName: _activeDatabaseName,
                    );
                  },
                  onManageThemes: () => ManageThemesDialog.show(context),
                  onPreferences: _handlePreferences,
                  onOpenRemote: _openServerConnectionDialog,
                  onAbout: () => AboutFile4BaseDialog.show(context, serverStatus: _serverStatus),
                  onNewDatabase: _handleNewDatabase,
                  onOpenSolution: _handleOpenSolution,
                  onSave: _handleSave,
                  onSaveAs: _handleSaveAs,
                  onSaveCopyAs: _handleSaveCopyAs,
                  onExportData: _handleExportData,
                  onImportData: _handleImportData,
                  onFileOptions: _handleFileOptions,
                  onChangePassword: _handleChangePassword,
                  onPageSetup: _handlePageSetup,
                  onPrint: _handlePrint,
                  onQuit: _handleQuit,
                  onExportRecords: _handleExportRecords,
                  onImportRecords: _handleImportRecords,
                  onSaveLayout: () => _layoutDesignerKey.currentState?.saveLayout(),
                  onNewRecord: _recordCommand((p) => p.create) ? () => _dataBrowserKey.currentState?.createNewRecord() : null,
                  onDuplicateRecord: _recordCommand((p) => p.create) ? () => _dataBrowserKey.currentState?.duplicateRecord() : null,
                  // The relookup endpoint is the data API's, not an
                  // occurrence's: unavailable on another solution's table.
                  onRelookupFieldContents: mode == OperationalMode.browse && _externalLayoutOccurrence == null
                      ? () => unawaited(_dataBrowserKey.currentState?.relookupFieldContents() ?? Future<void>.value())
                      : null,
                  onSortRecords: mode == OperationalMode.browse ? () => _dataBrowserKey.currentState?.sortRecords() : null,
                  onUnsortRecords: mode == OperationalMode.browse ? () => _dataBrowserKey.currentState?.unsort() : null,
                  onCommitRecord: mode == OperationalMode.browse ? () => _dataBrowserKey.currentState?.commitRecord() : null,
                  onRevertRecord: mode == OperationalMode.browse ? () => _dataBrowserKey.currentState?.revertRecord() : null,
                  onGoToRecord: mode == OperationalMode.browse
                      ? (target) => _dataBrowserKey.currentState?.goToRecordNamed(target)
                      : null,
                  onDeleteRecord: _recordCommand((p) => p.delete) ? () => _dataBrowserKey.currentState?.deleteCurrentRecord() : null,
                  onShowAllRecords: _externalLayoutOccurrence != null
                      ? null
                      : () {
                          unawaited(_changeMode(OperationalMode.browse));
                          _dataBrowserKey.currentState?.fetchRecords();
                        },
                  onManageValueLists: _currentUser == null
                      ? null
                      : () => ManageValueListsDialog.show(context),
                  onManageCustomFunctions: _currentUser == null
                      ? null
                      : () => ManageCustomFunctionsDialog.show(context),
                  onManageFileReferences: _currentUser == null ? null : _handleManageFileReferences,
                  onManageScriptTriggers: _currentUser == null ? null : _handleManageScriptTriggers,
                  onPerformFind: _externalLayoutOccurrence != null ? null : () => _dataBrowserKey.currentState?.performFind(),
                  onNewFindRequest: mode == OperationalMode.find
                      ? () => _dataBrowserKey.currentState?.newFindRequest()
                      : null,
                  onDuplicateFindRequest: mode == OperationalMode.find
                      ? () => _dataBrowserKey.currentState?.duplicateFindRequest()
                      : null,
                  onDeleteFindRequest: mode == OperationalMode.find
                      ? () => _dataBrowserKey.currentState?.deleteFindRequest()
                      : null,
                  onDeleteAllFindRequests: mode == OperationalMode.find
                      ? () => _dataBrowserKey.currentState?.deleteAllFindRequests()
                      : null,
                  onToggleFindOmit: mode == OperationalMode.find
                      ? () {
                          final browser = _dataBrowserKey.currentState;
                          if (browser == null) return;
                          final next = !browser.isOmit;
                          setState(() => _isFindOmit = next);
                          browser.toggleOmit(next);
                        }
                      : null,
                  onGoToFindRequest: mode == OperationalMode.find
                      ? (target) => _dataBrowserKey.currentState?.goToFindRequest(target)
                      : null,
                  onImportFromDataSource: _handleImportFromDataSource,
                  onScriptDebugger: () {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    unawaited(ScriptDebuggerDialog.show(
                      context,
                      apiClient: ref.read(apiClientProvider),
                      host: _dataBrowserKey.currentState,
                    ));
                  },
                  onDataViewer: () {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    unawaited(DataViewerDialog.show(
                      context,
                      apiClient: ref.read(apiClientProvider),
                      table: _selectedTable,
                      record: _dataBrowserKey.currentState?.currentRecord,
                      recordId: _dataBrowserKey.currentState?.currentRecordId,
                      initialWatches: _watchedExpressions,
                      onWatchesChanged: (watches) => _watchedExpressions = watches,
                    ));
                  },
                  onDesignReport: () {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    unawaited(DesignReportDialog.show(
                      context,
                      apiClient: ref.read(apiClientProvider),
                      solutionName: _reportedSolutionName,
                    ));
                  },
                  onSaveDesignAsText: () {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    unawaited(DesignReportDialog.show(
                      context,
                      apiClient: ref.read(apiClientProvider),
                      solutionName: _reportedSolutionName,
                      initialFormat: DesignReportFormat.xml,
                    ));
                  },
                  onManageCustomMenus: _designLocked
                      ? null
                      : () {
                          if (_currentUser == null) {
                            unawaited(_startAuthSequence());
                            return;
                          }
                          unawaited(ManageCustomMenusDialog.show(
                            context,
                            apiClient: ref.read(apiClientProvider),
                            layouts: _serverLayouts,
                            onChanged: () {
                              unawaited(_loadMenuSets());
                              unawaited(_loadTables(targetLayoutId: _activeLayout?.id));
                            },
                          ));
                        },
                  onDeveloperUtilities: _handleDeveloperUtilities,
                  onServerToolSelected: (toolKey) {
                    if (_currentUser == null) {
                      unawaited(_startAuthSequence());
                      return;
                    }
                    final section = switch (toolKey) {
                      'containers' => ServerToolSection.containers,
                      'backups' => ServerToolSection.backups,
                      'domain_tls' || 'tls' => ServerToolSection.domainTls,
                      'telemetry' => ServerToolSection.telemetry,
                      'sessions' => ServerToolSection.sessions,
                      'schedules' => ServerToolSection.schedules,
                      'audit_logs' || 'audit' => ServerToolSection.auditLogs,
                      'maintenance' => ServerToolSection.maintenance,
                      'notifications' => ServerToolSection.notifications,
                      _ => ServerToolSection.containers,
                    };
                    unawaited(ServerToolsDialog.show(
                      context,
                      ref.read(apiClientProvider),
                      initialSection: section,
                      activeDatabase: _activeDatabaseName,
                      management: _serverToolsManagementActions(),
                      onDatabaseRestored: _loadTables,
                      onVersionStatusChanged: ({required updateAvailable, required latestVersion}) {
                        if (mounted) {
                          setState(() {
                            _containerUpdateAvailable = updateAvailable;
                            _containerLatestVersion = latestVersion;
                          });
                        }
                      },
                    ));
                  },
                  containerUpdateAvailable: _containerUpdateAvailable,
                  containerLatestVersion: _containerLatestVersion,
                  menuSets: _menuSets,
                  activeMenuSet: _effectiveMenuSet,
                  onSelectMenuSet: (set) => setState(() {
                    _hasManualMenuSetOverride = true;
                    _manualMenuSetOverride = set;
                  }),
                  onRunCustomMenuItem: _runCustomMenuItem,
                  onManageDataSources: _currentUser == null
                      ? null
                      : () => ManageDataSourcesDialog.show(
                            context,
                            apiClient: ref.read(apiClientProvider),
                            canEdit: _currentUser!.role == 'owner',
                          ),
                  savedFinds: _savedFinds,
                  onRunSavedFind: _selectedTable == null ? null : _handleRunSavedFind,
                  onSaveCurrentFind: _selectedTable == null ? null : _handleSaveCurrentFind,
                  onManageSavedFinds: _selectedTable == null ? null : _handleManageSavedFinds,
                  isToolbarVisible: _isToolbarVisible,
                  onToggleToolbar: (visible) => setState(() => _isToolbarVisible = visible),
                  isPageMarginsVisible: _isPageMarginsVisible,
                  onTogglePageMargins: (visible) => setState(() => _isPageMarginsVisible = visible),
                  isFormattingBarVisible: _isFormattingBarVisible,
                  onToggleFormattingBar: (visible) => setState(() => _isFormattingBarVisible = visible),
                  isTextRulerVisible: _isTextRulerVisible,
                  onToggleTextRuler: (visible) => setState(() => _isTextRulerVisible = visible),
                  activeObjectStyle: _currentActiveStyle(mode),
                  onFormatStyleChanged: (newStyle) => _applyActiveStyle(mode, newStyle),
                  onOpenTextFormat: () => _openTextFormatModal(mode),
                  onOpenNumberFormat: () => _openNumberFormatModal(mode),
                  onOpenDateFormat: () => _openDateFormatModal(mode),
                  onOpenTimeFormat: () => _openTimeFormatModal(mode),
                  onOpenTimestampFormat: () => _openTimestampFormatModal(mode),
                  onOpenConditionalFormatting: () => _openConditionalFormatModal(mode),
                  onAlignObjects: mode == OperationalMode.layout
                      ? (align) => _layoutDesignerKey.currentState?.alignSelectedObjects(align)
                      : null,
                  onDistributeObjects: mode == OperationalMode.layout
                      ? (axis) => _layoutDesignerKey.currentState?.distributeSelectedObjects(axis)
                      : null,
                  onResizeObjects: mode == OperationalMode.layout
                      ? (resizeMode) => _layoutDesignerKey.currentState?.resizeSelectedObjects(resizeMode)
                      : null,
                  onZoomIn: () => ref.read(zoomProvider.notifier).zoomIn(),
                  onZoomOut: () => ref.read(zoomProvider.notifier).zoomOut(),
                  onResetZoom: () => ref.read(zoomProvider.notifier).resetZoom(),
                  onSelectZoom: (level) => ref.read(zoomProvider.notifier).setZoom(level),
                  zoomLevel: ref.watch(zoomProvider),
                  currentUserName: _currentUser?.username,
                  onInsertMedia: mode == OperationalMode.layout
                      ? (kind) => _layoutDesignerKey.currentState?.insertMedia(kind)
                      : null,
                  onInsertSymbol: mode == OperationalMode.layout
                      ? (symbol) => _layoutDesignerKey.currentState?.insertText(symbol)
                      : null,
                  onInsertMergeField: mode == OperationalMode.layout
                      ? () => _layoutDesignerKey.currentState?.insertMergeField()
                      : null,
                  onUndo: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.undo();
                      return;
                    }
                    if (!EditMenuFocusTracker.instance.undoActiveText(context) &&
                        mode == OperationalMode.browse) {
                      unawaited(_dataBrowserKey.currentState?.revertRecord());
                    }
                  },
                  onRedo: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.redo();
                      return;
                    }
                    EditMenuFocusTracker.instance.redoActiveText(context);
                  },
                  onCut: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.cutSelected();
                      return;
                    }
                    EditMenuFocusTracker.instance.cutActiveText(context);
                  },
                  onCopy: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.copySelected();
                      return;
                    }
                    EditMenuFocusTracker.instance.copyActiveText(context);
                  },
                  onPaste: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.pasteObjects();
                      return;
                    }
                    unawaited(EditMenuFocusTracker.instance.pasteActiveText(context));
                  },
                  onClear: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.clearSelected();
                      return;
                    }
                    EditMenuFocusTracker.instance.clearActiveText(context);
                  },
                  onSelectAll: () {
                    final designer = _layoutDesignerKey.currentState;
                    if (mode == OperationalMode.layout &&
                        designer != null &&
                        !designer.isEditingInlineText &&
                        !EditMenuFocusTracker.instance.hasActiveEditableFocus) {
                      designer.selectAllObjects();
                      return;
                    }
                    EditMenuFocusTracker.instance.selectAllActiveText(context);
                  },
                ),
                if (!isKiosk && _isFormattingBarVisible && _currentUser != null)
                  File4BaseFormattingBar(
                    style: _currentActiveStyle(mode),
                    targetLabel: _currentTargetLabel(mode),
                    onStyleChanged: (newStyle) => _applyActiveStyle(mode, newStyle),
                    onOpenTextFormatDialog: () => _openTextFormatModal(mode),
                    onOpenNumberFormat: () => _openNumberFormatModal(mode),
                    onOpenDateFormat: () => _openDateFormatModal(mode),
                    onOpenTimeFormat: () => _openTimeFormatModal(mode),
                    onOpenConditionalFormatting: () => _openConditionalFormatModal(mode),
                  ),
                // Main Workspace: Classic File4Base Left Status Sidebar + Content Area
                Expanded(
                  child: Stack(
                    children: [
                      // On a phone the status area is a strip above the
                      // layout: beside it, it would take a third of the width.
                      Flex(
                        direction: _phoneLayout(context) ? Axis.vertical : Axis.horizontal,
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          if (!isKiosk && _isToolbarVisible && mode != OperationalMode.layout && _currentUser != null)
                            File4BaseStatusSidebar(
                              mobile: isMobileApp,
                              compact: _phoneLayout(context),
                              layouts: _serverLayouts,
                              selectedLayout: _serverLayouts.where((l) => l.id == _activeLayout?.id).firstOrNull ??
                                  (_serverLayouts.isNotEmpty ? _serverLayouts.first : null),
                              onLayoutSelected: _selectLayout,
                              onNewLayout: _handleNewLayout,
                              onManageLayouts: _handleManageLayouts,
                              onRenameLayout: _handleRenameActiveLayout,
                              tables: _tables,
                              selectedTable: _selectedTable,
                              onTableSelected: (newTable) {
                                if (newTable != null) {
                                  setState(() {
                                    _selectedTable = newTable;
                                    unawaited(_loadSavedFinds());
                                    final matchLayout = _serverLayouts.where((l) {
                                      final toName = l.definition['table_occurrence']?.toString().toLowerCase();
                                      return toName == newTable.name.toLowerCase() ||
                                          toName == newTable.displayName.toLowerCase() ||
                                          l.tableOccurrenceId == newTable.id;
                                    }).firstOrNull;
                                    if (matchLayout != null) {
                                      _applyLayout(matchLayout);
                                    } else {
                                      _activeLayout = LayoutDefinitionModel.defaultForTable(
                                        newTable.displayName,
                                        newTable.columns.map((c) => (name: c.name, label: c.displayName)).toList(),
                                      );
                                    }
                                  });
                                }
                              },
                              mode: mode,
                              currentRecordIndex: _currentRecordIndex,
                              totalRecords: _totalRecords,
                              onPreviousRecord: () => _dataBrowserKey.currentState?.previousRecord(),
                              onNextRecord: () => _dataBrowserKey.currentState?.nextRecord(),
                              onGoToRecord: (index) => _dataBrowserKey.currentState?.goToRecord(index),
                              onManageDatabase: () async {
                                await ManageDatabaseDialog.show(context);
                                unawaited(_loadTables());
                              },
                              isFindOmit: _isFindOmit,
                              onToggleOmit: (val) {
                                setState(() => _isFindOmit = val);
                                _dataBrowserKey.currentState?.toggleOmit(val);
                              },
                              onPerformFind: _externalLayoutOccurrence != null ? null : () => _dataBrowserKey.currentState?.performFind(),
                              onShowAllRecords: _externalLayoutOccurrence != null
                                  ? null
                                  : () {
                                      unawaited(_changeMode(OperationalMode.browse));
                                      _dataBrowserKey.currentState?.fetchRecords();
                                    },
                              onNewRecord: _recordCommand((p) => p.create) ? () => _dataBrowserKey.currentState?.createNewRecord() : null,
                              onDeleteRecord: _recordCommand((p) => p.delete) ? () => _dataBrowserKey.currentState?.deleteCurrentRecord() : null,
                              selectedTool: _activeLayoutTool,
                              onToolSelected: (tool) => setState(() => _activeLayoutTool = tool),
                              strokeWidth: _layoutStrokeWidth,
                              pageSetup: _pageSetup,
                              onPageSetup: _handlePageSetup,
                              onStrokeWidthChanged: (w) {
                                setState(() => _layoutStrokeWidth = w);
                                _layoutDesignerKey.currentState?.applyStrokeWidth(w);
                              },
                            ),
                          Expanded(
                            child: _buildZoomableBody(context, mode, ref.watch(zoomProvider)),
                          ),
                        ],
                      ),
                      if (_kioskSimulatedByAdmin)
                        Positioned(
                          top: 8,
                          right: 12,
                          child: Material(
                            color: Colors.transparent,
                            child: InkWell(
                              key: const Key('kiosk_exit_simulation_badge'),
                              onTap: _exitKioskSimulation,
                              borderRadius: BorderRadius.circular(20),
                              child: Container(
                                padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
                                decoration: BoxDecoration(
                                  color: const Color(0xFF0F172A).withValues(alpha: 0.9),
                                  borderRadius: BorderRadius.circular(20),
                                  border: Border.all(
                                    color: Colors.tealAccent.withValues(alpha: 0.6),
                                  ),
                                  boxShadow: [
                                    BoxShadow(
                                      color: Colors.black.withValues(alpha: 0.25),
                                      blurRadius: 8,
                                      offset: const Offset(0, 2),
                                    ),
                                  ],
                                ),
                                child: const Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    Icon(Icons.fullscreen_exit, size: 15, color: Colors.tealAccent),
                                    SizedBox(width: 6),
                                    Text(
                                      'Kiosk Preview (Non-Admin) • Exit (Esc)',
                                      style: TextStyle(
                                        fontSize: 11,
                                        fontWeight: FontWeight.w600,
                                        color: Colors.white,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ),
                          ),
                        ),
                    ],
                  ),
                ),
                // Bottom Status Bar (Mode indicator, Zoom 100%, and Server status)
                if (!isKiosk)
                  _buildBottomStatusBar(context, mode),
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// File4Base Mobile on a phone (narrower than 600 logical pixels), where
  /// the status area goes above the layout.
  bool _phoneLayout(BuildContext context) => isMobileApp && MediaQuery.sizeOf(context).width < 600;

  Widget _buildBottomStatusBar(BuildContext context, OperationalMode mode) {
    final isDark = Theme.of(context).brightness == Brightness.dark;
    final borderColor = isDark ? const Color(0xFF38404B) : const Color(0xFFD1CFCA);
    final modeLabel = switch (mode) {
      OperationalMode.browse => 'Browse',
      OperationalMode.find => 'Find',
      OperationalMode.layout => 'Layout',
      OperationalMode.preview => 'Preview',
    };
    final zoomLevel = ref.watch(zoomProvider);
    final percent = (zoomLevel * 100).round();

    return Container(
      height: 24,
      padding: const EdgeInsets.symmetric(horizontal: 8),
      decoration: BoxDecoration(
        color: isDark ? const Color(0xFF161B22) : const Color(0xFFEBE9E4),
        border: Border(top: BorderSide(color: borderColor)),
      ),
      child: ToolbarRow(
        children: [
          // Zoom indicator (% of magnification + dropdown menu)
          PopupMenuButton<double>(
            tooltip: 'Zoom level ($percent%)',
            initialValue: zoomLevel,
            elevation: 4,
            padding: EdgeInsets.zero,
            color: isDark ? const Color(0xFF1E293B) : Colors.white,
            shape: RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(6),
              side: BorderSide(color: borderColor),
            ),
            onSelected: (val) => ref.read(zoomProvider.notifier).setZoom(val),
            itemBuilder: (context) => [
              for (final step in ZoomNotifier.zoomSteps.reversed)
                PopupMenuItem<double>(
                  value: step,
                  height: 28,
                  child: Row(
                    children: [
                      SizedBox(
                        width: 16,
                        child: (step - zoomLevel).abs() < 0.001
                            ? const Icon(Icons.check, size: 14, color: Color(0xFF0284C7))
                            : null,
                      ),
                      const SizedBox(width: 6),
                      Text(
                        '${(step * 100).round()}%${(step - 1.0).abs() < 0.001 ? " (100%)" : ""}',
                        style: TextStyle(
                          fontSize: 11,
                          fontWeight: (step - zoomLevel).abs() < 0.001
                              ? FontWeight.bold
                              : FontWeight.normal,
                        ),
                      ),
                    ],
                  ),
                ),
            ],
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 5, vertical: 1),
              decoration: BoxDecoration(
                border: Border.all(color: Colors.grey.withValues(alpha: 0.3)),
                borderRadius: BorderRadius.circular(2),
                color: isDark ? const Color(0xFF21262D) : const Color(0xFFF3F4F6),
              ),
              child: Text(
                '$percent',
                style: const TextStyle(fontSize: 10, fontFamily: 'monospace', fontWeight: FontWeight.bold),
              ),
            ),
          ),
          const SizedBox(width: 4),

          // Zoom Out (-) Button
          Tooltip(
            message: 'Zoom Out (Cmd -)',
            child: InkWell(
              borderRadius: BorderRadius.circular(2),
              onTap: zoomLevel > ZoomNotifier.zoomSteps.first + 0.001
                  ? () => ref.read(zoomProvider.notifier).zoomOut()
                  : null,
              child: Padding(
                padding: const EdgeInsets.all(1.0),
                child: Icon(
                  Icons.zoom_out,
                  size: 14,
                  color: zoomLevel > ZoomNotifier.zoomSteps.first + 0.001
                      ? (isDark ? Colors.white70 : Colors.black87)
                      : Colors.grey.withValues(alpha: 0.35),
                ),
              ),
            ),
          ),
          const SizedBox(width: 2),

          // Zoom In (+) Button
          Tooltip(
            message: 'Zoom In (Cmd +)',
            child: InkWell(
              borderRadius: BorderRadius.circular(2),
              onTap: zoomLevel < ZoomNotifier.zoomSteps.last - 0.001
                  ? () => ref.read(zoomProvider.notifier).zoomIn()
                  : null,
              child: Padding(
                padding: const EdgeInsets.all(1.0),
                child: Icon(
                  Icons.zoom_in,
                  size: 14,
                  color: zoomLevel < ZoomNotifier.zoomSteps.last - 0.001
                      ? (isDark ? Colors.white70 : Colors.black87)
                      : Colors.grey.withValues(alpha: 0.35),
                ),
              ),
            ),
          ),
          const SizedBox(width: 8),
          const VerticalDivider(width: 1, indent: 4, endIndent: 4),
          const SizedBox(width: 8),

          // Active Mode indicator
          Text(
            modeLabel,
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.bold,
              color: isDark ? const Color(0xFF90CAF9) : const Color(0xFF1E88E5),
            ),
          ),
          // File4Base Mobile has no room, nor menus to point at, for these.
          if (!isMobileApp) ...[
            const SizedBox(width: 12),
            const Text(
              'For Help, choose Help > File4Base Help',
              style: TextStyle(fontSize: 10, color: Colors.grey),
            ),
            const SizedBox(width: 8),
            const VerticalDivider(width: 1, indent: 4, endIndent: 4),
            const SizedBox(width: 8),
          ] else
            const SizedBox(width: 10),

          // Active MessagePack File & PostgreSQL Database info
          Tooltip(
            message: 'Active Solution (.f4p MessagePack) & PostgreSQL Database',
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                // File4Base Mobile shows the database only: it has no local file.
                if (!isMobileApp) ...[
                  const Icon(Icons.file_present_outlined, size: 13, color: Color(0xFF1E88E5)),
                  const SizedBox(width: 4),
                  Text(
                    _activeSolutionFileName,
                    style: const TextStyle(fontSize: 10, fontWeight: FontWeight.bold),
                  ),
                ],
                if (_activeDatabaseName.isNotEmpty) ...[
                  const SizedBox(width: 6),
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 5, vertical: 1),
                    decoration: BoxDecoration(
                      color: const Color(0xFF1E88E5).withValues(alpha: 0.12),
                      borderRadius: BorderRadius.circular(3),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        const Icon(Icons.storage, size: 10, color: Color(0xFF1E88E5)),
                        const SizedBox(width: 3),
                        Text(
                          _activeDatabaseName,
                          style: const TextStyle(fontSize: 9, fontWeight: FontWeight.bold, color: Color(0xFF1E88E5)),
                        ),
                      ],
                    ),
                  ),
                ],
              ],
            ),
          ),

          const SizedBox(width: 8),
          const VerticalDivider(width: 1, indent: 4, endIndent: 4),
          const SizedBox(width: 8),

          // File4Base Mobile keeps no local solution file to auto-save.
          if (!isMobileApp) ...[
            // Auto-save status indicator
            StreamBuilder<AutoSaveStatus>(
              stream: AutoSaveService.instance.statusStream,
              initialData: AutoSaveService.instance.currentStatus,
              builder: (context, snapshot) {
                final status = snapshot.data ?? AutoSaveStatus.idle;
                final (icon, label, color) = switch (status) {
                  AutoSaveStatus.saving => (Icons.sync, 'Saving...', Colors.blue),
                  AutoSaveStatus.saved  => (Icons.cloud_done_outlined, 'Saved', Colors.green),
                  AutoSaveStatus.dirty  => (Icons.edit_note_outlined, 'Unsaved', Colors.orange),
                  AutoSaveStatus.error  => (Icons.cloud_off_outlined, 'Save Error', Colors.red),
                  AutoSaveStatus.idle   => (Icons.cloud_done_outlined, 'Auto-save', Colors.grey),
                };
                return Tooltip(
                  message: status == AutoSaveStatus.error
                      ? 'Auto-save error: ${AutoSaveService.instance.lastError ?? "unknown"}'
                      : status == AutoSaveStatus.saved
                          ? 'Last saved: ${AutoSaveService.instance.lastSavedAt?.toLocal().toString().substring(11, 19) ?? ""}'
                          : 'Structure auto-saves every 3 seconds. Use File → Export Data... for row data.',
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (status == AutoSaveStatus.saving)
                        const SizedBox(
                          width: 10, height: 10,
                          child: CircularProgressIndicator(strokeWidth: 1.5, color: Colors.blue),
                        )
                      else
                        Icon(icon, size: 11, color: color),
                      const SizedBox(width: 3),
                      Text(label, style: TextStyle(fontSize: 9, fontWeight: FontWeight.bold, color: color)),
                    ],
                  ),
                );
              },
            ),

            const SizedBox(width: 8),
            const VerticalDivider(width: 1, indent: 4, endIndent: 4),
            const SizedBox(width: 8),
          ],

          // User info chip & switch user trigger
          InkWell(
            onTap: _startAuthSequence,
            borderRadius: BorderRadius.circular(4),
            child: Tooltip(
              message: _currentUser != null
                  ? 'Authenticated as ${_currentUser!.username} (${_currentUser!.role}). Click to switch user or database.'
                  : 'Not authenticated. Click to login.',
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: 5, vertical: 1),
                decoration: BoxDecoration(
                  color: _currentUser != null
                      ? (_currentUser!.role == 'owner'
                          ? Colors.purple.withValues(alpha: 0.15)
                          : (_currentUser!.role == 'admin'
                              ? Colors.blue.withValues(alpha: 0.15)
                              : Colors.teal.withValues(alpha: 0.15)))
                      : Colors.orange.withValues(alpha: 0.15),
                  borderRadius: BorderRadius.circular(3),
                ),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(
                      _currentUser?.role == 'owner'
                          ? Icons.workspace_premium
                          : (_currentUser?.role == 'admin'
                              ? Icons.admin_panel_settings
                              : (_currentUser != null ? Icons.person : Icons.login)),
                      size: 11,
                      color: _currentUser != null
                          ? (_currentUser!.role == 'owner'
                              ? Colors.purple
                              : (_currentUser!.role == 'admin' ? Colors.blue : Colors.teal))
                          : Colors.orange,
                    ),
                    const SizedBox(width: 3),
                    Text(
                      _currentUser != null
                          ? '${_currentUser!.username} (${_currentUser!.role})'
                          : 'Login',
                      style: TextStyle(
                        fontSize: 9,
                        fontWeight: FontWeight.bold,
                        color: _currentUser != null
                            ? (_currentUser!.role == 'owner'
                                ? Colors.purple
                                : (_currentUser!.role == 'admin' ? Colors.blue : Colors.teal))
                            : Colors.orange,
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),

          const Spacer(),

          if (_containerUpdateAvailable && _currentUser != null) ...[
            InkWell(
              onTap: _showUpdateAvailableDialog,
              borderRadius: BorderRadius.circular(4),
              child: Tooltip(
                message: 'File4Base v${_containerLatestVersion ?? ""} is available. Click to review and deploy.',
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                  decoration: BoxDecoration(
                    color: Colors.amber.shade700,
                    borderRadius: BorderRadius.circular(4),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Icon(Icons.system_update_alt, size: 11, color: Colors.white),
                      const SizedBox(width: 4),
                      Text(
                        'Container Update Available (v${_containerLatestVersion ?? "NEW"})',
                        style: const TextStyle(
                          fontSize: 9.5,
                          fontWeight: FontWeight.bold,
                          color: Colors.white,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
            const SizedBox(width: 8),
            const VerticalDivider(width: 1, indent: 4, endIndent: 4),
            const SizedBox(width: 8),
          ],

          // The other axis: this installed build is out of date. Shown to
          // whoever the solution's policy allows, Kiosk sessions excluded
          // (they have no menu bar at all).
          if (_clientUpdate != null && _canOfferClientUpdate) ...[
            InkWell(
              key: const Key('client_update_pill'),
              onTap: _showClientUpdateDialog,
              borderRadius: BorderRadius.circular(4),
              child: Tooltip(
                message:
                    'File4Base v${_clientUpdate!.latestVersion} is available for this computer. Click to download and install.',
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                  decoration: BoxDecoration(
                    color: Colors.blue.shade600,
                    borderRadius: BorderRadius.circular(4),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Icon(Icons.download_for_offline, size: 11, color: Colors.white),
                      const SizedBox(width: 4),
                      Text(
                        'App Update Available (v${_clientUpdate!.latestVersion})',
                        style: const TextStyle(
                          fontSize: 9.5,
                          fontWeight: FontWeight.bold,
                          color: Colors.white,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
            const SizedBox(width: 8),
            const VerticalDivider(width: 1, indent: 4, endIndent: 4),
            const SizedBox(width: 8),
          ],

          // Server Connection Status
          InkWell(
            onTap: () {
              final currentUrl = ref.read(serverUrlProvider);
              unawaited(ServerConnectionDialog.show(
                context,
                currentUrl: currentUrl,
                onConnect: (newUrl) {
                  ref.read(serverUrlProvider.notifier).setUrl(newUrl);
                  unawaited(_checkServer());
                },
              ));
            },
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  _serverStatus.startsWith('Online') ? Icons.cloud_done : Icons.cloud_off,
                  size: 13,
                  color: _serverStatus.startsWith('Online') ? Colors.green : Colors.orange,
                ),
                const SizedBox(width: 4),
                Text(
                  _serverStatus,
                  style: const TextStyle(fontSize: 10, fontWeight: FontWeight.w600),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildZoomableBody(BuildContext context, OperationalMode mode, double zoomLevel) {
    final child = _buildBody(context, mode);
    // In layout mode, the full designer studio manages its own scroll/canvas space
    if (mode == OperationalMode.layout || (zoomLevel - 1.0).abs() < 0.001) {
      return child;
    }

    return LayoutBuilder(
      builder: (context, constraints) {
        final scaledWidth = constraints.maxWidth * zoomLevel;
        final scaledHeight = constraints.maxHeight * zoomLevel;

        return Scrollbar(
          thumbVisibility: true,
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: Scrollbar(
              thumbVisibility: true,
              child: SingleChildScrollView(
                child: SizedBox(
                  width: math.max(constraints.maxWidth, scaledWidth),
                  height: math.max(constraints.maxHeight, scaledHeight),
                  child: Align(
                    alignment: Alignment.topLeft,
                    child: Transform.scale(
                      scale: zoomLevel,
                      alignment: Alignment.topLeft,
                      child: SizedBox(
                        width: constraints.maxWidth,
                        height: constraints.maxHeight,
                        child: child,
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _buildBody(BuildContext context, OperationalMode mode) {
    if (_currentUser == null) {
      return _buildProtectedWorkspace(context);
    }

    if (_isLoadingTables) {
      return const Center(child: CircularProgressIndicator());
    }

    final client = ref.read(apiClientProvider);
    // The browser of this solution's table, or of another solution's for a
    // layout on an external occurrence, written as far as its privileges go.
    Widget browser(TableModel table, ApiClient client, {TableOccurrenceModel? external}) {
      return DataBrowserWidget(
        key: _dataBrowserKey,
        table: table,
        apiClient: client,
        layout: _activeLayout,
        // The fields of the layout's own occurrence are read; those of other
        // external occurrences still say why they are not.
        externalOccurrences: externalOccurrenceKeys([
          for (final o in _occurrences)
            if (o.id != external?.id) o,
        ]),
        externalDatabase: external?.external?.database,
        privileges: external != null ? table.privileges : null,
        mode: mode,
        onModeChanged: _changeMode,
        onTableModified: _loadTables,
        currentUserName: _currentUser?.username,
        showPageMargins: !_isKioskRuntimeActive && _isPageMarginsVisible,
        showTextRuler: !_isKioskRuntimeActive && _isTextRulerVisible,
        pageSetup: _pageSetup,
        onFocusedFieldChanged: () {
          if (mounted) setState(() {});
        },
        onObjectStyleChanged: _applyBrowseObjectStyle,
        onGoToLayout: (name) {
          final match = _serverLayouts
              .where((l) => l.name.toLowerCase() == name.toLowerCase() || l.id == name)
              .firstOrNull;
          if (match != null) _selectLayout(match);
          return match != null;
        },
        onReLogin: _startAuthSequence,
        onCloseFile: _handleSignOut,
        onExitApplication: _handleQuit,
        onAdjustWindow: _handleAdjustWindow,
        onGoHome: _navigateToKioskHomeLayout,
        onInstallMenuSet: _installMenuSet,
        onFoundSetChanged: (requests) => _foundSetRequests = requests,
        onRecordChanged: (idx, total) {
          if (mounted) {
            setState(() {
              _currentRecordIndex = idx;
              _totalRecords = total;
            });
          }
        },
      );
    }

    // The layout designer, on this solution's table or, for a layout on an
    // external occurrence, on that table as its solution has it (#107).
    Widget designer(TableModel table, {TableOccurrenceModel? external}) {
      return LayoutDesignerWidget(
        key: _layoutDesignerKey,
        table: table,
        tables: external == null ? _tables : [table],
        externalOccurrence: external,
        apiClient: client,
        initialLayout: _activeLayout ??
            LayoutDefinitionModel.defaultForTable(
              table.displayName,
              table.columns.map((c) => (name: c.name, label: c.displayName)).toList(),
            ),
        layouts: _serverLayouts,
        showPageMargins: _isPageMarginsVisible,
        showTextRuler: _isTextRulerVisible,
        pageSetup: _pageSetup,
        onSelectionChanged: () {
          if (mounted) setState(() {});
        },
        onLayoutSelected: _selectLayout,
        onNewLayout: _handleNewLayout,
        onManageLayouts: _handleManageLayouts,
        onReviewScriptTriggers: (layoutId) => unawaited(_handleManageScriptTriggers(layoutId: layoutId)),
        onScriptTriggersChanged: (layoutId) => unawaited(_refreshLayoutTriggers({layoutId})),
        canSwitchScriptTriggers: _currentUser?.role == 'owner' || _currentUser?.role == 'admin',
        onRenameLayout: _handleRenameActiveLayout,
        onExitLayout: () => _changeMode(OperationalMode.browse),
        onManageDatabase: () async {
          await ManageDatabaseDialog.show(context);
          unawaited(_loadTables());
        },
        onManageSecurity: () async {
          if (_currentUser == null) {
            unawaited(_startAuthSequence());
            return;
          }
          if (_currentUser!.role == 'user') {
            ScaffoldMessenger.of(context).showSnackBar(
              const SnackBar(
                content: Text('Access Denied: Only Owner or Admin accounts can manage security and user accounts.'),
                backgroundColor: Colors.red,
              ),
            );
            return;
          }
          final client = ref.read(apiClientProvider);
          await ManageSecurityDialog.show(
            context,
            client,
            _currentUser!,
            databaseName: _activeDatabaseName,
            onModified: () async {
              AutoSaveService.instance.markDirty();
            },
          );
          await _loadUserPermissions();
          await _loadTables();
        },
        onManageScripts: () async {
          final client = ref.read(apiClientProvider);
          await ScriptWorkspaceDialog.show(
            context,
            client,
            databaseName: _activeDatabaseName,
          );
        },
        onManageThemes: () => ManageThemesDialog.show(context),
        onLayoutChanged: (updated) {
          _activeLayout = updated;
        },
        onSaved: () => _loadTables(targetLayoutId: _activeLayout?.id),
        onAutoSaveDirty: AutoSaveService.instance.markDirty,
        activeTool: _activeLayoutTool,
        onToolChanged: (tool) {
          if (mounted && tool != _activeLayoutTool) setState(() => _activeLayoutTool = tool);
        },
      );
    }

    // A layout on another solution's table browses that solution's records,
    // read and written there as the account this session holds in it, with
    // what that account may do (#107).
    ExternalAccess.of(client).solutionName = _activeSolutionName;
    final external = _externalLayoutOccurrence;
    if (external != null) {
      final designing = mode == OperationalMode.layout;
      return ExternalLayoutView(
        key: ValueKey('external-layout-${external.id}'),
        layoutName: _activeLayout?.name ?? '',
        occurrence: external,
        apiClient: client,
        designing: designing,
        // Layout mode designs it with that table's fields; the layout itself
        // is saved in this solution, so the designer keeps this session.
        builder: (context, table, occurrenceClient) => designing
            ? designer(table, external: external)
            : browser(table, occurrenceClient, external: external),
        onTable: (table) {
          if (mounted) setState(() => _externalPrivileges = table?.privileges);
        },
      );
    }

    if (_tables.isEmpty || _selectedTable == null) {
      return _buildWelcomeScreen(context, mode);
    }

    switch (mode) {
      case OperationalMode.browse:
      case OperationalMode.find:
        return browser(_selectedTable!, client);
      case OperationalMode.layout:
        return designer(_selectedTable!);
      case OperationalMode.preview:
        return LayoutPreviewWidget(
          key: ValueKey('preview_${_selectedTable!.id}_${_activeLayout?.id}_${_activeLayout?.name}_${_activeLayout?.objects.length}'),
          table: _selectedTable!,
          apiClient: client,
          layout: _activeLayout ??
              LayoutDefinitionModel.defaultForTable(
                _selectedTable!.displayName,
                _selectedTable!.columns.map((c) => (name: c.name, label: c.displayName)).toList(),
              ),
          pageSetup: _pageSetup,
          onPageSetup: _handlePageSetup,
          currentUserName: _currentUser?.username,
          // The sheet is the found set, not the whole table (#32).
          findRequests: _foundSetRequests,
          onAttach: (state) => _previewState = state,
          isKioskMode: _isKioskRuntimeActive,
          kioskAutoReturnSeconds: _fileOptions.kioskPreviewTimeoutSeconds,
          onReturnToBrowse: () => _changeMode(OperationalMode.browse),
        );
    }
  }

  Widget _buildWelcomeScreen(BuildContext context, OperationalMode mode) {
    final isDark = Theme.of(context).brightness == Brightness.dark;
    final brandLogo = isDark
        ? 'assets/branding/file4base-dark.png'
        : 'assets/branding/file4base-light.png';

    return ColoredBox(
      color: Theme.of(context).colorScheme.surfaceContainerHighest.withValues(alpha: 0.3),
      child: Center(
        child: Card(
          elevation: 3,
          shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
          child: Container(
            width: 520,
            padding: const EdgeInsets.all(32.0),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(16),
                  child: Image.asset(
                    brandLogo,
                    width: 72,
                    height: 72,
                    fit: BoxFit.contain,
                    errorBuilder: (_, _, _) => Image.asset(
                      'assets/branding/file4base-icon-128.png',
                      width: 72,
                      height: 72,
                      errorBuilder: (_, _, _) => const Icon(Icons.table_chart, size: 64, color: Colors.blue),
                    ),
                  ),
                ),
                const SizedBox(height: 16),
                const Text(
                  'Welcome to File4Base',
                  style: TextStyle(fontSize: 22, fontWeight: FontWeight.bold),
                ),
                const SizedBox(height: 8),
                Text(
                  'Open-source relational database engine with dynamic schema, relational occurrences, visual layouts, and 4 operational modes.',
                  textAlign: TextAlign.center,
                  style: TextStyle(color: Theme.of(context).colorScheme.onSurfaceVariant, fontSize: 13, height: 1.4),
                ),
                const SizedBox(height: 24),
                FilledButton.icon(
                  icon: const Icon(Icons.add_circle_outline, size: 18),
                  label: const Text('Create First Database Table'),
                  style: FilledButton.styleFrom(
                    padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 12),
                  ),
                  onPressed: () async {
                    await ManageDatabaseDialog.show(context);
                    unawaited(_loadTables());
                  },
                ),
                const SizedBox(height: 24),
                const Divider(),
                const SizedBox(height: 8),
                Row(
                  mainAxisAlignment: MainAxisAlignment.spaceEvenly,
                  children: [
                    _buildShortcutBadge('⌘B', 'Browse'),
                    _buildShortcutBadge('⌘F', 'Find'),
                    _buildShortcutBadge('⌘L', 'Layout'),
                    _buildShortcutBadge('⌘U', 'Preview'),
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _buildShortcutBadge(String shortcut, String label) {
    return Column(
      children: [
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          decoration: BoxDecoration(
            color: Colors.grey.withValues(alpha: 0.15),
            borderRadius: BorderRadius.circular(6),
            border: Border.all(color: Colors.grey.withValues(alpha: 0.3)),
          ),
          child: Text(shortcut, style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 12)),
        ),
        const SizedBox(height: 4),
        Text(label, style: const TextStyle(fontSize: 11, color: Colors.grey)),
      ],
    );
  }

  Widget _buildProtectedWorkspace(BuildContext context) {
    final theme = Theme.of(context);
    final isDark = theme.brightness == Brightness.dark;

    return ColoredBox(
      color: theme.colorScheme.surfaceContainerHighest.withValues(alpha: 0.2),
      child: Center(
        child: SingleChildScrollView(
          child: Card(
            elevation: 4,
            shape: RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(16),
              side: BorderSide(
                color: isDark ? Colors.grey.shade800 : Colors.grey.shade300,
              ),
            ),
            child: Container(
              width: 540,
              padding: const EdgeInsets.symmetric(horizontal: 36.0, vertical: 32.0),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Container(
                    width: 72,
                    height: 72,
                    decoration: BoxDecoration(
                      color: const Color(0xFF1E88E5).withValues(alpha: 0.12),
                      shape: BoxShape.circle,
                      border: Border.all(
                        color: const Color(0xFF1E88E5).withValues(alpha: 0.35),
                        width: 2,
                      ),
                    ),
                    child: const Icon(
                      Icons.shield_outlined,
                      size: 40,
                      color: Color(0xFF1E88E5),
                    ),
                  ),
                  const SizedBox(height: 20),
                  const Text(
                    'Protected Solution / Sign In',
                    style: TextStyle(fontSize: 22, fontWeight: FontWeight.bold),
                    textAlign: TextAlign.center,
                  ),
                  const SizedBox(height: 8),
                  Text(
                    'This database is protected against unauthorized access. Sign in with an authorized account to browse records, layouts, and schemas.',
                    textAlign: TextAlign.center,
                    style: TextStyle(
                      color: theme.colorScheme.onSurfaceVariant,
                      fontSize: 13,
                      height: 1.4,
                    ),
                  ),
                  const SizedBox(height: 18),
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
                    decoration: BoxDecoration(
                      color: isDark ? const Color(0xFF161B22) : const Color(0xFFF3F4F6),
                      borderRadius: BorderRadius.circular(8),
                      border: Border.all(
                        color: isDark ? const Color(0xFF30363D) : const Color(0xFFE5E7EB),
                      ),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        const Icon(Icons.dns_outlined, size: 14, color: Colors.blueAccent),
                        const SizedBox(width: 8),
                        Text(
                          'Database: $_activeDatabaseName',
                          style: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(height: 8),
                  // The client version loaded in this browser, so a stale
                  // cached build is easy to spot.
                  Text(
                    'File4Base client v${AboutFile4BaseDialog.version}',
                    style: TextStyle(fontSize: 11, color: theme.colorScheme.onSurfaceVariant),
                  ),
                  const SizedBox(height: 24),
                  SizedBox(
                    width: double.infinity,
                    child: FilledButton.icon(
                      icon: const Icon(Icons.login, size: 18),
                      label: const Text('Sign In to Database'),
                      style: FilledButton.styleFrom(
                        padding: const EdgeInsets.symmetric(vertical: 14),
                        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                      ),
                      onPressed: _startAuthSequence,
                    ),
                  ),
                  // File4Base Mobile opens solutions on a server only, as FileMaker Go.
                  if (!isMobileApp) ...[
                    const SizedBox(height: 12),
                    Row(
                      children: [
                        Expanded(
                          child: OutlinedButton.icon(
                            icon: const Icon(Icons.folder_open, size: 16),
                            label: const Text('Open Solution (.f4p)'),
                            style: OutlinedButton.styleFrom(
                              padding: const EdgeInsets.symmetric(vertical: 12),
                              shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                            ),
                            onPressed: _handleOpenSolution,
                          ),
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: OutlinedButton.icon(
                            icon: const Icon(Icons.add_box_outlined, size: 16),
                            label: const Text('New Solution...'),
                            style: OutlinedButton.styleFrom(
                              padding: const EdgeInsets.symmetric(vertical: 12),
                              shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
                            ),
                            onPressed: _handleNewDatabase,
                          ),
                        ),
                      ],
                    ),
                  ],
                  const SizedBox(height: 14),
                  TextButton.icon(
                    icon: const Icon(Icons.cloud_outlined, size: 16),
                    label: const Text('Connect to Remote Server...'),
                    onPressed: () {
                      final currentUrl = ref.read(serverUrlProvider);
                      unawaited(ServerConnectionDialog.show(
                        context,
                        currentUrl: currentUrl,
                        onConnect: (newUrl) {
                          ref.read(serverUrlProvider.notifier).setUrl(newUrl);
                          unawaited(_checkServer());
                        },
                      ));
                    },
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
