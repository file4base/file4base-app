import 'dart:ui_web' as ui_web;

import 'package:file4base_client/features/layout_engine/web_viewer_controller.dart';
import 'package:flutter/material.dart';
import 'package:web/web.dart' as web;

int _nextWebViewerViewId = 0;

/// Browser implementation of the Web Viewer frame using a sandboxed `<iframe>`
/// via `package:web` and `dart:ui_web` (#192).
Widget buildPlatformWebViewerFrame({
  required String objectId,
  required String url,
  required int reloadToken,
  required bool isDark,
  ValueChanged<String>? onOpenExternal,
}) {
  return _WebIframeFrame(
    key: ValueKey('web-viewer-iframe-$objectId'),
    objectId: objectId,
    url: url,
    reloadToken: reloadToken,
  );
}

class _WebIframeFrame extends StatefulWidget {
  const _WebIframeFrame({
    required this.objectId,
    required this.url,
    required this.reloadToken,
    super.key,
  });

  final String objectId;
  final String url;
  final int reloadToken;

  @override
  State<_WebIframeFrame> createState() => _WebIframeFrameState();
}

class _WebIframeFrameState extends State<_WebIframeFrame> {
  late final String _viewType;
  late final web.HTMLIFrameElement _iframe;

  @override
  void initState() {
    super.initState();
    _viewType = 'f4b-web-viewer-${widget.objectId}-${++_nextWebViewerViewId}';
    _iframe = web.HTMLIFrameElement()
      ..style.border = 'none'
      ..style.width = '100%'
      ..style.height = '100%';
    _applyUrl(widget.url);
    ui_web.platformViewRegistry.registerViewFactory(
      _viewType,
      (int _) => _iframe,
    );
  }

  @override
  void didUpdateWidget(covariant _WebIframeFrame oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.url != widget.url || oldWidget.reloadToken != widget.reloadToken) {
      _applyUrl(widget.url);
    }
  }

  void _applyUrl(String url) {
    _iframe.setAttribute(
      'sandbox',
      WebViewerController.sandboxForUrl(
        url,
        parentOrigin: web.window.location.origin,
      ),
    );
    final html = WebViewerController.decodeDataHtml(url);
    if (html != null) {
      _iframe.removeAttribute('src');
      _iframe.setAttribute('srcdoc', html);
      return;
    }
    _iframe.removeAttribute('srcdoc');
    _iframe.src = url;
  }

  @override
  Widget build(BuildContext context) {
    return HtmlElementView(viewType: _viewType);
  }
}
