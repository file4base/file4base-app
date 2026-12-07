import 'dart:math' as math;

import 'package:file4base_client/features/layout_engine/models/chart_definition.dart';

/// The keys of [json] a model does not read, kept as they were so that saving
/// a layout never drops what the server, a migration or another version of
/// File4Base stored in it.
Map<String, dynamic> unknownKeys(Map<String, dynamic> json, Set<String> known) => {
      for (final e in json.entries)
        if (!known.contains(e.key)) e.key: e.value,
    };

/// The kinds of band a layout is divided into (#32).
///
/// A report is these parts in order: the header, a leading grand summary, then
/// for each group a leading sub-summary, its body rows and a trailing
/// sub-summary, then a trailing grand summary and the footer.
///
/// Whether a sub-summary is leading or trailing is decided by **where it sits**
/// — above the body or below it — as it is in FileMaker, rather than by two
/// separate part types.
class LayoutPartType {
  static const String header = 'header';
  static const String leadingGrandSummary = 'leading_grand_summary';
  static const String subSummary = 'subsummary';
  static const String body = 'body';
  static const String trailingGrandSummary = 'trailing_grand_summary';
  static const String footer = 'footer';

  /// What each part is called in the designer's gutter and menus.
  static const Map<String, String> labels = {
    header: 'Header',
    leadingGrandSummary: 'Leading Grand Summary',
    subSummary: 'Sub-summary',
    body: 'Body',
    trailingGrandSummary: 'Trailing Grand Summary',
    footer: 'Footer',
  };

  /// The parts a layout has exactly one of, in the order they must appear.
  static const List<String> fixedOrder = [
    header,
    leadingGrandSummary,
    subSummary,
    body,
    subSummary,
    trailingGrandSummary,
    footer,
  ];

  static bool isGrandSummary(String type) =>
      type == leadingGrandSummary || type == trailingGrandSummary;

  /// A part whose content is a summary rather than a record.
  static bool isSummaryPart(String type) => type == subSummary || isGrandSummary(type);

  static String label(String type) => labels[type] ?? type;
}

class LayoutPartModel {

  const LayoutPartModel({
    required this.id,
    required this.type,
    required this.height,
    this.breakField,
    this.fillColor,
    this.extra = const {},
  });

  factory LayoutPartModel.fromJson(Map<String, dynamic> json) {
    return LayoutPartModel(
      id: json['id'] as String? ?? 'part_${DateTime.now().millisecondsSinceEpoch}',
      type: json['type'] as String? ?? 'body',
      height: (json['height'] as num?)?.toDouble() ?? 120.0,
      breakField: json['break_field'] as String?,
      fillColor: json['fill_color'] as String?,
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {'id', 'type', 'height', 'break_field', 'fill_color'};

  /// Every other key of the stored part, kept as it was read.
  final Map<String, dynamic> extra;

  final String id;

  /// One of [LayoutPartType]. Older layouts may also hold `top_navigation` or
  /// `title_header`, which render as a header.
  final String type;

  final double height;

  /// For a sub-summary, the field whose change starts a new group. A
  /// sub-summary without one summarizes nothing and says so.
  final String? breakField;

  /// The colour the part is filled with, as `#RRGGBB` or `#AARRGGBB`. Null
  /// leaves it to the layout's background.
  final String? fillColor;

  Map<String, dynamic> toJson() => {
        ...extra,
        'id': id,
        'type': type,
        'height': height,
        if (breakField != null) 'break_field': breakField,
        if (fillColor != null) 'fill_color': fillColor,
      };

  LayoutPartModel copyWith({
    String? id,
    String? type,
    double? height,
    String? breakField,
    bool clearBreakField = false,
    String? fillColor,
    bool clearFillColor = false,
  }) {
    return LayoutPartModel(
      id: id ?? this.id,
      type: type ?? this.type,
      height: height ?? this.height,
      breakField: clearBreakField ? null : (breakField ?? this.breakField),
      fillColor: clearFillColor ? null : (fillColor ?? this.fillColor),
      extra: extra,
    );
  }

  bool get isSubSummary => type == LayoutPartType.subSummary;
  bool get isGrandSummary => LayoutPartType.isGrandSummary(type);
  bool get isSummaryPart => LayoutPartType.isSummaryPart(type);
  bool get isBody => type == LayoutPartType.body;
}

/// How a field is presented on a layout. Everything but [editBox] is filled
/// from a value list (#31).
class FieldControlStyle {
  static const String editBox = 'edit_box';
  static const String dropDownList = 'drop_down_list';
  static const String popUpMenu = 'pop_up_menu';
  static const String checkboxSet = 'checkbox_set';
  static const String radioButtonSet = 'radio_button_set';

  /// An edit box that opens a calendar to pick a date from.
  static const String dropDownCalendar = 'drop_down_calendar';

  /// The styles offered in the inspector, with the label each one shows.
  static const Map<String, String> labels = {
    editBox: 'Edit box',
    dropDownList: 'Drop-down list',
    popUpMenu: 'Pop-up menu',
    checkboxSet: 'Checkbox set',
    radioButtonSet: 'Radio button set',
    dropDownCalendar: 'Drop-down calendar',
  };

  /// True when the style needs a value list to show anything.
  static bool needsValueList(String style) =>
      style == dropDownList || style == popUpMenu || style == checkboxSet || style == radioButtonSet;

  /// A style that lets the record hold more than one of the values.
  static bool isMultiValue(String style) => style == checkboxSet;
}

/// The ends of a relationship a layout object can read (#167): which one is
/// meant only needs saying when the relationship joins an occurrence to
/// itself, so the occurrence is at both ends.
abstract final class RelationshipSide {
  static const left = 'left';
  static const right = 'right';

  /// [value] when it names an end, otherwise null (the right end).
  static String? parse(Object? value) => value is String && (value == left || value == right) ? value : null;
}

class FieldBindingModel {

  const FieldBindingModel({
    required this.fieldName, this.tableOccurrence,
    this.relationshipId,
    this.relationshipSide,
    this.controlStyle = FieldControlStyle.editBox,
    this.valueListId,
    this.allowBrowseEntry = true,
    this.allowFindEntry = true,
    this.repetitionsShown,
    this.firstRepetition = 1,
    this.repetitionOrientation = RepetitionOrientation.vertical,
    this.placeholder,
    this.unresolvedRelationship = false,
    this.missing = false,
    this.occurrencePath = const [],
    this.extra = const {},
  });

  factory FieldBindingModel.fromJson(Map<String, dynamic> json) {
    return FieldBindingModel(
      tableOccurrence: json['table_occurrence'] as String?,
      relationshipId: json['relationship_id'] as String?,
      relationshipSide: RelationshipSide.parse(json['relationship_side']),
      fieldName: json['field_name'] as String? ?? '',
      controlStyle: json['control_style'] as String? ?? FieldControlStyle.editBox,
      valueListId: json['value_list_id'] as String?,
      allowBrowseEntry: json['allow_browse_entry'] as bool? ?? true,
      allowFindEntry: json['allow_find_entry'] as bool? ?? true,
      repetitionsShown: (json['repetitions_shown'] as num?)?.toInt(),
      firstRepetition: math.max(1, (json['first_repetition'] as num?)?.toInt() ?? 1),
      repetitionOrientation: json['repetition_orientation'] == RepetitionOrientation.horizontal
          ? RepetitionOrientation.horizontal
          : RepetitionOrientation.vertical,
      placeholder: json['placeholder'] as String?,
      unresolvedRelationship: json['unresolved_relationship'] as bool? ?? false,
      missing: json['missing'] as bool? ?? false,
      occurrencePath: json['occurrence_path'] is List
          ? [for (final o in json['occurrence_path'] as List) if (o is String && o.isNotEmpty) o]
          : const [],
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {
    'table_occurrence', 'relationship_id', 'relationship_side', 'field_name', 'control_style',
    'value_list_id', 'allow_browse_entry', 'allow_find_entry', 'repetitions_shown', 'first_repetition',
    'repetition_orientation', 'placeholder', 'unresolved_relationship', 'missing', 'occurrence_path',
  };

  /// Every other key of the stored binding, kept as it was read, such as
  /// `concealed` (the field shows its value masked, as a password).
  final Map<String, dynamic> extra;

  /// True when the field's value is shown masked, as FileMaker's "Conceal".
  bool get concealed => extra['concealed'] == true;

  /// The table occurrence the field is read from. Null, or the layout's own
  /// occurrence, means the record in hand; any other occurrence makes this a
  /// **related field**, read through [relationshipId] (#36).
  final String? tableOccurrence;

  /// The relationship followed to reach [tableOccurrence]. A related field
  /// needs one: the same two tables can be joined more than once, so the
  /// occurrence alone does not say which join to follow.
  final String? relationshipId;

  /// The end of [relationshipId] the field is read from, one of
  /// [RelationshipSide], when the relationship joins an occurrence to itself.
  /// Null reads the right end.
  final String? relationshipSide;

  final String fieldName;

  /// One of [FieldControlStyle].
  final String controlStyle;

  /// The value list that fills the control, when the style needs one.
  final String? valueListId;

  final bool allowBrowseEntry;
  final bool allowFindEntry;

  /// For a repeating field, how many of its repetitions the object shows,
  /// from the first, as FileMaker's "Show repetitions 1 through N". Null
  /// shows them all.
  final int? repetitionsShown;

  /// The repetition the object starts at, from 1: a box showing `Amount[3]`
  /// alone has 3 here and shows one repetition.
  final int firstRepetition;

  /// One of [RepetitionOrientation]: whether the repetitions shown are
  /// stacked or side by side. They share the object's box equally.
  final String repetitionOrientation;

  /// The text the control shows while it is empty.
  final String? placeholder;

  /// True when, in FileMaker, no relationship joined the field's occurrence
  /// to the layout's: the field is shown as unavailable rather than read
  /// from a column of the wrong record.
  final bool unresolvedRelationship;

  /// For a field of an occurrence several relationships away from the
  /// layout's, the occurrences reached in turn, by name, the last being
  /// [tableOccurrence]: the first record at the end of the chain is shown
  /// and edited, as FileMaker does in an anchor–buoy graph. Empty for a
  /// field of the record in hand or one relationship away.
  final List<String> occurrencePath;

  /// True when the field is read along [occurrencePath].
  bool get isAlongPath => occurrencePath.isNotEmpty && !isRelated;

  /// True when the field shows a record other than the one in hand: one
  /// relationship away, or several.
  bool get readsRelated => isRelated || isAlongPath;

  /// True when the field is not in the imported tables.
  final bool missing;

  /// True when the field is read through a relationship rather than from the
  /// record in hand.
  bool get isRelated => relationshipId != null && relationshipId!.isNotEmpty;

  /// How the field is written on a layout: `Companies::company_address` for a
  /// related field, the bare field name otherwise.
  ///
  /// A layout may name the occurrence by its id rather than by its name; an id
  /// says nothing to a reader, so the bare field name is used instead.
  String get qualifiedName {
    final occurrence = tableOccurrence ?? '';
    if (!(isRelated || isAlongPath) || occurrence.isEmpty || _looksLikeId(occurrence)) return fieldName;
    return '$occurrence::$fieldName';
  }

  static final RegExp _idPattern =
      RegExp(r'^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$', caseSensitive: false);

  static bool _looksLikeId(String value) => _idPattern.hasMatch(value.trim());

  /// The style actually used: a control that needs a value list but has none
  /// falls back to an edit box, so deleting a list cannot break a layout.
  String effectiveControlStyle({required bool hasValueList}) {
    if (FieldControlStyle.needsValueList(controlStyle) && !hasValueList) {
      return FieldControlStyle.editBox;
    }
    return controlStyle;
  }

  FieldBindingModel copyWith({
    String? tableOccurrence,
    String? relationshipId,
    String? relationshipSide,
    bool clearRelationship = false,
    String? fieldName,
    String? controlStyle,
    String? valueListId,
    bool clearValueList = false,
    bool? allowBrowseEntry,
    bool? allowFindEntry,
    int? repetitionsShown,
    String? repetitionOrientation,
    String? placeholder,
    bool clearPlaceholder = false,
  }) =>
      FieldBindingModel(
        tableOccurrence: clearRelationship ? null : (tableOccurrence ?? this.tableOccurrence),
        relationshipId: clearRelationship ? null : (relationshipId ?? this.relationshipId),
        relationshipSide: clearRelationship ? null : (relationshipSide ?? this.relationshipSide),
        fieldName: fieldName ?? this.fieldName,
        controlStyle: controlStyle ?? this.controlStyle,
        valueListId: clearValueList ? null : (valueListId ?? this.valueListId),
        allowBrowseEntry: allowBrowseEntry ?? this.allowBrowseEntry,
        allowFindEntry: allowFindEntry ?? this.allowFindEntry,
        repetitionsShown: repetitionsShown ?? this.repetitionsShown,
        firstRepetition: firstRepetition,
        repetitionOrientation: repetitionOrientation ?? this.repetitionOrientation,
        placeholder: clearPlaceholder ? null : (placeholder ?? this.placeholder),
        // Choosing another field or relationship settles what was unreachable.
        unresolvedRelationship: fieldName == null && relationshipId == null && !clearRelationship && unresolvedRelationship,
        missing: fieldName == null && missing,
        occurrencePath: clearRelationship || relationshipId != null ? const [] : occurrencePath,
        extra: extra,
      );

  Map<String, dynamic> toJson() => {
        ...extra,
        if (tableOccurrence != null) 'table_occurrence': tableOccurrence,
        if (relationshipId != null) 'relationship_id': relationshipId,
        if (relationshipSide != null) 'relationship_side': relationshipSide,
        'field_name': fieldName,
        'control_style': controlStyle,
        if (valueListId != null) 'value_list_id': valueListId,
        'allow_browse_entry': allowBrowseEntry,
        'allow_find_entry': allowFindEntry,
        if (repetitionsShown != null) 'repetitions_shown': repetitionsShown,
        if (firstRepetition > 1) 'first_repetition': firstRepetition,
        if (repetitionOrientation != RepetitionOrientation.vertical) 'repetition_orientation': repetitionOrientation,
        if (placeholder != null) 'placeholder': placeholder,
        if (unresolvedRelationship) 'unresolved_relationship': true,
        if (missing) 'missing': true,
        if (occurrencePath.isNotEmpty) 'occurrence_path': occurrencePath,
      };

  /// How many repetitions an object bound to a field with [maxRepetitions]
  /// shows: [repetitionsShown] within 1 and the maximum, all by default.
  int shownRepetitions(int maxRepetitions) {
    final max = maxRepetitions < 1 ? 1 : maxRepetitions;
    final first = math.min(firstRepetition, max);
    final left = max - first + 1;
    final shown = repetitionsShown ?? left;
    return shown < 1 ? 1 : (shown > left ? left : shown);
  }

  /// The repetitions the object shows, in order, from [firstRepetition].
  List<int> repetitionNumbers(int maxRepetitions) {
    final first = math.min(firstRepetition, maxRepetitions < 1 ? 1 : maxRepetitions);
    return [for (var i = 0; i < shownRepetitions(maxRepetitions); i++) first + i];
  }
}

/// How a repeating field's repetitions are laid out in its object.
class RepetitionOrientation {
  static const String vertical = 'vertical';
  static const String horizontal = 'horizontal';
}

/// A conditional formatting rule evaluated on a layout field or text object.
class ConditionalFormatRule {

  const ConditionalFormatRule({
    required this.operator,
    this.value = '',
    this.textColor,
    this.fillColor,
    this.bold = false,
    this.italic = false,
    this.underline = false,
    this.extra = const {},
  });

  factory ConditionalFormatRule.fromJson(Map<String, dynamic> json) {
    return ConditionalFormatRule(
      operator: json['operator']?.toString() ?? '<',
      value: json['value']?.toString() ?? '',
      textColor: json['text_color'] as String?,
      fillColor: json['fill_color'] as String?,
      bold: json['bold'] as bool? ?? false,
      italic: json['italic'] as bool? ?? false,
      underline: json['underline'] as bool? ?? false,
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {'operator', 'value', 'text_color', 'fill_color', 'bold', 'italic', 'underline'};

  /// Every other key of the stored rule, kept as it was read.
  final Map<String, dynamic> extra;

  /// One of `<`, `<=`, `=`, `!=`, `>=`, `>`, `contains`, `is_empty`,
  /// `is_not_empty`, or `formula`: [value] is then a calculation, evaluated
  /// by the server against the record shown, and the rule applies while it
  /// is true (FileMaker's "Formula is").
  bool get isFormula => operator == 'formula';

  final String operator;
  final String value;
  final String? textColor;
  final String? fillColor;
  final bool bold;
  final bool italic;
  final bool underline;

  bool matches(Object? rawValue) {
    final str = (rawValue?.toString() ?? '').trim();
    switch (operator) {
      case 'is_empty':
        return str.isEmpty;
      case 'is_not_empty':
        return str.isNotEmpty;
      case 'contains':
        return str.toLowerCase().contains(value.trim().toLowerCase());
      case '=':
        final aNum = double.tryParse(str);
        final bNum = double.tryParse(value.trim());
        if (aNum != null && bNum != null) return (aNum - bNum).abs() < 1e-9;
        return str.toLowerCase() == value.trim().toLowerCase();
      case '!=':
        return !copyWith(operator: '=').matches(rawValue);
      case '<':
      case '<=':
      case '>':
      case '>=':
        final aNum = double.tryParse(str.replaceAll(',', '.'));
        final bNum = double.tryParse(value.trim().replaceAll(',', '.'));
        if (aNum != null && bNum != null) {
          return switch (operator) {
            '<' => aNum < bNum,
            '<=' => aNum <= bNum,
            '>' => aNum > bNum,
            '>=' => aNum >= bNum,
            _ => false,
          };
        }
        final cmp = str.compareTo(value.trim());
        return switch (operator) {
          '<' => cmp < 0,
          '<=' => cmp <= 0,
          '>' => cmp > 0,
          '>=' => cmp >= 0,
          _ => false,
        };
      default:
        return false;
    }
  }

  ConditionalFormatRule copyWith({
    String? operator,
    String? value,
    String? textColor,
    String? fillColor,
    bool? bold,
    bool? italic,
    bool? underline,
    bool clearTextColor = false,
    bool clearFillColor = false,
  }) {
    return ConditionalFormatRule(
      operator: operator ?? this.operator,
      value: value ?? this.value,
      textColor: clearTextColor ? null : (textColor ?? this.textColor),
      fillColor: clearFillColor ? null : (fillColor ?? this.fillColor),
      bold: bold ?? this.bold,
      italic: italic ?? this.italic,
      underline: underline ?? this.underline,
      extra: extra,
    );
  }

  Map<String, dynamic> toJson() => {
        ...extra,
        'operator': operator,
        'value': value,
        if (textColor != null) 'text_color': textColor,
        if (fillColor != null) 'fill_color': fillColor,
        if (bold) 'bold': bold,
        if (italic) 'italic': italic,
        if (underline) 'underline': underline,
      };
}

class LayoutObjectStyle {

  const LayoutObjectStyle({
    this.fillColor,
    this.borderColor,
    this.borderWidth = 1.0,
    this.cornerRadius = 4.0,
    this.fontFamily,
    this.fontSize = 14.0,
    this.fontWeight = 'normal',
    this.fontStyle = 'normal',
    this.underline = false,
    this.strikethrough = false,
    this.textCase = 'none',
    this.textColor,
    this.textAlign = 'left',
    this.lineSpacing = 1.2,
    this.indentLeft = 0.0,
    this.indentRight = 0.0,
    this.firstLineIndent = 0.0,
    this.tabStopsPt = const [],
    this.numberFormat,
    this.decimalPlaces = 2,
    this.currencySymbol = '€',
    this.useThousandsSeparator = true,
    this.dateFormat,
    this.timeFormat,
    this.conditionalRules = const [],
    this.extra = const {},
  });

  factory LayoutObjectStyle.fromJson(Map<String, dynamic> json) {
    final rawTabs = json['tab_stops_pt'];
    final tabs = rawTabs is List
        ? rawTabs.whereType<num>().map((e) => e.toDouble()).toList()
        : const <double>[];
    final rawRules = json['conditional_rules'];
    final rules = rawRules is List
        ? rawRules
            .whereType<Map<String, dynamic>>()
            .map(ConditionalFormatRule.fromJson)
            .toList()
        : const <ConditionalFormatRule>[];

    return LayoutObjectStyle(
      fillColor: json['fill_color'] as String?,
      borderColor: json['border_color'] as String?,
      borderWidth: (json['border_width'] as num?)?.toDouble() ?? 1.0,
      cornerRadius: (json['corner_radius'] as num?)?.toDouble() ?? 4.0,
      fontFamily: json['font_family'] as String?,
      fontSize: (json['font_size'] as num?)?.toDouble() ?? 14.0,
      fontWeight: json['font_weight'] as String? ?? 'normal',
      fontStyle: json['font_style'] as String? ?? 'normal',
      underline: json['underline'] as bool? ?? false,
      strikethrough: json['strikethrough'] as bool? ?? false,
      textCase: json['text_case'] as String? ?? 'none',
      textColor: json['text_color'] as String?,
      textAlign: json['text_align'] as String? ?? 'left',
      lineSpacing: (json['line_spacing'] as num?)?.toDouble() ?? 1.2,
      indentLeft: (json['indent_left'] as num?)?.toDouble() ?? 0.0,
      indentRight: (json['indent_right'] as num?)?.toDouble() ?? 0.0,
      firstLineIndent: (json['first_line_indent'] as num?)?.toDouble() ?? 0.0,
      tabStopsPt: tabs,
      numberFormat: json['number_format'] as String?,
      decimalPlaces: (json['decimal_places'] as num?)?.toInt() ?? 2,
      currencySymbol: json['currency_symbol'] as String? ?? '€',
      useThousandsSeparator: json['use_thousands_separator'] as bool? ?? true,
      dateFormat: json['date_format'] as String?,
      timeFormat: json['time_format'] as String?,
      conditionalRules: rules,
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {
    'fill_color', 'border_color', 'border_width', 'corner_radius', 'font_family', 'font_size',
    'font_weight', 'font_style', 'underline', 'strikethrough', 'text_case', 'text_color', 'text_align',
    'line_spacing', 'indent_left', 'indent_right', 'first_line_indent', 'tab_stops_pt', 'number_format',
    'decimal_places', 'currency_symbol', 'use_thousands_separator', 'date_format', 'time_format',
    'conditional_rules',
  };

  /// Every other key of the stored style, kept as it was read.
  final Map<String, dynamic> extra;

  final String? fillColor;
  final String? borderColor;
  final double borderWidth;
  final double cornerRadius;
  final String? fontFamily;
  final double fontSize;
  final String? fontWeight;
  final String fontStyle;
  final bool underline;
  final bool strikethrough;
  final String textCase;
  final String? textColor;
  final String textAlign;
  final double lineSpacing;
  final double indentLeft;
  final double indentRight;
  final double firstLineIndent;
  final List<double> tabStopsPt;
  final String? numberFormat;
  final int decimalPlaces;
  final String currencySymbol;
  final bool useThousandsSeparator;
  final String? dateFormat;
  final String? timeFormat;
  final List<ConditionalFormatRule> conditionalRules;

  /// Evaluates [conditionalRules] against [rawValue] and returns an effective
  /// style with the matching rule's overrides applied. [formulaTrue] answers
  /// whether the calculation of the rule at an index is true for the record
  /// shown; without it a formula rule does not apply.
  LayoutObjectStyle effectiveForValue(Object? rawValue, {bool Function(int index)? formulaTrue}) {
    final look = conditionalLook(rawValue, formulaTrue: formulaTrue);
    if (look == null) return this;
    return copyWith(
      textColor: look.textColor,
      fillColor: look.fillColor,
      fontWeight: look.bold ? 'bold' : null,
      fontStyle: look.italic ? 'italic' : null,
      underline: look.underline ? true : null,
    );
  }

  /// What the rules of [conditionalRules] that apply give, as one rule: the
  /// colours of the last that sets each, bold, italic or underlined when any
  /// is. Null when none applies, so an object drawn its own way (a portal
  /// row, a related field, a value list's control) changes only then.
  ConditionalFormatRule? conditionalLook(Object? rawValue, {bool Function(int index)? formulaTrue}) {
    ConditionalFormatRule? look;
    for (final (i, rule) in conditionalRules.indexed) {
      if (!(rule.isFormula ? (formulaTrue?.call(i) ?? false) : rule.matches(rawValue))) continue;
      look = ConditionalFormatRule(
        operator: 'formula',
        textColor: rule.textColor ?? look?.textColor,
        fillColor: rule.fillColor ?? look?.fillColor,
        bold: rule.bold || (look?.bold ?? false),
        italic: rule.italic || (look?.italic ?? false),
        underline: rule.underline || (look?.underline ?? false),
      );
    }
    return look;
  }

  Map<String, dynamic> toJson() => {
        ...extra,
        if (fillColor != null) 'fill_color': fillColor,
        if (borderColor != null) 'border_color': borderColor,
        'border_width': borderWidth,
        'corner_radius': cornerRadius,
        if (fontFamily != null && fontFamily!.isNotEmpty) 'font_family': fontFamily,
        'font_size': fontSize,
        'font_weight': fontWeight,
        if (fontStyle != 'normal') 'font_style': fontStyle,
        if (underline) 'underline': underline,
        if (strikethrough) 'strikethrough': strikethrough,
        if (textCase != 'none') 'text_case': textCase,
        if (textColor != null) 'text_color': textColor,
        'text_align': textAlign,
        if ((lineSpacing - 1.2).abs() > 0.001) 'line_spacing': lineSpacing,
        if (indentLeft > 0) 'indent_left': indentLeft,
        if (indentRight > 0) 'indent_right': indentRight,
        if (firstLineIndent != 0) 'first_line_indent': firstLineIndent,
        if (tabStopsPt.isNotEmpty) 'tab_stops_pt': tabStopsPt,
        if (numberFormat != null && numberFormat != 'general') 'number_format': numberFormat,
        if (numberFormat != null && numberFormat != 'general') 'decimal_places': decimalPlaces,
        if (numberFormat == 'currency') 'currency_symbol': currencySymbol,
        if (numberFormat != null && numberFormat != 'general')
          'use_thousands_separator': useThousandsSeparator,
        if (dateFormat != null && dateFormat != 'as_entered') 'date_format': dateFormat,
        if (timeFormat != null && timeFormat != 'as_entered') 'time_format': timeFormat,
        if (conditionalRules.isNotEmpty)
          'conditional_rules': conditionalRules.map((r) => r.toJson()).toList(),
      };

  /// Copies the style. The `clear*` flags reset a nullable color to "none",
  /// which a plain null argument cannot express.
  LayoutObjectStyle copyWith({
    String? fillColor,
    String? borderColor,
    double? borderWidth,
    double? cornerRadius,
    String? fontFamily,
    double? fontSize,
    String? fontWeight,
    String? fontStyle,
    bool? underline,
    bool? strikethrough,
    String? textCase,
    String? textColor,
    String? textAlign,
    double? lineSpacing,
    double? indentLeft,
    double? indentRight,
    double? firstLineIndent,
    List<double>? tabStopsPt,
    String? numberFormat,
    int? decimalPlaces,
    String? currencySymbol,
    bool? useThousandsSeparator,
    String? dateFormat,
    String? timeFormat,
    List<ConditionalFormatRule>? conditionalRules,
    bool clearFillColor = false,
    bool clearBorderColor = false,
    bool clearTextColor = false,
    bool clearFontFamily = false,
    bool clearNumberFormat = false,
    bool clearDateFormat = false,
    bool clearTimeFormat = false,
  }) {
    return LayoutObjectStyle(
      fillColor: clearFillColor ? null : (fillColor ?? this.fillColor),
      borderColor: clearBorderColor ? null : (borderColor ?? this.borderColor),
      borderWidth: borderWidth ?? this.borderWidth,
      cornerRadius: cornerRadius ?? this.cornerRadius,
      fontFamily: clearFontFamily ? null : (fontFamily ?? this.fontFamily),
      fontSize: fontSize ?? this.fontSize,
      fontWeight: fontWeight ?? this.fontWeight,
      fontStyle: fontStyle ?? this.fontStyle,
      underline: underline ?? this.underline,
      strikethrough: strikethrough ?? this.strikethrough,
      textCase: textCase ?? this.textCase,
      textColor: clearTextColor ? null : (textColor ?? this.textColor),
      textAlign: textAlign ?? this.textAlign,
      lineSpacing: lineSpacing ?? this.lineSpacing,
      indentLeft: indentLeft ?? this.indentLeft,
      indentRight: indentRight ?? this.indentRight,
      firstLineIndent: firstLineIndent ?? this.firstLineIndent,
      tabStopsPt: tabStopsPt ?? this.tabStopsPt,
      numberFormat: clearNumberFormat ? null : (numberFormat ?? this.numberFormat),
      decimalPlaces: decimalPlaces ?? this.decimalPlaces,
      currencySymbol: currencySymbol ?? this.currencySymbol,
      useThousandsSeparator: useThousandsSeparator ?? this.useThousandsSeparator,
      dateFormat: clearDateFormat ? null : (dateFormat ?? this.dateFormat),
      timeFormat: clearTimeFormat ? null : (timeFormat ?? this.timeFormat),
      conditionalRules: conditionalRules ?? this.conditionalRules,
      extra: extra,
    );
  }
}

/// Action run when a button is clicked in Browse mode.
///
/// `type` is `single_step` (one script step, `stepType` + `params`, using the
/// same step types and parameters as the Script Workspace) or `perform_script`
/// (a stored script referenced by `scriptId` / `scriptName`, with an optional
/// `parameter`).
///
/// A script trigger has the same shape, with what [extra] carries besides:
/// its `id`, its FileMaker `event`, `enabled` (absent means on),
/// `quarantined_by_migration`, the `object_id` of the layout object it is set
/// on, and why its parameter could not be bound (`parameter_problem`). Keys
/// this model does not know are kept as they are, so saving a layout never
/// drops what another version of File4Base stored in it.
class ButtonActionModel {

  const ButtonActionModel({
    required this.type,
    this.stepType,
    this.params = const {},
    this.scriptId,
    this.scriptName,
    this.parameter,
    this.extra = const {},
  });

  const ButtonActionModel.singleStep(String step, {Map<String, dynamic> params = const {}})
      : this(type: 'single_step', stepType: step, params: params);

  const ButtonActionModel.performScript({required String id, required String name, String? parameter})
      : this(type: 'perform_script', scriptId: id, scriptName: name, parameter: parameter);

  factory ButtonActionModel.fromJson(Map<String, dynamic> json) {
    return ButtonActionModel(
      type: json['type'] as String? ?? 'single_step',
      stepType: json['step_type'] as String?,
      params: json['params'] is Map ? Map<String, dynamic>.from(json['params'] as Map) : const {},
      scriptId: json['script_id'] as String?,
      scriptName: json['script_name'] as String?,
      parameter: json['parameter'] as String?,
      extra: {
        for (final e in json.entries)
          if (!_knownKeys.contains(e.key)) e.key: e.value,
      },
    );
  }

  static const _knownKeys = {'type', 'step_type', 'params', 'script_id', 'script_name', 'parameter'};

  final String type;
  final String? stepType;
  final Map<String, dynamic> params;
  final String? scriptId;
  final String? scriptName;
  final String? parameter;

  /// Every other key of the stored action, kept as it was read.
  final Map<String, dynamic> extra;

  bool get isPerformScript => type == 'perform_script';

  /// A trigger's id, when it has one.
  String? get triggerId => extra['id'] as String?;

  /// The FileMaker event of a trigger, such as `OnLayoutEnter`.
  String get event => extra['event'] as String? ?? '';

  /// False only when the action says so: an action that predates the flag
  /// is on.
  bool get enabled => extra['enabled'] != false;

  /// Set while a migrated trigger has not been enabled since its import.
  bool get quarantinedByMigration => extra['quarantined_by_migration'] == true;

  /// The layout object a trigger is set on.
  String? get objectId => extra['object_id'] as String?;

  /// The FileMaker object a trigger was set on, when that object was not
  /// migrated: its `type`, `name` and `field`.
  Map<String, dynamic>? get sourceObject =>
      extra['object'] is Map ? Map<String, dynamic>.from(extra['object'] as Map) : null;

  /// Why the trigger's parameter could not be bound to the imported fields.
  String? get parameterProblem => extra['parameter_problem'] as String?;

  /// FileMaker runs the trigger in Find mode only.
  bool get findModeOnly => extra['modes'] is List && (extra['modes'] as List).length == 1 && (extra['modes'] as List).first == 'find';

  /// The modes FileMaker runs the trigger in (`browse`, `find`), or null
  /// for Browse mode only, which a trigger without the key means.
  List<String>? get modes =>
      extra['modes'] is List ? [for (final m in extra['modes'] as List) '$m'.toLowerCase()] : null;

  /// Whether the trigger runs in [mode] (`browse` or `find`).
  bool runsInMode(String mode) => (modes ?? const ['browse']).contains(mode);

  /// This action, switched on or off. Switching a trigger on means it has
  /// been reviewed, so it is no longer marked as held back by a migration.
  ButtonActionModel withEnabled({required bool on, String? event}) => ButtonActionModel(
        type: type,
        stepType: stepType,
        params: params,
        scriptId: scriptId,
        scriptName: scriptName,
        parameter: parameter,
        extra: {
          for (final e in extra.entries)
            if (!(on && e.key == 'quarantined_by_migration')) e.key: e.value,
          'enabled': on,
          'event': ?event,
        },
      );

  Map<String, dynamic> toJson() => {
        ...extra,
        'type': type,
        if (stepType != null) 'step_type': stepType,
        if (params.isNotEmpty) 'params': params,
        if (scriptId != null) 'script_id': scriptId,
        if (scriptName != null) 'script_name': scriptName,
        if (parameter != null && parameter!.isNotEmpty) 'parameter': parameter,
      };
}

/// Picture, PDF, audio/video or file embedded in a layout object.
///
/// The content is stored inline as base64 (`data`) so the layout stays
/// self-contained, or referenced by `url`. `fit` applies to pictures:
/// `contain`, `cover` or `fill`.
class LayoutMediaModel {

  const LayoutMediaModel({
    required this.kind,
    required this.name,
    this.mimeType,
    this.data,
    this.url,
    this.fit = 'contain',
    this.extra = const {},
  });

  factory LayoutMediaModel.fromJson(Map<String, dynamic> json) {
    return LayoutMediaModel(
      kind: json['kind'] as String? ?? 'file',
      name: json['name'] as String? ?? '',
      mimeType: json['mime_type'] as String?,
      data: json['data'] as String?,
      url: json['url'] as String?,
      fit: json['fit'] as String? ?? 'contain',
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {'kind', 'name', 'mime_type', 'data', 'url', 'fit'};

  /// Every other key of the stored media, kept as it was read.
  final Map<String, dynamic> extra;

  final String kind; // 'image', 'pdf', 'video', 'audio', 'file'
  final String name;
  final String? mimeType;
  final String? data;
  final String? url;
  final String fit;

  bool get isImage => kind == 'image';

  Map<String, dynamic> toJson() => {
        ...extra,
        'kind': kind,
        'name': name,
        if (mimeType != null) 'mime_type': mimeType,
        if (data != null) 'data': data,
        if (url != null) 'url': url,
        'fit': fit,
      };

  LayoutMediaModel copyWith({String? fit}) => LayoutMediaModel(
        kind: kind,
        name: name,
        mimeType: mimeType,
        data: data,
        url: url,
        fit: fit ?? this.fit,
        extra: extra,
      );
}

/// A portal: the region of a layout that repeats, once per related record
/// (#36).
///
/// The fields a row shows are the layout objects drawn **inside** the portal,
/// as they are in FileMaker: the portal's first row is the band they are
/// placed in, and each row redraws them against its own record.
class PortalConfigModel {

  const PortalConfigModel({
    this.relationshipId,
    this.occurrence,
    this.relationshipSide,
    this.initialRow = 1,
    this.rowCount = 5,
    this.rowHeight,
    this.showScrollBar = true,
    this.allowCreation = false,
    this.allowDeletion = false,
    this.sort = '',
    this.filter = '',
    this.occurrencePath = const [],
    this.extra = const {},
  });

  factory PortalConfigModel.fromJson(Map<String, dynamic> json) {
    return PortalConfigModel(
      relationshipId: json['relationship_id'] as String?,
      occurrence: json['occurrence'] as String?,
      relationshipSide: RelationshipSide.parse(json['relationship_side']),
      initialRow: (json['initial_row'] as num?)?.toInt() ?? 1,
      rowCount: (json['row_count'] as num?)?.toInt() ?? 5,
      rowHeight: (json['row_height'] as num?)?.toDouble(),
      showScrollBar: json['show_scroll_bar'] as bool? ?? true,
      allowCreation: json['allow_creation'] as bool? ?? false,
      allowDeletion: json['allow_deletion'] as bool? ?? false,
      sort: json['sort'] as String? ?? '',
      filter: json['filter'] as String? ?? '',
      occurrencePath: json['occurrence_path'] is List
          ? [for (final o in json['occurrence_path'] as List) o.toString()]
          : const [],
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {
    'relationship_id', 'occurrence', 'relationship_side', 'initial_row', 'row_count', 'row_height',
    'show_scroll_bar', 'allow_creation', 'allow_deletion', 'sort', 'filter', 'occurrence_path',
  };

  /// Every other key of the stored portal, kept as it was read: a migrated
  /// portal's `sort_fields` (FileMaker's whole sort order, which [sort] can
  /// only partly say) and `filter_problem` among them.
  final Map<String, dynamic> extra;

  /// The relationship followed to reach the records the rows show.
  final String? relationshipId;

  /// The occurrence whose records the rows show. It is what tells the two ends
  /// apart when a relationship joins two occurrences of the same table.
  final String? occurrence;

  /// The end of the relationship whose records the rows show, one of
  /// [RelationshipSide], when the relationship joins an occurrence to itself:
  /// [occurrence] is then at both ends. Null reads the right end, as before.
  final String? relationshipSide;

  /// First related record shown, counting from 1, so a portal can start past
  /// the first row.
  final int initialRow;

  /// How many rows the portal draws. The rest are reached by scrolling.
  final int rowCount;

  /// Height of one row. Null means the portal's own height divided by
  /// [rowCount], which is what dragging the portal taller does.
  final double? rowHeight;

  final bool showScrollBar;

  /// Offer an empty row at the end that creates a related record. It only does
  /// anything when the relationship allows creation; the server refuses
  /// otherwise.
  final bool allowCreation;

  /// Offer a button on each row that deletes its related record.
  final bool allowDeletion;

  /// Order of the rows, in the form the data API takes (`last_name`,
  /// `-fee_paid`). Empty means the relationship's own "Sort related records".
  final String sort;

  /// A calculation evaluated from the portal's occurrence against each
  /// related record: only the records it is true for are shown, as
  /// FileMaker's "Filter portal records". Empty shows them all.
  final String filter;

  /// The occurrences reached in turn from the layout's when the portal's is
  /// several relationships away (#26), the last being [occurrence]: the rows
  /// are every record reached at the end. Empty when [relationshipId] says.
  final List<String> occurrencePath;

  /// True when the portal lists the records along [occurrencePath].
  bool get isAlongPath => occurrencePath.isNotEmpty && !(relationshipId?.isNotEmpty ?? false);

  /// True when the portal knows which records to show.
  bool get isBound => (relationshipId != null && relationshipId!.isNotEmpty) || isAlongPath;

  /// The sort order to ask the server for, split into the fields it takes.
  List<String> get sortFields =>
      sort.split(',').map((f) => f.trim()).where((f) => f.isNotEmpty).toList();

  /// Height of one row inside a portal [portalHeight] tall.
  double effectiveRowHeight(double portalHeight) {
    if (rowHeight != null && rowHeight! > 0) return rowHeight!;
    final rows = rowCount > 0 ? rowCount : 1;
    return math.max(24.0, portalHeight / rows);
  }

  Map<String, dynamic> toJson() => {
        ...extra,
        if (relationshipId != null) 'relationship_id': relationshipId,
        if (occurrence != null) 'occurrence': occurrence,
        if (relationshipSide != null) 'relationship_side': relationshipSide,
        'initial_row': initialRow,
        'row_count': rowCount,
        if (rowHeight != null) 'row_height': rowHeight,
        'show_scroll_bar': showScrollBar,
        'allow_creation': allowCreation,
        'allow_deletion': allowDeletion,
        if (sort.isNotEmpty) 'sort': sort,
        if (filter.isNotEmpty) 'filter': filter,
        if (occurrencePath.isNotEmpty) 'occurrence_path': occurrencePath,
      };

  PortalConfigModel copyWith({
    String? relationshipId,
    String? occurrence,
    String? relationshipSide,
    bool clearRelationship = false,
    // The occurrences a portal several relationships away follows (#194).
    List<String>? occurrencePath,
    int? initialRow,
    int? rowCount,
    double? rowHeight,
    bool clearRowHeight = false,
    bool? showScrollBar,
    bool? allowCreation,
    bool? allowDeletion,
    String? sort,
    String? filter,
  }) {
    // FileMaker's sort order no longer holds once the rows' records or their
    // sort change, nor does a filter's problem once the filter does.
    final rowsChanged = clearRelationship ||
        (relationshipId != null && relationshipId != this.relationshipId) ||
        (occurrence != null && occurrence != this.occurrence) ||
        (relationshipSide != null && relationshipSide != this.relationshipSide) ||
        (occurrencePath != null && occurrencePath.join('\u0000') != this.occurrencePath.join('\u0000'));
    final sortChanged = rowsChanged || (sort != null && sort != this.sort);
    final filterChanged = rowsChanged || (filter != null && filter != this.filter);
    return PortalConfigModel(
      relationshipId: clearRelationship ? null : (relationshipId ?? this.relationshipId),
      occurrence: clearRelationship ? null : (occurrence ?? this.occurrence),
      relationshipSide: clearRelationship ? null : (relationshipSide ?? this.relationshipSide),
      initialRow: initialRow ?? this.initialRow,
      rowCount: rowCount ?? this.rowCount,
      rowHeight: clearRowHeight ? null : (rowHeight ?? this.rowHeight),
      showScrollBar: showScrollBar ?? this.showScrollBar,
      allowCreation: allowCreation ?? this.allowCreation,
      allowDeletion: allowDeletion ?? this.allowDeletion,
      sort: sort ?? this.sort,
      filter: filter ?? this.filter,
      // Choosing a relationship, or none, replaces the path; a path replaces
      // the relationship (see the caller's clearRelationship).
      occurrencePath: clearRelationship || relationshipId != null
          ? const []
          : (occurrencePath ?? this.occurrencePath),
      extra: {
        for (final e in extra.entries)
          if (!(sortChanged && e.key == 'sort_fields') && !(filterChanged && e.key == 'filter_problem'))
            e.key: e.value,
      },
    );
  }
}

class LayoutObjectModel { // picture / document shown inside the object

  const LayoutObjectModel({
    required this.id,
    required this.type,
    required this.x,
    required this.y,
    required this.width,
    required this.height,
    this.text = '',
    this.name,
    this.tooltip,
    this.tooltipFormula,
    this.urlFormula,
    this.fieldBinding,
    this.style = const LayoutObjectStyle(),
    this.anchors,
    this.isLocked = false,
    this.portalConfig,
    this.chartConfig,
    this.action,
    this.tabOrder,
    this.media,
    this.hideWhen,
    this.hideInFind = false,
    this.tabs = const [],
    this.defaultPanel = 0,
    this.tabHeight,
    this.panelControl,
    this.panelIndex = 0,
    this.extra = const {},
  });

  factory LayoutObjectModel.fromJson(Map<String, dynamic> json) {
    return LayoutObjectModel(
      id: json['id'] as String? ?? 'obj_${DateTime.now().millisecondsSinceEpoch}',
      type: json['type'] as String? ?? 'label',
      x: (json['x'] as num?)?.toDouble() ?? 0.0,
      y: (json['y'] as num?)?.toDouble() ?? 0.0,
      width: (json['width'] as num?)?.toDouble() ?? 120.0,
      height: (json['height'] as num?)?.toDouble() ?? 32.0,
      text: json['text'] as String? ?? '',
      name: json['name'] as String?,
      tooltip: json['tooltip'] as String?,
      tooltipFormula: json['tooltip_formula'] as String?,
      urlFormula: json['url_formula'] as String?,
      fieldBinding: json['field_binding'] != null
          ? FieldBindingModel.fromJson(json['field_binding'] as Map<String, dynamic>)
          : null,
      style: json['style'] != null
          ? LayoutObjectStyle.fromJson(json['style'] as Map<String, dynamic>)
          : const LayoutObjectStyle(),
      anchors: (json['anchors'] as Map<String, dynamic>?)?.map(
        (k, v) => MapEntry(k, v as bool),
      ),
      isLocked: json['is_locked'] as bool? ?? false,
      portalConfig: json['portal_config'] as Map<String, dynamic>?,
      chartConfig: json['chart_config'] is Map
          ? Map<String, dynamic>.from(json['chart_config'] as Map)
          : null,
      action: json['action'] is Map
          ? ButtonActionModel.fromJson(Map<String, dynamic>.from(json['action'] as Map))
          : null,
      tabOrder: (json['tab_order'] as num?)?.toInt(),
      media: json['media'] is Map
          ? LayoutMediaModel.fromJson(Map<String, dynamic>.from(json['media'] as Map))
          : null,
      hideWhen: json['hide_when'] as String?,
      hideInFind: json['hide_in_find'] as bool? ?? false,
      tabs: json['tabs'] is List ? [for (final t in json['tabs'] as List) t?.toString() ?? ''] : const [],
      defaultPanel: (json['default_panel'] as num?)?.toInt() ?? 0,
      tabHeight: (json['tab_height'] as num?)?.toDouble(),
      panelControl: json['panel'] is Map ? (json['panel'] as Map)['control']?.toString() : null,
      panelIndex: json['panel'] is Map ? ((json['panel'] as Map)['index'] as num?)?.toInt() ?? 0 : 0,
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {
    'id', 'type', 'x', 'y', 'width', 'height', 'text', 'name', 'tooltip', 'tooltip_formula', 'url_formula',
    'field_binding', 'style', 'anchors', 'is_locked', 'portal_config', 'chart_config', 'action', 'tab_order',
    'media', 'hide_when', 'hide_in_find', 'tabs', 'default_panel', 'tab_height', 'panel',
  };

  /// Every other key of the stored object, kept as it was read, such as
  /// `portal`: the id of the portal whose rows the object is drawn in, or
  /// `""` for none, which a migrated layout says because FileMaker nests a
  /// portal's row objects in it rather than telling them by their bounds.
  final Map<String, dynamic> extra;

  final String id;
  final String type; // 'field', 'label', 'button', 'button_bar', 'portal', 'tab_control', 'slide_control', 'popover_button', 'chart', 'web_viewer', 'rect', 'rounded_rect', 'oval', 'line', 'media'
  final double x;
  final double y;
  final double width;
  final double height;
  final String text; // label or button text
  final String? name; // object name / identifier
  final String? tooltip;

  /// A tooltip that is a calculation, evaluated against the record shown
  /// (FileMaker's tooltip calculation). Set when [tooltip] is not.
  final String? tooltipFormula;

  /// A Web Viewer address calculation evaluated against the record shown (#192).
  final String? urlFormula;
  final FieldBindingModel? fieldBinding;
  final LayoutObjectStyle style;
  final Map<String, bool>? anchors; // top, bottom, left, right
  final bool isLocked;
  final Map<String, dynamic>? portalConfig;

  /// For an object of type `chart`, what it draws (#37).
  final Map<String, dynamic>? chartConfig;
  final ButtonActionModel? action; // buttons: what a click runs in Browse mode
  final int? tabOrder; // position in the Tab key sequence (1-based); null = reading order
  final LayoutMediaModel? media;

  /// A calculation, evaluated against the record shown: when it is true the
  /// object is hidden in Browse mode, as FileMaker's "Hide object when".
  final String? hideWhen;

  /// Whether [hideWhen] applies in Find mode too.
  final bool hideInFind;

  /// For a `tab_control` or `slide_control`, the label of each panel, in
  /// order (a slide control's are empty).
  final List<String> tabs;

  /// For a tab or slide control, the panel in front when the layout opens;
  /// for a popover button, -1: its popover, the objects on its panel 0, is
  /// closed until the button is clicked.
  final int defaultPanel;

  /// For a tab control, the height of its row of tabs.
  final double? tabHeight;

  /// The id of the tab or slide control this object sits on a panel of, and
  /// which panel ([panelIndex]): the object is shown only while that panel
  /// is in front.
  final String? panelControl;
  final int panelIndex;

  /// Tab and slide controls, which show one panel of objects at a time.
  bool get isPanelControl => type == 'tab_control' || type == 'slide_control';

  /// Objects that take keyboard focus in Browse mode and so have a tab order.
  bool get isTabStop => type == 'field' || type == 'button' || type == 'popover_button';

  /// The portal's setup, for an object of type `portal` (#36).
  PortalConfigModel get portal => PortalConfigModel.fromJson(portalConfig ?? const {});

  /// The chart's setup, for an object of type `chart` (#37).
  ChartConfigModel get chart => ChartConfigModel.fromJson(chartConfig ?? const {});

  double get right => x + width;
  double get bottom => y + height;

  /// True when [other] is drawn inside this object, which is what puts a field
  /// in a portal's row.
  bool contains(LayoutObjectModel other) =>
      other.id != id &&
      other.x >= x &&
      other.y >= y &&
      other.right <= right &&
      other.bottom <= bottom;

  /// The portal this object says it is a row object of, `""` for none, or
  /// null when it does not say.
  String? get portalId => extra['portal'] is String ? extra['portal'] as String : null;

  /// True when this object is drawn in the rows of [portal]: it lies wholly
  /// inside it, on the same panel, and does not say it is in another
  /// portal or in none, as a migrated object lying over a portal it is not
  /// part of does.
  bool isRowObjectOf(LayoutObjectModel portal) =>
      type != 'portal' &&
      portal.contains(this) &&
      // An object of another panel only overlaps the portal.
      panelControl == portal.panelControl &&
      panelIndex == portal.panelIndex &&
      (portalId == null || portalId == portal.id);

  /// Objects that display their `text` (labels, buttons and drawn shapes).
  bool get hasEditableText =>
      type == 'label' || type == 'button' || type == 'popover_button' || isShape;

  bool get isShape => type == 'rect' || type == 'rounded_rect' || type == 'oval';

  Map<String, dynamic> toJson() => {
        ...extra,
        'id': id,
        'type': type,
        'x': x,
        'y': y,
        'width': width,
        'height': height,
        'text': text,
        if (name != null) 'name': name,
        if (tooltip != null) 'tooltip': tooltip,
        if (tooltipFormula != null) 'tooltip_formula': tooltipFormula,
        if (urlFormula != null) 'url_formula': urlFormula,
        if (fieldBinding != null) 'field_binding': fieldBinding!.toJson(),
        'style': style.toJson(),
        if (anchors != null) 'anchors': anchors,
        if (isLocked) 'is_locked': true,
        if (portalConfig != null) 'portal_config': portalConfig,
        if (chartConfig != null) 'chart_config': chartConfig,
        if (action != null) 'action': action!.toJson(),
        if (tabOrder != null) 'tab_order': tabOrder,
        if (media != null) 'media': media!.toJson(),
        if (hideWhen != null) 'hide_when': hideWhen,
        if (hideInFind) 'hide_in_find': true,
        if (tabs.isNotEmpty) 'tabs': tabs,
        if (isPanelControl || defaultPanel != 0) 'default_panel': defaultPanel,
        if (tabHeight != null) 'tab_height': tabHeight,
        if (panelControl != null) 'panel': {'control': panelControl, 'index': panelIndex},
      };

  /// Copies the object. The `clear*` flags remove an optional value, which a
  /// plain null argument cannot express.
  LayoutObjectModel copyWith({
    String? id,
    String? type,
    double? x,
    double? y,
    double? width,
    double? height,
    String? text,
    String? name,
    String? tooltip,
    String? tooltipFormula,
    String? urlFormula,
    bool clearUrlFormula = false,
    FieldBindingModel? fieldBinding,
    LayoutObjectStyle? style,
    Map<String, bool>? anchors,
    bool? isLocked,
    Map<String, dynamic>? portalConfig,
    Map<String, dynamic>? chartConfig,
    ButtonActionModel? action,
    int? tabOrder,
    LayoutMediaModel? media,
    bool clearAction = false,
    bool clearTabOrder = false,
    bool clearMedia = false,
    bool clearPortalConfig = false,
    String? hideWhen,
    bool clearHideWhen = false,
    bool? hideInFind,
    List<String>? tabs,
    int? defaultPanel,
  }) {
    // An object moved or resized is in the portal its new bounds put it in,
    // as an object drawn in the designer is: what it said no longer holds.
    final moved = (x != null && x != this.x) ||
        (y != null && y != this.y) ||
        (width != null && width != this.width) ||
        (height != null && height != this.height);
    return LayoutObjectModel(
      id: id ?? this.id,
      type: type ?? this.type,
      x: x ?? this.x,
      y: y ?? this.y,
      width: width ?? this.width,
      height: height ?? this.height,
      text: text ?? this.text,
      name: name ?? this.name,
      tooltip: tooltip ?? this.tooltip,
      tooltipFormula: tooltipFormula ?? this.tooltipFormula,
      urlFormula: clearUrlFormula ? null : (urlFormula ?? this.urlFormula),
      fieldBinding: fieldBinding ?? this.fieldBinding,
      style: style ?? this.style,
      anchors: anchors ?? this.anchors,
      isLocked: isLocked ?? this.isLocked,
      portalConfig: clearPortalConfig ? null : (portalConfig ?? this.portalConfig),
      chartConfig: chartConfig ?? this.chartConfig,
      action: clearAction ? null : (action ?? this.action),
      tabOrder: clearTabOrder ? null : (tabOrder ?? this.tabOrder),
      media: clearMedia ? null : (media ?? this.media),
      hideWhen: clearHideWhen ? null : (hideWhen ?? this.hideWhen),
      hideInFind: hideInFind ?? this.hideInFind,
      tabs: tabs ?? this.tabs,
      defaultPanel: defaultPanel ?? this.defaultPanel,
      tabHeight: tabHeight,
      panelControl: panelControl,
      panelIndex: panelIndex,
      extra: moved ? {for (final e in extra.entries) if (e.key != 'portal') e.key: e.value} : extra,
    );
  }
}

/// The ids of [objects] that sit on a panel of a tab or slide control that
/// is not in front, or on a control that is itself not shown: [selected]
/// gives the panel chosen for a control, by control id, and a control not
/// in it shows its default panel. [hidden] are objects hidden by their
/// condition, whose panels' objects are hidden with them.
Set<String> objectsOffPanel(
  Iterable<LayoutObjectModel> objects, {
  Map<String, int> selected = const {},
  Set<String> hidden = const {},
}) {
  final byId = {for (final o in objects) o.id: o};
  final off = <String>{};
  for (final o in byId.values) {
    var current = o;
    final seen = <String>{};
    while (current.panelControl != null && seen.add(current.id)) {
      final control = byId[current.panelControl];
      if (control == null) break;
      if (hidden.contains(control.id) ||
          (selected[control.id] ?? control.defaultPanel) != current.panelIndex) {
        off.add(o.id);
        break;
      }
      current = control;
    }
  }
  return off;
}

/// Effects played when a layout is shown in Browse mode.
const kLayoutTransitions = <String, String>{
  'none': 'None',
  'fade': 'Fade in',
  'slide_left': 'Slide from right',
  'slide_up': 'Slide from bottom',
  'zoom': 'Zoom in',
};

class LayoutDefinitionModel {

  const LayoutDefinitionModel({
    required this.id,
    required this.name,
    required this.tableOccurrence,
    this.width = 1024.0,
    this.theme = 'Enlightened',
    this.defaultView = 'form',
    this.dateOrder,
    this.parts = const [],
    this.objects = const [],
    this.backgroundColor,
    this.backgroundImage,
    this.onLayoutEnter,
    this.onLayoutExit,
    this.scriptTriggers = const [],
    this.transition = 'none',
    this.labelStock,
    this.extra = const {},
  });

  /// First layout of a table: one row per field, labelled with the field's
  /// label (what the user typed in New Field), not its SQL column name.
  ///
  /// [fields] carries both, so the layout shows "Home Address 1" while it binds
  /// to `home_address_1`. The body is sized to the rows it has to hold, so the
  /// fields of a wide table do not spill into the footer.
  factory LayoutDefinitionModel.defaultForTable(
    String toName,
    List<({String name, String label})> fields,
  ) {
    const headerHeight = 60.0;
    const footerHeight = 40.0;
    const firstRowY = 20.0;
    const rowHeight = 48.0;

    final rows = fields.where((f) => f.name != 'id').toList();
    final bodyHeight = math.max(120.0, firstRowY * 2 + rows.length * rowHeight);

    final parts = [
      const LayoutPartModel(id: 'header_part', type: 'header', height: headerHeight),
      LayoutPartModel(id: 'body_part', type: 'body', height: bodyHeight),
      const LayoutPartModel(id: 'footer_part', type: 'footer', height: footerHeight),
    ];

    final objects = <LayoutObjectModel>[
      LayoutObjectModel(
        id: 'title_label',
        type: 'label',
        x: 24,
        y: 16,
        width: 300,
        height: 28,
        text: '$toName Details',
        style: const LayoutObjectStyle(fontSize: 20, fontWeight: 'bold'),
      ),
    ];

    var currentY = headerHeight + firstRowY;
    for (final field in rows) {
      objects.add(LayoutObjectModel(
        id: 'lbl_${field.name}',
        type: 'label',
        x: 40,
        y: currentY + 6,
        width: 140,
        height: 24,
        text: field.label,
        style: const LayoutObjectStyle(fontSize: 13, fontWeight: 'bold', textAlign: 'right'),
      ));
      objects.add(LayoutObjectModel(
        id: 'fld_${field.name}',
        type: 'field',
        x: 190,
        y: currentY,
        width: 280,
        height: 36,
        fieldBinding: FieldBindingModel(fieldName: field.name),
      ));
      currentY += rowHeight;
    }

    return LayoutDefinitionModel(
      id: 'layout_${DateTime.now().millisecondsSinceEpoch}',
      name: '$toName Form',
      tableOccurrence: toName,
      width: 900.0,
      parts: parts,
      objects: objects,
    );
  }

  factory LayoutDefinitionModel.fromJson(Map<String, dynamic> json) {
    final rawParts = json['parts'] as List<dynamic>? ?? [];
    final rawObjs = json['objects'] as List<dynamic>? ?? [];

    return LayoutDefinitionModel(
      id: json['id'] as String? ?? 'layout_default',
      name: json['name'] as String? ?? 'Default Layout',
      tableOccurrence: json['table_occurrence'] as String? ?? '',
      width: (json['width'] as num?)?.toDouble() ?? 1024.0,
      theme: json['theme'] as String? ?? 'Enlightened',
      defaultView: json['default_view'] as String? ?? 'form',
      dateOrder: switch (json['date_order']) {
        final String o when o == 'dmy' || o == 'mdy' || o == 'iso' => o,
        _ => null,
      },
      parts: rawParts.map((p) => LayoutPartModel.fromJson(p as Map<String, dynamic>)).toList(),
      objects: rawObjs.map((o) => LayoutObjectModel.fromJson(o as Map<String, dynamic>)).toList(),
      backgroundColor: json['background_color'] as String?,
      backgroundImage: json['background_image'] is Map
          ? LayoutMediaModel.fromJson(Map<String, dynamic>.from(json['background_image'] as Map))
          : null,
      onLayoutEnter: json['on_layout_enter'] is Map
          ? ButtonActionModel.fromJson(Map<String, dynamic>.from(json['on_layout_enter'] as Map))
          : null,
      onLayoutExit: json['on_layout_exit'] is Map
          ? ButtonActionModel.fromJson(Map<String, dynamic>.from(json['on_layout_exit'] as Map))
          : null,
      scriptTriggers: [
        if (json['script_triggers'] is List)
          for (final t in json['script_triggers'] as List)
            if (t is Map) ButtonActionModel.fromJson(Map<String, dynamic>.from(t)),
      ],
      transition: json['transition'] as String? ?? 'none',
      labelStock: json['label_stock'] is Map
          ? Map<String, dynamic>.from(json['label_stock'] as Map)
          : null,
      extra: unknownKeys(json, _knownKeys),
    );
  }

  static const _knownKeys = {
    'id', 'name', 'table_occurrence', 'width', 'theme', 'default_view', 'date_order', 'parts', 'objects',
    'background_color', 'background_image', 'on_layout_enter', 'on_layout_exit', 'script_triggers',
    'transition', 'label_stock',
  };

  /// Every other key of the stored definition, kept as it was read.
  final Map<String, dynamic> extra;

  final String id;
  final String name;
  final String tableOccurrence;
  final double width;
  final String theme;
  final String defaultView;

  /// How a date typed into a field with no date format of its own is read,
  /// `dmy`, `mdy` or `iso`: the order the solution it was migrated from
  /// writes dates in. Null reads it in the device's order.
  final String? dateOrder;
  final List<LayoutPartModel> parts;
  final List<LayoutObjectModel> objects;

  /// Layout background (#RRGGBB); null = white.
  final String? backgroundColor;

  /// Picture drawn behind every object; its `fit` is `cover`, `contain`,
  /// `fill` or `tile`.
  final LayoutMediaModel? backgroundImage;

  /// Script triggers: Perform Script actions run in Browse mode when the
  /// layout is shown (OnLayoutEnter) or left for another layout (OnLayoutExit).
  final ButtonActionModel? onLayoutEnter;
  final ButtonActionModel? onLayoutExit;

  /// Every other trigger of the layout and of its objects (#26): the record
  /// and mode triggers of the layout and the triggers of its fields, which
  /// run when they say `enabled: true` ([runningTrigger]), and those of
  /// events File4Base does not run. A migrated trigger arrives here, off.
  final List<ButtonActionModel> scriptTriggers;

  /// The OnLayoutEnter trigger to run, unless it is switched off.
  ButtonActionModel? get activeOnLayoutEnter => onLayoutEnter?.enabled == true ? onLayoutEnter : null;

  /// The OnLayoutExit trigger to run, unless it is switched off.
  ButtonActionModel? get activeOnLayoutExit => onLayoutExit?.enabled == true ? onLayoutExit : null;

  /// The stored triggers set on the layout itself, not on an object.
  List<ButtonActionModel> get layoutLevelTriggers =>
      scriptTriggers.where((t) => t.objectId == null && t.sourceObject == null).toList();

  /// The stored triggers set on the object [objectId].
  List<ButtonActionModel> triggersOfObject(String objectId) =>
      scriptTriggers.where((t) => t.objectId == objectId).toList();

  /// The enabled trigger of the list for [event] on the layout, or on the
  /// object [objectId], to run in [mode] (`browse` or `find`), if any. A
  /// list entry runs only when it says `enabled: true`.
  ButtonActionModel? runningTrigger(String event, {String? objectId, String mode = 'browse'}) {
    final e = event.toLowerCase();
    for (final t in scriptTriggers) {
      if (t.extra['enabled'] != true || t.event.toLowerCase() != e || t.objectId != objectId) continue;
      if (objectId == null && t.sourceObject != null) continue;
      if (!t.isPerformScript || !t.runsInMode(mode)) continue;
      if (mode == 'find' && !_findModeEvents.contains(e)) continue;
      return t;
    }
    return null;
  }

  static const _findModeEvents = {'onobjectenter', 'onobjectexit', 'onobjectmodify', 'onmodeenter', 'onmodeexit'};
  static const _listEvents = {'onrecordload', 'onrecordcommit', 'onrecordrevert', 'onmodeenter', 'onmodeexit'};
  static const _objectEvents = {'onobjectenter', 'onobjectexit', 'onobjectmodify', 'onobjectvalidate', 'onobjectsave'};

  /// Why the stored [trigger] cannot be switched on here, or null when it
  /// can: File4Base runs OnLayoutEnter, OnLayoutExit and the record and mode
  /// events set on the layout, and the OnObject… events of a field object
  /// (#26), of a script that exists, one per event of the layout or object.
  String? whyTriggerCannotRun(ButtonActionModel trigger, {Set<String>? scriptIds}) {
    final event = trigger.event.toLowerCase();
    final onObject = trigger.objectId != null || trigger.sourceObject != null;
    final slot = onObject ? null : _slotOf(trigger.event);
    final label = trigger.event.isEmpty ? 'this event' : trigger.event;
    if (onObject) {
      if (!_objectEvents.contains(event)) return 'File4Base does not run $label triggers set on layout objects yet.';
      final object = trigger.objectId == null ? null : objects.where((o) => o.id == trigger.objectId).firstOrNull;
      if (object == null) return 'The object it was set on is not on this layout.';
      if (object.type != 'field') return 'File4Base runs object triggers on fields; this one is set on a ${object.type}.';
    } else if (slot == null && !_listEvents.contains(event)) {
      return 'File4Base does not run $label triggers yet.';
    }
    if (trigger.scriptId == null && (trigger.scriptName ?? '').isEmpty) return 'The trigger runs no script.';
    final otherFile = trigger.extra['file_reference'] as String?;
    if (otherFile != null && otherFile.isNotEmpty) {
      return 'The script "${trigger.scriptName ?? ''}" is in another file ($otherFile).';
    }
    if (scriptIds != null && (trigger.scriptId == null || !scriptIds.contains(trigger.scriptId))) {
      return 'The script "${trigger.scriptName ?? trigger.scriptId}" is not in this solution.';
    }
    if (trigger.parameterProblem != null) return 'The script parameter ${trigger.parameterProblem}.';
    final modes = trigger.modes;
    if (modes != null && !modes.contains('browse')) {
      if (modes.isEmpty) return 'FileMaker runs this trigger in no mode.';
      if (!_findModeEvents.contains(event)) return 'FileMaker runs this trigger in Find mode only.';
    }
    if (slot != null) {
      final current = slot == 'on_layout_enter' ? onLayoutEnter : onLayoutExit;
      if (current != null) return 'The layout already runs "${current.scriptName ?? ''}" on ${trigger.event}.';
      return null;
    }
    final other = scriptTriggers
        .where((t) =>
            t.triggerId != trigger.triggerId &&
            t.extra['enabled'] == true &&
            t.objectId == trigger.objectId &&
            t.event.toLowerCase() == event)
        .firstOrNull;
    if (other != null) {
      return '${onObject ? 'The object' : 'The layout'} already runs "${other.scriptName ?? ''}" on ${trigger.event}.';
    }
    return null;
  }

  static String? _slotOf(String event) => switch (event.toLowerCase()) {
        'onlayoutenter' => 'on_layout_enter',
        'onlayoutexit' => 'on_layout_exit',
        _ => null,
      };

  /// This layout with the stored trigger [triggerId] switched on: an
  /// OnLayoutEnter / OnLayoutExit trigger of the layout moves into its slot,
  /// any other is switched where it is. Call it only when
  /// [whyTriggerCannotRun] says nothing.
  LayoutDefinitionModel enableStoredTrigger(String triggerId) {
    final trigger = scriptTriggers.where((t) => t.triggerId == triggerId).firstOrNull;
    if (trigger == null) return this;
    final on = trigger.withEnabled(on: true);
    final rest = scriptTriggers.where((t) => t.triggerId != triggerId).toList();
    final slot = trigger.objectId == null && trigger.sourceObject == null ? _slotOf(trigger.event) : null;
    return switch (slot) {
      'on_layout_enter' => copyWith(onLayoutEnter: on, scriptTriggers: rest),
      'on_layout_exit' => copyWith(onLayoutExit: on, scriptTriggers: rest),
      _ => copyWith(scriptTriggers: [
          for (final t in scriptTriggers) t.triggerId == triggerId ? on : t,
        ]),
    };
  }

  /// This layout with its OnLayoutEnter (or OnLayoutExit) trigger switched
  /// off: it is kept in [scriptTriggers], where nothing runs it.
  LayoutDefinitionModel disableSlotTrigger({required bool enter}) {
    final current = enter ? onLayoutEnter : onLayoutExit;
    if (current == null) return this;
    final off = current.withEnabled(on: false, event: enter ? 'OnLayoutEnter' : 'OnLayoutExit');
    final kept = off.triggerId != null
        ? off
        : ButtonActionModel.fromJson({...off.toJson(), 'id': 'trigger_${DateTime.now().microsecondsSinceEpoch}'});
    return enter
        ? copyWith(clearOnLayoutEnter: true, scriptTriggers: [...scriptTriggers, kept])
        : copyWith(clearOnLayoutExit: true, scriptTriggers: [...scriptTriggers, kept]);
  }

  /// This layout with a stored trigger switched off.
  LayoutDefinitionModel disableStoredTrigger(String triggerId) => copyWith(scriptTriggers: [
        for (final t in scriptTriggers) t.triggerId == triggerId ? t.withEnabled(on: false) : t,
      ]);

  /// Effect played when the layout is shown, a key of [kLayoutTransitions].
  final String transition;

  /// For a labels layout, the sheet its labels are cut from: how big one is
  /// and how many sit across and down the page (#33). Null for every other
  /// kind of layout.
  final Map<String, dynamic>? labelStock;

  /// True when this layout is a sheet of labels rather than something browsed.
  bool get isLabels => labelStock != null;

  /// Total height of the layout: the sum of its parts (the footer ends it).
  double get height => parts.fold<double>(0.0, (acc, p) => acc + p.height);

  // ─── Report structure (#32) ──────────────────────────────────────────────

  /// Where the body sits among the parts. A layout without one reports -1,
  /// and nothing above or below it counts as leading or trailing.
  int get bodyIndex => parts.indexWhere((p) => p.isBody);

  /// The y coordinate the given part starts at, which is what places the
  /// objects drawn inside it.
  double partTop(String partId) {
    double top = 0;
    for (final part in parts) {
      if (part.id == partId) return top;
      top += part.height;
    }
    return top;
  }

  /// The part an object is drawn in, decided by where its top edge falls, the
  /// way the designer's bands read.
  LayoutPartModel? partAt(double y) {
    double top = 0;
    for (final part in parts) {
      if (y < top + part.height) return part;
      top += part.height;
    }
    return parts.isEmpty ? null : parts.last;
  }

  /// The objects drawn inside one part, in layout coordinates.
  List<LayoutObjectModel> objectsIn(LayoutPartModel part) {
    final top = partTop(part.id);
    final bottom = top + part.height;
    return objects.where((o) => o.y >= top && o.y < bottom).toList();
  }

  /// The sub-summary parts above the body, outermost first: the ones printed
  /// before the records of a group.
  List<LayoutPartModel> get leadingSubSummaries {
    final body = bodyIndex;
    if (body < 0) return const [];
    return parts.sublist(0, body).where((p) => p.isSubSummary).toList();
  }

  /// The sub-summary parts below the body, innermost first: the ones printed
  /// after the records of a group.
  List<LayoutPartModel> get trailingSubSummaries {
    final body = bodyIndex;
    if (body < 0) return const [];
    return parts.sublist(body + 1).where((p) => p.isSubSummary).toList();
  }

  LayoutPartModel? get leadingGrandSummary =>
      parts.where((p) => p.type == LayoutPartType.leadingGrandSummary).firstOrNull;

  LayoutPartModel? get trailingGrandSummary =>
      parts.where((p) => p.type == LayoutPartType.trailingGrandSummary).firstOrNull;

  /// True when this layout is a report: it groups or totals rather than just
  /// listing records.
  bool get isReport => parts.any((p) => p.isSummaryPart);

  /// The break fields this report groups by, outermost first.
  ///
  /// A leading sub-summary groups from the outside in, reading down the parts;
  /// a trailing one groups from the inside out, reading up. A field used by
  /// both appears once.
  List<String> get breakFields {
    final fields = <String>[];
    void add(String? field) {
      if (field == null || field.isEmpty || fields.contains(field)) return;
      fields.add(field);
    }

    for (final part in leadingSubSummaries) {
      add(part.breakField);
    }
    for (final part in trailingSubSummaries.reversed) {
      add(part.breakField);
    }
    return fields;
  }

  /// The sort order the found set must be in for this report to read
  /// correctly: by every break field, outermost first.
  ///
  /// A report over records sorted any other way interleaves groups, so the
  /// renderer checks this rather than printing nonsense.
  List<String> get requiredSortOrder => breakFields;

  Map<String, dynamic> toJson() => {
        ...extra,
        'id': id,
        'name': name,
        'table_occurrence': tableOccurrence,
        'width': width,
        'theme': theme,
        'default_view': defaultView,
        if (dateOrder != null) 'date_order': dateOrder,
        'parts': parts.map((p) => p.toJson()).toList(),
        'objects': objects.map((o) => o.toJson()).toList(),
        if (backgroundColor != null) 'background_color': backgroundColor,
        if (backgroundImage != null) 'background_image': backgroundImage!.toJson(),
        if (onLayoutEnter != null) 'on_layout_enter': onLayoutEnter!.toJson(),
        if (onLayoutExit != null) 'on_layout_exit': onLayoutExit!.toJson(),
        if (scriptTriggers.isNotEmpty) 'script_triggers': [for (final t in scriptTriggers) t.toJson()],
        if (transition != 'none') 'transition': transition,
        if (labelStock != null) 'label_stock': labelStock,
      };

  LayoutDefinitionModel copyWith({
    String? id,
    String? name,
    String? tableOccurrence,
    double? width,
    String? theme,
    String? defaultView,
    List<LayoutPartModel>? parts,
    List<LayoutObjectModel>? objects,
    String? backgroundColor,
    bool clearBackgroundColor = false,
    LayoutMediaModel? backgroundImage,
    bool clearBackgroundImage = false,
    ButtonActionModel? onLayoutEnter,
    bool clearOnLayoutEnter = false,
    ButtonActionModel? onLayoutExit,
    bool clearOnLayoutExit = false,
    List<ButtonActionModel>? scriptTriggers,
    String? transition,
    Map<String, dynamic>? labelStock,
    bool clearLabelStock = false,
  }) {
    return LayoutDefinitionModel(
      id: id ?? this.id,
      name: name ?? this.name,
      tableOccurrence: tableOccurrence ?? this.tableOccurrence,
      width: width ?? this.width,
      theme: theme ?? this.theme,
      defaultView: defaultView ?? this.defaultView,
      dateOrder: dateOrder,
      parts: parts ?? this.parts,
      objects: objects ?? this.objects,
      backgroundColor: clearBackgroundColor ? null : (backgroundColor ?? this.backgroundColor),
      backgroundImage: clearBackgroundImage ? null : (backgroundImage ?? this.backgroundImage),
      onLayoutEnter: clearOnLayoutEnter ? null : (onLayoutEnter ?? this.onLayoutEnter),
      onLayoutExit: clearOnLayoutExit ? null : (onLayoutExit ?? this.onLayoutExit),
      scriptTriggers: scriptTriggers ?? this.scriptTriggers,
      transition: transition ?? this.transition,
      labelStock: clearLabelStock ? null : (labelStock ?? this.labelStock),
      extra: extra,
    );
  }
}
