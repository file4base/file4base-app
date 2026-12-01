import 'package:file4base_client/core/widgets/pinch_zoom_viewport.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

// File4Base Mobile shows a layout as FileMaker Go does: fitted to the width
// of the screen, never enlarged, then pinched to zoom.
double scaleOf(WidgetTester tester) =>
    tester.widget<InteractiveViewer>(find.byType(InteractiveViewer)).transformationController!.value.getMaxScaleOnAxis();

Future<void> pump(WidgetTester tester, double contentWidth) async {
  tester.view.physicalSize = const Size(400, 800);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: PinchZoomViewport(
        contentWidth: contentWidth,
        child: SizedBox(height: 1200, width: contentWidth, child: const Text('layout')),
      ),
    ),
  ));
  await tester.pump();
}

void main() {
  testWidgets('a layout wider than the screen is scaled to its width', (tester) async {
    await pump(tester, 1000);
    expect(scaleOf(tester), closeTo(0.4, 0.001));
    final viewer = tester.widget<InteractiveViewer>(find.byType(InteractiveViewer));
    expect(viewer.minScale, closeTo(0.4, 0.001));
    expect(viewer.maxScale, 3);
  });

  testWidgets('a layout that fits keeps its size', (tester) async {
    await pump(tester, 300);
    expect(scaleOf(tester), 1);
  });
}
