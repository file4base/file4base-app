// #37 — a chart on a layout. The Chart Tool was in the toolbar and drew
// nothing; there was no chart object and no setup.
//
// A chart draws the figures #32 works out: the found set grouped by a field,
// with one summary field per series. A scatter chart is the exception — it
// plots two numbers per record, so it reads the records themselves.

/// The kinds of chart that can be drawn.
class ChartType {
  static const String column = 'column';
  static const String bar = 'bar';
  static const String line = 'line';
  static const String area = 'area';
  static const String pie = 'pie';
  static const String scatter = 'scatter';

  static const Map<String, String> labels = {
    column: 'Column',
    bar: 'Bar',
    line: 'Line',
    area: 'Area',
    pie: 'Pie',
    scatter: 'Scatter',
  };

  static const List<String> all = [column, bar, line, area, pie, scatter];

  /// A pie shows one series as shares of a whole; the rest can show several.
  static bool isSingleSeries(String type) => type == pie;

  /// Charts that read grouped figures rather than the records themselves.
  static bool isGrouped(String type) => type != scatter;

  /// Charts whose categories run up the side rather than along the bottom.
  static bool isHorizontal(String type) => type == bar;

  static String label(String type) => labels[type] ?? type;
}

/// Where a chart's figures come from (#192).
class ChartDataSource {
  static const String foundSet = 'found_set';
  static const String currentRecord = 'current_record';
  static const String relatedRecords = 'related_records';

  static const Map<String, String> labels = {
    foundSet: 'Current Found Set',
    currentRecord: 'Current Record',
    relatedRecords: 'Related Records',
  };

  static const List<String> all = [foundSet, currentRecord, relatedRecords];

  static String normalize(String? raw) => all.contains(raw) ? raw! : foundSet;

  static String label(String source) => labels[source] ?? source;
}

/// One series of a chart: where its numbers come from and how it is drawn.
class ChartSeriesModel {

  const ChartSeriesModel({
    required this.field,
    this.label = '',
    this.color,
    this.formula,
  });

  factory ChartSeriesModel.fromJson(Map<String, dynamic> json) => ChartSeriesModel(
        field: json['field'] as String? ?? '',
        label: json['label'] as String? ?? '',
        color: json['color'] as String?,
        formula: json['formula'] as String?,
      );
  /// For a grouped chart, the summary or numeric field whose figure each column
  /// is. For a scatter, the number field plotted up the side.
  final String field;

  /// What the legend calls it. Empty falls back to the field name or formula.
  final String label;

  /// `#RRGGBB`, or null to take the next colour of the default palette.
  final String? color;

  /// An optional calculated expression producing numbers for this series (#192).
  final String? formula;

  bool get hasSource => field.isNotEmpty || (formula != null && formula!.isNotEmpty);

  String get displayLabel =>
      label.isNotEmpty ? label : (field.isNotEmpty ? field : (formula ?? ''));

  Map<String, dynamic> toJson() => {
        'field': field,
        if (label.isNotEmpty) 'label': label,
        if (color != null) 'color': color,
        if (formula != null && formula!.isNotEmpty) 'formula': formula,
      };

  ChartSeriesModel copyWith({
    String? field,
    String? label,
    String? color,
    String? formula,
    bool clearFormula = false,
  }) =>
      ChartSeriesModel(
        field: field ?? this.field,
        label: label ?? this.label,
        color: color ?? this.color,
        formula: clearFormula ? null : (formula ?? this.formula),
      );
}

/// A chart's setup: what it draws and how.
class ChartConfigModel {

  const ChartConfigModel({
    this.chartType = ChartType.column,
    this.title = '',
    this.titleFormula,
    this.categoryField,
    this.categoryFormula,
    this.xAxisTitle = '',
    this.yAxisTitle = '',
    this.dataSource = ChartDataSource.foundSet,
    this.summarizeGroups = true,
    this.occurrence,
    this.relationshipId,
    this.occurrencePath = const [],
    this.series = const [],
    this.showValues = true,
    this.showLegend = true,
    this.showPercentages = false,
  });

  factory ChartConfigModel.fromJson(Map<String, dynamic> json) => ChartConfigModel(
        chartType: json['chart_type'] as String? ?? ChartType.column,
        title: json['title'] as String? ?? '',
        titleFormula: json['title_formula'] as String?,
        categoryField: json['category_field'] as String?,
        categoryFormula: json['category_formula'] as String?,
        xAxisTitle: json['x_axis_title'] as String? ?? '',
        yAxisTitle: json['y_axis_title'] as String? ?? '',
        dataSource: ChartDataSource.normalize(json['data_source'] as String?),
        summarizeGroups: json['summarize_groups'] as bool? ?? true,
        occurrence: json['occurrence'] as String?,
        relationshipId: json['relationship_id'] as String?,
        occurrencePath: [
          for (final item in json['occurrence_path'] as List? ?? const [])
            if (item is String && item.isNotEmpty) item,
        ],
        series: [
          for (final s in (json['series'] as List? ?? const []))
            ChartSeriesModel.fromJson(Map<String, dynamic>.from(s as Map)),
        ],
        showValues: json['show_values'] as bool? ?? true,
        showLegend: json['show_legend'] as bool? ?? true,
        showPercentages: json['show_percentages'] as bool? ?? false,
      );
  /// One of [ChartType].
  final String chartType;

  final String title;
  final String? titleFormula;

  /// Grouped charts: the field whose values are the categories along the
  /// bottom — the same thing a report breaks on. Scatter: the number field
  /// plotted along the bottom.
  final String? categoryField;
  final String? categoryFormula;

  final String xAxisTitle;
  final String yAxisTitle;

  /// One of [ChartDataSource].
  final String dataSource;

  /// Whether grouped `found_set` charts aggregate values by category.
  final bool summarizeGroups;

  final String? occurrence;
  final String? relationshipId;
  final List<String> occurrencePath;

  final List<ChartSeriesModel> series;

  final bool showValues;
  final bool showLegend;

  /// Pie: label each slice with its share as well as its value.
  final bool showPercentages;

  bool get hasCategory =>
      (categoryField?.isNotEmpty ?? false) || (categoryFormula?.isNotEmpty ?? false);

  bool get usesRelatedRecords =>
      dataSource == ChartDataSource.relatedRecords &&
      ((occurrence?.isNotEmpty ?? false) ||
          (relationshipId?.isNotEmpty ?? false) ||
          occurrencePath.isNotEmpty);

  /// True when the chart knows what to draw.
  bool get isBound {
    if (drawnSeries.isEmpty) return false;
    if (dataSource == ChartDataSource.currentRecord) return true;
    return hasCategory;
  }

  /// The series actually drawn: a pie shows one.
  List<ChartSeriesModel> get drawnSeries {
    final named = series.where((s) => s.hasSource).toList();
    if (ChartType.isSingleSeries(chartType) && named.length > 1) return [named.first];
    return named;
  }

  Map<String, dynamic> toJson() => {
        'chart_type': chartType,
        if (title.isNotEmpty) 'title': title,
        if (titleFormula != null && titleFormula!.isNotEmpty) 'title_formula': titleFormula,
        if (categoryField != null) 'category_field': categoryField,
        if (categoryFormula != null && categoryFormula!.isNotEmpty) 'category_formula': categoryFormula,
        if (xAxisTitle.isNotEmpty) 'x_axis_title': xAxisTitle,
        if (yAxisTitle.isNotEmpty) 'y_axis_title': yAxisTitle,
        if (dataSource != ChartDataSource.foundSet) 'data_source': dataSource,
        if (!summarizeGroups) 'summarize_groups': summarizeGroups,
        if (occurrence != null && occurrence!.isNotEmpty) 'occurrence': occurrence,
        if (relationshipId != null && relationshipId!.isNotEmpty) 'relationship_id': relationshipId,
        if (occurrencePath.isNotEmpty) 'occurrence_path': occurrencePath,
        'series': [for (final s in series) s.toJson()],
        'show_values': showValues,
        'show_legend': showLegend,
        if (showPercentages) 'show_percentages': showPercentages,
      };

  ChartConfigModel copyWith({
    String? chartType,
    String? title,
    String? titleFormula,
    bool clearTitleFormula = false,
    String? categoryField,
    bool clearCategoryField = false,
    String? categoryFormula,
    bool clearCategoryFormula = false,
    String? xAxisTitle,
    String? yAxisTitle,
    String? dataSource,
    bool? summarizeGroups,
    String? occurrence,
    bool clearOccurrence = false,
    String? relationshipId,
    bool clearRelationshipId = false,
    List<String>? occurrencePath,
    List<ChartSeriesModel>? series,
    bool? showValues,
    bool? showLegend,
    bool? showPercentages,
  }) =>
      ChartConfigModel(
        chartType: chartType ?? this.chartType,
        title: title ?? this.title,
        titleFormula: clearTitleFormula ? null : (titleFormula ?? this.titleFormula),
        categoryField: clearCategoryField ? null : (categoryField ?? this.categoryField),
        categoryFormula: clearCategoryFormula ? null : (categoryFormula ?? this.categoryFormula),
        xAxisTitle: xAxisTitle ?? this.xAxisTitle,
        yAxisTitle: yAxisTitle ?? this.yAxisTitle,
        dataSource: dataSource ?? this.dataSource,
        summarizeGroups: summarizeGroups ?? this.summarizeGroups,
        occurrence: clearOccurrence ? null : (occurrence ?? this.occurrence),
        relationshipId: clearRelationshipId ? null : (relationshipId ?? this.relationshipId),
        occurrencePath: occurrencePath ?? this.occurrencePath,
        series: series ?? this.series,
        showValues: showValues ?? this.showValues,
        showLegend: showLegend ?? this.showLegend,
        showPercentages: showPercentages ?? this.showPercentages,
      );
}

/// One point of a chart: a category and a number per series.
class ChartPoint {

  const ChartPoint({required this.category, required this.values});
  final String category;
  final List<double?> values;
}

/// The numbers a chart draws, worked out from the figures or the records.
class ChartData {

  const ChartData({this.points = const [], this.seriesLabels = const []});
  final List<ChartPoint> points;
  final List<String> seriesLabels;

  bool get isEmpty => points.isEmpty || seriesLabels.isEmpty;

  /// The largest value drawn, which sets the top of the axis. Zero when
  /// everything is empty or negative.
  double get maxValue {
    var max = 0.0;
    for (final point in points) {
      for (final value in point.values) {
        if (value != null && value > max) max = value;
      }
    }
    return max;
  }

  /// The smallest value drawn, so an axis that must show negatives does.
  double get minValue {
    var min = 0.0;
    for (final point in points) {
      for (final value in point.values) {
        if (value != null && value < min) min = value;
      }
    }
    return min;
  }

  /// The total of the first series, which is what a pie divides up.
  double get firstSeriesTotal {
    var total = 0.0;
    for (final point in points) {
      final value = point.values.isEmpty ? null : point.values.first;
      if (value != null && value > 0) total += value;
    }
    return total;
  }
}
