import 'package:file4base_client/features/layout_engine/web_viewer_controller.dart';
import 'package:flutter/material.dart';

/// Non-web Web Viewer frame renderer (#192).
///
/// Keeps desktop and mobile builds free of native WebView OS packages while
/// still rendering `data:text/html` payloads as readable text and offering a
/// one-click handoff to the system browser for HTTP(S) URLs.
Widget buildPlatformWebViewerFrame({
  required String objectId,
  required String url,
  required int reloadToken,
  required bool isDark,
  ValueChanged<String>? onOpenExternal,
}) {
  final html = WebViewerController.decodeDataHtml(url);
  if (html != null) {
    final stripped = html
        .replaceAll(RegExp(r'<style[^>]*>[\s\S]*?</style>', caseSensitive: false), ' ')
        .replaceAll(RegExp(r'<script[^>]*>[\s\S]*?</script>', caseSensitive: false), ' ')
        .replaceAll(RegExp('<[^>]+>'), ' ')
        .replaceAll(RegExp(r'\s+'), ' ')
        .trim();
    return SingleChildScrollView(
      key: ValueKey('web-viewer-html-$objectId-$reloadToken'),
      padding: const EdgeInsets.all(16),
      child: SelectableText(
        stripped.isNotEmpty ? stripped : html,
        style: TextStyle(
          fontSize: 13,
          color: isDark ? Colors.white70 : Colors.black87,
        ),
      ),
    );
  }

  final isHttp = url.toLowerCase().startsWith('http://') ||
      url.toLowerCase().startsWith('https://');
  return Center(
    key: ValueKey('web-viewer-stub-$objectId-$reloadToken'),
    child: SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            Icons.language,
            size: 28,
            color: isDark ? Colors.blue.shade300 : const Color(0xFF0066CC),
          ),
          const SizedBox(height: 8),
          SelectableText(
            url,
            textAlign: TextAlign.center,
            style: TextStyle(
              fontSize: 12,
              color: isDark ? Colors.blue.shade200 : const Color(0xFF0066CC),
            ),
          ),
          const SizedBox(height: 6),
          Text(
            'Embedded browser pages render inline in the File4Base Web Client.',
            textAlign: TextAlign.center,
            style: TextStyle(
              fontSize: 11,
              color: isDark ? Colors.white54 : Colors.grey.shade600,
            ),
          ),
          if (isHttp && onOpenExternal != null) ...[
            const SizedBox(height: 12),
            FilledButton.tonalIcon(
              onPressed: () => onOpenExternal(url),
              icon: const Icon(Icons.open_in_new, size: 15),
              label: const Text('Open in Browser', style: TextStyle(fontSize: 12)),
            ),
          ],
        ],
      ),
    ),
  );
}
