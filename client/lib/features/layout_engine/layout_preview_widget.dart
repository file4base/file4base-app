import 'dart:async';
import 'dart:math' as math;

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/models/page_setup_model.dart';
import 'package:file4base_client/features/data_browser/data_browser_widget.dart';
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/data_browser/report_view.dart';
import 'package:file4base_client/features/layout_engine/chart_view.dart';
import 'package:file4base_client/features/layout_engine/label_sheet_view.dart';
import 'package:file4base_client/features/layout_engine/layout_object_visuals.dart';
import 'package:file4base_client/features/layout_engine/layout_print_service.dart';
import 'package:file4base_client/features/layout_engine/models/chart_definition.dart';
import 'package:file4base_client/features/layout_engine/models/layout_blueprint.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/features/layout_engine/script_files.dart';
import 'package:flutter/material.dart';
import 'package:pdf/widgets.dart' as pw;
import 'package:printing/printing.dart';

class LayoutPreviewWidget extends StatefulWidget {

  const LayoutPreviewWidget({
    required this.table, required this.apiClient, required this.layout, super.key,
    this.pageSetup = const PageSetupModel(),
    this.onPageSetup,
    this.currentUserName,
    this.findRequests = const [],
    this.onAttach,
    this.isKioskMode = false,
    this.kioskAutoReturnSeconds = 10,
    this.onReturnToBrowse,
    this.records,
  });
  final TableModel table;
  final ApiClient apiClient;
  final LayoutDefinitionModel layout;
  final PageSetupModel pageSetup;
  final VoidCallback? onPageSetup;
  final String? currentUserName;

  /// The find requests that define the found set. Empty prints every record.
  /// A report prints the records that were found, not the whole table (#32).
  final List<Map<String, dynamic>> findRequests;

  /// Receives this preview's state while it is on screen (null when it
  /// goes away), so File > Print can print the previewed page.
  final ValueChanged<LayoutPreviewWidgetState?>? onAttach;

  /// When true, hides the standard Preview toolbar and runs an auto-return
  /// timer so Kiosk users are returned to interactive Browse mode automatically.
  final bool isKioskMode;
  final int kioskAutoReturnSeconds;
  final VoidCallback? onReturnToBrowse;

  /// The records to draw, already read: Save Records as PDF draws the
  /// current record or the found set the window holds (#133). Null reads
  /// them from [findRequests].
  final List<Map<String, dynamic>>? records;

  @override
  State<LayoutPreviewWidget> createState() => LayoutPreviewWidgetState();
}

class LayoutPreviewWidgetState extends State<LayoutPreviewWidget> {
  /// The printable sheet (paper with margins), captured for printing.
  final GlobalKey _sheetKey = GlobalKey();
  bool _isPrinting = false;

  /// Whether the records are loaded and the sheet can be printed.
  bool get isReady => !_isLoading && _sheetKey.currentContext != null;
  List<Map<String, dynamic>> _records = [];
  bool _isLoading = true;
  int _currentRecordIndex = 0;
  Timer? _kioskCountdownTimer;
  int _kioskSecondsRemaining = 0;

  @override
  void initState() {
    super.initState();
    widget.onAttach?.call(this);
    unawaited(_fetchRecords());
    if (widget.layout.objects.any((o) => o.fieldBinding?.readsRelated ?? false)) unawaited(_loadRelationshipGraph());
    _initKioskCountdown();
  }

  /// The relationship graph a related field is read through, read only for
  /// a layout that has one. Until it is read, and when it cannot be, the
  /// field shows its name rather than a column of the layout's table.
  Map<String, RelationshipModel> _relationships = const {};
  Map<String, TableOccurrenceModel> _occurrences = const {};
  Map<String, TableModel> _tablesById = const {};

  Future<void> _loadRelationshipGraph() async {
    try {
      final results = await Future.wait([
        widget.apiClient.listRelationships(),
        widget.apiClient.listOccurrences(),
        widget.apiClient.listTables(),
      ]);
      if (!mounted) return;
      setState(() {
        _relationships = {for (final r in results[0] as List<RelationshipModel>) r.id: r};
        _occurrences = {for (final o in results[1] as List<TableOccurrenceModel>) o.id: o};
        _tablesById = {for (final t in results[2] as List<TableModel>) t.id: t};
      });
    } on Exception catch (_) {
      // Left empty: the field shows its name.
    }
  }

  RelatedContext? _relatedFor(Map<String, dynamic> record) {
    if (_relationships.isEmpty || _occurrences.isEmpty || _tablesById.isEmpty) return null;
    return RelatedContext(
      apiClient: widget.apiClient,
      fromTable: widget.table.name,
      recordId: record['id']?.toString(),
      relationshipsById: _relationships,
      occurrencesById: _occurrences,
      tablesById: _tablesById,
      formatValue: DataBrowserWidgetState.fieldText,
      batched: true,
      layoutOccurrence: widget.layout.tableOccurrence,
    );
  }

  /// A field box that shows a notice rather than a value.
  Widget _fieldNotice(LayoutObjectModel obj, String text) => Container(
        alignment: _parseAlignment(obj.style.textAlign),
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
        decoration: BoxDecoration(
          color: Colors.grey.shade50,
          borderRadius: BorderRadius.circular(obj.style.cornerRadius),
          border: Border.all(color: Colors.grey.shade400, width: obj.style.borderWidth),
        ),
        child: Text(text,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 11, color: Colors.amber.shade800)),
      );

  void _initKioskCountdown() {
    _kioskCountdownTimer?.cancel();
    if (widget.isKioskMode && widget.kioskAutoReturnSeconds > 0) {
      _kioskSecondsRemaining = widget.kioskAutoReturnSeconds;
      _kioskCountdownTimer = Timer.periodic(const Duration(seconds: 1), (timer) {
        if (!mounted) {
          timer.cancel();
          return;
        }
        if (_kioskSecondsRemaining <= 1) {
          timer.cancel();
          widget.onReturnToBrowse?.call();
        } else {
          setState(() => _kioskSecondsRemaining--);
        }
      });
    }
  }

  @override
  void dispose() {
    _kioskCountdownTimer?.cancel();
    widget.onAttach?.call(null);
    super.dispose();
  }

  @override
  void didUpdateWidget(covariant LayoutPreviewWidget oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.table.id != widget.table.id) {
      unawaited(_fetchRecords());
    }
    if (oldWidget.isKioskMode != widget.isKioskMode ||
        oldWidget.kioskAutoReturnSeconds != widget.kioskAutoReturnSeconds) {
      _initKioskCountdown();
    }
  }

  /// The figures of the report, one grouping per break level (#32).
  ReportFigures _reportFigures = const {};

  /// True when the previewed layout groups or totals: the sheet is then the
  /// report, not one record.
  bool get _isReport => widget.layout.isReport;

  /// A labels layout: the sheet is a grid of labels, one record each (#33).
  LabelStock? get _stock => LabelStock.fromJson(widget.layout.labelStock);
  bool get _isLabels => widget.layout.isLabels && _stock != null;

  /// The records split into sheets of labels.
  List<List<Map<String, dynamic>>> get _labelPages =>
      _isLabels ? LabelSheetView.paginate(_records, _stock!) : const [];

  /// Which sheet of labels is being previewed.
  int _labelPage = 0;

  /// What a field's value looks like inside merge text: a DATE comes back as
  /// a full timestamp and must read as a date.
  String _mergeFieldText(String fieldName, Object? value) {
    final col = widget.table.columns.where((c) => c.name == fieldName).firstOrNull;
    return col == null
        ? (value?.toString() ?? '')
        : DataBrowserWidgetState.fieldText(col, value);
  }

  Map<String, SummarySpecModel> get _summarySpecs => {
        for (final col in widget.table.columns)
          if (col.fieldType == 'SUMMARY')
            col.name: ?SummarySpecModel.tryParse(col.calculationFormula),
      };

  Future<void> _fetchRecords() async {
    try {
      // A report is over the whole found set, sorted the way its parts need,
      // so it reads as one group after another rather than interleaved.
      final found = widget.findRequests.isNotEmpty;
      final everyRecord = _isReport || _isLabels;
      final given = widget.records;
      final rows = given != null
          ? List<Map<String, dynamic>>.from(given)
          : everyRecord
          ? (found
              ? await widget.apiClient.executeFindAll(widget.table.name, widget.findRequests)
              : await widget.apiClient.listAllRows(widget.table.name))
          : (found
              ? await widget.apiClient.executeFind(widget.table.name, widget.findRequests)
              : await widget.apiClient.listRows(widget.table.name));
      if (mounted) {
        setState(() {
          _records = _isReport ? _sortedForReport(rows) : rows;
          _labelPage = 0;
          if (_currentRecordIndex >= rows.length && rows.isNotEmpty) {
            _currentRecordIndex = rows.length - 1;
          }
          _isLoading = false;
        });
        if (_isReport) await _fetchReportFigures();
        await _fetchChartFigures();
      }
    } catch (_) {
      if (mounted) setState(() => _isLoading = false);
    }
  }

  /// Puts the records in the order the report's parts need.
  List<Map<String, dynamic>> _sortedForReport(List<Map<String, dynamic>> rows) {
    final breaks = widget.layout.breakFields;
    if (breaks.isEmpty) return rows;
    final sorted = List<Map<String, dynamic>>.from(rows);
    sorted.sort((a, b) {
      for (final field in breaks) {
        final cmp = (a[field]?.toString() ?? '').compareTo(b[field]?.toString() ?? '');
        if (cmp != 0) return cmp;
      }
      return 0;
    });
    return sorted;
  }

  /// The figures each chart on the sheet draws, by object id (#37).
  final Map<String, SummaryResultModel> _chartFigures = {};

  bool _usesSummaryEndpoint(ChartConfigModel config) =>
      config.dataSource == ChartDataSource.foundSet &&
      config.summarizeGroups &&
      ChartType.isGrouped(config.chartType) &&
      (config.categoryField?.isNotEmpty ?? false) &&
      config.drawnSeries.isNotEmpty &&
      config.drawnSeries.every(
        (s) => s.field.isNotEmpty &&
            widget.table.columns.any(
              (c) => c.name == s.field && c.fieldType.toUpperCase() == 'SUMMARY',
            ),
      );

  Future<void> _fetchChartFigures() async {
    for (final object in widget.layout.objects.where((o) => o.type == 'chart')) {
      final config = object.chart;
      if (!config.isBound || !_usesSummaryEndpoint(config)) continue;
      try {
        final figures = await widget.apiClient.summarize(
          widget.table.name,
          requests: widget.findRequests,
          fields: [for (final s in config.drawnSeries) s.field],
          groupBy: [config.categoryField!],
        );
        if (mounted) setState(() => _chartFigures[object.id] = figures);
      } catch (_) {
        // The sheet still prints; that chart draws its notice.
      }
    }
  }

  Future<void> _fetchReportFigures() async {
    final breaks = widget.layout.breakFields;
    final fields = _summarySpecs.keys.toList();
    try {
      final figures = <int, SummaryResultModel>{};
      for (var level = 0; level <= breaks.length; level++) {
        figures[level] = await widget.apiClient.summarize(
          widget.table.name,
          requests: widget.findRequests,
          fields: fields,
          groupBy: breaks.take(level).toList(),
        );
      }
      if (mounted) setState(() => _reportFigures = figures);
    } catch (_) {
      // The sheet still draws; the figures are simply blank.
    }
  }

  /// The pages of every record this preview holds, or of its report or its
  /// sheets of labels, cut to the Page Setup paper (#133).
  Future<List<PdfSheetPage>> captureSheets() async {
    final pages = <PdfSheetPage>[];
    Future<void> grab() async {
      await WidgetsBinding.instance.endOfFrame;
      final sheet = await LayoutPrintService.capture(_sheetKey);
      pages.addAll(await LayoutPrintService.slicePages(sheet, widget.pageSetup));
      sheet.dispose();
    }

    if (_isLabels) {
      for (var page = 0; page < _labelPages.length; page++) {
        if (mounted) setState(() => _labelPage = page);
        await grab();
      }
      return pages;
    }
    final indexes = _isReport || _records.isEmpty ? [0] : List<int>.generate(_records.length, (i) => i);
    for (final i in indexes) {
      if (mounted && i != _currentRecordIndex) setState(() => _currentRecordIndex = i);
      await grab();
    }
    return pages;
  }

  /// Prints (or saves as PDF) the previewed sheet: the current record, or
  /// every record when [allRecords] is set. Each record starts a new sheet
  /// of the Page Setup paper size.
  Future<void> printPages({required bool allRecords, bool saveAsPdf = false}) async {
    if (_isPrinting) return;
    setState(() => _isPrinting = true);
    final startIndex = _currentRecordIndex;
    try {
      final doc = pw.Document(title: widget.layout.name, creator: 'File4Base');
      // Labels print one page per sheet, and a report is drawn once over the
      // whole found set — printing either "for every record" would repeat it
      // once per record (#32, #33).
      if (_isLabels) {
        final startSheet = _labelPage;
        final sheets = allRecords
            ? List<int>.generate(_labelPages.length, (i) => i)
            : [_labelPage];
        for (final page in sheets) {
          if (page != _labelPage) setState(() => _labelPage = page);
          await WidgetsBinding.instance.endOfFrame;
          final sheet = await LayoutPrintService.capture(_sheetKey);
          await LayoutPrintService.addSheet(doc, sheet, widget.pageSetup);
          sheet.dispose();
        }
        if (mounted && _labelPage != startSheet) setState(() => _labelPage = startSheet);
      }
      final indexes = _isLabels
          ? <int>[]
          : (allRecords && _records.isNotEmpty && !_isReport
              ? List<int>.generate(_records.length, (i) => i)
              : [_currentRecordIndex]);
      for (final i in indexes) {
        if (i != _currentRecordIndex) {
          setState(() => _currentRecordIndex = i);
        }
        await WidgetsBinding.instance.endOfFrame;
        final sheet = await LayoutPrintService.capture(_sheetKey);
        await LayoutPrintService.addSheet(doc, sheet, widget.pageSetup);
        sheet.dispose();
      }
      final bytes = await doc.save();
      final name = '${widget.layout.name}'
              '${_isReport || allRecords ? '' : ' - record ${startIndex + 1}'}'
          .replaceAll(RegExp(r'[\\/:*?"<>|]'), '_');
      if (saveAsPdf) {
        await Printing.sharePdf(bytes: bytes, filename: '$name.pdf');
      } else {
        await Printing.layoutPdf(
          name: name,
          format: LayoutPrintService.pageFormat(widget.pageSetup),
          onLayout: (_) async => bytes,
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('Could not print: $e'), backgroundColor: Colors.red),
        );
      }
    } finally {
      if (mounted) {
        setState(() {
          _currentRecordIndex = startIndex.clamp(0, _records.isEmpty ? 0 : _records.length - 1);
          _isPrinting = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_isLoading) {
      return const Center(child: CircularProgressIndicator());
    }

    return Column(
      children: [
        if (widget.isKioskMode)
          Container(
            height: 40,
            padding: const EdgeInsets.symmetric(horizontal: 16),
            color: const Color(0xFF0F172A),
            child: Row(
              children: [
                const Icon(Icons.visibility_outlined, size: 16, color: Color(0xFF38BDF8)),
                const SizedBox(width: 8),
                Text(
                  'Kiosk Preview — ${widget.layout.name}',
                  style: const TextStyle(color: Colors.white, fontSize: 12, fontWeight: FontWeight.bold),
                ),
                const SizedBox(width: 12),
                if (_kioskSecondsRemaining > 0)
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
                    decoration: BoxDecoration(
                      color: const Color(0xFF0284C7).withValues(alpha: 0.25),
                      borderRadius: BorderRadius.circular(4),
                    ),
                    child: Text(
                      'Auto-returning to Browse Mode in ${_kioskSecondsRemaining}s (Pause/Resume Script)',
                      style: const TextStyle(color: Color(0xFF7DD3FC), fontSize: 11),
                    ),
                  ),
                const Spacer(),
                TextButton.icon(
                  onPressed: () => printPages(allRecords: false, saveAsPdf: true),
                  icon: const Icon(Icons.picture_as_pdf, size: 14, color: Colors.white70),
                  label: const Text('Save PDF', style: TextStyle(color: Colors.white70, fontSize: 11)),
                ),
                const SizedBox(width: 8),
                FilledButton.icon(
                  style: FilledButton.styleFrom(
                    backgroundColor: const Color(0xFF0284C7),
                    foregroundColor: Colors.white,
                    visualDensity: VisualDensity.compact,
                  ),
                  onPressed: () {
                    _kioskCountdownTimer?.cancel();
                    widget.onReturnToBrowse?.call();
                  },
                  icon: const Icon(Icons.arrow_back, size: 14),
                  label: const Text('Return to Browse', style: TextStyle(fontSize: 11)),
                ),
              ],
            ),
          )
        else
        // Preview control bar
        Container(
          height: 48,
          color: Theme.of(context).colorScheme.surface,
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                const Icon(Icons.print, size: 20, color: Colors.purple),
                const SizedBox(width: 8),
                Text(
                  'Preview Mode: ${widget.layout.name}',
                  style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 13),
                ),
                const SizedBox(width: 16),
                Chip(
                  // A report is one sheet over the found set, not one sheet
                  // per record (#32).
                  label: Text(
                    _isLabels
                        ? '${_records.length} label(s) on ${_labelPages.length} sheet(s)'
                        : _isReport
                            ? 'One report over ${_records.length} record(s)'
                            : '${_records.length} Records to Print',
                    style: const TextStyle(fontSize: 11),
                  ),
                  padding: EdgeInsets.zero,
                ),
                if (_isLabels && _labelPages.length > 1) ...[
                  const SizedBox(width: 8),
                  IconButton(
                    icon: const Icon(Icons.navigate_before, size: 18),
                    tooltip: 'Previous sheet',
                    onPressed: _labelPage > 0 ? () => setState(() => _labelPage--) : null,
                  ),
                  Text(
                    'Sheet ${_labelPage + 1} of ${_labelPages.length}',
                    style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 11),
                  ),
                  IconButton(
                    icon: const Icon(Icons.navigate_next, size: 18),
                    tooltip: 'Next sheet',
                    onPressed: _labelPage < _labelPages.length - 1
                        ? () => setState(() => _labelPage++)
                        : null,
                  ),
                ]
                else if (!_isReport && !_isLabels && _records.length > 1) ...[
                  const SizedBox(width: 8),
                  IconButton(
                    icon: const Icon(Icons.navigate_before, size: 18),
                    tooltip: 'Previous Record',
                    onPressed: _currentRecordIndex > 0
                        ? () => setState(() => _currentRecordIndex--)
                        : null,
                  ),
                  Text(
                    'Record ${_currentRecordIndex + 1} of ${_records.length}',
                    style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 11),
                  ),
                  IconButton(
                    icon: const Icon(Icons.navigate_next, size: 18),
                    tooltip: 'Next Record',
                    onPressed: _currentRecordIndex < _records.length - 1
                        ? () => setState(() => _currentRecordIndex++)
                        : null,
                  ),
                ],
                const SizedBox(width: 8),
                Chip(
                  avatar: Icon(
                    widget.pageSetup.isLandscape ? Icons.crop_landscape : Icons.crop_portrait,
                    size: 14,
                    color: const Color(0xFF1E88E5),
                  ),
                  label: Text(
                    '${widget.pageSetup.paperSizeName} (${widget.pageSetup.isLandscape ? "Landscape" : "Portrait"}) - ${widget.pageSetup.printableWidthMm.toStringAsFixed(0)}×${widget.pageSetup.printableHeightMm.toStringAsFixed(0)} mm',
                    style: const TextStyle(fontSize: 11),
                  ),
                  padding: EdgeInsets.zero,
                ),
                const SizedBox(width: 16),
                OutlinedButton.icon(
                  icon: const Icon(Icons.settings_overscan, size: 16),
                  label: const Text('Page Setup...', style: TextStyle(fontSize: 12)),
                  onPressed: widget.onPageSetup,
                ),
                const SizedBox(width: 8),
                if (_isPrinting)
                  const Padding(
                    padding: EdgeInsets.symmetric(horizontal: 12),
                    child: SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2)),
                  )
                else
                  MenuAnchor(
                    builder: (context, controller, _) => FilledButton.tonalIcon(
                      icon: const Icon(Icons.print, size: 16),
                      label: const Text('Print / Export PDF', style: TextStyle(fontSize: 12)),
                      onPressed: () => controller.isOpen ? controller.close() : controller.open(),
                    ),
                    menuChildren: [
                      MenuItemButton(
                        leadingIcon: const Icon(Icons.print, size: 16),
                        onPressed: () => printPages(allRecords: false),
                        child: const Text('Print this page...'),
                      ),
                      if (_records.length > 1)
                        MenuItemButton(
                          leadingIcon: const Icon(Icons.library_books_outlined, size: 16),
                          onPressed: () => printPages(allRecords: true),
                          child: Text('Print all ${_records.length} records...'),
                        ),
                      const Divider(height: 1),
                      MenuItemButton(
                        leadingIcon: const Icon(Icons.picture_as_pdf, size: 16),
                        onPressed: () => printPages(allRecords: false, saveAsPdf: true),
                        child: const Text('Save this page as PDF'),
                      ),
                      if (_records.length > 1)
                        MenuItemButton(
                          leadingIcon: const Icon(Icons.picture_as_pdf_outlined, size: 16),
                          onPressed: () => printPages(allRecords: true, saveAsPdf: true),
                          child: Text('Save all ${_records.length} records as PDF'),
                        ),
                    ],
                  ),
              ],
            ),
          ),
        ),
        const Divider(height: 1),
        // Document Page Preview (Simulating Sheet paper)
        Expanded(
          child: ColoredBox(
            color: Theme.of(context).colorScheme.surfaceContainerLowest,
            child: SingleChildScrollView(
              padding: const EdgeInsets.all(32),
              child: Center(
                child: Container(
                  width: widget.pageSetup.totalWidthPt.clamp(500.0, 1200.0),
                  constraints: BoxConstraints(
                    minHeight: widget.pageSetup.totalHeightPt.clamp(600.0, 1600.0),
                  ),
                  decoration: BoxDecoration(
                    color: Colors.white,
                    boxShadow: const [
                      BoxShadow(color: Colors.black26, blurRadius: 16, offset: Offset(0, 6)),
                    ],
                    border: Border.all(color: Colors.grey.shade300),
                  ),
                  // Only this sheet is printed: the boundary excludes the shadow,
                  // the border and the rest of the window.
                  child: RepaintBoundary(
                  key: _sheetKey,
                  child: Container(
                  color: Colors.white,
                  constraints: BoxConstraints(
                    minHeight: widget.pageSetup.totalHeightPt.clamp(600.0, 1600.0) - 2,
                  ),
                  padding: EdgeInsets.fromLTRB(
                    widget.pageSetup.marginLeftPt.clamp(10.0, 100.0),
                    widget.pageSetup.marginTopPt.clamp(10.0, 100.0),
                    widget.pageSetup.marginRightPt.clamp(10.0, 100.0),
                    widget.pageSetup.marginBottomPt.clamp(10.0, 100.0),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      // Header part
                      _buildHeader(context),
                      const SizedBox(height: 16),
                      const Divider(thickness: 1.5),
                      const SizedBox(height: 16),
                      // Records body: a report draws every record through the
                      // layout's parts (#32); otherwise the exact layout for
                      // the record in hand, or a plain table.
                      if (_isLabels)
                        Center(
                          child: LabelSheetView(
                            layout: widget.layout,
                            stock: _stock!,
                            records: _labelPage < _labelPages.length
                                ? _labelPages[_labelPage]
                                : const [],
                            userName: widget.currentUserName,
                            formatField: _mergeFieldText,
                          ),
                        )
                      else if (_isReport)
                        ReportView(
                          key: const ValueKey('preview-report'),
                          layout: widget.layout,
                          table: widget.table,
                          records: _records,
                          figures: _reportFigures,
                          specs: _summarySpecs,
                          formatValue: DataBrowserWidgetState.fieldText,
                          forPrint: true,
                          fitWidth: widget.pageSetup.printableWidthPt,
                          relatedFor: _relatedFor,
                        )
                      else if (widget.layout.objects.isNotEmpty)
                        _buildLayoutPreviewCanvas(context)
                      else if (_records.isEmpty)
                        const Padding(
                          padding: EdgeInsets.all(32.0),
                          child: Center(child: Text('No records in table found to preview.', style: TextStyle(color: Colors.grey))),
                        )
                      else
                        _buildRecordTable(context),
                      const SizedBox(height: 32),
                      const Divider(),
                      // Footer part
                      _buildFooter(context),
                    ],
                  ),
                  ),
                  ),
                ),
              ),
            ),
          ),
        ),
      ],
    );
  }

  Widget _buildLayoutPreviewCanvas(BuildContext context) {
    final record = _records.isNotEmpty
        ? _records[_currentRecordIndex]
        : <String, dynamic>{};

    var maxObjY = 0.0;
    for (final obj in widget.layout.objects) {
      final bottom = obj.y + obj.height;
      if (bottom > maxObjY) maxObjY = bottom;
    }
    // The layout ends at the bottom of its footer (or of a lower object).
    final canvasHeight = widget.layout.height > 0
        ? math.max(widget.layout.height, maxObjY)
        : math.max(maxObjY, 300.0) + 40.0;
    final canvasWidth = widget.layout.width;
    final offPanel = objectsOffPanel(widget.layout.objects);

    // A layout wider than the printable width is scaled down to fit the sheet
    // (fit to page width), so nothing is cut off on screen or on paper.
    return FittedBox(
      fit: BoxFit.scaleDown,
      alignment: Alignment.topLeft,
      child: Container(
        width: canvasWidth,
        height: canvasHeight,
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          color: Colors.white,
          borderRadius: BorderRadius.circular(4),
          border: Border.all(color: Colors.grey.shade300, width: 0.8),
        ),
        child: Stack(
          clipBehavior: Clip.none,
          children: [
            Positioned.fill(child: LayoutBackgroundView(layout: widget.layout)),
            // A tab or slide control prints the panel in front when the
            // layout opens.
            ...widget.layout.objects.where((o) => !offPanel.contains(o.id)).map((obj) {
              return Positioned(
                left: obj.x,
                top: obj.y,
                width: obj.width,
                height: obj.height,
                child: _buildPreviewLayoutObject(obj, record),
              );
            }),
          ],
        ),
      ),
    );
  }

  Widget _buildPreviewLayoutObject(LayoutObjectModel obj, Map<String, dynamic> record) {
    switch (obj.type) {
      case 'chart':
        // A chart on a printed sheet draws the same figures it does in Browse
        // mode, over the found set or current record (#37, #192).
        final config = obj.chart;
        if (!config.isBound) return const SizedBox.shrink();
        final data = switch (config.dataSource) {
          ChartDataSource.currentRecord =>
            chartDataFromCurrentRecord(config, record, formatCategory: _mergeFieldText),
          _ when !ChartType.isGrouped(config.chartType) =>
            chartDataFromRecords(config, _records),
          _ when _usesSummaryEndpoint(config) =>
            chartDataFromSummary(config, _chartFigures[obj.id], formatCategory: _mergeFieldText),
          _ => chartDataFromGroupedRecords(config, _records, formatCategory: _mergeFieldText),
        };
        return ChartView(
          config: config,
          data: data,
        );

      case 'label':
        return Container(
          alignment: _parseAlignment(obj.style.textAlign),
          decoration: layoutBoxDecoration(obj.style),
          padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
          child: Text(
            resolveLayoutMergeText(obj.text,
                record: record, userName: widget.currentUserName, pageNumber: _currentRecordIndex + 1),
            textAlign: _parseTextAlign(obj.style.textAlign),
            style: TextStyle(
              fontSize: obj.style.fontSize > 0 ? obj.style.fontSize : 13,
              fontWeight: obj.style.fontWeight == 'bold' ? FontWeight.bold : FontWeight.normal,
              color: obj.style.textColor != null ? _parseColor(obj.style.textColor!) : Colors.black87,
            ),
          ),
        );

      case 'field':
        // A field of another record is read through its relationship, never
        // from a column of this table with the same name.
        final binding = obj.fieldBinding;
        final unreadable = layoutFieldUnreadableNotice(binding);
        if (unreadable != null) return _fieldNotice(obj, unreadable);
        if (binding != null && binding.readsRelated) {
          final related = _relatedFor(record);
          if (related == null || related.recordId == null) return _fieldNotice(obj, '<${binding.qualifiedName}>');
          return RelatedFieldView(
            key: ValueKey('preview-related-${obj.id}-${related.recordId}'),
            object: obj,
            related: related,
            isDark: false,
          );
        }
        final fieldName = binding?.fieldName ?? obj.text;
        final col = widget.table.columns
            .where((c) => c.name.toLowerCase() == fieldName.toLowerCase())
            .firstOrNull;

        final rawVal = col != null ? (record[col.name]?.toString() ?? '') : '';
        return Container(
          alignment: _parseAlignment(obj.style.textAlign),
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
          decoration: BoxDecoration(
            color: obj.style.fillColor != null ? _parseColor(obj.style.fillColor!) : Colors.grey.shade50,
            borderRadius: BorderRadius.circular(obj.style.cornerRadius),
            border: Border.all(
              color: obj.style.borderColor != null ? _parseColor(obj.style.borderColor!) : Colors.grey.shade400,
              width: obj.style.borderWidth,
            ),
          ),
          child: Text(
            rawVal.isNotEmpty ? rawVal : (col == null ? '<$fieldName>' : ''),
            textAlign: _parseTextAlign(obj.style.textAlign),
            style: TextStyle(
              fontSize: obj.style.fontSize > 0 ? obj.style.fontSize : 13,
              fontWeight: obj.style.fontWeight == 'bold' ? FontWeight.bold : FontWeight.normal,
              color: col == null ? Colors.amber.shade800 : Colors.black87,
              fontFamily: col?.isPrimaryKey == true ? 'monospace' : null,
            ),
            overflow: TextOverflow.ellipsis,
          ),
        );

      case 'button':
      case 'popover_button':
        final btnText = resolveLayoutMergeText(obj.text.isEmpty && obj.action == null ? 'Button' : obj.text,
            record: record, userName: widget.currentUserName);
        if (obj.style.fillColor == '#00000000' && obj.style.borderWidth <= 0) {
          // Drawn by what is under it (a grouped button, an icon).
          return btnText.isEmpty
              ? const SizedBox.shrink()
              : Center(child: Text(btnText, overflow: TextOverflow.ellipsis, style: layoutTextStyle(obj.style)));
        }
        return Container(
          alignment: Alignment.center,
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          decoration: BoxDecoration(
            color: obj.style.fillColor != null ? _parseColor(obj.style.fillColor!) : Colors.grey.shade200,
            borderRadius: BorderRadius.circular(obj.style.cornerRadius),
            border: Border.all(
              color: obj.style.borderColor != null ? _parseColor(obj.style.borderColor!) : Colors.grey.shade400,
              width: obj.style.borderWidth,
            ),
          ),
          child: Text(
            btnText,
            style: TextStyle(
              fontSize: obj.style.fontSize > 0 ? obj.style.fontSize : 12,
              fontWeight: FontWeight.w600,
              color: parseLayoutColor(obj.style.textColor) ?? Colors.black87,
            ),
            overflow: TextOverflow.ellipsis,
          ),
        );

      case 'tab_control':
      case 'slide_control':
        return LayoutPanelControlView(obj: obj, selected: obj.defaultPanel);

      case 'portal':
        return Container(
          decoration: BoxDecoration(
            color: Colors.grey.shade50,
            border: Border.all(color: Colors.grey.shade400),
            borderRadius: BorderRadius.circular(obj.style.cornerRadius),
          ),
          padding: const EdgeInsets.all(8),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  const Icon(Icons.table_rows, size: 14, color: Color(0xFF1E88E5)),
                  const SizedBox(width: 4),
                  Text(
                    obj.text.isEmpty ? 'Portal / Related Records' : obj.text,
                    style: const TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.black87),
                  ),
                ],
              ),
              const Divider(height: 12),
              const Expanded(
                child: Center(
                  child: Text('Print Preview: Related Records',
                      style: TextStyle(fontSize: 10, color: Colors.black54)),
                ),
              ),
            ],
          ),
        );

      default:
        final drawn = buildDrawnLayoutObject(obj,
            record: record, userName: widget.currentUserName, pageNumber: _currentRecordIndex + 1);
        if (drawn != null) return drawn;
        return Container(
          decoration: BoxDecoration(
            color: obj.style.fillColor != null ? _parseColor(obj.style.fillColor!) : Colors.transparent,
            border: Border.all(
              color: obj.style.borderColor != null ? _parseColor(obj.style.borderColor!) : Colors.grey.shade400,
              width: obj.style.borderWidth,
            ),
            borderRadius: BorderRadius.circular(obj.style.cornerRadius),
          ),
        );
    }
  }

  Alignment _parseAlignment(String align) {
    switch (align) {
      case 'center':
        return Alignment.center;
      case 'right':
        return Alignment.centerRight;
      default:
        return Alignment.centerLeft;
    }
  }

  TextAlign _parseTextAlign(String align) {
    switch (align) {
      case 'center':
        return TextAlign.center;
      case 'right':
        return TextAlign.right;
      default:
        return TextAlign.left;
    }
  }

  Color _parseColor(String colorStr, [Color fallback = Colors.black87]) {
    try {
      if (colorStr.startsWith('#')) {
        final hex = colorStr.substring(1);
        if (hex.length == 6) return Color(int.parse('0xFF$hex'));
        if (hex.length == 8) return Color(int.parse('0x$hex'));
      }
    } catch (_) {}
    return fallback;
  }

  Widget _buildHeader(BuildContext context) {
    return Row(
      mainAxisAlignment: MainAxisAlignment.spaceBetween,
      children: [
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                widget.table.displayName,
                style: const TextStyle(fontSize: 22, fontWeight: FontWeight.bold, color: Colors.black87),
                overflow: TextOverflow.ellipsis,
              ),
              const SizedBox(height: 4),
              Text(
                'Layout: ${widget.layout.name} | Occurrence: ${widget.layout.tableOccurrence}',
                style: TextStyle(fontSize: 12, color: Colors.grey.shade600),
                overflow: TextOverflow.ellipsis,
              ),
            ],
          ),
        ),
        const SizedBox(width: 16),
        Image.asset(
          'assets/branding/file4base-icon-64.png',
          width: 36,
          height: 36,
          errorBuilder: (_, _, _) => const Icon(Icons.table_chart, size: 36, color: Colors.blue),
        ),
      ],
    );
  }

  Widget _buildRecordTable(BuildContext context) {
    final columns = widget.table.columns.where((c) => !c.isPrimaryKey).toList();

    return Table(
      border: TableBorder(
        horizontalInside: BorderSide(color: Colors.grey.shade200),
        bottom: BorderSide(color: Colors.grey.shade400),
      ),
      children: [
        // Table Header
        TableRow(
          decoration: BoxDecoration(color: Colors.grey.shade100),
          children: [
            const Padding(
              padding: EdgeInsets.all(8.0),
              child: Text('#', style: TextStyle(fontWeight: FontWeight.bold, fontSize: 12, color: Colors.black87)),
            ),
            ...columns.map((c) => Padding(
                  padding: const EdgeInsets.all(8.0),
                  child: Text(c.displayName, style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 12, color: Colors.black87)),
                )),
          ],
        ),
        // Record Rows
        ..._records.asMap().entries.map((entry) {
          final idx = entry.key + 1;
          final row = entry.value;
          return TableRow(
            children: [
              Padding(
                padding: const EdgeInsets.all(8.0),
                child: Text('$idx', style: const TextStyle(fontSize: 12, color: Colors.black54)),
              ),
              ...columns.map((c) {
                final val = row[c.name]?.toString() ?? '';
                return Padding(
                  padding: const EdgeInsets.all(8.0),
                  child: Text(val, style: const TextStyle(fontSize: 12, color: Colors.black87)),
                );
              }),
            ],
          );
        }),
      ],
    );
  }

  Widget _buildFooter(BuildContext context) {
    final now = DateTime.now();
    final dateStr = '${now.year}-${now.month.toString().padLeft(2, '0')}-${now.day.toString().padLeft(2, '0')}';

    return Row(
      mainAxisAlignment: MainAxisAlignment.spaceBetween,
      children: [
        Expanded(
          child: Text(
            'Generated on $dateStr by File4Base',
            style: TextStyle(fontSize: 11, color: Colors.grey.shade500),
            overflow: TextOverflow.ellipsis,
          ),
        ),
        const SizedBox(width: 8),
        Text(
          _records.isNotEmpty ? 'Record ${_currentRecordIndex + 1} of ${_records.length}' : 'Page 1 of 1',
          style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: Colors.grey.shade600),
        ),
      ],
    );
  }
}

