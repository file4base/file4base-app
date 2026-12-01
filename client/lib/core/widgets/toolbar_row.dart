import 'package:flutter/material.dart';

/// A toolbar row that keeps its desktop layout when it fits, spacers
/// included, and scrolls sideways when it does not (a phone, a narrow
/// window) instead of overflowing.
class ToolbarRow extends StatelessWidget {
  const ToolbarRow({required this.children, super.key, this.crossAxisAlignment = CrossAxisAlignment.center});

  final List<Widget> children;
  final CrossAxisAlignment crossAxisAlignment;

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) => SingleChildScrollView(
        scrollDirection: Axis.horizontal,
        child: ConstrainedBox(
          constraints: BoxConstraints(minWidth: constraints.maxWidth),
          child: IntrinsicWidth(
            child: Row(crossAxisAlignment: crossAxisAlignment, children: children),
          ),
        ),
      ),
    );
  }
}
