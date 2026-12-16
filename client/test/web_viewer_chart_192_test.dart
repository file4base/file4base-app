import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/features/layout_engine/chart_view.dart';
import 'package:file4base_client/features/layout_engine/layout_action_runner.dart';
import 'package:file4base_client/features/layout_engine/models/chart_definition.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/features/layout_engine/web_viewer_controller.dart';
import 'package:file4base_client/features/layout_engine/web_viewer_widget.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

class _WebViewerHost implements LayoutActionHost, WebViewerActionHost {
  final calls = <String>[];
  int nextCode = 0;

  @override
  Future<int> actionSetWebViewer({
    required String objectName,
    required String action,
    String? url,
  }) async {
    calls.add('$objectName|$action|${url ?? ''}');
    return nextCode;
  }

  @override
  String actionResolveText(String text) => text;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  group('Layout & Chart models (#192)', () {
    test('LayoutObjectModel round-trips url_formula and clearUrlFormula', () {
      const obj = LayoutObjectModel(
        id: 'wv1',
        type: 'web_viewer',
        x: 10,
        y: 20,
        width: 400,
        height: 250,
        name: 'website',
        urlFormula: '"https://example.org/" & GetAsURLEncoded ( site )',
      );
      final encoded = obj.toJson();
      expect(encoded['url_formula'], obj.urlFormula);

      final decoded = LayoutObjectModel.fromJson(encoded);
      expect(decoded.urlFormula, obj.urlFormula);

      final cleared = decoded.copyWith(clearUrlFormula: true);
      expect(cleared.urlFormula, isNull);
      expect(cleared.toJson().containsKey('url_formula'), isFalse);
    });

    test('ChartConfigModel round-trips data_source, axes, occurrence_path, and series formula', () {
      const config = ChartConfigModel(
        chartType: ChartType.bar,
        title: 'Amounts',
        categoryField: 'city',
        xAxisTitle: 'City',
        yAxisTitle: 'Amount',
        dataSource: ChartDataSource.relatedRecords,
        summarizeGroups: false,
        occurrence: 'Items',
        occurrencePath: ['Orders', 'Items'],
        series: [
          ChartSeriesModel(
            field: 'amount',
            label: 'Total',
            color: '#3879A3',
            formula: 'amount * 1.2',
          ),
        ],
        showLegend: false,
      );

      expect(config.isBound, isTrue);
      expect(config.usesRelatedRecords, isTrue);

      final decoded = ChartConfigModel.fromJson(config.toJson());
      expect(decoded.chartType, ChartType.bar);
      expect(decoded.dataSource, ChartDataSource.relatedRecords);
      expect(decoded.summarizeGroups, isFalse);
      expect(decoded.xAxisTitle, 'City');
      expect(decoded.yAxisTitle, 'Amount');
      expect(decoded.occurrence, 'Items');
      expect(decoded.occurrencePath, ['Orders', 'Items']);
      expect(decoded.drawnSeries.single.formula, 'amount * 1.2');
    });
  });

  group('Chart aggregation & axis titles (#192)', () {
    test('chartDataFromGroupedRecords sums groups and honors summarizeGroups=false', () {
      const summedConfig = ChartConfigModel(
        categoryField: 'city',
        series: [ChartSeriesModel(field: 'amount', label: 'Amount')],
      );
      final records = <Map<String, dynamic>>[
        {'city': 'Madrid', 'amount': 10},
        {'city': 'Paris', 'amount': '25.5'},
        {'city': 'Madrid', 'amount': 5},
      ];

      final summed = chartDataFromGroupedRecords(summedConfig, records);
      expect(summed.seriesLabels, ['Amount']);
      expect(summed.points.map((p) => p.category).toList(), ['Madrid', 'Paris']);
      expect(summed.points[0].values, [15.0]);
      expect(summed.points[1].values, [25.5]);

      final ungrouped = chartDataFromGroupedRecords(
        summedConfig.copyWith(summarizeGroups: false),
        records,
      );
      expect(ungrouped.points, hasLength(3));
      expect(ungrouped.points.map((p) => p.values.first).toList(), [10.0, 25.5, 5.0]);
    });

    test('chartDataFromCurrentRecord splits return-delimited category and series values', () {
      const config = ChartConfigModel(
        dataSource: ChartDataSource.currentRecord,
        categoryField: 'months',
        series: [ChartSeriesModel(field: 'totals', label: 'Monthly')],
      );
      final data = chartDataFromCurrentRecord(config, {
        'months': 'Jan\rFeb\nMar',
        'totals': '12\r18\n24.5',
      });
      expect(data.points.map((p) => p.category).toList(), ['Jan', 'Feb', 'Mar']);
      expect(data.points.map((p) => p.values.first).toList(), [12.0, 18.0, 24.5]);
    });

    testWidgets('ChartView renders title, xAxisTitle, and yAxisTitle', (tester) async {
      const config = ChartConfigModel(
        title: 'Sales by City',
        categoryField: 'city',
        xAxisTitle: 'City',
        yAxisTitle: 'EUR',
        series: [ChartSeriesModel(field: 'amount', label: 'Sales')],
      );
      const data = ChartData(
        seriesLabels: ['Sales'],
        points: [
          ChartPoint(category: 'Madrid', values: [100]),
          ChartPoint(category: 'Lyon', values: [80]),
        ],
      );

      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 360,
              height: 240,
              child: ChartView(config: config, data: data),
            ),
          ),
        ),
      );

      expect(find.text('Sales by City'), findsOneWidget);
      expect(find.text('City'), findsOneWidget);
      expect(find.text('EUR'), findsOneWidget);
    });
  });

  group('Web Viewer controller, widget & Set Web Viewer (#192)', () {
    test('WebViewerController tracks history, reset, and safe schemes', () {
      final ctrl = WebViewerController();
      addTearDown(ctrl.dispose);

      ctrl.syncDefaultUrl('https://example.org/one');
      expect(ctrl.currentUrl, 'https://example.org/one');
      expect(ctrl.canGoBack, isFalse);

      ctrl.goToUrl('https://example.org/two');
      expect(ctrl.currentUrl, 'https://example.org/two');
      expect(ctrl.canGoBack, isTrue);

      ctrl.goBack();
      expect(ctrl.currentUrl, 'https://example.org/one');
      expect(ctrl.canGoForward, isTrue);

      ctrl.goForward();
      expect(ctrl.currentUrl, 'https://example.org/two');

      ctrl.reset();
      expect(ctrl.currentUrl, 'https://example.org/one');
      expect(ctrl.overrideUrl, isNull);

      expect(WebViewerController.isSafeScheme('https://example.org'), isTrue);
      expect(WebViewerController.isSafeScheme('data:text/html,%3Ch1%3EHi%3C%2Fh1%3E'), isTrue);
      expect(WebViewerController.isSafeScheme('javascript:alert(1)'), isFalse);
      expect(
        WebViewerController.decodeDataHtml('data:text/html,%3Ch1%3EHello%3C%2Fh1%3E'),
        '<h1>Hello</h1>',
      );
    });

    testWidgets('WebViewerWidget displays data:text/html and blocks unsafe schemes', (tester) async {
      final ctrl = WebViewerController();
      addTearDown(ctrl.dispose);
      ctrl.syncDefaultUrl('data:text/html,%3Cp%3EHello%20World%3C%2Fp%3E');

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 420,
              height: 260,
              child: WebViewerWidget(
                objectId: 'wv1',
                controller: ctrl,
                isDark: false,
              ),
            ),
          ),
        ),
      );
      expect(find.textContaining('Hello World'), findsOneWidget);

      ctrl.goToUrl('javascript:alert(1)');
      await tester.pump();
      expect(find.text('Blocked unsafe URL scheme for Web Viewer.'), findsOneWidget);
    });

    test('LayoutActionRunner executes Set Web Viewer actions and captures missing objects', () async {
      final host = _WebViewerHost();
      final runner = LayoutActionRunner(
        apiClient: ApiClient(baseUrl: 'http://localhost:1'),
        host: host,
      );
      final ctx = ScriptCallContext(session: ScriptSessionState()..errorCapture = true);

      final go = await runner.runStep(
        'Set Web Viewer',
        {
          'object_name': '"website"',
          'action': 'go_to_url',
          'url': '"https://example.org/visits"',
        },
        depth: 0,
        callContext: ctx,
      );
      expect(go.completed, isTrue);
      expect(ctx.session.lastError, 0);

      final reload = await runner.runStep(
        'Set Web Viewer',
        {'object_name': 'website', 'action': 'reload'},
        depth: 0,
        callContext: ctx,
      );
      expect(reload.completed, isTrue);
      expect(ctx.session.lastError, 0);

      final reset = await runner.runStep(
        'Set Web Viewer',
        {'object_name': '"website"', 'action': 'reset'},
        depth: 0,
        callContext: ctx,
      );
      expect(reset.completed, isTrue);
      expect(host.calls, [
        'website|go_to_url|https://example.org/visits',
        'website|reload|',
        'website|reset|',
      ]);

      host.nextCode = 116;
      final missing = await runner.runStep(
        'Set Web Viewer',
        {'object_name': '"missing_wv"', 'action': 'reload'},
        depth: 0,
        callContext: ctx,
      );
      expect(missing.completed, isTrue);
      expect(ctx.session.lastError, 116);
    });

    test('WebViewerController.sandboxForUrl strips allow-same-origin for data:text/html and same-origin URLs', () {
      const parent = 'https://app.example.com';
      expect(
        WebViewerController.sandboxForUrl('data:text/html,<script>alert(1)</script>', parentOrigin: parent),
        'allow-scripts allow-forms allow-popups',
      );
      expect(
        WebViewerController.sandboxForUrl('https://app.example.com/admin/', parentOrigin: parent),
        'allow-scripts allow-forms allow-popups',
      );
      expect(
        WebViewerController.sandboxForUrl('https://app.example.com:443/page', parentOrigin: parent),
        'allow-scripts allow-forms allow-popups',
      );
      expect(
        WebViewerController.sandboxForUrl('about:blank', parentOrigin: parent),
        'allow-scripts allow-forms allow-popups',
      );
      expect(
        WebViewerController.sandboxForUrl('https://maps.example.org/embed', parentOrigin: parent),
        'allow-scripts allow-forms allow-popups allow-same-origin',
      );
    });
  });
}
