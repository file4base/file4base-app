import 'package:file4base_client/features/layout_engine/web_viewer_controller.dart';
import 'package:file4base_client/features/layout_engine/web_viewer_frame_stub.dart'
    if (dart.library.js_interop) 'package:file4base_client/features/layout_engine/web_viewer_frame_web.dart';
import 'package:flutter/material.dart';

/// Interactive Web Viewer layout object rendered in Browse mode (#192).
class WebViewerWidget extends StatelessWidget {
  const WebViewerWidget({
    required this.objectId,
    required this.controller,
    required this.isDark,
    super.key,
    this.cornerRadius = 0,
    this.isFindMode = false,
    this.onOpenExternal,
  });

  final String objectId;
  final WebViewerController controller;
  final bool isDark;
  final double cornerRadius;
  final bool isFindMode;
  final ValueChanged<String>? onOpenExternal;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: controller,
      builder: (context, _) {
        final url = controller.currentUrl;
        final isHttp = url.toLowerCase().startsWith('http://') ||
            url.toLowerCase().startsWith('https://');
        final isSafe = WebViewerController.isSafeScheme(url);

        return Container(
          key: ValueKey('web-viewer-$objectId'),
          decoration: BoxDecoration(
            color: isDark ? const Color(0xFF161B22) : Colors.white,
            border: Border.all(
              color: isDark ? const Color(0xFF38404B) : const Color(0xFFD1D5DB),
            ),
            borderRadius: BorderRadius.circular(cornerRadius),
          ),
          clipBehavior: Clip.antiAlias,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              _toolbar(url, isHttp: isHttp),
              Expanded(
                child: _content(url, isSafe: isSafe),
              ),
            ],
          ),
        );
      },
    );
  }

  Widget _toolbar(String url, {required bool isHttp}) {
    final borderColor = isDark ? const Color(0xFF30363D) : const Color(0xFFE5E7EB);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      decoration: BoxDecoration(
        color: isDark ? const Color(0xFF21262D) : const Color(0xFFF3F4F6),
        border: Border(bottom: BorderSide(color: borderColor)),
      ),
      child: Row(
        children: [
          IconButton(
            tooltip: 'Back',
            visualDensity: VisualDensity.compact,
            padding: EdgeInsets.zero,
            constraints: const BoxConstraints.tightFor(width: 26, height: 26),
            icon: const Icon(Icons.arrow_back, size: 14),
            onPressed: controller.canGoBack ? controller.goBack : null,
          ),
          IconButton(
            tooltip: 'Forward',
            visualDensity: VisualDensity.compact,
            padding: EdgeInsets.zero,
            constraints: const BoxConstraints.tightFor(width: 26, height: 26),
            icon: const Icon(Icons.arrow_forward, size: 14),
            onPressed: controller.canGoForward ? controller.goForward : null,
          ),
          IconButton(
            tooltip: 'Reload',
            visualDensity: VisualDensity.compact,
            padding: EdgeInsets.zero,
            constraints: const BoxConstraints.tightFor(width: 26, height: 26),
            icon: const Icon(Icons.refresh, size: 14),
            onPressed: url.isNotEmpty ? controller.reload : null,
          ),
          if (controller.overrideUrl != null)
            IconButton(
              tooltip: 'Reset',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints.tightFor(width: 26, height: 26),
              icon: const Icon(Icons.restart_alt, size: 14),
              onPressed: controller.reset,
            ),
          const SizedBox(width: 6),
          Expanded(
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
              decoration: BoxDecoration(
                color: isDark ? const Color(0xFF0D1117) : Colors.white,
                borderRadius: BorderRadius.circular(4),
                border: Border.all(
                  color: isDark ? const Color(0xFF30363D) : const Color(0xFFD1D5DB),
                ),
              ),
              child: Text(
                url.isNotEmpty ? url : '(No URL specified for this record)',
                style: TextStyle(
                  fontSize: 11.5,
                  color: url.isNotEmpty ? const Color(0xFF0066CC) : Colors.grey.shade500,
                ),
                overflow: TextOverflow.ellipsis,
              ),
            ),
          ),
          if (isHttp && onOpenExternal != null) ...[
            const SizedBox(width: 6),
            IconButton(
              tooltip: 'Open in Browser',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints.tightFor(width: 28, height: 28),
              icon: const Icon(Icons.open_in_new, size: 15),
              onPressed: () => onOpenExternal!(url),
            ),
          ],
        ],
      ),
    );
  }

  Widget _content(String url, {required bool isSafe}) {
    if (isFindMode) {
      return Center(
        child: Text(
          'Web Viewer unavailable in Find mode.',
          style: TextStyle(fontSize: 12, color: Colors.grey.shade500),
        ),
      );
    }
    if (url.isEmpty) {
      return Center(
        child: Text(
          'No URL is set on this record.',
          style: TextStyle(fontSize: 12.5, color: Colors.grey.shade500),
        ),
      );
    }
    if (!isSafe) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Text(
            'Blocked unsafe URL scheme for Web Viewer.',
            textAlign: TextAlign.center,
            style: TextStyle(fontSize: 12, color: Colors.red.shade400),
          ),
        ),
      );
    }
    return buildPlatformWebViewerFrame(
      objectId: objectId,
      url: url,
      reloadToken: controller.reloadToken,
      isDark: isDark,
      onOpenExternal: onOpenExternal,
    );
  }
}
