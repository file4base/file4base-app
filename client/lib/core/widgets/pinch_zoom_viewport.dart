import 'dart:math' as math;

import 'package:flutter/material.dart';

/// Shows [child], [contentWidth] wide, as FileMaker Go shows a layout: scaled
/// down to the width of the screen when it is wider, never up, then pinched
/// to zoom in (up to [maxScale] times its own size) and dragged to move
/// around, the vertical scroll included.
class PinchZoomViewport extends StatefulWidget {
  const PinchZoomViewport({required this.contentWidth, required this.child, super.key, this.maxScale = 3});

  final double contentWidth;
  final Widget child;
  final double maxScale;

  @override
  State<PinchZoomViewport> createState() => _PinchZoomViewportState();
}

class _PinchZoomViewportState extends State<PinchZoomViewport> {
  final _controller = TransformationController();

  /// The scale the view was last fitted at: when the width available or the
  /// content changes, the view is fitted again.
  double? _fittedAt;

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, constraints) {
      final fit = widget.contentWidth <= 0 ? 1.0 : math.min(1, constraints.maxWidth / widget.contentWidth).toDouble();
      if (_fittedAt != fit) {
        final first = _fittedAt == null;
        _fittedAt = fit;
        // Scaled on every axis: InteractiveViewer reads its scale as the
        // largest of the three.
        final fitted = Matrix4.diagonal3Values(fit, fit, fit);
        if (first) {
          _controller.value = fitted;
        } else {
          // The viewer listens to the controller: change it after this layout.
          WidgetsBinding.instance.addPostFrameCallback((_) {
            if (mounted) _controller.value = fitted;
          });
        }
      }
      return InteractiveViewer(
        transformationController: _controller,
        constrained: false,
        minScale: fit,
        maxScale: math.max(widget.maxScale, fit),
        child: SizedBox(width: widget.contentWidth, child: widget.child),
      );
    });
  }
}
