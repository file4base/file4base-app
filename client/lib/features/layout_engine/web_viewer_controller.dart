import 'package:flutter/foundation.dart';

/// Navigation and URL state for a single Web Viewer layout object (#192).
///
/// Tracks the formula- or template-derived default URL for the active record as
/// well as transient overrides triggered by `Set Web Viewer` (Go to URL,
/// Reload, Reset, Back, Forward).
class WebViewerController extends ChangeNotifier {
  String _defaultUrl = '';
  String? _overrideUrl;
  int _reloadToken = 0;
  final List<String> _history = [];
  int _historyIndex = -1;

  String get defaultUrl => _defaultUrl;
  String? get overrideUrl => _overrideUrl;
  String get currentUrl => (_overrideUrl ?? _defaultUrl).trim();
  int get reloadToken => _reloadToken;
  bool get canGoBack => _historyIndex > 0;
  bool get canGoForward => _historyIndex >= 0 && _historyIndex < _history.length - 1;

  /// Updates the record-derived default URL when navigating records or editing
  /// referenced fields, clearing any prior transient script override.
  void syncDefaultUrl(String url) {
    final normalized = url.trim();
    if (_defaultUrl == normalized) return;
    _defaultUrl = normalized;
    _overrideUrl = null;
    _history.clear();
    if (normalized.isNotEmpty) {
      _history.add(normalized);
      _historyIndex = 0;
    } else {
      _historyIndex = -1;
    }
    notifyListeners();
  }

  /// Navigates the viewer to [url] (used by `Set Web Viewer` -> `go_to_url`).
  void goToUrl(String url) {
    final normalized = url.trim();
    if (normalized.isEmpty) return;
    if (normalized == currentUrl && _overrideUrl != null) {
      reload();
      return;
    }
    if (_historyIndex < _history.length - 1) {
      _history.removeRange(_historyIndex + 1, _history.length);
    }
    _history.add(normalized);
    _historyIndex = _history.length - 1;
    _overrideUrl = normalized;
    _reloadToken++;
    notifyListeners();
  }

  /// Restores the viewer to the layout object's evaluated default URL.
  void reset() {
    _overrideUrl = null;
    _history.clear();
    if (_defaultUrl.isNotEmpty) {
      _history.add(_defaultUrl);
      _historyIndex = 0;
    } else {
      _historyIndex = -1;
    }
    _reloadToken++;
    notifyListeners();
  }

  /// Triggers a reload of the currently displayed URL.
  void reload() {
    _reloadToken++;
    notifyListeners();
  }

  /// Moves one entry back in the viewer's URL history when available.
  void goBack() {
    if (!canGoBack) return;
    _historyIndex--;
    _overrideUrl = _history[_historyIndex];
    _reloadToken++;
    notifyListeners();
  }

  /// Moves one entry forward in the viewer's URL history when available.
  void goForward() {
    if (!canGoForward) return;
    _historyIndex++;
    _overrideUrl = _history[_historyIndex];
    _reloadToken++;
    notifyListeners();
  }

  /// Allows HTTP(S), `about:blank`, and `data:text/html` URLs while blocking
  /// active-script schemes such as `javascript:`.
  static bool isSafeScheme(String url) {
    final trimmed = url.trim().toLowerCase();
    if (trimmed.isEmpty) return true;
    return trimmed.startsWith('http://') ||
        trimmed.startsWith('https://') ||
        trimmed == 'about:blank' ||
        trimmed.startsWith('data:text/html');
  }

  /// Decodes a `data:text/html,...` URI payload when valid, or returns null.
  static String? decodeDataHtml(String url) {
    final trimmed = url.trim();
    if (!trimmed.toLowerCase().startsWith('data:text/html')) return null;
    try {
      final uri = Uri.parse(trimmed);
      return uri.data?.contentAsString();
    } on FormatException {
      return null;
    }
  }

  /// Computes the HTML `<iframe>` `sandbox` attribute for [url] against
  /// [parentOrigin]. `data:text/html` (`srcdoc`), `about:blank`, and
  /// same-origin URLs never receive `allow-same-origin`, preventing untrusted
  /// record/formula content from running in the Web Client origin.
  static String sandboxForUrl(String url, {required String parentOrigin}) {
    const base = 'allow-scripts allow-forms allow-popups';
    final trimmed = url.trim();
    if (trimmed.isEmpty ||
        trimmed.toLowerCase() == 'about:blank' ||
        decodeDataHtml(trimmed) != null) {
      return base;
    }
    final target = Uri.tryParse(trimmed);
    final parent = Uri.tryParse(parentOrigin.trim());
    if (target == null ||
        parent == null ||
        !target.hasAuthority ||
        (target.scheme.toLowerCase() != 'http' &&
            target.scheme.toLowerCase() != 'https') ||
        !parent.hasAuthority) {
      return base;
    }
    if (_normalizedOrigin(target) == _normalizedOrigin(parent)) {
      return base;
    }
    return '$base allow-same-origin';
  }

  static String _normalizedOrigin(Uri uri) {
    final scheme = uri.scheme.toLowerCase();
    final host = uri.host.toLowerCase();
    final port = uri.hasPort
        ? uri.port
        : (scheme == 'https' ? 443 : (scheme == 'http' ? 80 : 0));
    return '$scheme://$host:$port';
  }
}
