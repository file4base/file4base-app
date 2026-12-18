import 'dart:async';
import 'dart:convert';
import 'package:file4base_client/core/api/default_server_url.dart';
import 'package:file4base_client/core/api/server_discovery.dart';
import 'package:flutter/material.dart';
import 'package:http/http.dart' as http;

class ServerConnectionDialog extends StatefulWidget {

  const ServerConnectionDialog({
    required this.currentUrl,
    required this.onConnect,
    super.key,
    this.discoveryService,
  });
  final String currentUrl;
  final ValueChanged<String> onConnect;
  final ServerDiscoveryService? discoveryService;

  static Future<void> show(
    BuildContext context, {
    required String currentUrl,
    required ValueChanged<String> onConnect,
    ServerDiscoveryService? discoveryService,
  }) async {
    await showDialog(
      context: context,
      builder: (context) => ServerConnectionDialog(
        currentUrl: currentUrl,
        onConnect: onConnect,
        discoveryService: discoveryService,
      ),
    );
  }

  @override
  State<ServerConnectionDialog> createState() => _ServerConnectionDialogState();
}

class _ServerConnectionDialogState extends State<ServerConnectionDialog> {
  late TextEditingController _hostController;
  late TextEditingController _portController;
  String _protocol = 'http';
  bool _isTesting = false;
  bool _isDiscovering = false;
  String? _testResult;
  bool _testSuccess = false;
  ServerDiscoveryService? _ownedDiscovery;

  ServerDiscoveryService get _discovery =>
      widget.discoveryService ?? (_ownedDiscovery ??= ServerDiscoveryService());

  @override
  void initState() {
    super.initState();
    _hostController = TextEditingController();
    _portController = TextEditingController();
    _show(Uri.tryParse(widget.currentUrl) ?? Uri.parse(defaultServerUrl()));
  }

  /// Fills the fields from [uri]. A URL without a port (the Web Client on
  /// https://host) leaves the port empty, so the default port of its scheme
  /// is kept instead of 8080.
  void _show(Uri uri) {
    _protocol = uri.scheme == 'https' ? 'https' : 'http';
    _hostController.text = uri.host.isNotEmpty ? uri.host : '127.0.0.1';
    _portController.text = uri.hasPort ? uri.port.toString() : (uri.host.isNotEmpty ? '' : '8080');
  }

  @override
  void dispose() {
    _ownedDiscovery?.close();
    _hostController.dispose();
    _portController.dispose();
    super.dispose();
  }

  Future<void> _discoverServer() async {
    setState(() {
      _isDiscovering = true;
      _testResult = null;
    });

    final hostInput = _hostController.text.trim();
    final portInput = _portController.text.trim();
    DiscoveredServer? resolved;

    if (hostInput.isNotEmpty &&
        portInput.isEmpty &&
        (_discovery.isLocalHostname(hostInput) || _discovery.extractDomain(hostInput) != null)) {
      resolved = await _discovery.resolveUserInput(hostInput);
    } else {
      final matches = await _discovery.discoverLocalServers();
      if (matches.length == 1) {
        resolved = matches.first;
      } else if (matches.length > 1 && mounted) {
        resolved = await showDialog<DiscoveredServer>(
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
    }

    if (!mounted) return;
    if (resolved == null) {
      setState(() {
        _isDiscovering = false;
        _testSuccess = false;
        _testResult = 'No File4Base server was discovered via local DNS (file4base.local, file4base) '
            'or domain DNS pointers.';
      });
      return;
    }

    final uri = Uri.parse(resolved.url);
    setState(() {
      _isDiscovering = false;
      _show(uri);
      _testSuccess = true;
      _testResult = '${resolved!.describe()} (${resolved.url})'
          '${resolved.engine != null ? ' — Engine: ${resolved.engine}' : ''}';
    });
  }

  String get _constructedUrl {
    final host = _hostController.text.trim();
    final port = _portController.text.trim();
    if (port.isEmpty) {
      return '$_protocol://$host';
    }
    return '$_protocol://$host:$port';
  }

  Future<void> _testConnection() async {
    setState(() {
      _isTesting = true;
      _testResult = null;
    });

    final targetUrl = _constructedUrl;
    try {
      final response = await http
          .get(Uri.parse('$targetUrl/healthz'))
          .timeout(const Duration(seconds: 4));

      if (response.statusCode >= 200 && response.statusCode < 300) {
        final data = jsonDecode(response.body) as Map<String, dynamic>;
        setState(() {
          _isTesting = false;
          _testSuccess = true;
          _testResult = 'Connection successful! Engine: ${data['engine'] ?? 'PostgreSQL'}';
        });
      } else {
        setState(() {
          _isTesting = false;
          _testSuccess = false;
          _testResult = 'Server returned HTTP ${response.statusCode}';
        });
      }
    } catch (e) {
      setState(() {
        _isTesting = false;
        _testSuccess = false;
        _testResult = 'Cannot reach server at $targetUrl.\n'
            '• Check if File4Base Server or Docker is started.\n'
            '• Verify port is exposed and not blocked by firewall.';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Row(
        children: [
          Icon(Icons.dns, size: 24, color: Color(0xFF1E88E5)),
          SizedBox(width: 10),
          Text('Server Host & Port Settings', style: TextStyle(fontWeight: FontWeight.bold, fontSize: 16)),
        ],
      ),
      content: SizedBox(
        width: 460,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text(
              'Configure the File4Base Server connection. Enter an explicit host/port, a local DNS '
              'name (file4base.local, file4base), or an Internet domain (example.com) and click Discover.',
              style: TextStyle(fontSize: 12, color: Colors.grey),
            ),
            const SizedBox(height: 16),
            Row(
              children: [
                SizedBox(
                  width: 116,
                  child: DropdownButtonFormField<String>(
                    initialValue: _protocol,
                    isExpanded: true,
                    decoration: const InputDecoration(labelText: 'Proto', isDense: true),
                    items: const [
                      DropdownMenuItem(value: 'http', child: Text('http://')),
                      DropdownMenuItem(value: 'https', child: Text('https://')),
                    ],
                    onChanged: (val) {
                      if (val != null) setState(() => _protocol = val);
                    },
                  ),
                ),
                const SizedBox(width: 8),
                Expanded(
                  flex: 3,
                  child: TextField(
                    controller: _hostController,
                    decoration: const InputDecoration(
                      labelText: 'Server Host / IP',
                      hintText: '127.0.0.1',
                      isDense: true,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                Expanded(
                  flex: 2,
                  child: TextField(
                    controller: _portController,
                    decoration: const InputDecoration(
                      labelText: 'Port',
                      hintText: '8080',
                      isDense: true,
                    ),
                    keyboardType: TextInputType.number,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 16),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                OutlinedButton.icon(
                  icon: _isTesting
                      ? const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2))
                      : const Icon(Icons.network_check, size: 16),
                  label: const Text('Test Connection', style: TextStyle(fontSize: 12)),
                  onPressed: (_isTesting || _isDiscovering) ? null : _testConnection,
                ),
                OutlinedButton.icon(
                  key: const Key('connection_discover_button'),
                  icon: _isDiscovering
                      ? const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2))
                      : const Icon(Icons.travel_explore, size: 16),
                  label: const Text('Discover', style: TextStyle(fontSize: 12)),
                  onPressed: (_isTesting || _isDiscovering) ? null : () => unawaited(_discoverServer()),
                ),
                TextButton(
                  child: const Text('Reset to Default', style: TextStyle(fontSize: 12)),
                  onPressed: () {
                    setState(() {
                      _show(Uri.parse(defaultServerUrl()));
                      _testResult = null;
                    });
                  },
                ),
              ],
            ),
            if (_testResult != null) ...[
              const SizedBox(height: 12),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(10),
                decoration: BoxDecoration(
                  color: _testSuccess ? Colors.green.withValues(alpha: 0.1) : Colors.orange.withValues(alpha: 0.1),
                  borderRadius: BorderRadius.circular(8),
                  border: Border.all(
                    color: _testSuccess ? Colors.green.withValues(alpha: 0.4) : Colors.orange.withValues(alpha: 0.4),
                  ),
                ),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(
                      _testSuccess ? Icons.check_circle : Icons.warning_amber_rounded,
                      size: 18,
                      color: _testSuccess ? Colors.green : Colors.orange.shade800,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        _testResult!,
                        style: TextStyle(
                          fontSize: 11,
                          color: _testSuccess ? Colors.green.shade900 : Colors.orange.shade900,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: () {
            widget.onConnect(_constructedUrl);
            Navigator.of(context).pop();
          },
          child: const Text('Connect'),
        ),
      ],
    );
  }
}
