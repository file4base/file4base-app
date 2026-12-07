import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:file4base_client/core/api/api_client.dart';
import 'package:file4base_client/core/models/page_setup_model.dart';
import 'package:file4base_client/core/services/solution_storage.dart';
import 'package:file4base_client/core/widgets/file4base_status_sidebar.dart' show LayoutTool;
import 'package:file4base_client/features/data_browser/related_records.dart';
import 'package:file4base_client/features/layout_engine/button_setup_dialog.dart';
import 'package:file4base_client/features/layout_engine/chart_view.dart';
import 'package:file4base_client/features/layout_engine/layout_action_runner.dart';
import 'package:file4base_client/features/layout_engine/layout_object_visuals.dart';
import 'package:file4base_client/features/layout_engine/models/chart_definition.dart';
import 'package:file4base_client/features/layout_engine/models/layout_definition.dart';
import 'package:file4base_client/features/layout_engine/script_trigger_runtime.dart';
import 'package:file4base_client/features/layout_engine/view_format_tools.dart';
import 'package:file4base_client/features/script_workspace/calculation_builder_dialog.dart';
import 'package:flutter/gestures.dart' show DragStartBehavior, kDoubleTapTimeout;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

enum _ResizeHandle {
  topLeft,
  topCenter,
  topRight,
  middleRight,
  bottomRight,
  bottomCenter,
  bottomLeft,
  middleLeft,
}

enum _LayoutSaveStatus { idle, dirty, saving, saved, error }

/// The definition of [layout] as Layout mode saves it. A layout that had
/// stored script triggers and has none left says so with an empty list: a
/// definition without the list keeps the stored triggers (#26).
Map<String, dynamic> layoutDefinitionJson(LayoutDefinitionModel layout, {required bool hadStoredTriggers}) {
  final json = layout.toJson();
  if (layout.scriptTriggers.isEmpty && hadStoredTriggers) json['script_triggers'] = <Object?>[];
  return json;
}

class LayoutDesignerWidget extends StatefulWidget {

  const LayoutDesignerWidget({
    required this.table, required this.apiClient, required this.initialLayout, required this.onSaved, super.key,
    this.tables = const [],
    this.layouts = const [],
    this.onLayoutSelected,
    this.onNewLayout,
    this.onManageLayouts,
    this.onRenameLayout,
    this.onExitLayout,
    this.onManageDatabase,
    this.onManageSecurity,
    this.onManageScripts,
    this.onReviewScriptTriggers,
    this.onScriptTriggersChanged,
    this.canSwitchScriptTriggers = false,
    this.onManageThemes,
    this.onAutoSaveDirty,
    this.onLayoutChanged,
    this.activeTool = LayoutTool.pointer,
    this.onToolChanged,
    this.showPageMargins = false,
    this.showTextRuler = false,
    this.pageSetup = const PageSetupModel(),
    this.onSelectionChanged,
    this.externalOccurrence,
  });
  final TableModel table;
  final List<TableModel> tables;
  final ApiClient apiClient;
  final LayoutDefinitionModel initialLayout;
  final List<LayoutModel> layouts;
  final ValueChanged<LayoutModel>? onLayoutSelected;
  final VoidCallback? onNewLayout;
  final VoidCallback? onManageLayouts;
  final VoidCallback? onRenameLayout;
  final VoidCallback? onExitLayout;
  final VoidCallback? onManageDatabase;
  final VoidCallback? onManageSecurity;
  /// Opens the Script Workspace; completes when it is closed, so the
  /// designer can reload the scripts available to buttons.
  final Future<void> Function()? onManageScripts;

  /// Opens File > Manage > Script Triggers on this layout's triggers (#26).
  final ValueChanged<String>? onReviewScriptTriggers;

  /// Called with the layout's id once one of its triggers was switched.
  final ValueChanged<String>? onScriptTriggersChanged;

  /// Switching a trigger on or off is an owner's or an administrator's, and
  /// goes through the trigger review, as File > Manage > Script Triggers
  /// does: the layout is never saved with a trigger switched on (#26).
  final bool canSwitchScriptTriggers;
  final VoidCallback? onManageThemes;
  final VoidCallback onSaved;
  final VoidCallback? onAutoSaveDirty;
  final ValueChanged<LayoutDefinitionModel>? onLayoutChanged;
  final LayoutTool activeTool;
  final bool showPageMargins;
  final bool showTextRuler;
  final PageSetupModel pageSetup;
  final VoidCallback? onSelectionChanged;

  /// The occurrence of another solution's table the layout is based on
  /// (#107), when it is: [table] is then that table, read in its solution.
  /// Its fields are placed and bound as any other, by name; they are
  /// defined in that solution, so none can be added here, and its
  /// relationships are not followed from this layout yet.
  final TableOccurrenceModel? externalOccurrence;

  /// Reports tool changes made inside the designer (toolbar picks, the
  /// automatic return to the pointer after placing an object) so other tool
  /// palettes can follow.
  final ValueChanged<LayoutTool>? onToolChanged;

  /// Largest file accepted by Insert > Picture / PDF / Audio-Video / File.
  /// Media is stored inline in the layout definition.
  static const int maxMediaBytes = 2 * 1024 * 1024;

  @override
  State<LayoutDesignerWidget> createState() => LayoutDesignerWidgetState();
}

class LayoutDesignerWidgetState extends State<LayoutDesignerWidget> {
  /// The panel shown of each tab or slide control, by control id.
  final Map<String, int> _designerPanels = {};

  /// Extra hit-testable margin around each object for its resize handles.
  static const double _handlePad = 8.0;

  late LayoutDefinitionModel _layout;
  late LayoutTool _activeTool;
  late TableModel _currentTable;
  String? _primarySelectedId;
  // Ids of every selected object while more than one is selected (Shift-click
  // or marquee). Empty for a single selection.
  Set<String> _multiIds = {};
  String? get _selectedObjectId => _primarySelectedId;
  set _selectedObjectId(String? id) {
    _primarySelectedId = id;
    _multiIds = {};
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) widget.onSelectionChanged?.call();
    });
  }

  /// Every selected object id (the single selection or the multi-selection).
  Set<String> get _selectedIds =>
      _multiIds.isNotEmpty ? _multiIds : {?_primarySelectedId};

  bool get _isShiftHeld => HardwareKeyboard.instance.isShiftPressed;

  void _setSelection(Set<String> ids) {
    setState(() {
      if (ids.length > 1) {
        _primarySelectedId = ids.last;
        _multiIds = ids;
      } else {
        _selectedObjectId = ids.isEmpty ? null : ids.first;
      }
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) widget.onSelectionChanged?.call();
    });
  }

  /// Current style of the selected object, or default style when nothing is selected.
  LayoutObjectStyle get activeStyle =>
      _selectedObject?.style ?? const LayoutObjectStyle();

  /// Short label describing the currently selected target for the Formatting Bar.
  String? get activeTargetLabel {
    final ids = _selectedIds;
    if (ids.length > 1) return '${ids.length} objects';
    final sel = _selectedObject;
    if (sel == null) return null;
    if (sel.type == 'field') {
      return '::${sel.fieldBinding?.qualifiedName ?? 'field'}';
    }
    return sel.text.isNotEmpty ? sel.text : sel.type;
  }

  /// Applies [newStyle] to every selected object in the designer.
  void applyStyle(LayoutObjectStyle newStyle) {
    final ids = _selectedIds;
    if (ids.isEmpty) return;
    _pushUndoState();
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects
            .map((o) => ids.contains(o.id) ? o.copyWith(style: newStyle) : o)
            .toList(),
      );
    });
    _markLayoutDirty();
    widget.onSelectionChanged?.call();
  }

  /// Aligns the selected objects (`left`, `center`, `right`, `top`, `middle`, `bottom`).
  void alignSelectedObjects(String alignment) {
    final ids = _selectedIds;
    if (ids.isEmpty) return;
    if (ids.length == 1) {
      _alignSelected(alignment);
      return;
    }
    final selected = _layout.objects.where((o) => ids.contains(o.id)).toList();
    if (selected.isEmpty) return;
    _pushUndoState();
    final minX = selected.map((o) => o.x).reduce(math.min);
    final maxRight = selected.map((o) => o.x + o.width).reduce(math.max);
    final centerX = (minX + maxRight) / 2;
    final minY = selected.map((o) => o.y).reduce(math.min);
    final maxBottom = selected.map((o) => o.y + o.height).reduce(math.max);
    final centerY = (minY + maxBottom) / 2;

    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) {
          if (!ids.contains(o.id) || o.isLocked) return o;
          return switch (alignment) {
            'left' => o.copyWith(x: minX),
            'center' => o.copyWith(x: _snap(centerX - o.width / 2)),
            'right' => o.copyWith(x: _snap(maxRight - o.width)),
            'top' => o.copyWith(y: minY),
            'middle' => o.copyWith(y: _snap(centerY - o.height / 2)),
            'bottom' => o.copyWith(y: _snap(maxBottom - o.height)),
            _ => o,
          };
        }).toList(),
      );
    });
    _markLayoutDirty();
  }

  /// Distributes selected objects evenly (`horizontal` or `vertical`).
  void distributeSelectedObjects(String axis) {
    final ids = _selectedIds;
    final selected = _layout.objects
        .where((o) => ids.contains(o.id) && !o.isLocked)
        .toList();
    if (selected.length < 3) return;
    _pushUndoState();
    final updatedPositions = <String, Offset>{};
    if (axis == 'horizontal') {
      selected.sort((a, b) => a.x.compareTo(b.x));
      final firstX = selected.first.x;
      final lastX = selected.last.x;
      final step = (lastX - firstX) / (selected.length - 1);
      for (var i = 0; i < selected.length; i++) {
        updatedPositions[selected[i].id] =
            Offset(_snap(firstX + step * i), selected[i].y);
      }
    } else {
      selected.sort((a, b) => a.y.compareTo(b.y));
      final firstY = selected.first.y;
      final lastY = selected.last.y;
      final step = (lastY - firstY) / (selected.length - 1);
      for (var i = 0; i < selected.length; i++) {
        updatedPositions[selected[i].id] =
            Offset(selected[i].x, _snap(firstY + step * i));
      }
    }
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) {
          final pos = updatedPositions[o.id];
          return pos == null ? o : o.copyWith(x: pos.dx, y: pos.dy);
        }).toList(),
      );
    });
    _markLayoutDirty();
  }

  /// Resizes selected objects to match the smallest or largest dimension (`smallest_width`, `largest_width`, `smallest_height`, `largest_height`).
  void resizeSelectedObjects(String mode) {
    final ids = _selectedIds;
    final selected = _layout.objects
        .where((o) => ids.contains(o.id) && !o.isLocked)
        .toList();
    if (selected.length < 2) return;
    _pushUndoState();
    final minW = selected.map((o) => o.width).reduce(math.min);
    final maxW = selected.map((o) => o.width).reduce(math.max);
    final minH = selected.map((o) => o.height).reduce(math.min);
    final maxH = selected.map((o) => o.height).reduce(math.max);

    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) {
          if (!ids.contains(o.id) || o.isLocked) return o;
          return switch (mode) {
            'smallest_width' => o.copyWith(width: minW),
            'largest_width' => o.copyWith(width: maxW),
            'smallest_height' => o.copyWith(height: minH),
            'largest_height' => o.copyWith(height: maxH),
            _ => o,
          };
        }).toList(),
      );
    });
    _markLayoutDirty();
  }

  void _toggleInSelection(String id) {
    final ids = {..._selectedIds};
    if (!ids.remove(id)) ids.add(id);
    _setSelection(ids);
  }

  // Marquee (rubber band) selection on the empty canvas
  Offset? _marqueeStart;
  Rect? _marqueeRect;
  Set<String> _marqueeBase = {};
  bool _snapToGrid = true;
  final bool _showGrid = true;
  bool _isSaving = false;
  bool _isPersisted = false;

  // Panes toggle
  bool _showLeftPane = true;
  bool _showRightPane = true;
  int _leftPaneTab = 0; // 0 = Fields, 1 = Objects
  int _inspectorTab = 0; // 0 = Position, 1 = Styles, 2 = Data, 3 = Text

  // Left Pane filters & preferences
  String _fieldSearchQuery = '';
  String _objectSearchQuery = '';
  bool _sortFieldsAsc = false;
  String _dragPlacement = 'horizontal'; // 'horizontal' or 'vertical'
  bool _dragIncludeLabel = true;
  String _dragControlStyle = 'edit_box';
  bool _dragPreferencesExpanded = false;

  // Part resizing state
  /// The part being dragged taller or shorter, by id (#32).
  String? _resizingPartId;
  double _partResizeStartY = 0;
  double _partResizeStartHeight = 0;
  double _partResizeCurrentHeight = 0;

  // Object 8-handle resizing state
  _ResizeHandle? _activeResizeHandle;
  Offset _objResizeStart = Offset.zero;
  Rect? _objResizeStartBounds;

  // Dragging objects on canvas
  final Map<String, Offset> _dragStart = {};
  final Map<String, Offset> _objStartPos = {};

  // Undo / Redo stacks
  final List<LayoutDefinitionModel> _undoStack = [];
  final List<LayoutDefinitionModel> _redoStack = [];

  // Auto-save debounce
  Timer? _autoSaveTimer;
  _LayoutSaveStatus _autoSaveStatus = _LayoutSaveStatus.idle;
  static const _autoSaveDelay = Duration(milliseconds: 1500);

  // Global key for canvas drag target
  final GlobalKey _canvasKey = GlobalKey();

  // Keyboard shortcuts (Delete, Cmd+D, Cmd+Z, arrows) only apply while the
  // canvas has focus, never while typing in a text field.
  final FocusNode _canvasFocus = FocusNode(debugLabel: 'layout-canvas');

  // Drag-to-draw for the line and shape tools
  Offset? _drawStart;
  Rect? _drawRect;

  // In-place text editing on the canvas (double click)
  String? _editingTextObjectId;
  final TextEditingController _inlineTextCtrl = TextEditingController();
  final FocusNode _inlineTextFocus = FocusNode(debugLabel: 'layout-inline-text');
  String? _lastTapObjectId;
  DateTime _lastTapTime = DateTime.fromMillisecondsSinceEpoch(0);

  // Set Tab Order mode: objects clicked so far, in order
  final List<String> _tabSequence = [];


  // Line width for new drawings (status sidebar stroke control)
  double _defaultStrokeWidth = 1.0;

  bool get _isTabOrderMode => _activeTool == LayoutTool.tabOrder;

  static bool _isDrawingTool(LayoutTool t) =>
      t == LayoutTool.line || t == LayoutTool.rectangle || t == LayoutTool.roundedRect || t == LayoutTool.oval;

  @override
  void initState() {
    super.initState();
    _layout = _ensureStandardParts(widget.initialLayout);
    _activeTool = widget.activeTool;
    _currentTable = widget.table;
    _isPersisted = !_layout.id.startsWith('layout_');
    unawaited(_loadValueLists());
    unawaited(_loadRelationshipGraph());
  }

  /// The database's value lists, so a field object can be bound to one (#31).
  List<ValueListModel> _valueLists = const [];

  // ─── Relationships (#36) ───────────────────────────────────────────────────

  List<RelationshipModel> _relationships = const [];
  Map<String, TableOccurrenceModel> _occurrences = const {};

  Future<void> _loadRelationshipGraph() async {
    try {
      final results = await Future.wait([
        widget.apiClient.listRelationships(),
        widget.apiClient.listOccurrences(),
      ]);
      if (!mounted) return;
      setState(() {
        _relationships = results[0] as List<RelationshipModel>;
        _occurrences = {
          for (final o in results[1] as List<TableOccurrenceModel>) o.id: o,
        };
      });
    } catch (_) {
      // Designing a layout does not depend on them; the pickers say there are
      // no relationships.
    }
  }

  Map<String, TableModel> get _tablesById => {
        for (final t in widget.tables) t.id: t,
        widget.table.id: widget.table,
      };

  /// The table of the last occurrence of a field's [path], or null when it
  /// is not in the graph or is another solution's.
  TableModel? _endOfPathTable(List<String> path) {
    if (path.isEmpty) return null;
    final last = path.last.toLowerCase();
    final occurrence =
        _occurrences.values.where((o) => o.id == path.last || o.name.toLowerCase() == last).firstOrNull;
    if (occurrence == null || occurrence.isExternal) return null;
    return _tablesById[occurrence.baseTableId];
  }

  /// The occurrence a field of the record in hand names: the layout's own.
  String get _ownOccurrence => widget.externalOccurrence?.name ?? _currentTable.name;

  /// Why no field can be added to the layout's table here, or null.
  String? get _externalFieldsNotice {
    final external = widget.externalOccurrence?.external;
    if (external == null) return null;
    return 'The fields of ${external.table} are defined in ${external.database}, through the file reference '
        '"${external.fileReference}". Add a field there, then reopen this layout.';
  }

  /// The occurrences this layout can show through one relationship. A
  /// layout on another solution's table follows none yet: that table's
  /// name says nothing about this solution's occurrences.
  List<RelatedTarget> get _relatedTargets => widget.externalOccurrence != null ? const [] : reachableTargets(
        fromTable: _currentTable.name,
        relationships: _relationships,
        occurrencesById: _occurrences,
        tablesById: _tablesById,
      );

  /// What a portal may show (#194): the occurrences one relationship away, and
  /// those several away along the path a portal follows.
  List<RelatedTarget> get _portalTargets => [
        ..._relatedTargets,
        if (widget.externalOccurrence == null)
          ...reachablePaths(
            fromOccurrence: _layout.tableOccurrence,
            relationships: _relationships,
            occurrencesById: _occurrences,
            tablesById: _tablesById,
          ),
      ];

  /// The occurrence a related binding names, or null when it is not a related
  /// binding or the relationship it followed is gone. A relationship joining
  /// an occurrence to itself is read at the end [side] names, the right one
  /// by default.
  RelatedTarget? _targetOf(String? relationshipId, String? occurrence, {String? side}) {
    if (relationshipId == null || relationshipId.isEmpty) return null;
    for (final t in _relatedTargets) {
      if (t.relationship.id != relationshipId) continue;
      if (t.requestSide != null && t.side != (side ?? RelationshipSide.right)) continue;
      if (occurrence == null || occurrence.isEmpty) return t;
      if (occurrence == t.occurrence.id || occurrence == t.occurrence.name) return t;
    }
    return null;
  }

  Future<void> _loadValueLists() async {
    try {
      final lists = await widget.apiClient.listValueLists();
      if (mounted) setState(() => _valueLists = lists);
    } catch (_) {
      // Designing a layout does not depend on them; the picker says there
      // are none.
    }
  }

  @override
  void didUpdateWidget(covariant LayoutDesignerWidget old) {
    super.didUpdateWidget(old);
    if (old.initialLayout.id != widget.initialLayout.id ||
        old.initialLayout.name != widget.initialLayout.name) {
      _layout = _ensureStandardParts(widget.initialLayout);
      _selectedObjectId = null;
      _isPersisted = !_layout.id.startsWith('layout_');
      _undoStack.clear();
      _redoStack.clear();
    }
    if (old.activeTool != widget.activeTool && widget.activeTool != _activeTool) {
      _commitInlineEdit();
      _activeTool = widget.activeTool;
      if (_isTabOrderMode) _startTabOrderMode();
    }
    if (old.table.id != widget.table.id) {
      _currentTable = widget.table;
    }
  }

  @override
  void dispose() {
    _canvasFocus.dispose();
    _inlineTextCtrl.dispose();
    _inlineTextFocus.dispose();
    _autoSaveTimer?.cancel();
    if (_autoSaveStatus == _LayoutSaveStatus.dirty) {
      widget.onLayoutChanged?.call(_layout);
      if (_isPersisted) {
        unawaited(widget.apiClient.updateLayout(_layout.id, _layout.name, _layoutJson()).then((_) {}, onError: (_) {}));
      }
    }
    super.dispose();
  }

  LayoutDefinitionModel _ensureStandardParts(LayoutDefinitionModel def) {
    // A sheet of labels is nothing but labels: it has a body and no header or
    // footer, and giving it one would put a band on every label (#33).
    if (def.isLabels && def.parts.any((p) => p.isBody)) return def;

    var parts = List<LayoutPartModel>.from(def.parts);
    if (parts.isEmpty) {
      parts = [
        const LayoutPartModel(id: 'header_part', type: 'header', height: 60.0),
        const LayoutPartModel(id: 'body_part', type: 'body', height: 400.0),
        const LayoutPartModel(id: 'footer_part', type: 'footer', height: 40.0),
      ];
      return def.copyWith(parts: parts);
    }
    final hasHeader = parts.any((p) => p.type == 'header');
    final hasBody = parts.any((p) => p.type == 'body');
    final hasFooter = parts.any((p) => p.type == 'footer');

    if (!hasHeader) {
      parts.insert(0, const LayoutPartModel(id: 'header_part', type: 'header', height: 60.0));
    }
    if (!hasBody) {
      parts.insert(1, const LayoutPartModel(id: 'body_part', type: 'body', height: 400.0));
    }
    if (!hasFooter) {
      parts.add(const LayoutPartModel(id: 'footer_part', type: 'footer', height: 40.0));
    }
    return def.copyWith(parts: parts);
  }

  LayoutPartModel get _headerPart =>
      _layout.parts.firstWhere((p) => p.type == 'header', orElse: () => const LayoutPartModel(id: 'h', type: 'header', height: 60));
  LayoutPartModel get _bodyPart =>
      _layout.parts.firstWhere((p) => p.type == 'body', orElse: () => const LayoutPartModel(id: 'b', type: 'body', height: 400));

  /// The canvas ends at the bottom of the last part, or lower when an object
  /// sits below it (so that object stays reachable).
  double get _canvasHeight {
    final partsHeight = _layout.parts.fold<double>(0.0, (acc, p) => acc + p.height);
    final lowest = _layout.objects.fold<double>(0.0, (m, o) => math.max(m, o.y + o.height));
    return math.max(partsHeight, lowest);
  }

  // ─── Parts (#32) ───────────────────────────────────────────────────────────

  /// A part is addressed by its id, not by its type: a report has more than
  /// one sub-summary, so a type no longer identifies one.
  LayoutPartModel? _partById(String id) =>
      _layout.parts.where((p) => p.id == id).firstOrNull;

  /// Where a part starts down the canvas.
  double _partTop(String id) => _layout.partTop(id);

  /// How tall a part may be.
  double _clampPartHeight(String type, double height) => switch (type) {
        LayoutPartType.header => height.clamp(20.0, 800.0),
        LayoutPartType.footer => height.clamp(20.0, 600.0),
        LayoutPartType.body => height.clamp(40.0, 3000.0),
        _ => height.clamp(16.0, 600.0),
      };

  /// Adds a part, pushing the objects below it down so each one stays in the
  /// band it was drawn in.
  void _insertPart(String type, {String? breakField}) {
    _pushUndoState();
    const newHeight = 40.0;
    final parts = List<LayoutPartModel>.from(_layout.parts);
    final at = _insertionIndexFor(type, parts);
    final top = parts.take(at).fold<double>(0.0, (acc, p) => acc + p.height);

    parts.insert(
      at,
      LayoutPartModel(
        id: 'part_${DateTime.now().microsecondsSinceEpoch}',
        type: type,
        height: newHeight,
        breakField: breakField,
      ),
    );

    setState(() {
      _layout = _layout.copyWith(
        parts: parts,
        objects: [
          for (final o in _layout.objects)
            if (o.y >= top) o.copyWith(y: o.y + newHeight) else o,
        ],
      );
    });
    _markLayoutDirty();
  }

  /// Where a new part belongs, so the bands stay in the order a report reads:
  /// header, leading grand summary, leading sub-summaries, body, trailing
  /// sub-summaries, trailing grand summary, footer.
  int _insertionIndexFor(String type, List<LayoutPartModel> parts) {
    final body = parts.indexWhere((p) => p.isBody);
    switch (type) {
      case LayoutPartType.leadingGrandSummary:
        final header = parts.indexWhere((p) => p.type == LayoutPartType.header);
        return header < 0 ? 0 : header + 1;
      case LayoutPartType.trailingGrandSummary:
        final footer = parts.indexWhere((p) => p.type == LayoutPartType.footer);
        return footer < 0 ? parts.length : footer;
      case LayoutPartType.subSummary:
        // A new sub-summary goes just above the body, which is where a report
        // most often wants one; it can be dragged below afterwards.
        return body < 0 ? parts.length : body;
      default:
        return body < 0 ? parts.length : body;
    }
  }

  /// Removes a part, with the objects drawn in it, and pulls everything below
  /// it back up.
  void _deletePart(String id) {
    final part = _partById(id);
    if (part == null) return;
    // The three standard bands are what a layout is made of; only the summary
    // parts a report adds can be taken away again.
    if (!part.isSummaryPart) return;

    _pushUndoState();
    final top = _partTop(id);
    final bottom = top + part.height;

    setState(() {
      _layout = _layout.copyWith(
        parts: _layout.parts.where((p) => p.id != id).toList(),
        objects: [
          for (final o in _layout.objects)
            if (o.y < top)
              o
            else if (o.y >= bottom)
              o.copyWith(y: o.y - part.height),
        ],
      );
      if (_primarySelectedId != null && _partById(_primarySelectedId!) == null) {
        _selectedIds.removeWhere((objId) => _layout.objects.every((o) => o.id != objId));
      }
    });
    _markLayoutDirty();
  }

  /// Sets the total layout height by resizing the body part, which is the one
  /// that grows.
  void _setLayoutHeight(double total) {
    final others = _layout.parts
        .where((p) => !p.isBody)
        .fold<double>(0.0, (acc, p) => acc + p.height);
    _setPartHeight(_bodyPart.id, (total - others).clamp(40.0, 3000.0));
  }

  void _setPartHeight(String id, double height) {
    final part = _partById(id);
    if (part == null) return;
    final h = _clampPartHeight(part.type, height);
    _pushUndoState();
    setState(() {
      _layout = _layout.copyWith(
        parts: _layout.parts.map((p) => p.id == id ? p.copyWith(height: h) : p).toList(),
      );
    });
    _markLayoutDirty();
  }

  /// Whether the layout has had stored script triggers while open here:
  /// once the last is removed, the definition says so with an empty list,
  /// as one without the list keeps the stored triggers (#26).
  bool _hadStoredTriggers = false;

  Map<String, dynamic> _layoutJson() {
    if (_layout.scriptTriggers.isNotEmpty) _hadStoredTriggers = true;
    return layoutDefinitionJson(_layout, hadStoredTriggers: _hadStoredTriggers);
  }

  /// Applies a change to the layout's own properties (background, scripts...).
  void _editLayout(LayoutDefinitionModel Function(LayoutDefinitionModel current) change) {
    if (_layout.scriptTriggers.isNotEmpty) _hadStoredTriggers = true;
    _pushUndoState();
    setState(() => _layout = change(_layout));
    _markLayoutDirty();
  }

  Future<List<ScriptModel>>? _scriptsFuture;

  LayoutObjectModel? get _selectedObject {
    if (_selectedObjectId == null) return null;
    try {
      return _layout.objects.firstWhere((o) => o.id == _selectedObjectId);
    } catch (_) {
      return null;
    }
  }

  double _snap(double value) {
    if (!_snapToGrid) return value;
    return (value / 8.0).roundToDouble() * 8.0;
  }

  // Clipboard for layout objects across layouts within the session
  static List<LayoutObjectModel> _copiedObjects = const [];

  bool get isEditingInlineText => _editingTextObjectId != null;
  bool get hasSelection => _selectedIds.isNotEmpty;
  bool get canUndo => _undoStack.isNotEmpty;
  bool get canRedo => _redoStack.isNotEmpty;
  bool get canPasteObjects => _copiedObjects.isNotEmpty;

  void undo() => _undo();
  void redo() => _redo();

  void _pushUndoState() {
    _undoStack.add(_layout);
    if (_undoStack.length > 50) _undoStack.removeAt(0);
    _redoStack.clear();
  }

  void _undo() {
    if (_undoStack.isEmpty) return;
    _redoStack.add(_layout);
    final previous = _undoStack.removeLast();
    setState(() {
      _layout = previous;
      if (_selectedIds.any((id) => !_layout.objects.any((o) => o.id == id))) {
        _selectedObjectId = null;
      }
    });
    _markLayoutDirty();
  }

  void _redo() {
    if (_redoStack.isEmpty) return;
    _undoStack.add(_layout);
    final next = _redoStack.removeLast();
    setState(() {
      _layout = next;
    });
    _markLayoutDirty();
  }

  void _markLayoutDirty() {
    _autoSaveTimer?.cancel();
    widget.onLayoutChanged?.call(_layout);
    setState(() => _autoSaveStatus = _LayoutSaveStatus.dirty);
    _autoSaveTimer = Timer(_autoSaveDelay, _performAutoSave);
  }

  /// Selects the object [objectId] (from Manage Script Triggers), when the
  /// layout has it.
  void selectObject(String objectId) {
    if (!_layout.objects.any((o) => o.id == objectId)) return;
    setState(() {
      _selectedObjectId = objectId;
      _inspectorTab = 2;
    });
  }

  /// Takes the script triggers of [fresh], the same layout as read again
  /// after Manage Script Triggers switched some (#26), keeping every other
  /// edit made here.
  void adoptScriptTriggers(LayoutDefinitionModel fresh) {
    if (fresh.id != _layout.id) return;
    setState(() {
      _layout = _layout.copyWith(
        onLayoutEnter: fresh.onLayoutEnter,
        clearOnLayoutEnter: fresh.onLayoutEnter == null,
        onLayoutExit: fresh.onLayoutExit,
        clearOnLayoutExit: fresh.onLayoutExit == null,
        scriptTriggers: fresh.scriptTriggers,
      );
    });
  }

  Future<LayoutDefinitionModel> commitAndSave() async {
    _autoSaveTimer?.cancel();
    try {
      if (_isPersisted) {
        await widget.apiClient.updateLayout(
          _layout.id,
          _layout.name,
          _layoutJson(),
        );
      } else {
        final created = await widget.apiClient.createLayout(
          _layout.name,
          toId: widget.externalOccurrence?.id ?? _currentTable.id,
          definition: _layoutJson(),
        );
        _layout = _layout.copyWith(id: created.id);
        _isPersisted = true;
      }
      widget.onLayoutChanged?.call(_layout);
      widget.onSaved();
      widget.onAutoSaveDirty?.call();
      if (mounted) setState(() => _autoSaveStatus = _LayoutSaveStatus.saved);
    } catch (_) {
      widget.onLayoutChanged?.call(_layout);
    }
    return _layout;
  }

  Future<void> _performAutoSave() async {
    if (_isSaving) return;
    setState(() => _autoSaveStatus = _LayoutSaveStatus.saving);
    try {
      if (_isPersisted) {
        await widget.apiClient.updateLayout(
          _layout.id,
          _layout.name,
          _layoutJson(),
        );
      } else {
        final created = await widget.apiClient.createLayout(
          _layout.name,
          toId: widget.externalOccurrence?.id ?? _currentTable.id,
          definition: _layoutJson(),
        );
        _layout = _layout.copyWith(id: created.id);
        _isPersisted = true;
      }
      if (mounted) {
        setState(() => _autoSaveStatus = _LayoutSaveStatus.saved);
        widget.onLayoutChanged?.call(_layout);
        widget.onAutoSaveDirty?.call();
      }
    } catch (_) {
      if (mounted) setState(() => _autoSaveStatus = _LayoutSaveStatus.error);
    }
  }

  Future<void> saveLayoutExplicitly() async {
    setState(() => _isSaving = true);
    try {
      await commitAndSave();
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Layout "${_layout.name}" saved successfully!'),
            backgroundColor: Colors.green.shade700,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('Failed to save layout: $e'), backgroundColor: Colors.red),
        );
      }
    } finally {
      if (mounted) setState(() => _isSaving = false);
    }
  }

  Future<void> saveLayout() => saveLayoutExplicitly();

  // ─── Part Resizing Logic ───────────────────────────────────────────────────

  void _onPartResizeStart(String partId, DragStartDetails details) {
    final part = _partById(partId);
    if (part == null) return;
    _pushUndoState();
    setState(() {
      _resizingPartId = partId;
      _partResizeStartY = details.globalPosition.dy;
      _partResizeStartHeight = part.height;
      _partResizeCurrentHeight = part.height;
    });
  }

  void _onPartResizeUpdate(DragUpdateDetails details) {
    final id = _resizingPartId;
    if (id == null) return;
    final part = _partById(id);
    if (part == null) return;

    final delta = details.globalPosition.dy - _partResizeStartY;
    var newHeight = _clampPartHeight(part.type, _partResizeStartHeight + delta);
    if (_snapToGrid) {
      newHeight = (newHeight / 8.0).roundToDouble() * 8.0;
    }

    setState(() {
      _partResizeCurrentHeight = newHeight;
      _layout = _layout.copyWith(
        parts: _layout.parts.map((p) => p.id == id ? p.copyWith(height: newHeight) : p).toList(),
      );
    });
  }

  void _onPartResizeEnd(DragEndDetails details) {
    if (_resizingPartId == null) return;
    setState(() {
      _resizingPartId = null;
    });
    _markLayoutDirty();
  }

  /// Part Setup: how tall a band is, what a sub-summary groups by, and —
  /// for the parts a report adds — removing it again (#32).
  Future<void> _showPartSetupDialog(String partId) async {
    final part = _partById(partId);
    if (part == null) return;

    final heightCtrl = TextEditingController(text: part.height.round().toString());
    var breakField = part.breakField;
    final breakable = _currentTable.columns.where((c) => !c.isPrimaryKey).toList();

    final result = await showDialog<String>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDialogState) => AlertDialog(
          title: Row(
            children: [
              Icon(part.isSummaryPart ? Icons.summarize_outlined : Icons.table_rows,
                  color: const Color(0xFF1E88E5)),
              const SizedBox(width: 8),
              Expanded(child: Text('${_partLabel(part)} Setup')),
            ],
          ),
          content: SizedBox(
            width: 380,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                TextField(
                  key: const ValueKey('part-height'),
                  controller: heightCtrl,
                  keyboardType: TextInputType.number,
                  autofocus: !part.isSubSummary,
                  decoration: const InputDecoration(
                    labelText: 'Part height (pt)',
                    border: OutlineInputBorder(),
                    isDense: true,
                  ),
                ),
                if (part.isSubSummary) ...[
                  const SizedBox(height: 16),
                  const Text('When sorted by:',
                      style: TextStyle(fontSize: 12, fontWeight: FontWeight.bold)),
                  const SizedBox(height: 4),
                  DropdownButtonFormField<String>(
                    key: const ValueKey('part-break-field'),
                    initialValue: breakable.any((c) => c.name == breakField) ? breakField : null,
                    decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
                    hint: const Text('Choose a field', style: TextStyle(fontSize: 12)),
                    items: [
                      for (final col in breakable)
                        DropdownMenuItem(
                          value: col.name,
                          child: Text('${col.displayName} (${col.fieldType})',
                              style: const TextStyle(fontSize: 12)),
                        ),
                    ],
                    onChanged: (v) => setDialogState(() => breakField = v),
                  ),
                  const Padding(
                    padding: EdgeInsets.only(top: 6),
                    child: Text(
                      'This band is drawn once for each group of records that share this '
                      'field. The found set has to be sorted by it, outermost field first, '
                      'or the groups come out split up.',
                      style: TextStyle(fontSize: 11, color: Colors.grey),
                    ),
                  ),
                ],
                if (part.isGrandSummary)
                  const Padding(
                    padding: EdgeInsets.only(top: 12),
                    child: Text(
                      'This band is drawn once, over the whole found set.',
                      style: TextStyle(fontSize: 11, color: Colors.grey),
                    ),
                  ),
              ],
            ),
          ),
          actions: [
            if (part.isSummaryPart)
              TextButton(
                key: const ValueKey('part-delete'),
                onPressed: () => Navigator.of(ctx).pop('delete'),
                style: TextButton.styleFrom(foregroundColor: Colors.red),
                child: const Text('Delete part'),
              ),
            TextButton(onPressed: () => Navigator.of(ctx).pop(), child: const Text('Cancel')),
            FilledButton(onPressed: () => Navigator.of(ctx).pop('apply'), child: const Text('Apply')),
          ],
        ),
      ),
    );

    if (!mounted) return;
    if (result == 'delete') {
      _deletePart(partId);
      return;
    }
    if (result != 'apply') return;

    final h = double.tryParse(heightCtrl.text.trim());
    _pushUndoState();
    setState(() {
      _layout = _layout.copyWith(
        parts: _layout.parts.map((p) {
          if (p.id != partId) return p;
          var updated = p;
          if (h != null && h > 10) updated = updated.copyWith(height: _clampPartHeight(p.type, h));
          if (p.isSubSummary) {
            updated = breakField == null
                ? updated.copyWith(clearBreakField: true)
                : updated.copyWith(breakField: breakField);
          }
          return updated;
        }).toList(),
      );
    });
    _markLayoutDirty();
  }

  /// The Part tool: which band to add.
  Future<void> _showAddPartDialog() async {
    final type = await showDialog<String>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('Add a part'),
        children: [
          for (final entry in const {
            LayoutPartType.subSummary: (
              Icons.segment,
              'Sub-summary',
              'Drawn once per group of records, for a report that subtotals.',
            ),
            LayoutPartType.leadingGrandSummary: (
              Icons.vertical_align_top,
              'Leading grand summary',
              'Drawn once, before the records, over the whole found set.',
            ),
            LayoutPartType.trailingGrandSummary: (
              Icons.vertical_align_bottom,
              'Trailing grand summary',
              'Drawn once, after the records, over the whole found set.',
            ),
          }.entries)
            ListTile(
              key: ValueKey('add-part-${entry.key}'),
              leading: Icon(entry.value.$1, color: const Color(0xFF1E88E5)),
              title: Text(entry.value.$2, style: const TextStyle(fontSize: 13)),
              subtitle: Text(entry.value.$3, style: const TextStyle(fontSize: 11)),
              enabled: entry.key == LayoutPartType.subSummary ||
                  !_layout.parts.any((p) => p.type == entry.key),
              onTap: () => Navigator.of(ctx).pop(entry.key),
            ),
          const Divider(height: 1),
          ListTile(
            leading: const Icon(Icons.close, size: 18),
            title: const Text('Cancel', style: TextStyle(fontSize: 13)),
            onTap: () => Navigator.of(ctx).pop(),
          ),
        ],
      ),
    );

    if (!mounted || type == null) return;
    _insertPart(type);
    // A sub-summary is useless until it knows what it groups by, so its setup
    // opens straight away.
    if (type == LayoutPartType.subSummary) {
      final added = _layout.parts.lastWhere((p) => p.isSubSummary);
      await _showPartSetupDialog(added.id);
    }
  }

  // ─── Object Creation & Placement ───────────────────────────────────────────

  void _placeObjectFromTool(Offset localPos, {Rect? bounds}) {
    if (_activeTool == LayoutTool.pointer ||
        _activeTool == LayoutTool.format ||
        _activeTool == LayoutTool.rotate ||
        _activeTool == LayoutTool.tabOrder) {
      return;
    }

    if (_activeTool == LayoutTool.part) {
      unawaited(_showAddPartDialog());
      _setTool(LayoutTool.pointer);
      return;
    }

    _pushUndoState();
    final newId = 'obj_${DateTime.now().millisecondsSinceEpoch}';
    final x = _snap(localPos.dx - 60).clamp(0.0, _layout.width - 40);
    final y = _snap(localPos.dy - 18).clamp(0.0, 3000.0);
    final stroke = _defaultStrokeWidth;

    // Drawn shapes take the dragged rectangle; a plain click uses a default size.
    Rect box(double w, double h) => bounds != null
        ? Rect.fromLTWH(_snap(bounds.left), _snap(bounds.top), math.max(16, _snap(bounds.width)),
            math.max(16, _snap(bounds.height)))
        : Rect.fromLTWH(x, y, w, h);

    LayoutObjectModel newObj;
    switch (_activeTool) {
      case LayoutTool.text:
        newObj = LayoutObjectModel(
          id: newId, type: 'label', x: x, y: y, width: 140, height: 26,
          text: 'Text Label',
          style: const LayoutObjectStyle(fontSize: 13),
        );
      case LayoutTool.line:
        final r = _lineBox(bounds ?? Rect.fromLTWH(localPos.dx - 80, localPos.dy, 160, 0), stroke);
        newObj = LayoutObjectModel(
          id: newId, type: 'line', x: r.left.clamp(0.0, _layout.width - 16), y: math.max(0, r.top),
          width: r.width, height: r.height,
          style: LayoutObjectStyle(borderColor: '#616161', borderWidth: stroke),
        );
      case LayoutTool.rectangle:
        final r = box(140, 70);
        newObj = LayoutObjectModel(
          id: newId, type: 'rect', x: r.left, y: r.top, width: r.width, height: r.height,
          style: LayoutObjectStyle(borderColor: '#9E9E9E', borderWidth: stroke, cornerRadius: 0, textAlign: 'center'),
        );
      case LayoutTool.roundedRect:
        final r = box(140, 70);
        newObj = LayoutObjectModel(
          id: newId, type: 'rounded_rect', x: r.left, y: r.top, width: r.width, height: r.height,
          style: LayoutObjectStyle(borderColor: '#9E9E9E', borderWidth: stroke, cornerRadius: 8, textAlign: 'center'),
        );
      case LayoutTool.oval:
        final r = box(90, 90);
        newObj = LayoutObjectModel(
          id: newId, type: 'oval', x: r.left, y: r.top, width: r.width, height: r.height,
          style: LayoutObjectStyle(borderColor: '#9E9E9E', borderWidth: stroke, textAlign: 'center'),
        );
      case LayoutTool.field:
        final cols = _currentTable.columns.where((c) => !c.isPrimaryKey).toList();
        final defaultCol = cols.isNotEmpty ? cols.first.name : 'field';
        newObj = LayoutObjectModel(
          id: newId, type: 'field', x: x, y: y, width: 220, height: 32,
          fieldBinding: FieldBindingModel(fieldName: defaultCol),
        );
      case LayoutTool.button:
        newObj = LayoutObjectModel(
          id: newId, type: 'button', x: x, y: y, width: 130, height: 34,
          text: 'Button',
          style: const LayoutObjectStyle(fillColor: '#1E88E5', textColor: '#FFFFFF', cornerRadius: 5),
        );
      case LayoutTool.popoverButton:
        newObj = LayoutObjectModel(
          id: newId, type: 'popover_button', x: x, y: y, width: 140, height: 34,
          text: 'Popover',
          style: const LayoutObjectStyle(fillColor: '#ECEFF1', textColor: '#263238', cornerRadius: 5),
        );
      case LayoutTool.buttonBar:
        newObj = LayoutObjectModel(
          id: newId, type: 'button_bar', x: x, y: y, width: 270, height: 34,
          text: 'Segment 1 | Segment 2 | Segment 3',
          style: const LayoutObjectStyle(fillColor: '#FFFFFF', borderColor: '#B0BEC5'),
        );
      case LayoutTool.tabControl:
        newObj = LayoutObjectModel(
          id: newId, type: 'tab_control', x: x, y: y, width: 340, height: 180,
          text: 'Tab 1 | Tab 2',
          style: const LayoutObjectStyle(fillColor: '#FAFAFA', borderColor: '#CFD8DC'),
        );
      case LayoutTool.portal:
        newObj = LayoutObjectModel(
          id: newId, type: 'portal', x: x, y: y, width: 440, height: 180,
          text: 'Related Records Portal',
          // A new portal shows nothing until Portal Setup names a
          // relationship; the defaults are there so the panel has values to
          // show (#36).
          portalConfig: const PortalConfigModel().toJson(),
          style: const LayoutObjectStyle(fillColor: '#FFFFFF', borderColor: '#90CAF9'),
        );
      case LayoutTool.chart:
        newObj = LayoutObjectModel(
          id: newId, type: 'chart', x: x, y: y, width: 320, height: 200,
          text: 'Chart',
          // A new chart draws nothing until Chart Setup names a field and a
          // series; the defaults are there so the panel has values (#37).
          chartConfig: const ChartConfigModel().toJson(),
          style: const LayoutObjectStyle(fillColor: '#FFFFFF', borderColor: '#B0BEC5', cornerRadius: 6),
        );
      case LayoutTool.webViewer:
        newObj = LayoutObjectModel(
          id: newId, type: 'web_viewer', x: x, y: y, width: 380, height: 220,
          text: 'https://example.com',
          style: const LayoutObjectStyle(fillColor: '#FFFFFF', borderColor: '#90A4AE'),
        );
      default:
        newObj = LayoutObjectModel(
          id: newId, type: 'label', x: x, y: y, width: 140, height: 26, text: 'Label',
        );
    }

    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, newObj]);
      _selectedObjectId = newId;
    });
    _setTool(LayoutTool.pointer); // Return to pointer after placing
    _markLayoutDirty();
    if (newObj.type == 'label') _startInlineEdit(newObj);
  }

  void _placeFieldAt({required ColumnModel column, required Offset pos}) {
    _pushUndoState();
    final x = _snap(pos.dx).clamp(0.0, _layout.width - 240);
    final y = _snap(pos.dy).clamp(0.0, 3000.0);
    final newObjects = <LayoutObjectModel>[];

    if (_dragIncludeLabel) {
      if (_dragPlacement == 'horizontal') {
        // Label to left, field to right
        final lblId = 'lbl_${DateTime.now().millisecondsSinceEpoch}';
        final fldId = 'fld_${DateTime.now().millisecondsSinceEpoch + 1}';
        newObjects.add(
          LayoutObjectModel(
            id: lblId,
            type: 'label',
            x: x,
            y: y + 4,
            width: 120,
            height: 24,
            text: column.displayName,
            style: const LayoutObjectStyle(fontSize: 12, fontWeight: 'bold', textAlign: 'right'),
          ),
        );
        newObjects.add(
          LayoutObjectModel(
            id: fldId,
            type: 'field',
            x: x + 128,
            y: y,
            width: 220,
            height: 32,
            fieldBinding: FieldBindingModel(
              fieldName: column.name,
              controlStyle: _dragControlStyle,
            ),
          ),
        );
      } else {
        // Label on top, field below
        final lblId = 'lbl_${DateTime.now().millisecondsSinceEpoch}';
        final fldId = 'fld_${DateTime.now().millisecondsSinceEpoch + 1}';
        newObjects.add(
          LayoutObjectModel(
            id: lblId,
            type: 'label',
            x: x,
            y: y,
            width: 220,
            height: 20,
            text: column.displayName,
            style: const LayoutObjectStyle(fontSize: 12, fontWeight: 'bold'),
          ),
        );
        newObjects.add(
          LayoutObjectModel(
            id: fldId,
            type: 'field',
            x: x,
            y: y + 22,
            width: 220,
            height: 32,
            fieldBinding: FieldBindingModel(
              fieldName: column.name,
              controlStyle: _dragControlStyle,
            ),
          ),
        );
      }
    } else {
      // Just the field
      final fldId = 'fld_${DateTime.now().millisecondsSinceEpoch}';
      newObjects.add(
        LayoutObjectModel(
          id: fldId,
          type: 'field',
          x: x,
          y: y,
          width: 240,
          height: 32,
          fieldBinding: FieldBindingModel(
            fieldName: column.name,
            controlStyle: _dragControlStyle,
          ),
        ),
      );
    }

    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, ...newObjects]);
      _selectedObjectId = newObjects.last.id;
    });
    _markLayoutDirty();
  }

  void clearSelected() => _deleteSelectedObject();

  void copySelected() {
    final ids = _selectedIds;
    final sources = _layout.objects.where((o) => ids.contains(o.id)).toList();
    if (sources.isEmpty) return;
    _copiedObjects = List<LayoutObjectModel>.unmodifiable(sources);
  }

  void cutSelected() {
    final ids = _selectedIds;
    final sources = _layout.objects.where((o) => ids.contains(o.id)).toList();
    if (sources.isEmpty) return;
    _copiedObjects = List<LayoutObjectModel>.unmodifiable(sources);
    _deleteSelectedObject();
  }

  void pasteObjects() {
    if (_copiedObjects.isEmpty) return;
    _pushUndoState();
    final stamp = DateTime.now().millisecondsSinceEpoch;
    final pasted = [
      for (var i = 0; i < _copiedObjects.length; i++)
        _copiedObjects[i].copyWith(
          id: 'obj_${stamp}_$i',
          x: _snap(_copiedObjects[i].x + 16),
          y: _snap(_copiedObjects[i].y + 16),
        ),
    ];
    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, ...pasted]);
    });
    _setSelection(pasted.map((o) => o.id).toSet());
    _markLayoutDirty();
  }

  void selectAllObjects() {
    if (_layout.objects.isEmpty) return;
    _setSelection(_layout.objects.map((o) => o.id).toSet());
  }

  void _deleteSelectedObject() {
    final ids = _selectedIds;
    if (ids.isEmpty) return;
    _pushUndoState();
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.where((o) => !ids.contains(o.id)).toList(),
      );
      _selectedObjectId = null;
    });
    _markLayoutDirty();
  }

  void _duplicateSelectedObject() {
    final ids = _selectedIds;
    final sources = _layout.objects.where((o) => ids.contains(o.id)).toList();
    if (sources.isEmpty) return;
    _pushUndoState();
    final stamp = DateTime.now().millisecondsSinceEpoch;
    final dups = [
      for (var i = 0; i < sources.length; i++)
        sources[i].copyWith(
          id: 'obj_${stamp}_$i',
          x: _snap(sources[i].x + 16),
          y: _snap(sources[i].y + 16),
        ),
    ];
    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, ...dups]);
    });
    _setSelection(dups.map((o) => o.id).toSet());
    _markLayoutDirty();
  }

  void _bringToFront() {
    final sel = _selectedObject;
    if (sel == null) return;
    _pushUndoState();
    setState(() {
      final list = _layout.objects.where((o) => o.id != sel.id).toList()..add(sel);
      _layout = _layout.copyWith(objects: list);
    });
    _markLayoutDirty();
  }

  void _sendToBack() {
    final sel = _selectedObject;
    if (sel == null) return;
    _pushUndoState();
    setState(() {
      final list = [sel, ..._layout.objects.where((o) => o.id != sel.id)];
      _layout = _layout.copyWith(objects: list);
    });
    _markLayoutDirty();
  }

  void _alignSelected(String alignment) {
    final sel = _selectedObject;
    if (sel == null) return;
    _pushUndoState();
    var newX = sel.x;
    var newY = sel.y;

    switch (alignment) {
      case 'left':
        newX = 24.0;
      case 'center':
        newX = _snap((_layout.width - sel.width) / 2);
      case 'right':
        newX = _snap(_layout.width - sel.width - 24);
      case 'top':
        newY = 16.0;
      case 'middle':
        newY = _snap(_headerPart.height + (_bodyPart.height - sel.height) / 2);
      case 'bottom':
        newY = _snap(_headerPart.height + _bodyPart.height - sel.height - 16);
    }

    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) => o.id == sel.id ? o.copyWith(x: newX, y: newY) : o).toList(),
      );
    });
    _markLayoutDirty();
  }

  void _nudgeSelected(Offset delta, {required bool pushUndo}) {
    final ids = _selectedIds;
    if (ids.length > 1) {
      if (pushUndo) _pushUndoState();
      setState(() {
        _layout = _layout.copyWith(
          objects: _layout.objects
              .map((o) => ids.contains(o.id) && !o.isLocked
                  ? o.copyWith(
                      x: (o.x + delta.dx).clamp(0.0, math.max(0.0, _layout.width - o.width)),
                      y: math.max(0.0, o.y + delta.dy),
                    )
                  : o)
              .toList(),
        );
      });
      _markLayoutDirty();
      return;
    }
    final sel = _selectedObject;
    if (sel == null || sel.isLocked) return;
    if (pushUndo) _pushUndoState();
    _editSelected((sel) => sel.copyWith(
      x: (sel.x + delta.dx).clamp(0.0, math.max(0.0, _layout.width - sel.width)),
      y: math.max(0.0, sel.y + delta.dy),
    ));
  }

  // ─── Tools ─────────────────────────────────────────────────────────────────

  /// The tool currently active in the designer (for menus and palettes).
  LayoutTool get activeTool => _activeTool;

  void _setTool(LayoutTool tool) {
    _commitInlineEdit();
    setState(() {
      _activeTool = tool;
      _drawStart = null;
      _drawRect = null;
    });
    if (tool == LayoutTool.tabOrder) _startTabOrderMode();
    widget.onToolChanged?.call(tool);
  }

  /// Applies a line width to the selected object (if it draws a line or a
  /// border) and uses it for the next drawn objects.
  void applyStrokeWidth(double width) {
    _defaultStrokeWidth = width;
    final sel = _selectedObject;
    if (sel == null || sel.type == 'field' || sel.type == 'label') {
      setState(() {});
      return;
    }
    _pushUndoState();
    _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(borderWidth: width)));
  }

  // ─── Drag-to-draw (line, rectangle, rounded rectangle, oval) ──────────────

  void _onCanvasPanStart(DragStartDetails d) {
    if (_activeTool == LayoutTool.pointer && !_isTabOrderMode && _editingTextObjectId == null) {
      _canvasFocus.requestFocus();
      setState(() {
        _marqueeStart = d.localPosition;
        _marqueeRect = Rect.fromPoints(d.localPosition, d.localPosition);
        _marqueeBase = _isShiftHeld ? {..._selectedIds} : {};
        if (!_isShiftHeld) _selectedObjectId = null;
      });
      return;
    }
    if (!_isDrawingTool(_activeTool)) return;
    setState(() {
      _drawStart = d.localPosition;
      _drawRect = Rect.fromPoints(d.localPosition, d.localPosition);
    });
  }

  void _onCanvasPanUpdate(DragUpdateDetails d) {
    if (_marqueeStart != null) {
      final rect = Rect.fromPoints(_marqueeStart!, d.localPosition);
      final off = objectsOffPanel(_layout.objects, selected: _designerPanels);
      final hit = _layout.objects
          .where((o) => !off.contains(o.id) && rect.overlaps(Rect.fromLTWH(o.x, o.y, o.width, o.height)))
          .map((o) => o.id);
      _setSelection({..._marqueeBase, ...hit});
      setState(() => _marqueeRect = rect);
      return;
    }
    if (_drawStart == null) return;
    setState(() => _drawRect = Rect.fromPoints(_drawStart!, d.localPosition));
  }

  void _onCanvasPanEnd(DragEndDetails _) {
    if (_marqueeStart != null) {
      setState(() {
        _marqueeStart = null;
        _marqueeRect = null;
      });
      return;
    }
    final rect = _drawRect;
    final start = _drawStart;
    setState(() {
      _drawStart = null;
      _drawRect = null;
    });
    if (rect == null || start == null) return;
    if (rect.width < 6 && rect.height < 6) {
      _placeObjectFromTool(start);
      return;
    }
    _placeObjectFromTool(start, bounds: rect);
  }

  /// Box of a line drawn from a drag: the longer axis wins, the box keeps a
  /// minimum thickness so the line stays easy to select.
  Rect _lineBox(Rect drag, double stroke) {
    final thickness = math.max(8.0, stroke + 6);
    if (drag.width >= drag.height) {
      final y = drag.center.dy - thickness / 2;
      return Rect.fromLTWH(_snap(drag.left), _snap(y), math.max(16, _snap(drag.width)), thickness);
    }
    final x = drag.center.dx - thickness / 2;
    return Rect.fromLTWH(_snap(x), _snap(drag.top), thickness, math.max(16, _snap(drag.height)));
  }

  // ─── In-place text editing ─────────────────────────────────────────────────

  void _startInlineEdit(LayoutObjectModel obj) {
    if (!obj.hasEditableText || obj.isLocked) return;
    _commitInlineEdit();
    setState(() {
      _selectedObjectId = obj.id;
      _editingTextObjectId = obj.id;
      _inlineTextCtrl.text = obj.text;
      _inlineTextCtrl.selection = TextSelection(baseOffset: 0, extentOffset: obj.text.length);
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted && _editingTextObjectId == obj.id) _inlineTextFocus.requestFocus();
    });
  }

  void _commitInlineEdit() {
    final id = _editingTextObjectId;
    if (id == null) return;
    _editingTextObjectId = null;
    final obj = _layout.objects.where((o) => o.id == id).firstOrNull;
    if (obj != null && obj.text != _inlineTextCtrl.text) {
      _pushUndoState();
      _updateSelected(obj.copyWith(text: _inlineTextCtrl.text));
    } else if (mounted) {
      setState(() {});
    }
    _canvasFocus.requestFocus();
  }

  void _cancelInlineEdit() {
    setState(() => _editingTextObjectId = null);
    _canvasFocus.requestFocus();
  }

  /// Single tap selects; a second tap on the same object within the
  /// double-click interval starts text editing. Done by hand so selection
  /// does not wait for the double-tap timeout.
  void _onObjectTap(LayoutObjectModel obj) {
    _canvasFocus.requestFocus();
    if (_isTabOrderMode) {
      if (obj.isTabStop) _assignNextTabOrder(obj);
      return;
    }
    final now = DateTime.now();
    final isDoubleClick = _lastTapObjectId == obj.id && now.difference(_lastTapTime) < kDoubleTapTimeout;
    _lastTapObjectId = obj.id;
    _lastTapTime = now;
    if (_editingTextObjectId != null && _editingTextObjectId != obj.id) _commitInlineEdit();
    if (_isShiftHeld) {
      _toggleInSelection(obj.id);
      return;
    }
    if (_selectedIds.length > 1 && _selectedIds.contains(obj.id) && !isDoubleClick) {
      // A plain click inside a group narrows the selection to that object.
      setState(() => _selectedObjectId = obj.id);
      return;
    }
    setState(() => _selectedObjectId = obj.id);
    if (isDoubleClick) {
      if (_isButton(obj)) {
        unawaited(_openButtonSetup(obj));
      } else if (obj.type == 'chart') {
        unawaited(_showChartSetup(obj));
      } else if (obj.type == 'portal') {
        unawaited(_showPortalSetupFromObject(obj));
      } else {
        _startInlineEdit(obj);
      }
    }
  }

  // ─── Set Tab Order ─────────────────────────────────────────────────────────

  List<LayoutObjectModel> get _tabStops => _layout.objects.where((o) => o.isTabStop).toList();

  /// Tab stops in the order the Tab key visits them in Browse mode.
  List<LayoutObjectModel> get _orderedTabStops => sortLayoutTabStops(_tabStops);

  void _startTabOrderMode() {
    _tabSequence.clear();
    setState(() => _selectedObjectId = null);
  }

  /// Clicking objects in Set Tab Order mode builds a new sequence: clicked
  /// objects take positions 1..n in click order, the others keep their
  /// previous relative order after them.
  void _assignNextTabOrder(LayoutObjectModel obj) {
    if (_tabSequence.isEmpty) _pushUndoState();
    _tabSequence
      ..remove(obj.id)
      ..add(obj.id);
    final previous = _orderedTabStops.map((o) => o.id).toList();
    final order = [..._tabSequence, ...previous.where((id) => !_tabSequence.contains(id))];
    _applyTabOrder(order);
  }

  void _applyTabOrder(List<String> orderedIds) {
    final position = {for (var i = 0; i < orderedIds.length; i++) orderedIds[i]: i + 1};
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects
            .map((o) => position.containsKey(o.id) ? o.copyWith(tabOrder: position[o.id]) : o)
            .toList(),
      );
    });
    _markLayoutDirty();
  }

  void _autoTabOrder() {
    _pushUndoState();
    _tabSequence.clear();
    final stops = _tabStops
      ..sort((a, b) {
        final dy = a.y.compareTo(b.y);
        return dy != 0 ? dy : a.x.compareTo(b.x);
      });
    _applyTabOrder(stops.map((o) => o.id).toList());
  }

  void _clearTabOrder() {
    _pushUndoState();
    _tabSequence.clear();
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) => o.tabOrder != null ? o.copyWith(clearTabOrder: true) : o).toList(),
      );
    });
    _markLayoutDirty();
  }

  // ─── Insert menu (Layout mode) ─────────────────────────────────────────────

  static const _mediaExtensions = {
    'image': ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp'],
    'pdf': ['pdf'],
    'video': ['mp4', 'mov', 'webm', 'm4v', 'mp3', 'wav', 'm4a', 'ogg'],
    'file': <String>[],
  };

  static String _mimeFor(String ext) => switch (ext) {
        'png' => 'image/png',
        'jpg' || 'jpeg' => 'image/jpeg',
        'gif' => 'image/gif',
        'webp' => 'image/webp',
        'bmp' => 'image/bmp',
        'pdf' => 'application/pdf',
        'mp4' || 'm4v' => 'video/mp4',
        'mov' => 'video/quicktime',
        'webm' => 'video/webm',
        'mp3' => 'audio/mpeg',
        'wav' => 'audio/wav',
        'm4a' => 'audio/mp4',
        'ogg' => 'audio/ogg',
        _ => 'application/octet-stream',
      };

  /// Insert > Picture / PDF / Audio-Video / File. The file goes inside the
  /// selected shape (rectangle, rounded rectangle, oval or media object), or
  /// into a new media object when nothing suitable is selected.
  /// [kind] is `image`, `pdf`, `video` (audio or video) or `file`.
  Future<void> insertMedia(String kind) async {
    _commitInlineEdit();
    final picked = await SolutionStorageService.pickFile(allowedExtensions: _mediaExtensions[kind] ?? const []);
    if (picked == null || !mounted) return;
    if (picked.bytes.length > LayoutDesignerWidget.maxMediaBytes) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text('"${picked.name}" is ${(picked.bytes.length / 1048576).toStringAsFixed(1)} MB. '
            'The limit for files embedded in a layout is ${LayoutDesignerWidget.maxMediaBytes ~/ 1048576} MB.'),
        backgroundColor: Colors.red,
      ));
      return;
    }
    final ext = picked.name.contains('.') ? picked.name.split('.').last.toLowerCase() : '';
    final mime = _mimeFor(ext);
    final resolvedKind = kind == 'video' && mime.startsWith('audio/') ? 'audio' : kind;
    final media = LayoutMediaModel(
      kind: resolvedKind,
      name: picked.name,
      mimeType: mime,
      data: base64Encode(picked.bytes),
    );

    _pushUndoState();
    final sel = _selectedObject;
    if (sel != null && (sel.isShape || sel.type == 'media')) {
      _editSelected((sel) => sel.copyWith(media: media));
      return;
    }

    var w = 200.0;
    var h = 150.0;
    if (resolvedKind == 'image') {
      try {
        final img = await decodeImageFromList(picked.bytes);
        final scale = math.min(1.0, math.min(320 / img.width, 240 / img.height));
        w = math.max(24.0, img.width * scale);
        h = math.max(24.0, img.height * scale);
        img.dispose();
      } catch (_) {}
    } else {
      w = 160;
      h = 90;
    }
    final obj = LayoutObjectModel(
      id: 'obj_${DateTime.now().millisecondsSinceEpoch}',
      type: 'media',
      x: 40,
      y: _snap(_headerPart.height + 24),
      width: w.roundToDouble(),
      height: h.roundToDouble(),
      media: media,
      style: const LayoutObjectStyle(borderWidth: 0, cornerRadius: 0),
    );
    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, obj]);
      _selectedObjectId = obj.id;
    });
    _markLayoutDirty();
  }

  /// Insert > Current Date / Current Time / Current User Name / Merge Field.
  /// Inserts the merge [symbol] at the cursor of the text being edited, at
  /// the end of the selected text object, or as a new text label. Symbols
  /// are resolved in Browse and Preview modes.
  void insertText(String symbol) {
    if (_editingTextObjectId != null) {
      final sel = _inlineTextCtrl.selection;
      final text = _inlineTextCtrl.text;
      final start = sel.isValid ? sel.start : text.length;
      final end = sel.isValid ? sel.end : text.length;
      _inlineTextCtrl.value = TextEditingValue(
        text: text.replaceRange(start, end, symbol),
        selection: TextSelection.collapsed(offset: start + symbol.length),
      );
      _inlineTextFocus.requestFocus();
      return;
    }
    _pushUndoState();
    final target = _selectedObject;
    if (target != null && target.hasEditableText) {
      final sep = target.text.isEmpty || target.text.endsWith(' ') ? '' : ' ';
      _updateSelected(target.copyWith(text: '${target.text}$sep$symbol'));
      return;
    }
    final obj = LayoutObjectModel(
      id: 'obj_${DateTime.now().millisecondsSinceEpoch}',
      type: 'label',
      x: 40,
      y: _snap(_headerPart.height + 24),
      width: math.max(140, symbol.length * 8.0),
      height: 26,
      text: symbol,
      style: const LayoutObjectStyle(fontSize: 13),
    );
    setState(() {
      _layout = _layout.copyWith(objects: [..._layout.objects, obj]);
      _selectedObjectId = obj.id;
    });
    _markLayoutDirty();
  }

  /// Insert > Merge Field: picks a field of the current table.
  Future<void> insertMergeField() async {
    final cols = _currentTable.columns;
    final picked = await showDialog<String>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('Insert Merge Field'),
        children: [
          if (cols.isEmpty)
            const Padding(padding: EdgeInsets.all(16), child: Text('The table has no fields.')),
          for (final c in cols)
            SimpleDialogOption(
              onPressed: () => Navigator.of(ctx).pop(c.name),
              child: Text('${c.displayName}  (${c.name})', style: const TextStyle(fontSize: 13)),
            ),
        ],
      ),
    );
    if (picked != null) insertText(LayoutMergeSymbols.field(picked));
  }

  Future<void> _openScriptWorkspace() async {
    await widget.onManageScripts?.call();
  }

  static bool _isButton(LayoutObjectModel o) => o.type == 'button' || o.type == 'popover_button';

  /// Button Setup: label and click action of a button (double click, Enter,
  /// context menu or the inspector).
  Future<void> _openButtonSetup(LayoutObjectModel button) async {
    _commitInlineEdit();
    final updated = await ButtonSetupDialog.show(
      context,
      button: button,
      apiClient: widget.apiClient,
      layoutNames: widget.layouts.map((l) => l.name).toList(),
      columns: _currentTable.columns,
      contextTable: _currentTable.name,
      onOpenScriptWorkspace: widget.onManageScripts == null ? null : _openScriptWorkspace,
    );
    if (updated == null || !mounted) return;
    _pushUndoState();
    _updateSelected(updated);
    _canvasFocus.requestFocus();
  }

  Future<void> _showObjectContextMenu(LayoutObjectModel obj, Offset globalPosition) async {
    setState(() => _selectedObjectId = obj.id);
    final overlay = Overlay.of(context).context.findRenderObject()! as RenderBox;
    final choice = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(globalPosition & const Size(1, 1), Offset.zero & overlay.size),
      items: [
        if (_isButton(obj))
          const PopupMenuItem(
            value: 'setup',
            child: ListTile(dense: true, leading: Icon(Icons.smart_button, size: 18), title: Text('Button Setup...')),
          ),
        if (obj.hasEditableText)
          const PopupMenuItem(
            value: 'text',
            child: ListTile(dense: true, leading: Icon(Icons.edit, size: 18), title: Text('Edit text')),
          ),
        const PopupMenuItem(
          value: 'duplicate',
          child: ListTile(dense: true, leading: Icon(Icons.copy, size: 18), title: Text('Duplicate')),
        ),
        const PopupMenuItem(
          value: 'front',
          child: ListTile(dense: true, leading: Icon(Icons.flip_to_front, size: 18), title: Text('Bring to front')),
        ),
        const PopupMenuItem(
          value: 'back',
          child: ListTile(dense: true, leading: Icon(Icons.flip_to_back, size: 18), title: Text('Send to back')),
        ),
        const PopupMenuItem(
          value: 'delete',
          child: ListTile(
              dense: true, leading: Icon(Icons.delete_outline, size: 18, color: Colors.red), title: Text('Delete')),
        ),
      ],
    );
    switch (choice) {
      case 'setup':
        await _openButtonSetup(obj);
      case 'text':
        _startInlineEdit(obj);
      case 'duplicate':
        _duplicateSelectedObject();
      case 'front':
        _bringToFront();
      case 'back':
        _sendToBack();
      case 'delete':
        _deleteSelectedObject();
    }
  }

  // ─── Dialogs ───────────────────────────────────────────────────────────────

  Future<void> _showNewFieldDialog() async {
    final externalNotice = _externalFieldsNotice;
    if (externalNotice != null) {
      await showDialog<void>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: const Text('New Field'),
          content: Text(externalNotice, key: const ValueKey('external-new-field-notice')),
          actions: [TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('OK'))],
        ),
      );
      return;
    }
    final nameCtrl = TextEditingController();
    var selectedType = 'varchar';
    final formKey = GlobalKey<FormState>();

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDlgState) => AlertDialog(
          title: const Row(
            children: [
              Icon(Icons.add_box_outlined, color: Color(0xFF1E88E5)),
              SizedBox(width: 8),
              Text('Create New Field'),
            ],
          ),
          content: SizedBox(
            width: 360,
            child: Form(
              key: formKey,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text('Add a new field to "${_currentTable.displayName}":',
                      style: const TextStyle(fontSize: 13)),
                  const SizedBox(height: 12),
                  TextFormField(
                    controller: nameCtrl,
                    autofocus: true,
                    decoration: const InputDecoration(
                      labelText: 'Field Name',
                      border: OutlineInputBorder(),
                      isDense: true,
                    ),
                    validator: (v) =>
                        (v == null || v.trim().isEmpty) ? 'Please enter a field name' : null,
                  ),
                  const SizedBox(height: 14),
                  DropdownButtonFormField<String>(
                    initialValue: selectedType,
                    decoration: const InputDecoration(
                      labelText: 'Field Type',
                      border: OutlineInputBorder(),
                      isDense: true,
                    ),
                    items: const [
                      DropdownMenuItem(value: 'varchar', child: Text('Text (varchar)')),
                      DropdownMenuItem(value: 'int', child: Text('Number / Integer (int)')),
                      DropdownMenuItem(value: 'numeric', child: Text('Decimal / Number (numeric)')),
                      DropdownMenuItem(value: 'date', child: Text('Date (date)')),
                      DropdownMenuItem(value: 'time', child: Text('Time (time)')),
                      DropdownMenuItem(value: 'timestamp', child: Text('Timestamp (timestamp)')),
                      DropdownMenuItem(value: 'boolean', child: Text('Boolean (boolean)')),
                      DropdownMenuItem(value: 'json', child: Text('Container / JSON (json)')),
                    ],
                    onChanged: (v) {
                      if (v != null) setDlgState(() => selectedType = v);
                    },
                  ),
                ],
              ),
            ),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Cancel')),
            FilledButton(
              onPressed: () {
                if (formKey.currentState?.validate() == true) {
                  Navigator.of(ctx).pop(true);
                }
              },
              child: const Text('Create Field'),
            ),
          ],
        ),
      ),
    );

    if (confirmed == true) {
      final fName = nameCtrl.text.trim();
      try {
        await widget.apiClient.addColumn(
          _currentTable.id,
          name: fName,
          displayName: fName,
          fieldType: selectedType,
        );
        final refreshedTables = await widget.apiClient.listTables();
        final match = refreshedTables.firstWhere((t) => t.id == _currentTable.id, orElse: () => _currentTable);
        setState(() {
          _currentTable = match;
        });
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text('Field "$fName" added to ${_currentTable.displayName}!'),
              backgroundColor: Colors.green.shade700,
            ),
          );
        }
      } catch (e) {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text('Failed to create field: $e'), backgroundColor: Colors.red),
          );
        }
      }
    }
  }

  Future<void> _showRenameDialog() async {
    final ctrl = TextEditingController(text: _layout.name);
    final confirmed = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Row(
          children: [
            Icon(Icons.edit, color: Color(0xFF1E88E5)),
            SizedBox(width: 8),
            Text('Rename Layout'),
          ],
        ),
        content: SizedBox(
          width: 340,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              const Text('Enter new layout name:', style: TextStyle(fontSize: 13)),
              const SizedBox(height: 8),
              TextField(
                controller: ctrl,
                autofocus: true,
                decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
                onSubmitted: (v) => Navigator.of(ctx).pop(v),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(), child: const Text('Cancel')),
          FilledButton(onPressed: () => Navigator.of(ctx).pop(ctrl.text), child: const Text('Rename')),
        ],
      ),
    );

    if (confirmed != null && confirmed.trim().isNotEmpty && confirmed.trim() != _layout.name) {
      _pushUndoState();
      setState(() {
        _layout = _layout.copyWith(name: confirmed.trim());
      });
      await commitAndSave();
    }
  }

  // ─── Build UI ──────────────────────────────────────────────────────────────

  @override
  Widget build(BuildContext context) {
    final isDark = Theme.of(context).brightness == Brightness.dark;

    return KeyboardListener(
      focusNode: _canvasFocus,
      autofocus: true,
      onKeyEvent: (event) {
        // Keys typed in the inspector or in an inline text editor bubble up to
        // this listener: only act when the canvas itself has the focus.
        if (!_canvasFocus.hasPrimaryFocus) return;
        if (event is KeyDownEvent || event is KeyRepeatEvent) {
          final step = HardwareKeyboard.instance.isShiftPressed ? 8.0 : 1.0;
          final nudge = switch (event.logicalKey) {
            LogicalKeyboardKey.arrowLeft => Offset(-step, 0),
            LogicalKeyboardKey.arrowRight => Offset(step, 0),
            LogicalKeyboardKey.arrowUp => Offset(0, -step),
            LogicalKeyboardKey.arrowDown => Offset(0, step),
            _ => null,
          };
          if (nudge != null) {
            _nudgeSelected(nudge, pushUndo: event is KeyDownEvent);
            return;
          }
        }
        if (event is KeyDownEvent) {
          if (event.logicalKey == LogicalKeyboardKey.delete ||
              event.logicalKey == LogicalKeyboardKey.backspace) {
            if (_selectedObjectId != null) {
              _deleteSelectedObject();
            }
          } else if (event.logicalKey == LogicalKeyboardKey.escape) {
            if (_activeTool != LayoutTool.pointer) {
              _setTool(LayoutTool.pointer);
            } else {
              setState(() => _selectedObjectId = null);
            }
          } else if (event.logicalKey == LogicalKeyboardKey.enter && _selectedObject != null && _isButton(_selectedObject!)) {
            unawaited(_openButtonSetup(_selectedObject!));
          } else if (event.logicalKey == LogicalKeyboardKey.enter && _selectedObject?.hasEditableText == true) {
            _startInlineEdit(_selectedObject!);
          } else if (event.logicalKey == LogicalKeyboardKey.keyD &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            _duplicateSelectedObject();
          } else if (event.logicalKey == LogicalKeyboardKey.keyC &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            copySelected();
          } else if (event.logicalKey == LogicalKeyboardKey.keyX &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            cutSelected();
          } else if (event.logicalKey == LogicalKeyboardKey.keyV &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            pasteObjects();
          } else if (event.logicalKey == LogicalKeyboardKey.keyA &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            selectAllObjects();
          } else if (event.logicalKey == LogicalKeyboardKey.keyY &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            _redo();
          } else if (event.logicalKey == LogicalKeyboardKey.keyZ &&
              (HardwareKeyboard.instance.isMetaPressed || HardwareKeyboard.instance.isControlPressed)) {
            if (HardwareKeyboard.instance.isShiftPressed) {
              _redo();
            } else {
              _undo();
            }
          }
        }
      },
      child: ColoredBox(
        color: isDark ? const Color(0xFF1A1E24) : const Color(0xFFE5E5E7),
        child: Column(
          children: [
            // Bar 1: File4Base Studio Tools Toolbar
            _buildLayoutToolsToolbar(context, isDark),
            // Bar 2: Layout Context & Options Subbar
            _buildLayoutContextBar(context, isDark),
            const Divider(height: 1, thickness: 1),
            // Center Workspace: Left Pane + Canvas + Right Inspector
            Expanded(
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  if (_showLeftPane) ...[
                    SizedBox(width: 250, child: _buildLeftPane(context, isDark)),
                    const VerticalDivider(width: 1, thickness: 1),
                  ],
                  // Canvas Area
                  Expanded(child: _buildCanvasArea(context, isDark)),
                  if (_showRightPane) ...[
                    const VerticalDivider(width: 1, thickness: 1),
                    SizedBox(width: 280, child: _buildRightInspector(context, isDark)),
                  ],
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  // ─── Bar 1: Layout Tools Toolbar ───────────────────────────────────────────

  Widget _buildLayoutToolsToolbar(BuildContext context, bool isDark) {
    final barBg = isDark ? const Color(0xFF22272E) : const Color(0xFFF3F3F5);

    return Container(
      height: 52,
      padding: const EdgeInsets.symmetric(horizontal: 10),
      decoration: BoxDecoration(
        color: barBg,
        border: Border(bottom: BorderSide(color: isDark ? Colors.white12 : Colors.black12)),
      ),
      child: Row(
        children: [
          // Left: New Layout / Report
          OutlinedButton.icon(
            style: OutlinedButton.styleFrom(
              visualDensity: VisualDensity.compact,
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
              side: BorderSide(color: isDark ? Colors.white24 : Colors.black26),
              shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(5)),
            ),
            icon: const Icon(Icons.add, size: 15, color: Colors.green),
            label: const Text('New Layout / Report',
                style: TextStyle(fontSize: 11, fontWeight: FontWeight.w600)),
            onPressed: widget.onNewLayout,
          ),
          const SizedBox(width: 14),
          const VerticalDivider(width: 1, indent: 8, endIndent: 8),
          const SizedBox(width: 10),

          // Center: Layout Tools Label & Palette
          Expanded(
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                children: [
                  Text('Layout Tools',
                      style: TextStyle(
                          fontSize: 9,
                          fontWeight: FontWeight.bold,
                          letterSpacing: 0.5,
                          color: isDark ? Colors.white60 : Colors.black54)),
                  const SizedBox(height: 2),
                  Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      _toolItem(LayoutTool.pointer, Icons.near_me, 'Pointer (Select/Move)'),
                      _toolItem(LayoutTool.text, Icons.title, 'Text Tool'),
                      _toolItem(LayoutTool.line, Icons.horizontal_rule, 'Line Tool'),
                      _toolItem(LayoutTool.rectangle, Icons.crop_square, 'Rectangle Tool'),
                      _toolItem(LayoutTool.roundedRect, Icons.crop_square_rounded, 'Rounded Rectangle Tool'),
                      _toolItem(LayoutTool.oval, Icons.circle_outlined, 'Oval Tool'),
                      const SizedBox(width: 4),
                      Container(height: 18, width: 1, color: isDark ? Colors.white24 : Colors.black12),
                      const SizedBox(width: 4),
                      _toolItem(LayoutTool.field, Icons.input, 'Field / Control Tool'),
                      _toolItem(LayoutTool.button, Icons.smart_button, 'Button Tool'),
                      _toolItem(LayoutTool.popoverButton, Icons.open_in_new, 'Popover Button Tool'),
                      _toolItem(LayoutTool.buttonBar, Icons.view_column_outlined, 'Button Bar Tool'),
                      _toolItem(LayoutTool.tabOrder, Icons.keyboard_tab, 'Set Tab Order (Tab key sequence)'),
                      _toolItem(LayoutTool.portal, Icons.table_chart_outlined, 'Portal Tool'),
                      _toolItem(LayoutTool.chart, Icons.bar_chart, 'Chart Tool'),
                      _toolItem(LayoutTool.webViewer, Icons.language, 'Web Viewer Tool'),
                      const SizedBox(width: 4),
                      Container(height: 18, width: 1, color: isDark ? Colors.white24 : Colors.black12),
                      const SizedBox(width: 4),
                      _toolItem(LayoutTool.part, Icons.table_rows_outlined, 'Part Tool (Setup Parts)'),
                      _toolItem(LayoutTool.format, Icons.brush_outlined, 'Format Painter'),
                    ],
                  ),
                ],
              ),
            ),
          ),

          const SizedBox(width: 10),
          const VerticalDivider(width: 1, indent: 8, endIndent: 8),
          const SizedBox(width: 10),

          // Right: Manage Menu & Show/Hide Panes
          PopupMenuButton<String>(
            tooltip: 'Manage System Artifacts',
            onSelected: (val) {
              switch (val) {
                case 'db':
                  widget.onManageDatabase?.call();
                case 'layouts':
                  widget.onManageLayouts?.call();
                case 'security':
                  widget.onManageSecurity?.call();
                case 'scripts':
                  unawaited(_openScriptWorkspace());
                case 'themes':
                  widget.onManageThemes?.call();
              }
            },
            itemBuilder: (ctx) => const [
              PopupMenuItem(
                value: 'db',
                child: Row(
                  children: [
                    Icon(Icons.storage, size: 16, color: Color(0xFF1E88E5)),
                    SizedBox(width: 8),
                    Text('Database...'),
                  ],
                ),
              ),
              PopupMenuItem(
                value: 'layouts',
                child: Row(
                  children: [
                    Icon(Icons.view_quilt, size: 16, color: Color(0xFF1E88E5)),
                    SizedBox(width: 8),
                    Text('Layouts...'),
                  ],
                ),
              ),
              PopupMenuItem(
                value: 'security',
                child: Row(
                  children: [
                    Icon(Icons.security, size: 16, color: Color(0xFF1E88E5)),
                    SizedBox(width: 8),
                    Text('Security...'),
                  ],
                ),
              ),
              PopupMenuItem(
                value: 'scripts',
                child: Row(
                  children: [
                    Icon(Icons.code, size: 16, color: Color(0xFF1E88E5)),
                    SizedBox(width: 8),
                    Text('Script Workspace...'),
                  ],
                ),
              ),
              PopupMenuItem(
                value: 'themes',
                child: Row(
                  children: [
                    Icon(Icons.palette, size: 16, color: Color(0xFF1E88E5)),
                    SizedBox(width: 8),
                    Text('Themes...'),
                  ],
                ),
              ),
            ],
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(4),
                border: Border.all(color: isDark ? Colors.white24 : Colors.black26),
              ),
              child: const Row(
                children: [
                  Icon(Icons.settings, size: 15),
                  SizedBox(width: 4),
                  Text('Manage', style: TextStyle(fontSize: 11, fontWeight: FontWeight.w600)),
                  Icon(Icons.arrow_drop_down, size: 15),
                ],
              ),
            ),
          ),
          const SizedBox(width: 8),

          // Show/Hide Left & Right Panes
          Tooltip(
            message: _showLeftPane ? 'Hide Fields & Objects Pane' : 'Show Fields & Objects Pane',
            child: IconButton(
              icon: Icon(
                _showLeftPane ? Icons.view_sidebar : Icons.view_sidebar_outlined,
                size: 18,
                color: _showLeftPane ? const Color(0xFF1E88E5) : (isDark ? Colors.white60 : Colors.black54),
              ),
              visualDensity: VisualDensity.compact,
              onPressed: () => setState(() => _showLeftPane = !_showLeftPane),
            ),
          ),
          Tooltip(
            message: _showRightPane ? 'Hide Inspector Pane' : 'Show Inspector Pane',
            child: IconButton(
              icon: Icon(
                _showRightPane ? Icons.tune : Icons.tune_outlined,
                size: 18,
                color: _showRightPane ? const Color(0xFF1E88E5) : (isDark ? Colors.white60 : Colors.black54),
              ),
              visualDensity: VisualDensity.compact,
              onPressed: () => setState(() => _showRightPane = !_showRightPane),
            ),
          ),
        ],
      ),
    );
  }

  Widget _toolItem(LayoutTool tool, IconData icon, String tooltip) {
    final isActive = _activeTool == tool;
    final isDark = Theme.of(context).brightness == Brightness.dark;

    return Tooltip(
      message: tooltip,
      child: InkWell(
        onTap: () => _setTool(tool),
        borderRadius: BorderRadius.circular(4),
        child: Container(
          width: 28,
          height: 28,
          margin: const EdgeInsets.symmetric(horizontal: 1.5),
          decoration: BoxDecoration(
            color: isActive
                ? (isDark ? const Color(0xFF1E88E5).withValues(alpha: 0.35) : const Color(0xFF1E88E5).withValues(alpha: 0.18))
                : Colors.transparent,
            borderRadius: BorderRadius.circular(4),
            border: Border.all(
              color: isActive ? const Color(0xFF1E88E5) : Colors.transparent,
              width: 1.2,
            ),
          ),
          child: Icon(
            icon,
            size: 16,
            color: isActive
                ? const Color(0xFF1E88E5)
                : (isDark ? Colors.white70 : Colors.black87),
          ),
        ),
      ),
    );
  }

  // ─── Bar 2: Layout Context & Options Subbar ─────────────────────────────────

  Widget _buildLayoutContextBar(BuildContext context, bool isDark) {
    final subbarBg = isDark ? const Color(0xFF1E232B) : const Color(0xFFEBE9E4);

    return Container(
      height: 40,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      color: subbarBg,
      child: Row(
        children: [
          // Layout Selector Dropdown
          Text('Layout:', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: isDark ? Colors.white70 : Colors.black87)),
          const SizedBox(width: 6),
          Container(
            height: 26,
            padding: const EdgeInsets.symmetric(horizontal: 8),
            decoration: BoxDecoration(
              color: isDark ? const Color(0xFF2D333B) : Colors.white,
              borderRadius: BorderRadius.circular(4),
              border: Border.all(color: isDark ? Colors.white24 : Colors.black26),
            ),
            child: DropdownButtonHideUnderline(
              child: DropdownButton<String>(
                value: widget.layouts.any((l) => l.id == _layout.id) ? _layout.id : null,
                hint: Text(_layout.name, style: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600)),
                icon: const Icon(Icons.arrow_drop_down, size: 16),
                isDense: true,
                items: widget.layouts.map((l) {
                  return DropdownMenuItem<String>(
                    value: l.id,
                    child: Text(l.name, style: const TextStyle(fontSize: 12)),
                  );
                }).toList(),
                onChanged: (id) {
                  if (id != null) {
                    final match = widget.layouts.firstWhere((l) => l.id == id);
                    widget.onLayoutSelected?.call(match);
                  }
                },
              ),
            ),
          ),
          const SizedBox(width: 4),
          // Rename button
          Tooltip(
            message: 'Rename Layout',
            child: IconButton(
              icon: const Icon(Icons.edit_outlined, size: 14, color: Color(0xFF1E88E5)),
              visualDensity: VisualDensity.compact,
              onPressed: _showRenameDialog,
            ),
          ),
          const SizedBox(width: 10),

          // Table Occurrence Badge
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
            decoration: BoxDecoration(
              color: isDark ? const Color(0xFF282E38) : Colors.grey.shade200,
              borderRadius: BorderRadius.circular(4),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                const Icon(Icons.table_chart_outlined, size: 12, color: Colors.blue),
                const SizedBox(width: 4),
                Text('Table: ${_currentTable.displayName}',
                    style: const TextStyle(fontSize: 11, fontWeight: FontWeight.w500)),
              ],
            ),
          ),

          const SizedBox(width: 12),
          const VerticalDivider(width: 1, indent: 6, endIndent: 6),
          const SizedBox(width: 8),

          // Theme Selector
          Text('Theme:', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold, color: isDark ? Colors.white70 : Colors.black87)),
          const SizedBox(width: 4),
          DropdownButtonHideUnderline(
            child: DropdownButton<String>(
              value: _layout.theme,
              isDense: true,
              style: TextStyle(fontSize: 11, color: isDark ? Colors.white : Colors.black87),
              items: const [
                DropdownMenuItem(value: 'Enlightened', child: Text('Enlightened')),
                DropdownMenuItem(value: 'Enlightened Touch', child: Text('Enlightened Touch')),
                DropdownMenuItem(value: 'Enlightened Print', child: Text('Enlightened Print')),
                DropdownMenuItem(value: 'Minimalist', child: Text('Minimalist')),
              ],
              onChanged: (newTheme) {
                if (newTheme != null) {
                  _pushUndoState();
                  setState(() => _layout = _layout.copyWith(theme: newTheme));
                  _markLayoutDirty();
                }
              },
            ),
          ),

          const SizedBox(width: 10),
          // Snap & Grid Toggles
          Tooltip(
            message: 'Snap to 8pt Grid',
            child: InkWell(
              onTap: () => setState(() => _snapToGrid = !_snapToGrid),
              borderRadius: BorderRadius.circular(4),
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
                decoration: BoxDecoration(
                  color: _snapToGrid ? const Color(0xFF1E88E5).withValues(alpha: 0.15) : Colors.transparent,
                  borderRadius: BorderRadius.circular(4),
                  border: Border.all(color: _snapToGrid ? const Color(0xFF1E88E5) : Colors.transparent),
                ),
                child: Row(
                  children: [
                    Icon(Icons.grid_on, size: 13, color: _snapToGrid ? const Color(0xFF1E88E5) : Colors.grey),
                    const SizedBox(width: 4),
                    Text('Snap 8px', style: TextStyle(fontSize: 10, fontWeight: FontWeight.w600, color: _snapToGrid ? const Color(0xFF1E88E5) : Colors.grey)),
                  ],
                ),
              ),
            ),
          ),

          const Spacer(),

          // Undo / Redo
          IconButton(
            icon: const Icon(Icons.undo, size: 15),
            tooltip: 'Undo (Cmd+Z)',
            visualDensity: VisualDensity.compact,
            onPressed: _undoStack.isNotEmpty ? _undo : null,
          ),
          IconButton(
            icon: const Icon(Icons.redo, size: 15),
            tooltip: 'Redo (Cmd+Shift+Z)',
            visualDensity: VisualDensity.compact,
            onPressed: _redoStack.isNotEmpty ? _redo : null,
          ),

          const SizedBox(width: 6),
          // Auto-save Indicator
          _buildAutoSaveIndicator(),

          const SizedBox(width: 12),
          // File4Base Primary [ Exit Layout ] Action Button
          FilledButton.icon(
            style: FilledButton.styleFrom(
              backgroundColor: const Color(0xFF0284C7),
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 7),
              shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(6)),
              elevation: 0,
            ),
            icon: const Icon(Icons.check_circle_outline, size: 14, color: Colors.white),
            label: const Text('Exit Layout',
                style: TextStyle(fontSize: 12, fontWeight: FontWeight.bold, color: Colors.white)),
            onPressed: () async {
              await commitAndSave();
              widget.onExitLayout?.call();
            },
          ),
        ],
      ),
    );
  }

  // ─── Left Pane: Fields & Objects ───────────────────────────────────────────

  Widget _buildLeftPane(BuildContext context, bool isDark) {
    final bg = isDark ? const Color(0xFF1E232B) : const Color(0xFFF9F9FA);

    return ColoredBox(
      color: bg,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // Left Pane Tabs (Fields | Objects)
          Container(
            height: 36,
            decoration: BoxDecoration(
              color: isDark ? const Color(0xFF262C36) : const Color(0xFFECEEF1),
              border: Border(bottom: BorderSide(color: isDark ? Colors.white12 : Colors.black12)),
            ),
            child: Row(
              children: [
                Expanded(
                  child: InkWell(
                    onTap: () => setState(() => _leftPaneTab = 0),
                    child: Container(
                      alignment: Alignment.center,
                      decoration: BoxDecoration(
                        color: _leftPaneTab == 0 ? bg : Colors.transparent,
                        border: _leftPaneTab == 0
                            ? const Border(top: BorderSide(color: Color(0xFF1E88E5), width: 2))
                            : null,
                      ),
                      child: Text('Fields',
                          style: TextStyle(
                            fontSize: 11,
                            fontWeight: _leftPaneTab == 0 ? FontWeight.bold : FontWeight.normal,
                            color: _leftPaneTab == 0 ? const Color(0xFF1E88E5) : (isDark ? Colors.white70 : Colors.black87),
                          )),
                    ),
                  ),
                ),
                Expanded(
                  child: InkWell(
                    onTap: () => setState(() => _leftPaneTab = 1),
                    child: Container(
                      alignment: Alignment.center,
                      decoration: BoxDecoration(
                        color: _leftPaneTab == 1 ? bg : Colors.transparent,
                        border: _leftPaneTab == 1
                            ? const Border(top: BorderSide(color: Color(0xFF1E88E5), width: 2))
                            : null,
                      ),
                      child: Text('Objects',
                          style: TextStyle(
                            fontSize: 11,
                            fontWeight: _leftPaneTab == 1 ? FontWeight.bold : FontWeight.normal,
                            color: _leftPaneTab == 1 ? const Color(0xFF1E88E5) : (isDark ? Colors.white70 : Colors.black87),
                          )),
                    ),
                  ),
                ),
              ],
            ),
          ),

          // Content of Tab
          Expanded(
            child: _leftPaneTab == 0
                ? _buildFieldsTab(context, isDark)
                : _buildObjectsTab(context, isDark),
          ),
        ],
      ),
    );
  }

  // ─── Fields Tab ────────────────────────────────────────────────────────────

  Widget _buildFieldsTab(BuildContext context, bool isDark) {
    final availableTables = widget.tables.isNotEmpty ? widget.tables : [_currentTable];

    var cols = List<ColumnModel>.from(_currentTable.columns);
    if (_fieldSearchQuery.isNotEmpty) {
      cols = cols
          .where((c) =>
              c.displayName.toLowerCase().contains(_fieldSearchQuery.toLowerCase()) ||
              c.name.toLowerCase().contains(_fieldSearchQuery.toLowerCase()))
          .toList();
    }
    if (_sortFieldsAsc) {
      cols.sort((a, b) => a.displayName.compareTo(b.displayName));
    }

    final external = widget.externalOccurrence;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (external != null)
          Padding(
            key: const ValueKey('external-fields-source'),
            padding: const EdgeInsets.fromLTRB(8, 8, 8, 0),
            child: Text(
              '"${external.name}": fields of ${external.external!.table} in ${external.external!.database}',
              style: const TextStyle(fontSize: 10.5, fontStyle: FontStyle.italic),
            ),
          ),
        // Table Occurrence Selector
        Padding(
          padding: const EdgeInsets.fromLTRB(8, 8, 8, 4),
          child: Container(
            height: 28,
            padding: const EdgeInsets.symmetric(horizontal: 8),
            decoration: BoxDecoration(
              color: isDark ? const Color(0xFF2C323D) : Colors.white,
              borderRadius: BorderRadius.circular(4),
              border: Border.all(color: isDark ? Colors.white24 : Colors.black26),
            ),
            child: DropdownButtonHideUnderline(
              child: DropdownButton<String>(
                value: availableTables.any((t) => t.id == _currentTable.id) ? _currentTable.id : null,
                hint: Text('Current Table ("${_currentTable.displayName}")',
                    style: const TextStyle(fontSize: 11, fontWeight: FontWeight.w600)),
                isDense: true,
                isExpanded: true,
                icon: const Icon(Icons.arrow_drop_down, size: 16),
                items: availableTables.map((t) {
                  return DropdownMenuItem<String>(
                    value: t.id,
                    child: Text('Current Table ("${t.displayName}")',
                        style: const TextStyle(fontSize: 11)),
                  );
                }).toList(),
                onChanged: (id) {
                  if (id != null) {
                    final match = availableTables.firstWhere((t) => t.id == id);
                    setState(() => _currentTable = match);
                  }
                },
              ),
            ),
          ),
        ),

        // Search & Sort bar
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          child: Row(
            children: [
              Expanded(
                child: SizedBox(
                  height: 26,
                  child: TextField(
                    decoration: InputDecoration(
                      hintText: 'Search fields...',
                      hintStyle: const TextStyle(fontSize: 11),
                      prefixIcon: const Icon(Icons.search, size: 14),
                      suffixIcon: _fieldSearchQuery.isNotEmpty
                          ? IconButton(
                              icon: const Icon(Icons.clear, size: 12),
                              onPressed: () => setState(() => _fieldSearchQuery = ''),
                            )
                          : null,
                      contentPadding: EdgeInsets.zero,
                      border: OutlineInputBorder(borderRadius: BorderRadius.circular(4)),
                      isDense: true,
                    ),
                    style: const TextStyle(fontSize: 11),
                    onChanged: (v) => setState(() => _fieldSearchQuery = v),
                  ),
                ),
              ),
              const SizedBox(width: 4),
              Tooltip(
                message: _sortFieldsAsc ? 'Original Field Order' : 'Sort A to Z',
                child: IconButton(
                  icon: Icon(_sortFieldsAsc ? Icons.sort_by_alpha : Icons.sort, size: 16),
                  visualDensity: VisualDensity.compact,
                  onPressed: () => setState(() => _sortFieldsAsc = !_sortFieldsAsc),
                ),
              ),
            ],
          ),
        ),

        // Fields Header: Name | Type
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
          color: isDark ? const Color(0xFF262C36) : Colors.grey.shade200,
          child: const Row(
            children: [
              Expanded(child: Text('Name', style: TextStyle(fontSize: 10, fontWeight: FontWeight.bold))),
              Text('Type', style: TextStyle(fontSize: 10, fontWeight: FontWeight.bold)),
            ],
          ),
        ),

        // Fields List with Drag support
        Expanded(
          child: ListView.builder(
            itemCount: cols.length,
            itemBuilder: (ctx, idx) {
              final col = cols[idx];
              return Draggable<ColumnModel>(
                data: col,
                feedback: Material(
                  elevation: 6,
                  borderRadius: BorderRadius.circular(4),
                  child: Container(
                    padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
                    decoration: BoxDecoration(
                      color: const Color(0xFF1E88E5),
                      borderRadius: BorderRadius.circular(4),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        _fieldIconWidget(col.fieldType, isSelected: true),
                        const SizedBox(width: 6),
                        Text(col.displayName,
                            style: const TextStyle(
                                color: Colors.white, fontWeight: FontWeight.bold, fontSize: 12)),
                      ],
                    ),
                  ),
                ),
                childWhenDragging: Opacity(
                  opacity: 0.35,
                  child: _buildFieldRow(col, isDark),
                ),
                child: InkWell(
                  onTap: () {
                    // Clicking places the field into the body part
                    _placeFieldAt(
                      column: col,
                      pos: Offset(60, _headerPart.height + 40),
                    );
                  },
                  child: _buildFieldRow(col, isDark),
                ),
              );
            },
          ),
        ),

        // Bottom Actions: + New Field & Drag Preferences
        Container(
          padding: const EdgeInsets.all(8),
          decoration: BoxDecoration(
            color: isDark ? const Color(0xFF242A34) : const Color(0xFFF1F1F3),
            border: Border(top: BorderSide(color: isDark ? Colors.white12 : Colors.black12)),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: OutlinedButton.icon(
                      style: OutlinedButton.styleFrom(
                        visualDensity: VisualDensity.compact,
                        padding: const EdgeInsets.symmetric(vertical: 6),
                        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(4)),
                      ),
                      icon: const Icon(Icons.add, size: 14, color: Colors.green),
                      label: const Text('New Field', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
                      // On another solution's table it says where fields
                      // are added instead.
                      onPressed: _showNewFieldDialog,
                    ),
                  ),
                  const SizedBox(width: 6),
                  const Tooltip(
                    message: 'Drag & Drop Help:\nDrag any field to the canvas to place it at that location with your configured label & control preferences.',
                    child: Icon(Icons.help_outline, size: 16, color: Colors.grey),
                  ),
                ],
              ),
              const SizedBox(height: 6),
              // Collapsible Drag Preferences
              InkWell(
                onTap: () => setState(() => _dragPreferencesExpanded = !_dragPreferencesExpanded),
                child: Row(
                  children: [
                    Icon(
                      _dragPreferencesExpanded ? Icons.arrow_drop_down : Icons.arrow_right,
                      size: 16,
                      color: Colors.grey,
                    ),
                    const Text('Drag Preferences',
                        style: TextStyle(fontSize: 10, fontWeight: FontWeight.bold, color: Colors.grey)),
                  ],
                ),
              ),
              if (_dragPreferencesExpanded) ...[
                const SizedBox(height: 6),
                Row(
                  children: [
                    const Text('Placement:', style: TextStyle(fontSize: 10)),
                    const Spacer(),
                    ChoiceChip(
                      label: const Text('Horiz', style: TextStyle(fontSize: 9)),
                      selected: _dragPlacement == 'horizontal',
                      visualDensity: VisualDensity.compact,
                      onSelected: (s) => setState(() => _dragPlacement = 'horizontal'),
                    ),
                    const SizedBox(width: 4),
                    ChoiceChip(
                      label: const Text('Vert', style: TextStyle(fontSize: 9)),
                      selected: _dragPlacement == 'vertical',
                      visualDensity: VisualDensity.compact,
                      onSelected: (s) => setState(() => _dragPlacement = 'vertical'),
                    ),
                  ],
                ),
                const SizedBox(height: 4),
                Row(
                  children: [
                    const Text('Include Label:', style: TextStyle(fontSize: 10)),
                    const Spacer(),
                    Switch(
                      value: _dragIncludeLabel,
                      onChanged: (v) => setState(() => _dragIncludeLabel = v),
                      materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    ),
                  ],
                ),
                const SizedBox(height: 4),
                Row(
                  children: [
                    const Text('Control Style:', style: TextStyle(fontSize: 10)),
                    const SizedBox(width: 6),
                    Expanded(
                      child: DropdownButtonHideUnderline(
                        child: DropdownButton<String>(
                          value: _dragControlStyle,
                          isDense: true,
                          style: TextStyle(fontSize: 10, color: isDark ? Colors.white : Colors.black87),
                          items: const [
                            DropdownMenuItem(value: 'edit_box', child: Text('Edit Box')),
                            DropdownMenuItem(value: 'drop_down_list', child: Text('Drop-down List')),
                            DropdownMenuItem(value: 'pop_up_menu', child: Text('Pop-up Menu')),
                            DropdownMenuItem(value: 'checkbox_set', child: Text('Checkbox Set')),
                            DropdownMenuItem(value: 'radio_button_set', child: Text('Radio Button Set')),
                            DropdownMenuItem(value: 'drop_down_calendar', child: Text('Calendar')),
                          ],
                          onChanged: (v) {
                            if (v != null) setState(() => _dragControlStyle = v);
                          },
                        ),
                      ),
                    ),
                  ],
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildFieldRow(ColumnModel col, bool isDark) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
      decoration: BoxDecoration(
        border: Border(bottom: BorderSide(color: isDark ? Colors.white10 : Colors.black12, width: 0.5)),
      ),
      child: Row(
        children: [
          _fieldIconWidget(col.fieldType),
          const SizedBox(width: 6),
          Expanded(
            child: Text(
              col.displayName,
              style: const TextStyle(fontSize: 11, fontWeight: FontWeight.w500),
              overflow: TextOverflow.ellipsis,
            ),
          ),
          Text(
            _formatFieldType(col.fieldType),
            style: const TextStyle(fontSize: 10, color: Colors.grey),
          ),
        ],
      ),
    );
  }

  Widget _fieldIconWidget(String type, {bool isSelected = false}) {
    final (symbol, color) = switch (type.toLowerCase()) {
      'varchar' || 'text' || 'string' => ('TT', Colors.blue),
      'int' || 'integer' || 'numeric' || 'decimal' || 'double' => ('#', Colors.deepPurple),
      'date' => ('📅', Colors.teal),
      'time' => ('⏱', Colors.amber.shade800),
      'timestamp' => ('⏱📅', Colors.orange),
      'boolean' => ('☑', Colors.green),
      'json' || 'container' => ('🖼', Colors.indigo),
      _ => ('T', Colors.blueGrey),
    };

    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 3, vertical: 1),
      decoration: BoxDecoration(
        color: isSelected ? Colors.white24 : color.withValues(alpha: 0.12),
        borderRadius: BorderRadius.circular(3),
      ),
      child: Text(
        symbol,
        style: TextStyle(
          fontSize: 9,
          fontWeight: FontWeight.bold,
          color: isSelected ? Colors.white : color,
        ),
      ),
    );
  }

  String _formatFieldType(String type) => switch (type.toLowerCase()) {
        'varchar' || 'text' => 'Text',
        'int' || 'integer' => 'Integer',
        'numeric' || 'decimal' => 'Number',
        'date' => 'Date',
        'time' => 'Time',
        'timestamp' => 'Timestamp',
        'boolean' => 'Boolean',
        'json' => 'Container',
        _ => type,
      };

  // ─── Objects Tab ───────────────────────────────────────────────────────────

  Widget _buildObjectsTab(BuildContext context, bool isDark) {
    var objs = List<LayoutObjectModel>.from(_layout.objects);
    if (_objectSearchQuery.isNotEmpty) {
      objs = objs
          .where((o) =>
              (o.name ?? '').toLowerCase().contains(_objectSearchQuery.toLowerCase()) ||
              o.text.toLowerCase().contains(_objectSearchQuery.toLowerCase()) ||
              (o.fieldBinding?.fieldName ?? '').toLowerCase().contains(_objectSearchQuery.toLowerCase()))
          .toList();
    }

    final headerObjs = objs.where((o) => o.y < _headerPart.height).toList();
    final bodyObjs = objs
        .where((o) => o.y >= _headerPart.height && o.y < _headerPart.height + _bodyPart.height)
        .toList();
    final footerObjs = objs.where((o) => o.y >= _headerPart.height + _bodyPart.height).toList();

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.all(8),
          child: SizedBox(
            height: 26,
            child: TextField(
              decoration: InputDecoration(
                hintText: 'Filter objects...',
                hintStyle: const TextStyle(fontSize: 11),
                prefixIcon: const Icon(Icons.search, size: 14),
                contentPadding: EdgeInsets.zero,
                border: OutlineInputBorder(borderRadius: BorderRadius.circular(4)),
                isDense: true,
              ),
              style: const TextStyle(fontSize: 11),
              onChanged: (v) => setState(() => _objectSearchQuery = v),
            ),
          ),
        ),
        Expanded(
          child: ListView(
            children: [
              _buildObjectSection('HEADER', headerObjs, isDark),
              _buildObjectSection('BODY', bodyObjs, isDark),
              _buildObjectSection('FOOTER', footerObjs, isDark),
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildObjectSection(String title, List<LayoutObjectModel> items, bool isDark) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
          color: isDark ? const Color(0xFF262C36) : Colors.grey.shade200,
          child: Row(
            children: [
              Text(title, style: const TextStyle(fontSize: 10, fontWeight: FontWeight.bold)),
              const Spacer(),
              Text('${items.length}', style: const TextStyle(fontSize: 10, color: Colors.grey)),
            ],
          ),
        ),
        if (items.isEmpty)
          const Padding(
            padding: EdgeInsets.symmetric(horizontal: 10, vertical: 6),
            child: Text('(No objects in this part)',
                style: TextStyle(fontSize: 10, fontStyle: FontStyle.italic, color: Colors.grey)),
          )
        else
          ...items.map((obj) {
            final isSelected = obj.id == _selectedObjectId;
            final labelText = obj.type == 'field'
                ? ':: ${obj.fieldBinding?.fieldName ?? "field"}'
                : (obj.text.isNotEmpty ? obj.text : obj.type);

            return InkWell(
              onTap: () => setState(() => _selectedObjectId = obj.id),
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
                decoration: BoxDecoration(
                  color: isSelected
                      ? const Color(0xFF1E88E5).withValues(alpha: 0.15)
                      : Colors.transparent,
                  border: Border(bottom: BorderSide(color: isDark ? Colors.white10 : Colors.black12, width: 0.5)),
                ),
                child: Row(
                  children: [
                    _objectTypeIcon(obj.type),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        labelText,
                        style: TextStyle(
                          fontSize: 11,
                          fontWeight: isSelected ? FontWeight.bold : FontWeight.normal,
                          color: isSelected ? const Color(0xFF1E88E5) : (isDark ? Colors.white : Colors.black87),
                        ),
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                    Text(
                      '${obj.x.round()},${obj.y.round()}',
                      style: const TextStyle(fontSize: 9, color: Colors.grey),
                    ),
                    const SizedBox(width: 4),
                    IconButton(
                      icon: const Icon(Icons.delete_outline, size: 13, color: Colors.red),
                      visualDensity: VisualDensity.compact,
                      padding: EdgeInsets.zero,
                      constraints: const BoxConstraints(maxWidth: 18, maxHeight: 18),
                      onPressed: () {
                        setState(() {
                          _selectedObjectId = obj.id;
                        });
                        _deleteSelectedObject();
                      },
                    ),
                  ],
                ),
              ),
            );
          }),
      ],
    );
  }

  Widget _objectTypeIcon(String type) => switch (type) {
        'field' => const Icon(Icons.input, size: 13, color: Colors.blue),
        'button' => const Icon(Icons.smart_button, size: 13, color: Colors.indigo),
        'portal' => const Icon(Icons.table_chart, size: 13, color: Colors.teal),
        'rect' || 'rounded_rect' || 'oval' || 'line' => const Icon(Icons.crop_square, size: 13, color: Colors.purple),
        _ => const Icon(Icons.title, size: 13, color: Colors.blueGrey),
      };

  // ─── Center Canvas Area ────────────────────────────────────────────────────

  Widget _buildCanvasArea(BuildContext context, bool isDark) {
    final cursorForTool = _activeTool == LayoutTool.pointer
        ? SystemMouseCursors.basic
        : SystemMouseCursors.precise;


    final canvas = MouseRegion(
      cursor: cursorForTool,
      child: ColoredBox(
        color: isDark ? const Color(0xFF171A1E) : const Color(0xFFD6D6D8),
        child: InteractiveViewer(
          constrained: false,
          boundaryMargin: const EdgeInsets.all(120),
          minScale: 0.4,
          panEnabled: _activeTool == LayoutTool.pointer && _selectedObjectId == null && _editingTextObjectId == null,
          child: Padding(
            padding: const EdgeInsets.all(28.0),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                // File4Base Horizontal Part Rail
                _buildPartLabelsGutter(isDark),
                const SizedBox(width: 2),
                // The Canvas Design Sheet
                DragTarget<ColumnModel>(
                  onAcceptWithDetails: (details) {
                    final renderBox = _canvasKey.currentContext?.findRenderObject() as RenderBox?;
                    if (renderBox != null) {
                      final localPos = renderBox.globalToLocal(details.offset);
                      _placeFieldAt(column: details.data, pos: localPos);
                    }
                  },
                  builder: (context, candidateData, rejectedData) {
                    return GestureDetector(
                      key: _canvasKey,
                      onTapDown: (details) {
                        _canvasFocus.requestFocus();
                        _commitInlineEdit();
                        if (_isTabOrderMode) return;
                        // Drawing tools create on tap-up (click) or on drag end.
                        if (_isDrawingTool(_activeTool)) return;
                        if (_activeTool != LayoutTool.pointer &&
                            _activeTool != LayoutTool.format &&
                            _activeTool != LayoutTool.rotate) {
                          _placeObjectFromTool(details.localPosition);
                        }
                      },
                      onTapUp: (details) {
                        if (_isDrawingTool(_activeTool)) {
                          _placeObjectFromTool(details.localPosition);
                        } else if (!_isTabOrderMode && !_isShiftHeld) {
                          // Deselect here, not in onTapDown: onTapDown also fires
                          // (after the press deadline) when the click lands on an
                          // object or a resize handle, which would drop the
                          // selection mid-click and kill a handle drag.
                          setState(() => _selectedObjectId = null);
                        }
                      },
                      // Draw from the pointer-down point, not from where the drag slop was passed.
                      dragStartBehavior: DragStartBehavior.down,
                      onPanStart: _onCanvasPanStart,
                      onPanUpdate: _onCanvasPanUpdate,
                      onPanEnd: _onCanvasPanEnd,
                      child: Container(
                        width: _layout.width,
                        height: _canvasHeight,
                        decoration: BoxDecoration(
                          border: Border.all(color: Colors.black38),
                          boxShadow: const [
                            BoxShadow(color: Colors.black26, blurRadius: 10, offset: Offset(0, 4)),
                          ],
                        ),
                        child: Stack(
                          clipBehavior: Clip.none,
                          children: [
                            Positioned.fill(child: LayoutBackgroundView(layout: _layout)),
                            if (_showGrid)
                              CustomPaint(
                                size: Size(_layout.width, _canvasHeight),
                                painter: _GridPainter(isDark: false),
                              ),
                            // Part Boundaries & Draggable Dividers
                            ..._buildPartDividers(),
                            if (widget.showPageMargins)
                              PageMarginsOverlay(
                                canvasWidth: _layout.width,
                                canvasHeight: _canvasHeight,
                                pageSetup: widget.pageSetup,
                              ),
                            // Layout Objects
                            // A tab or slide control shows the objects of the
                            // panel brought in front.
                            ...() {
                              final off = objectsOffPanel(_layout.objects, selected: _designerPanels);
                              return _layout.objects
                                  .where((o) => !off.contains(o.id))
                                  .map((obj) => _buildCanvasObject(context, obj));
                            }(),
                            if (_marqueeRect != null)
                              Positioned.fromRect(
                                rect: _marqueeRect!,
                                child: IgnorePointer(
                                  child: Container(
                                    decoration: BoxDecoration(
                                      color: const Color(0x141E88E5),
                                      border: Border.all(color: const Color(0xFF1E88E5)),
                                    ),
                                  ),
                                ),
                              ),
                            // Shape being drawn
                            if (_drawRect != null)
                              Positioned.fromRect(
                                rect: _activeTool == LayoutTool.line
                                    ? _lineBox(_drawRect!, _defaultStrokeWidth)
                                    : _drawRect!,
                                child: IgnorePointer(
                                  child: Container(
                                    decoration: _activeTool == LayoutTool.line
                                        ? null
                                        : ShapeDecoration(
                                            color: const Color(0x141E88E5),
                                            shape: _activeTool == LayoutTool.oval
                                                ? const OvalBorder(side: BorderSide(color: Color(0xFF1E88E5)))
                                                : RoundedRectangleBorder(
                                                    side: const BorderSide(color: Color(0xFF1E88E5)),
                                                    borderRadius: BorderRadius.circular(
                                                        _activeTool == LayoutTool.roundedRect ? 8 : 0),
                                                  ),
                                          ),
                                    child: _activeTool == LayoutTool.line
                                        ? LayoutLineView(
                                            obj: LayoutObjectModel(
                                              id: '_draw',
                                              type: 'line',
                                              x: 0,
                                              y: 0,
                                              width: _drawRect!.width,
                                              height: _drawRect!.height,
                                              style: LayoutObjectStyle(borderWidth: _defaultStrokeWidth),
                                            ),
                                            colorOverride: const Color(0xFF1E88E5),
                                          )
                                        : null,
                                  ),
                                ),
                              ),
                            // Live Drag Tooltip
                            if (_resizingPartId != null)
                              Positioned(
                                left: 16,
                                top: _partTop(_resizingPartId!) + _partResizeCurrentHeight + 4,
                                child: Container(
                                  padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
                                  decoration: BoxDecoration(
                                    color: const Color(0xFF1E88E5),
                                    borderRadius: BorderRadius.circular(4),
                                    boxShadow: const [
                                      BoxShadow(color: Colors.black26, blurRadius: 4, offset: Offset(0, 2))
                                    ],
                                  ),
                                  child: Text(
                                    '${_partLabel(_partById(_resizingPartId!)).toUpperCase()}: '
                                    '${_partResizeCurrentHeight.round()} pt',
                                    style: const TextStyle(
                                        color: Colors.white, fontSize: 11, fontWeight: FontWeight.bold),
                                  ),
                                ),
                              ),
                          ],
                        ),
                      ),
                    );
                  },
                ),
              ],
            ),
          ),
        ),
      ),
    );

    if (!_isTabOrderMode && !widget.showTextRuler) return canvas;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (_isTabOrderMode) _buildTabOrderBar(isDark),
        if (widget.showTextRuler)
          File4BaseTextRuler(
            style: activeStyle,
            width: _selectedObject?.width ?? _layout.width,
            onStyleChanged: applyStyle,
          ),
        Expanded(child: canvas),
      ],
    );
  }

  Widget _buildTabOrderBar(bool isDark) {
    final stops = _tabStops.length;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
      color: isDark ? const Color(0xFF263238) : const Color(0xFFFFF8E1),
      child: Row(
        children: [
          const Icon(Icons.keyboard_tab, size: 16, color: Color(0xFFF57C00)),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              stops == 0
                  ? 'Set Tab Order: this layout has no fields or buttons.'
                  : 'Set Tab Order: click the $stops fields and buttons in the order the Tab key should visit them '
                      'in Browse mode (${_tabSequence.length} of $stops set).',
              style: const TextStyle(fontSize: 11, fontWeight: FontWeight.w600),
            ),
          ),
          TextButton.icon(
            icon: const Icon(Icons.auto_fix_high, size: 14),
            label: const Text('Auto (reading order)', style: TextStyle(fontSize: 11)),
            onPressed: stops == 0 ? null : _autoTabOrder,
          ),
          TextButton.icon(
            icon: const Icon(Icons.clear_all, size: 14),
            label: const Text('Clear', style: TextStyle(fontSize: 11)),
            onPressed: stops == 0 ? null : _clearTabOrder,
          ),
          const SizedBox(width: 4),
          FilledButton(
            style: FilledButton.styleFrom(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
              minimumSize: const Size(0, 28),
            ),
            onPressed: () => _setTool(LayoutTool.pointer),
            child: const Text('Done', style: TextStyle(fontSize: 11)),
          ),
        ],
      ),
    );
  }

  // ─── File4Base Horizontal Part Rail (Left Canvas Margin) ──────────────────

  Widget _buildPartLabelsGutter(bool isDark) {
    return Column(
      children: [
        for (final part in _layout.parts) _partTabWidget(part, isDark: isDark),
      ],
    );
  }

  /// Double-clicking a portal opens its setup, which is the same panel the
  /// inspector shows (#36).
  Future<void> _showPortalSetupFromObject(LayoutObjectModel portal) async {
    // Portal Setup lives in the inspector's Data tab, so a double click puts
    // the reader there rather than opening a second copy of it.
    setState(() {
      _selectedObjectId = portal.id;
      _inspectorTab = 2;
    });
  }

  /// Stand-in figures so a chart has a shape on the canvas. They are plainly
  /// made up — the real ones arrive in Browse mode.
  ChartData _sampleChartData(ChartConfigModel config) {
    final series = config.drawnSeries;
    if (series.isEmpty) return const ChartData();
    const sample = [
      ('First', [3.0, 2.0]),
      ('Second', [5.0, 3.0]),
      ('Third', [2.0, 4.0]),
    ];
    return ChartData(
      seriesLabels: [for (final s in series) s.label.isEmpty ? s.field : s.label],
      points: [
        for (final (name, values) in sample)
          ChartPoint(
            category: name,
            values: [for (var i = 0; i < series.length; i++) values[i % values.length]],
          ),
      ],
    );
  }

  /// Chart Setup: what the chart draws and how (#37).
  Future<void> _showChartSetup(LayoutObjectModel object) async {
    final columns = _currentTable.columns.where((c) => !c.isPrimaryKey).toList();
    final summaryColumns = columns.where((c) => c.fieldType == 'SUMMARY').toList();
    final numberColumns =
        columns.where((c) => c.storageType == 'NUMBER' && c.fieldType != 'SUMMARY').toList();

    var config = object.chart;
    final titleCtrl = TextEditingController(text: config.title);

    final saved = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDialogState) {
          final grouped = ChartType.isGrouped(config.chartType);
          // A grouped chart plots summary fields over groups; a scatter plots
          // two plain numbers per record.
          final seriesChoices = grouped ? summaryColumns : numberColumns;
          final categoryChoices = grouped ? columns : numberColumns;

          void edit(ChartConfigModel Function(ChartConfigModel) change) =>
              setDialogState(() => config = change(config));

          return AlertDialog(
            title: const Row(
              children: [
                Icon(Icons.bar_chart, color: Color(0xFF1E88E5)),
                SizedBox(width: 8),
                Text('Chart Setup'),
              ],
            ),
            content: SizedBox(
              width: 560,
              height: 460,
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  SizedBox(
                    width: 300,
                    child: ListView(
                      children: [
                        const Text('Chart type:',
                            style: TextStyle(fontWeight: FontWeight.bold, fontSize: 12)),
                        const SizedBox(height: 4),
                        Wrap(
                          spacing: 5,
                          runSpacing: 4,
                          children: [
                            for (final type in ChartType.all)
                              ChoiceChip(
                                key: ValueKey('chart-type-$type'),
                                label: Text(ChartType.label(type),
                                    style: const TextStyle(fontSize: 11)),
                                selected: config.chartType == type,
                                onSelected: (_) => edit((c) => c.copyWith(chartType: type)),
                              ),
                          ],
                        ),
                        const SizedBox(height: 12),
                        TextField(
                          key: const ValueKey('chart-title'),
                          controller: titleCtrl,
                          decoration: const InputDecoration(
                            labelText: 'Title',
                            border: OutlineInputBorder(),
                            isDense: true,
                          ),
                          style: const TextStyle(fontSize: 12),
                          onChanged: (v) => edit((c) => c.copyWith(title: v)),
                        ),
                        const SizedBox(height: 12),
                        Text(grouped ? 'Group the records by:' : 'Across the bottom:',
                            style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 12)),
                        const SizedBox(height: 4),
                        DropdownButtonFormField<String>(
                          key: const ValueKey('chart-category'),
                          isExpanded: true,
                          initialValue: categoryChoices.any((c) => c.name == config.categoryField)
                              ? config.categoryField
                              : null,
                          decoration:
                              const InputDecoration(border: OutlineInputBorder(), isDense: true),
                          hint: const Text('Choose a field', style: TextStyle(fontSize: 12)),
                          items: [
                            for (final col in categoryChoices)
                              DropdownMenuItem(
                                value: col.name,
                                child: Text('${col.displayName} (${col.fieldType})',
                                    style: const TextStyle(fontSize: 12)),
                              ),
                          ],
                          onChanged: (v) => edit((c) => c.copyWith(categoryField: v)),
                        ),
                        const SizedBox(height: 12),
                        Text(
                          grouped
                              ? (ChartType.isSingleSeries(config.chartType)
                                  ? 'Slice sizes from:'
                                  : 'Series:')
                              : 'Up the side:',
                          style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 12),
                        ),
                        const SizedBox(height: 4),
                        if (seriesChoices.isEmpty)
                          Text(
                            grouped
                                ? 'This table has no summary fields. A chart draws figures worked '
                                    'out over groups, so add a Summary field in Manage Database.'
                                : 'This table has no number fields to plot.',
                            style: TextStyle(fontSize: 10.5, color: Colors.orange.shade800),
                          )
                        else
                          Wrap(
                            spacing: 5,
                            runSpacing: 4,
                            children: [
                              for (final col in seriesChoices)
                                FilterChip(
                                  key: ValueKey('chart-series-${col.name}'),
                                  label: Text(col.displayName,
                                      style: const TextStyle(fontSize: 11)),
                                  selected: config.series.any((s) => s.field == col.name),
                                  onSelected: (on) => edit((c) {
                                    final series = List.of(c.series);
                                    if (on) {
                                      // A pie draws one series, so choosing a
                                      // second replaces the first.
                                      if (ChartType.isSingleSeries(c.chartType) ||
                                          !grouped) {
                                        series.clear();
                                      }
                                      series.add(ChartSeriesModel(
                                          field: col.name, label: col.displayName));
                                    } else {
                                      series.removeWhere((s) => s.field == col.name);
                                    }
                                    return c.copyWith(series: series);
                                  }),
                                ),
                            ],
                          ),
                        const Divider(height: 24),
                        CheckboxListTile(
                          key: const ValueKey('chart-show-values'),
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          title: const Text('Show the figures', style: TextStyle(fontSize: 11.5)),
                          value: config.showValues,
                          onChanged: (v) => edit((c) => c.copyWith(showValues: v ?? true)),
                        ),
                        CheckboxListTile(
                          key: const ValueKey('chart-show-legend'),
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          title: const Text('Show the legend', style: TextStyle(fontSize: 11.5)),
                          value: config.showLegend,
                          onChanged: (v) => edit((c) => c.copyWith(showLegend: v ?? true)),
                        ),
                        if (config.chartType == ChartType.pie)
                          CheckboxListTile(
                            key: const ValueKey('chart-show-percentages'),
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            title: const Text('Show each slice as a percentage',
                                style: TextStyle(fontSize: 11.5)),
                            value: config.showPercentages,
                            onChanged: (v) =>
                                edit((c) => c.copyWith(showPercentages: v ?? false)),
                          ),
                      ],
                    ),
                  ),
                  const VerticalDivider(width: 20),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        const Text('Preview (made-up figures)',
                            style: TextStyle(fontSize: 10.5, color: Colors.grey)),
                        const SizedBox(height: 4),
                        Expanded(
                          child: DecoratedBox(
                            decoration: BoxDecoration(
                              border: Border.all(color: Colors.grey.shade400),
                              borderRadius: BorderRadius.circular(4),
                            ),
                            child: ChartView(
                              key: const ValueKey('chart-setup-preview'),
                              config: config,
                              data: _sampleChartData(config),
                              notice: config.isBound
                                  ? null
                                  : 'Choose a field and a series to see the chart',
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(
                  onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Cancel')),
              FilledButton(
                key: const ValueKey('chart-apply'),
                onPressed: () => Navigator.of(ctx).pop(true),
                child: const Text('Apply'),
              ),
            ],
          );
        },
      ),
    );

    if (saved != true || !mounted) return;
    _pushUndoState();
    setState(() {
      _layout = _layout.copyWith(
        objects: [
          for (final o in _layout.objects)
            if (o.id == object.id) o.copyWith(chartConfig: config.toJson()) else o,
        ],
      );
    });
    _markLayoutDirty();
  }

  /// The layout's parts, three to a row, for the inspector's size boxes.
  List<List<LayoutPartModel>> _partRows() {
    final rows = <List<LayoutPartModel>>[];
    for (var i = 0; i < _layout.parts.length; i += 3) {
      rows.add(_layout.parts.sublist(i, math.min(i + 3, _layout.parts.length)));
    }
    return rows;
  }

  /// What a part's tab reads. A sub-summary names the field it breaks on,
  /// which is how a report says what it groups by (#32).
  String _partLabel(LayoutPartModel? part) {
    if (part == null) return '';
    if (!part.isSubSummary) return LayoutPartType.label(part.type);
    final field = part.breakField;
    if (field == null || field.isEmpty) return 'Sub-summary (no field)';
    final column = _currentTable.columns.where((c) => c.name == field).firstOrNull;
    return 'Sub-summary by ${column?.displayName ?? field}';
  }

  Widget _partTabWidget(LayoutPartModel part, {bool isDark = false}) {
    final isResizing = _resizingPartId == part.id;
    final label = _partLabel(part);
    final isSummary = part.isSummaryPart;

    final accentColor = isResizing
        ? const Color(0xFF0284C7)
        : (isSummary ? const Color(0xFF0369A1) : const Color(0xFF475569));

    return GestureDetector(
      key: ValueKey('part-tab-${part.id}'),
      onDoubleTap: () => _showPartSetupDialog(part.id),
      child: Tooltip(
        message: '$label (${part.height.round()} pt) — double-click to configure',
        child: Container(
          width: 96,
          height: part.height,
          padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
          decoration: BoxDecoration(
            color: isResizing
                ? (isDark ? const Color(0xFF0C4A6E) : const Color(0xFFE0F2FE))
                : (isSummary
                    ? (isDark ? const Color(0xFF1E293B) : const Color(0xFFF0F9FF))
                    : (isDark ? const Color(0xFF1E2430) : const Color(0xFFF1F5F9))),
            border: Border(
              top: BorderSide(color: isDark ? Colors.white12 : const Color(0xFFCBD5E1)),
              left: BorderSide(color: accentColor, width: 3),
              bottom: BorderSide(
                color: isDark ? Colors.white24 : const Color(0xFF94A3B8),
                width: 1.2,
              ),
            ),
          ),
          child: Align(
            alignment: Alignment.topLeft,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  label,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 10,
                    fontWeight: FontWeight.w700,
                    color: isResizing
                        ? (isDark ? const Color(0xFF38BDF8) : const Color(0xFF0369A1))
                        : (isDark ? Colors.white : const Color(0xFF0F172A)),
                  ),
                ),
                if (part.height >= 34)
                  Text(
                    '${part.height.round()} pt',
                    style: TextStyle(
                      fontSize: 9,
                      color: isDark ? Colors.white54 : const Color(0xFF64748B),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  // ─── Draggable Part Dividers ───────────────────────────────────────────────

  List<Widget> _buildPartDividers() {
    final dividers = <Widget>[];
    double bottom = 0;
    for (final part in _layout.parts) {
      bottom += part.height;
      dividers.add(_dividerLine(part: part, yOffset: bottom));
    }
    return dividers;
  }

  Widget _dividerLine({
    required LayoutPartModel part,
    required double yOffset,
  }) {
    final partId = part.id;
    final label = _partLabel(part);
    final isResizing = _resizingPartId == partId;
    return Positioned(
      left: 0,
      right: 0,
      top: yOffset - 7,
      height: 14,
      child: MouseRegion(
        cursor: SystemMouseCursors.resizeUpDown,
        child: GestureDetector(
          behavior: HitTestBehavior.opaque,
          onPanStart: (details) => _onPartResizeStart(partId, details),
          onPanUpdate: _onPartResizeUpdate,
          onPanEnd: _onPartResizeEnd,
          onDoubleTap: () => _showPartSetupDialog(partId),
          child: Stack(
            clipBehavior: Clip.none,
            alignment: Alignment.centerLeft,
            children: [
              // Visible horizontal line across canvas
              Positioned(
                left: 0,
                right: 0,
                top: 6,
                child: Container(
                  height: 1.5,
                  color: isResizing
                      ? const Color(0xFF1E88E5)
                      : const Color(0xFF64B5F6).withValues(alpha: 0.8),
                ),
              ),
              // Draggable Handle Tag on the line
              Positioned(
                left: 4,
                top: 0,
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1.5),
                  decoration: BoxDecoration(
                    color: isResizing ? const Color(0xFF1E88E5) : const Color(0xFFBBDEFB),
                    borderRadius: BorderRadius.circular(3),
                    border: Border.all(color: const Color(0xFF1976D2)),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Icon(Icons.drag_handle,
                          size: 10,
                          color: isResizing ? Colors.white : const Color(0xFF0D47A1)),
                      const SizedBox(width: 3),
                      Text(
                        label.toUpperCase(),
                        style: TextStyle(
                          fontSize: 9,
                          fontWeight: FontWeight.bold,
                          color: isResizing ? Colors.white : const Color(0xFF0D47A1),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  // ─── Interactive Canvas Object with 8-Handle Resizing ──────────────────────

  Widget _buildCanvasObject(BuildContext context, LayoutObjectModel obj) {
    final selectedIds = _selectedIds;
    final isSelected = selectedIds.contains(obj.id);
    final showHandles = selectedIds.length == 1 && isSelected && !_isTabOrderMode && _editingTextObjectId != obj.id;
    const pad = _handlePad;

    // The outer box is larger than the object so the resize handles, which
    // straddle its edge, stay inside the hit-testable area.
    return Positioned(
      left: obj.x - pad,
      top: obj.y - pad,
      width: obj.width + 2 * pad,
      height: obj.height + 2 * pad,
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          Positioned(
            left: pad,
            top: pad,
            width: obj.width,
            height: obj.height,
            child: _buildCanvasObjectBody(context, obj, isSelected),
          ),
          if (showHandles) ..._buildEightResizeHandles(obj),
        ],
      ),
    );
  }

  Widget _buildCanvasObjectBody(BuildContext context, LayoutObjectModel obj, bool isSelected) {
    return GestureDetector(
        behavior: HitTestBehavior.opaque,
        onTap: () => _onObjectTap(obj),
        onSecondaryTapDown: (d) => _showObjectContextMenu(obj, d.globalPosition),
        onPanStart: (details) {
          if (_activeTool != LayoutTool.pointer || _editingTextObjectId == obj.id) return;
          _pushUndoState();
          _dragStart[obj.id] = details.globalPosition;
          _objStartPos.clear();
          if (!_selectedIds.contains(obj.id)) setState(() => _selectedObjectId = obj.id);
          for (final o in _layout.objects.where((o) => _selectedIds.contains(o.id) && !o.isLocked)) {
            _objStartPos[o.id] = Offset(o.x, o.y);
          }
        },
        onPanUpdate: (details) {
          if (_activeTool != LayoutTool.pointer || _editingTextObjectId == obj.id) return;
          final start = _dragStart[obj.id];
          if (start == null || _objStartPos.isEmpty) return;
          final delta = details.globalPosition - start;
          setState(() {
            _layout = _layout.copyWith(
              objects: _layout.objects.map((o) {
                final startPos = _objStartPos[o.id];
                if (startPos == null) return o;
                final newX = _snap((startPos.dx + delta.dx).clamp(0.0, math.max(0.0, _layout.width - o.width)));
                final newY = _snap((startPos.dy + delta.dy).clamp(0.0, 3000.0));
                return o.copyWith(x: newX, y: newY);
              }).toList(),
            );
          });
        },
        onPanEnd: (_) {
          if (_dragStart.remove(obj.id) == null) return;
          _objStartPos.clear();
          _markLayoutDirty();
        },
        child: Stack(
          clipBehavior: Clip.none,
          children: [
            // Body of the Object
            Positioned.fill(child: _buildObjectBody(obj)),
            // In-place text editor (double click / Enter)
            if (_editingTextObjectId == obj.id) Positioned.fill(child: _buildInlineEditor(obj)),
            // Selection outline (drawn over the object so its own line color stays visible)
            if (isSelected && _editingTextObjectId != obj.id)
              Positioned(
                left: -2,
                top: -2,
                right: -2,
                bottom: -2,
                child: IgnorePointer(
                  child: Container(
                    decoration: BoxDecoration(
                      border: Border.all(color: const Color(0xFF1E88E5)),
                    ),
                  ),
                ),
              ),
            // What the button runs, shown under it (Layout mode only)
            if (_isButton(obj))
              Positioned(
                left: 0,
                top: obj.height + 3,
                child: IgnorePointer(
                  child: Container(
                    padding: const EdgeInsets.symmetric(horizontal: 5, vertical: 1),
                    decoration: BoxDecoration(
                      color: obj.action == null ? const Color(0xFFF5F5F5) : const Color(0xFFE3F2FD),
                      borderRadius: BorderRadius.circular(3),
                      border: Border.all(color: obj.action == null ? Colors.black12 : const Color(0xFF90CAF9)),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Icon(obj.action == null ? Icons.touch_app_outlined : Icons.play_arrow,
                            size: 11, color: obj.action == null ? Colors.grey : const Color(0xFF1565C0)),
                        const SizedBox(width: 3),
                        Text(
                          obj.action == null ? 'No action (double click to set up)' : describeButtonAction(obj.action!),
                          style: TextStyle(
                            fontSize: 10,
                            color: obj.action == null ? Colors.grey.shade600 : const Color(0xFF1565C0),
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            // Tab order badge
            if (_isTabOrderMode && obj.isTabStop) _buildTabOrderBadge(obj),
          ],
        ),
    );
  }

  Widget _buildObjectBody(LayoutObjectModel obj) {
    if (obj.isShape) {
      return LayoutShapeView(obj: obj, text: _editingTextObjectId == obj.id ? '' : obj.text);
    }
    if (obj.type == 'line') return LayoutLineView(obj: obj);
    if (obj.type == 'media') {
      return Container(
        decoration: _objectDecoration(obj, false),
        child: obj.media != null ? LayoutMediaView(media: obj.media!) : _buildObjectInner(obj),
      );
    }
    return Container(
      decoration: _objectDecoration(obj, false),
      child: _editingTextObjectId == obj.id ? null : _buildObjectInner(obj),
    );
  }

  Widget _buildInlineEditor(LayoutObjectModel obj) {
    final isLabel = obj.type == 'label';
    return Material(
      color: Colors.white,
      elevation: 2,
      child: CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.escape): _cancelInlineEdit,
          const SingleActivator(LogicalKeyboardKey.enter, meta: true): _commitInlineEdit,
          const SingleActivator(LogicalKeyboardKey.enter, control: true): _commitInlineEdit,
          // Buttons hold a single line: Enter confirms.
          if (!isLabel && !obj.isShape) const SingleActivator(LogicalKeyboardKey.enter): _commitInlineEdit,
        },
        child: TextField(
          controller: _inlineTextCtrl,
          focusNode: _inlineTextFocus,
          maxLines: null,
          expands: true,
          textAlign: layoutTextAlign(obj.style.textAlign),
          textAlignVertical: obj.isShape ? TextAlignVertical.center : TextAlignVertical.top,
          style: layoutTextStyle(obj.style.copyWith(textColor: obj.type == 'button' ? '#000000' : null)),
          decoration: const InputDecoration(
            isDense: true,
            contentPadding: EdgeInsets.symmetric(horizontal: 4, vertical: 4),
            border: OutlineInputBorder(borderSide: BorderSide(color: Color(0xFF1E88E5), width: 1.5)),
            focusedBorder: OutlineInputBorder(borderSide: BorderSide(color: Color(0xFF1E88E5), width: 1.5)),
          ),
          onTapOutside: (_) => _commitInlineEdit(),
        ),
      ),
    );
  }

  Widget _buildTabOrderBadge(LayoutObjectModel obj) {
    final position = _orderedTabStops.indexWhere((o) => o.id == obj.id) + 1;
    final explicit = obj.tabOrder != null;
    final clicked = _tabSequence.contains(obj.id);
    return Positioned(
      left: -10,
      top: -10,
      child: IgnorePointer(
        child: Container(
          constraints: const BoxConstraints(minWidth: 22),
          height: 22,
          padding: const EdgeInsets.symmetric(horizontal: 5),
          alignment: Alignment.center,
          decoration: BoxDecoration(
            color: clicked
                ? const Color(0xFFF57C00)
                : explicit
                    ? const Color(0xFF1E88E5)
                    : Colors.grey.shade500,
            borderRadius: BorderRadius.circular(11),
            border: Border.all(color: Colors.white, width: 1.5),
            boxShadow: const [BoxShadow(color: Colors.black26, blurRadius: 3)],
          ),
          child: Text('$position',
              style: const TextStyle(color: Colors.white, fontSize: 11, fontWeight: FontWeight.bold)),
        ),
      ),
    );
  }

  List<Widget> _buildEightResizeHandles(LayoutObjectModel obj) {
    const handleSize = 10.0;
    const half = handleSize / 2;
    const pad = _handlePad;

    Widget handle(_ResizeHandle handleType, Alignment alignment, MouseCursor cursor) {
      double? left;
      double? right;
      double? top;
      double? bottom;
      switch (handleType) {
        case _ResizeHandle.topLeft:
          left = pad - half;
          top = pad - half;
        case _ResizeHandle.topCenter:
          left = pad + obj.width / 2 - half;
          top = pad - half;
        case _ResizeHandle.topRight:
          right = pad - half;
          top = pad - half;
        case _ResizeHandle.middleRight:
          right = pad - half;
          top = pad + obj.height / 2 - half;
        case _ResizeHandle.bottomRight:
          right = pad - half;
          bottom = pad - half;
        case _ResizeHandle.bottomCenter:
          left = pad + obj.width / 2 - half;
          bottom = pad - half;
        case _ResizeHandle.bottomLeft:
          left = pad - half;
          bottom = pad - half;
        case _ResizeHandle.middleLeft:
          left = pad - half;
          top = pad + obj.height / 2 - half;
      }

      return Positioned(
        left: left,
        right: right,
        top: top,
        bottom: bottom,
        width: handleSize,
        height: handleSize,
        child: MouseRegion(
          cursor: cursor,
          child: GestureDetector(
            behavior: HitTestBehavior.opaque,
            onPanStart: (details) {
              _pushUndoState();
              setState(() {
                _activeResizeHandle = handleType;
                _objResizeStart = details.globalPosition;
                _objResizeStartBounds = Rect.fromLTWH(obj.x, obj.y, obj.width, obj.height);
              });
            },
            onPanUpdate: (details) {
              if (_activeResizeHandle != handleType || _objResizeStartBounds == null) return;
              final delta = details.globalPosition - _objResizeStart;
              final b = _objResizeStartBounds!;
              var newX = b.left;
              var newY = b.top;
              var newW = b.width;
              var newH = b.height;

              switch (handleType) {
                case _ResizeHandle.topLeft:
                  newX = _snap(math.min(b.right - 16, b.left + delta.dx));
                  newY = _snap(math.min(b.bottom - 10, b.top + delta.dy));
                  newW = b.right - newX;
                  newH = b.bottom - newY;
                case _ResizeHandle.topCenter:
                  newY = _snap(math.min(b.bottom - 10, b.top + delta.dy));
                  newH = b.bottom - newY;
                case _ResizeHandle.topRight:
                  newY = _snap(math.min(b.bottom - 10, b.top + delta.dy));
                  newW = _snap(math.max(16.0, b.width + delta.dx));
                  newH = b.bottom - newY;
                case _ResizeHandle.middleRight:
                  newW = _snap(math.max(16.0, b.width + delta.dx));
                case _ResizeHandle.bottomRight:
                  newW = _snap(math.max(16.0, b.width + delta.dx));
                  newH = _snap(math.max(10.0, b.height + delta.dy));
                case _ResizeHandle.bottomCenter:
                  newH = _snap(math.max(10.0, b.height + delta.dy));
                case _ResizeHandle.bottomLeft:
                  newX = _snap(math.min(b.right - 16, b.left + delta.dx));
                  newW = b.right - newX;
                  newH = _snap(math.max(10.0, b.height + delta.dy));
                case _ResizeHandle.middleLeft:
                  newX = _snap(math.min(b.right - 16, b.left + delta.dx));
                  newW = b.right - newX;
              }

              setState(() {
                _layout = _layout.copyWith(
                  objects: _layout.objects
                      .map((o) => o.id == obj.id
                          ? o.copyWith(x: newX, y: newY, width: newW, height: newH)
                          : o)
                      .toList(),
                );
              });
            },
            onPanEnd: (_) {
              setState(() {
                _activeResizeHandle = null;
                _objResizeStartBounds = null;
              });
              _markLayoutDirty();
            },
            child: Container(
              decoration: BoxDecoration(
                color: const Color(0xFF1E88E5),
                border: Border.all(color: Colors.white, width: 1.2),
              ),
            ),
          ),
        ),
      );
    }

    return [
      handle(_ResizeHandle.topLeft, Alignment.topLeft, SystemMouseCursors.resizeUpLeftDownRight),
      handle(_ResizeHandle.topCenter, Alignment.topCenter, SystemMouseCursors.resizeUpDown),
      handle(_ResizeHandle.topRight, Alignment.topRight, SystemMouseCursors.resizeUpRightDownLeft),
      handle(_ResizeHandle.middleRight, Alignment.centerRight, SystemMouseCursors.resizeLeftRight),
      handle(_ResizeHandle.bottomRight, Alignment.bottomRight, SystemMouseCursors.resizeUpLeftDownRight),
      handle(_ResizeHandle.bottomCenter, Alignment.bottomCenter, SystemMouseCursors.resizeUpDown),
      handle(_ResizeHandle.bottomLeft, Alignment.bottomLeft, SystemMouseCursors.resizeUpRightDownLeft),
      handle(_ResizeHandle.middleLeft, Alignment.centerLeft, SystemMouseCursors.resizeLeftRight),
    ];
  }

  BoxDecoration _objectDecoration(LayoutObjectModel obj, bool isSelected) {
    var bg = Colors.transparent;
    final fill = parseLayoutColor(obj.style.fillColor);
    if (fill != null) {
      bg = fill;
    } else if (obj.type == 'button') {
      bg = const Color(0xFF1E88E5);
    } else if (obj.type == 'portal' || obj.type == 'tab_control' || obj.type == 'chart') {
      bg = const Color(0xFFFAFAFA);
    }

    final borderColor = isSelected ? const Color(0xFF1E88E5) : _parseBorderColor(obj);
    final borderWidth = isSelected ? 2.0 : obj.style.borderWidth;
    return BoxDecoration(
      color: bg,
      borderRadius: BorderRadius.circular(obj.style.cornerRadius),
      border: borderWidth <= 0 ? null : Border.all(color: borderColor, width: borderWidth),
    );
  }

  Color _parseBorderColor(LayoutObjectModel obj) => parseLayoutColor(obj.style.borderColor) ?? Colors.black26;

  Widget _buildObjectInner(LayoutObjectModel obj) {
    switch (obj.type) {
      case 'label':
        return Container(
          decoration: layoutBoxDecoration(obj.style),
          padding: EdgeInsets.only(
            left: 4 + obj.style.indentLeft,
            right: 4 + obj.style.indentRight,
          ),
          child: Align(
            alignment: _getAlignment(obj.style.textAlign),
            child: Text(
              applyLayoutTextCase(obj.text.isEmpty ? '(Label)' : obj.text, obj.style.textCase),
              textAlign: layoutTextAlign(obj.style.textAlign),
              style: layoutTextStyle(obj.style),
              overflow: TextOverflow.clip,
            ),
          ),
        );

      case 'field':
        final cStyle = obj.fieldBinding?.controlStyle ?? 'edit_box';
        final fill = parseLayoutColor(obj.style.fillColor) ?? Colors.white;
        return Container(
          padding: EdgeInsets.only(
            left: 8 + obj.style.indentLeft,
            right: 8 + obj.style.indentRight,
            top: 4,
            bottom: 4,
          ),
          decoration: BoxDecoration(
            color: fill,
            borderRadius: BorderRadius.circular(3),
            border: Border.all(color: Colors.black26),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  applyLayoutTextCase(
                    ':: ${obj.fieldBinding?.qualifiedName ?? "field"}',
                    obj.style.textCase,
                  ),
                  textAlign: layoutTextAlign(obj.style.textAlign),
                  style: layoutTextStyle(obj.style, fallbackColor: Colors.blueGrey),
                  overflow: TextOverflow.ellipsis,
                ),
              ),
              // A field read through a relationship, rather than from the
              // record in hand (#36).
              if (obj.fieldBinding?.isRelated ?? false)
                const Padding(
                  padding: EdgeInsets.only(right: 2),
                  child: Icon(Icons.link, size: 12, color: Colors.indigo),
                ),
              // A migrated field Browse mode cannot read: say so here too.
              if (layoutFieldUnreadableNotice(obj.fieldBinding) case final notice?)
                Tooltip(
                  message: notice,
                  child: const Icon(Icons.warning_amber_rounded, size: 12, color: Colors.orange),
                ),
              if (cStyle == 'drop_down_list' || cStyle == 'pop_up_menu')
                const Icon(Icons.arrow_drop_down, size: 16, color: Colors.grey)
              else if (cStyle == 'checkbox_set')
                const Icon(Icons.check_box_outlined, size: 14, color: Colors.grey)
              else if (cStyle == 'drop_down_calendar')
                const Icon(Icons.calendar_today, size: 12, color: Colors.grey),
            ],
          ),
        );

      case 'button':
        return Center(
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 6),
            child: Text(
              obj.text.isEmpty ? 'Button' : obj.text,
              style: layoutTextStyle(obj.style, fallbackColor: Colors.white)
                  .copyWith(fontWeight: obj.style.fontWeight == 'bold' ? FontWeight.bold : FontWeight.w600),
              overflow: TextOverflow.ellipsis,
            ),
          ),
        );

      case 'popover_button':
        return Container(
          padding: const EdgeInsets.symmetric(horizontal: 8),
          alignment: Alignment.center,
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(obj.text.isEmpty ? 'Popover' : obj.text,
                  style: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600)),
              const SizedBox(width: 4),
              const Icon(Icons.arrow_drop_down, size: 16),
            ],
          ),
        );

      case 'button_bar':
        return const Row(
          children: [
            Expanded(child: Center(child: Text('Segment 1', style: TextStyle(fontSize: 11)))),
            VerticalDivider(width: 1),
            Expanded(child: Center(child: Text('Segment 2', style: TextStyle(fontSize: 11)))),
            VerticalDivider(width: 1),
            Expanded(child: Center(child: Text('Segment 3', style: TextStyle(fontSize: 11)))),
          ],
        );

      case 'tab_control' || 'slide_control' when obj.tabs.isNotEmpty:
        return LayoutPanelControlView(
          obj: obj,
          selected: _designerPanels[obj.id] ?? obj.defaultPanel,
          onSelect: (i) => setState(() => _designerPanels[obj.id] = i),
        );

      case 'tab_control':
        return Column(
          children: [
            Container(
              height: 24,
              color: Colors.grey.shade200,
              child: Row(
                children: [
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 10),
                    alignment: Alignment.center,
                    color: Colors.white,
                    child: const Text('Tab 1', style: TextStyle(fontSize: 10, fontWeight: FontWeight.bold)),
                  ),
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 10),
                    alignment: Alignment.center,
                    child: const Text('Tab 2', style: TextStyle(fontSize: 10, color: Colors.grey)),
                  ),
                ],
              ),
            ),
            const Expanded(
              child: Center(
                child: Text('Tab Panel Content', style: TextStyle(fontSize: 10, color: Colors.grey)),
              ),
            ),
          ],
        );

      case 'portal':
        final portal = obj.portal;
        final target = _targetOf(portal.relationshipId, portal.occurrence, side: portal.relationshipSide);
        final rowHeight = portal.effectiveRowHeight(obj.height);
        return Padding(
          padding: const EdgeInsets.all(6),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  const Icon(Icons.table_rows, size: 13, color: Colors.indigo),
                  const SizedBox(width: 4),
                  Expanded(
                    child: Text(
                      target != null
                          ? '${target.occurrence.name} · ${portal.rowCount} rows'
                          : (obj.text.isNotEmpty ? obj.text : 'Related Portal'),
                      style: const TextStyle(
                          fontSize: 11, fontWeight: FontWeight.bold, color: Colors.indigo),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ],
              ),
              const Divider(height: 8),
              Expanded(
                child: target == null
                    ? const Center(
                        child: Text('Choose a relationship in Portal Setup',
                            style: TextStyle(fontSize: 10, color: Colors.grey)),
                      )
                    // The first row is the band the fields are drawn in; the
                    // ones below it show how far the rows repeat.
                    : CustomPaint(
                        painter: _PortalRowsPainter(rowHeight: rowHeight),
                        child: const SizedBox.expand(),
                      ),
              ),
            ],
          ),
        );

      case 'chart':
        final chart = obj.chart;
        if (!chart.isBound) {
          return const Center(
            child: Padding(
              padding: EdgeInsets.all(8),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(Icons.bar_chart, size: 26, color: Colors.indigo),
                  SizedBox(height: 4),
                  Text('Choose a field and a series in Chart Setup',
                      textAlign: TextAlign.center,
                      style: TextStyle(fontSize: 9.5, color: Colors.grey)),
                ],
              ),
            ),
          );
        }
        // On the canvas a chart is drawn with made-up figures, so its shape
        // and its labels can be judged without leaving Layout mode (#37).
        return ChartView(
          config: chart,
          data: _sampleChartData(chart),
        );

      case 'web_viewer':
        final wvLabel = (obj.urlFormula != null && obj.urlFormula!.isNotEmpty)
            ? 'fx: ${obj.urlFormula}'
            : (obj.text.isNotEmpty ? obj.text : 'https://...');
        return ColoredBox(
          color: Colors.white,
          child: Column(
            children: [
              Container(
                height: 20,
                color: Colors.grey.shade100,
                padding: const EdgeInsets.symmetric(horizontal: 6),
                child: Row(
                  children: [
                    const Icon(Icons.language, size: 12, color: Colors.blue),
                    const SizedBox(width: 4),
                    Expanded(
                      child: Text(wvLabel,
                          style: const TextStyle(fontSize: 9, color: Colors.grey),
                          overflow: TextOverflow.ellipsis),
                    ),
                  ],
                ),
              ),
              const Expanded(
                child: Center(
                  child: Text('Web Viewer Window', style: TextStyle(fontSize: 10, color: Colors.grey)),
                ),
              ),
            ],
          ),
        );

      case 'media':
        return const Center(child: Icon(Icons.image_not_supported_outlined, color: Colors.grey));

      default:
        return Center(child: Text(obj.type, style: const TextStyle(fontSize: 10)));
    }
  }

  Alignment _getAlignment(String align) => switch (align) {
        'right' => Alignment.centerRight,
        'center' => Alignment.center,
        _ => Alignment.centerLeft,
      };

  // ─── Right Inspector ───────────────────────────────────────────────────────

  Widget _buildRightInspector(BuildContext context, bool isDark) {
    final sel = _selectedObject;
    final bg = isDark ? const Color(0xFF1E232B) : const Color(0xFFF9F9FA);

    return ColoredBox(
      color: bg,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // Inspector 4 Tabs: Position | Styles | Data | Text
          Container(
            height: 38,
            decoration: BoxDecoration(
              color: isDark ? const Color(0xFF262C36) : const Color(0xFFECEEF1),
              border: Border(bottom: BorderSide(color: isDark ? Colors.white12 : Colors.black12)),
            ),
            child: Row(
              children: [
                _inspectorTabBtn(0, Icons.straighten, 'Position & Geometry', isDark),
                _inspectorTabBtn(1, Icons.palette_outlined, 'Appearance & Styles', isDark),
                _inspectorTabBtn(2, Icons.storage_outlined, 'Data Binding', isDark),
                _inspectorTabBtn(3, Icons.text_fields, 'Typography & Text', isDark),
              ],
            ),
          ),

          Expanded(
            child: sel == null
                ? _buildLayoutInspector(context, isDark)
                : _buildActiveInspectorTab(context, sel, isDark),
          ),
        ],
      ),
    );
  }

  Widget _inspectorTabBtn(int index, IconData icon, String tip, bool isDark) {
    final isSelected = _inspectorTab == index;
    return Expanded(
      child: Tooltip(
        message: tip,
        child: InkWell(
          onTap: () => setState(() => _inspectorTab = index),
          child: Container(
            alignment: Alignment.center,
            decoration: BoxDecoration(
              color: isSelected ? (isDark ? const Color(0xFF1E232B) : const Color(0xFFF9F9FA)) : Colors.transparent,
              border: isSelected
                  ? const Border(top: BorderSide(color: Color(0xFF1E88E5), width: 2))
                  : null,
            ),
            child: Icon(
              icon,
              size: 16,
              color: isSelected ? const Color(0xFF1E88E5) : (isDark ? Colors.white60 : Colors.black54),
            ),
          ),
        ),
      ),
    );
  }

  /// Shown in the inspector when no object is selected: the properties of
  /// the layout itself.
  Widget _buildLayoutInspector(BuildContext context, bool isDark) {
    final bgImage = _layout.backgroundImage;
    return ListView(
      padding: const EdgeInsets.all(12),
      children: [
        Row(
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
              decoration: BoxDecoration(
                color: const Color(0xFF1E88E5).withValues(alpha: 0.15),
                borderRadius: BorderRadius.circular(4),
              ),
              child: const Text('LAYOUT',
                  style: TextStyle(fontWeight: FontWeight.bold, fontSize: 10, color: Color(0xFF1E88E5))),
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(_layout.name,
                  overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 12, fontWeight: FontWeight.bold)),
            ),
          ],
        ),
        const SizedBox(height: 6),
        const Text('Click an object on the canvas to inspect it instead.',
            style: TextStyle(color: Colors.grey, fontSize: 10)),
        const Divider(height: 24),

        _inspectorSectionTitle('LAYOUT SIZE'),
        Row(
          children: [
            _numField('Width', _layout.width, (v) {
              if (v < 200) return;
              _editLayout((l) => l.copyWith(width: v.roundToDouble()));
            }, objectId: 'layout'),
            const SizedBox(width: 8),
            _numField('Height', _layout.height, (v) => _setLayoutHeight(v.roundToDouble()), objectId: 'layout'),
          ],
        ),
        const SizedBox(height: 8),
        // One box per band the layout actually has, by id: a report has more
        // than one sub-summary, and a sheet of labels has nothing but a body
        // (#32, #33).
        for (final row in _partRows())
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Row(
              children: [
                for (final (i, part) in row.indexed) ...[
                  if (i > 0) const SizedBox(width: 8),
                  _numField(
                    _partLabel(part),
                    part.height,
                    (v) => _setPartHeight(part.id, v),
                    objectId: 'layout',
                  ),
                ],
                for (var i = row.length; i < 3; i++) ...[
                  const SizedBox(width: 8),
                  const Expanded(child: SizedBox.shrink()),
                ],
              ],
            ),
          ),
        const SizedBox(height: 4),
        Text(
          _layout.isLabels
              ? 'A sheet of labels is nothing but labels: this is the size of one.'
              : 'The layout ends at the bottom of the last part. Height changes the body.',
          style: const TextStyle(color: Colors.grey, fontSize: 10),
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('BACKGROUND COLOR'),
        _colorPicker(
          key: 'layout-bg',
          ownerId: _layout.id,
          current: _layout.backgroundColor,
          allowNone: true,
          onPick: (c) => _editLayout(
              (l) => c == null ? l.copyWith(clearBackgroundColor: true) : l.copyWith(backgroundColor: c)),
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('BACKGROUND PICTURE'),
        if (bgImage != null) ...[
          Row(
            children: [
              const Icon(Icons.image_outlined, size: 14, color: Colors.grey),
              const SizedBox(width: 6),
              Expanded(child: Text(bgImage.name, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 11))),
            ],
          ),
          const SizedBox(height: 8),
          _inspectorDropdown<String>(
            label: 'Fit',
            value: const {'cover', 'contain', 'fill', 'tile'}.contains(bgImage.fit) ? bgImage.fit : 'cover',
            items: const {'cover': 'Fill the layout (crop)', 'contain': 'Fit inside', 'fill': 'Stretch', 'tile': 'Tile'},
            onChanged: (v) => _editLayout((l) => l.copyWith(backgroundImage: l.backgroundImage?.copyWith(fit: v))),
          ),
          const SizedBox(height: 8),
        ],
        Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            _actionBtn(Icons.image_outlined, bgImage == null ? 'Choose Picture...' : 'Replace...', _pickBackgroundImage),
            if (bgImage != null)
              _actionBtn(Icons.delete_outline, 'Remove', () => _editLayout((l) => l.copyWith(clearBackgroundImage: true))),
          ],
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('SCRIPT TRIGGERS'),
        FutureBuilder<List<ScriptModel>>(
          future: _scriptsFuture ??= widget.apiClient.listScripts().catchError((_) => <ScriptModel>[]),
          builder: (context, snap) {
            final scripts = snap.data ?? const <ScriptModel>[];
            Widget trigger(String label, ButtonActionModel? current, void Function(ScriptModel?) onPick) {
              final ids = scripts.map((s) => s.id).toSet();
              final value = current?.scriptId != null && ids.contains(current!.scriptId) ? current.scriptId! : '';
              return _inspectorDropdown<String>(
                label: label,
                value: value,
                items: {
                  '': snap.connectionState == ConnectionState.waiting ? 'Loading scripts...' : '(None)',
                  for (final sc in scripts) sc.id: sc.name,
                  if (current?.scriptId != null && !ids.contains(current!.scriptId) && snap.hasData)
                    current.scriptId!: '${current.scriptName ?? current.scriptId} (missing)',
                },
                onChanged: (id) => onPick(scripts.where((sc) => sc.id == id).firstOrNull),
              );
            }

            return Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                trigger(
                  'OnLayoutEnter',
                  _layout.onLayoutEnter,
                  (sc) => _editLayout((l) => sc == null
                      ? l.copyWith(clearOnLayoutEnter: true)
                      : l.copyWith(onLayoutEnter: ButtonActionModel.performScript(id: sc.id, name: sc.name))),
                ),
                const SizedBox(height: 8),
                trigger(
                  'OnLayoutExit',
                  _layout.onLayoutExit,
                  (sc) => _editLayout((l) => sc == null
                      ? l.copyWith(clearOnLayoutExit: true)
                      : l.copyWith(onLayoutExit: ButtonActionModel.performScript(id: sc.id, name: sc.name))),
                ),
                const SizedBox(height: 4),
                const Text('Run in Browse mode when this layout is shown, and when you go to another layout.',
                    style: TextStyle(color: Colors.grey, fontSize: 10)),
                ..._storedLayoutTriggers(snap.hasData ? scripts.map((s) => s.id).toSet() : null),
              ],
            );
          },
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('TRANSITION EFFECT'),
        _inspectorDropdown<String>(
          label: 'When the layout is shown',
          value: kLayoutTransitions.containsKey(_layout.transition) ? _layout.transition : 'none',
          items: kLayoutTransitions,
          onChanged: (v) => _editLayout((l) => l.copyWith(transition: v)),
        ),
      ],
    );
  }

  Widget _inspectorDropdown<T>({
    required String label,
    required T value,
    required Map<T, String> items,
    required ValueChanged<T> onChanged,
  }) {
    return DropdownButtonFormField<T>(
      key: ValueKey('${_layout.id}-dd-$label-$value'),
      initialValue: value,
      isExpanded: true,
      style: TextStyle(fontSize: 11, color: Theme.of(context).colorScheme.onSurface),
      decoration: InputDecoration(
        labelText: label,
        isDense: true,
        border: const OutlineInputBorder(),
        contentPadding: const EdgeInsets.symmetric(horizontal: 8, vertical: 8),
      ),
      items: [
        for (final e in items.entries)
          DropdownMenuItem<T>(value: e.key, child: Text(e.value, overflow: TextOverflow.ellipsis)),
      ],
      onChanged: (v) {
        if (v != null && v != value) onChanged(v);
      },
    );
  }

  /// Picks the picture drawn behind the whole layout.
  Future<void> _pickBackgroundImage() async {
    final picked = await SolutionStorageService.pickFile(allowedExtensions: _mediaExtensions['image']!);
    if (picked == null || !mounted) return;
    if (picked.bytes.length > LayoutDesignerWidget.maxMediaBytes) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text('"${picked.name}" is ${(picked.bytes.length / 1048576).toStringAsFixed(1)} MB. '
            'The limit for pictures embedded in a layout is ${LayoutDesignerWidget.maxMediaBytes ~/ 1048576} MB.'),
        backgroundColor: Colors.red,
      ));
      return;
    }
    final ext = picked.name.contains('.') ? picked.name.split('.').last.toLowerCase() : '';
    _editLayout((l) => l.copyWith(
          backgroundImage: LayoutMediaModel(
            kind: 'image',
            name: picked.name,
            mimeType: _mimeFor(ext),
            data: base64Encode(picked.bytes),
            fit: l.backgroundImage?.fit ?? 'cover',
          ),
        ));
  }

  Widget _buildActiveInspectorTab(BuildContext context, LayoutObjectModel sel, bool isDark) {
    return switch (_inspectorTab) {
      0 => _buildPositionTab(sel, isDark),
      1 => _buildAppearanceTab(sel, isDark),
      2 => _buildDataTab(sel, isDark),
      _ => _buildTypographyTab(sel, isDark),
    };
  }

  // Tab 0: Position & Geometry
  Widget _buildPositionTab(LayoutObjectModel sel, bool isDark) {
    return ListView(
      padding: const EdgeInsets.all(12),
      children: [
        // Object Type Badge
        Row(
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
              decoration: BoxDecoration(
                color: const Color(0xFF1E88E5).withValues(alpha: 0.15),
                borderRadius: BorderRadius.circular(4),
              ),
              child: Text(
                sel.type.toUpperCase(),
                style: const TextStyle(fontWeight: FontWeight.bold, fontSize: 10, color: Color(0xFF1E88E5)),
              ),
            ),
            const Spacer(),
            IconButton(
              icon: const Icon(Icons.copy, size: 14),
              tooltip: 'Duplicate (Cmd+D)',
              onPressed: _duplicateSelectedObject,
            ),
            IconButton(
              icon: const Icon(Icons.delete_outline, size: 15, color: Colors.red),
              tooltip: 'Delete',
              onPressed: _deleteSelectedObject,
            ),
          ],
        ),
        const SizedBox(height: 10),

        // Position & Coordinates
        _inspectorSectionTitle('POSITION'),
        Row(
          children: [
            _numField('Left (X)', sel.x, (v) => _editSelected((sel) => sel.copyWith(x: v))),
            const SizedBox(width: 8),
            _numField('Top (Y)', sel.y, (v) => _editSelected((sel) => sel.copyWith(y: v))),
          ],
        ),
        const SizedBox(height: 8),
        Row(
          children: [
            _numField('Right', sel.x + sel.width, (v) => _editSelected((sel) => sel.copyWith(width: math.max(10, v - sel.x)))),
            const SizedBox(width: 8),
            _numField('Bottom', sel.y + sel.height, (v) => _editSelected((sel) => sel.copyWith(height: math.max(4, v - sel.y)))),
          ],
        ),
        const SizedBox(height: 8),
        Row(
          children: [
            _numField('Width', sel.width, (v) => _editSelected((sel) => sel.copyWith(width: math.max(10, v)))),
            const SizedBox(width: 8),
            _numField('Height', sel.height, (v) => _editSelected((sel) => sel.copyWith(height: math.max(4, v)))),
          ],
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('BEHAVIOR'),
        // A calculation: when it is true on the record shown, Browse mode
        // hides the object, as FileMaker's "Hide object when".
        _calculationRow(
          field: _InspectorTextField(
            key: ValueKey('${sel.id}-hide-when'),
            value: sel.hideWhen ?? '',
            label: 'Hide object when',
            onSubmitted: (v) => _editSelected((o) =>
                v.trim().isEmpty ? o.copyWith(clearHideWhen: true) : o.copyWith(hideWhen: v.trim())),
          ),
          key: ValueKey('${sel.id}-hide-when-calc'),
          initial: sel.hideWhen ?? '',
          onChosen: (v) => _editSelected((o) =>
              v.trim().isEmpty ? o.copyWith(clearHideWhen: true) : o.copyWith(hideWhen: v.trim())),
        ),
        if (sel.fieldBinding != null) ...[
          const SizedBox(height: 8),
          _InspectorTextField(
            key: ValueKey('${sel.id}-placeholder'),
            value: sel.fieldBinding!.placeholder ?? '',
            label: 'Placeholder text',
            onSubmitted: (v) => _editSelected((o) => o.copyWith(
                fieldBinding: v.isEmpty
                    ? o.fieldBinding!.copyWith(clearPlaceholder: true)
                    : o.fieldBinding!.copyWith(placeholder: v))),
          ),
        ],

        const Divider(height: 24),
        _inspectorSectionTitle('AUTOSIZING (ANCHORS)'),
        _buildAutosizingBox(sel),

        const Divider(height: 24),
        _inspectorSectionTitle('ARRANGE & ALIGN'),
        Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            _actionBtn(Icons.align_horizontal_left, 'Left', () => _alignSelected('left')),
            _actionBtn(Icons.align_horizontal_center, 'Center', () => _alignSelected('center')),
            _actionBtn(Icons.align_horizontal_right, 'Right', () => _alignSelected('right')),
            _actionBtn(Icons.align_vertical_top, 'Top', () => _alignSelected('top')),
            _actionBtn(Icons.align_vertical_center, 'Middle', () => _alignSelected('middle')),
            _actionBtn(Icons.align_vertical_bottom, 'Bottom', () => _alignSelected('bottom')),
            _actionBtn(Icons.flip_to_front, 'Bring Front', _bringToFront),
            _actionBtn(Icons.flip_to_back, 'Send Back', _sendToBack),
          ],
        ),
      ],
    );
  }

  Widget _buildAutosizingBox(LayoutObjectModel sel) {
    final anchors = sel.anchors ?? {'top': true, 'bottom': false, 'left': true, 'right': false};

    Widget anchorPin(String key, IconData icon) {
      final isPinned = anchors[key] == true;
      return InkWell(
        onTap: () {
          final updated = Map<String, bool>.from(anchors);
          updated[key] = !isPinned;
          _editSelected((sel) => sel.copyWith(anchors: updated));
        },
        child: Container(
          width: 22,
          height: 22,
          decoration: BoxDecoration(
            color: isPinned ? const Color(0xFF1E88E5) : Colors.grey.shade300,
            borderRadius: BorderRadius.circular(3),
          ),
          child: Icon(icon, size: 14, color: isPinned ? Colors.white : Colors.black54),
        ),
      );
    }

    return Center(
      child: Container(
        width: 120,
        height: 80,
        decoration: BoxDecoration(
          color: Colors.grey.shade100,
          border: Border.all(color: Colors.grey.shade400),
          borderRadius: BorderRadius.circular(4),
        ),
        child: Stack(
          alignment: Alignment.center,
          children: [
            Positioned(top: 4, child: anchorPin('top', Icons.arrow_upward)),
            Positioned(bottom: 4, child: anchorPin('bottom', Icons.arrow_downward)),
            Positioned(left: 4, child: anchorPin('left', Icons.arrow_back)),
            Positioned(right: 4, child: anchorPin('right', Icons.arrow_forward)),
            Container(
              width: 44,
              height: 28,
              decoration: BoxDecoration(
                color: Colors.white,
                border: Border.all(color: Colors.black26),
                borderRadius: BorderRadius.circular(2),
              ),
              child: const Center(child: Text('Object', style: TextStyle(fontSize: 8))),
            ),
          ],
        ),
      ),
    );
  }

  // Tab 1: Appearance & Styles
  static const _palette = <String, String>{
    '#FFFFFF': 'White',
    '#F5F5F7': 'Light Grey',
    '#9E9E9E': 'Grey',
    '#616161': 'Dark Grey',
    '#000000': 'Black',
    '#1E88E5': 'Blue',
    '#0D47A1': 'Navy',
    '#00ACC1': 'Cyan',
    '#2E7D32': 'Green',
    '#F59E0B': 'Amber',
    '#F57C00': 'Orange',
    '#EF4444': 'Red',
    '#8E24AA': 'Purple',
    '#21262D': 'Dark',
  };

  Widget _buildAppearanceTab(LayoutObjectModel sel, bool isDark) {
    final isLine = sel.type == 'line';
    final hasCorners = sel.type != 'oval' && sel.type != 'line' && sel.type != 'rect';
    final canHoldMedia = sel.isShape || sel.type == 'media';

    return ListView(
      padding: const EdgeInsets.all(12),
      children: [
        if (!isLine) ...[
          _inspectorSectionTitle('FILL COLOR'),
          _colorPicker(
            key: 'fill',
            ownerId: sel.id,
            current: sel.style.fillColor,
            allowNone: true,
            onPick: (c) => _editSelected((sel) => sel.copyWith(
              style: c == null ? sel.style.copyWith(clearFillColor: true) : sel.style.copyWith(fillColor: c),
            )),
          ),
          const Divider(height: 24),
        ],
        _inspectorSectionTitle(isLine ? 'LINE COLOR' : 'LINE (BORDER) COLOR'),
        _colorPicker(
          key: 'border',
          ownerId: sel.id,
          current: sel.style.borderColor,
          allowNone: !isLine,
          onPick: (c) => _editSelected((sel) => sel.copyWith(
            style: c == null ? sel.style.copyWith(clearBorderColor: true) : sel.style.copyWith(borderColor: c),
          )),
        ),
        const SizedBox(height: 12),
        _inspectorSectionTitle(isLine ? 'LINE WIDTH' : 'LINE WIDTH & CORNERS'),
        Row(
          children: [
            Expanded(
              child: Slider(
                value: sel.style.borderWidth.clamp(0.0, 12.0),
                max: 12,
                divisions: 24,
                label: '${sel.style.borderWidth} pt',
                onChanged: (v) => _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(borderWidth: v))),
              ),
            ),
            SizedBox(
              width: 44,
              child: Text('${sel.style.borderWidth.toStringAsFixed(1)} pt', style: const TextStyle(fontSize: 11)),
            ),
          ],
        ),
        if (hasCorners)
          Row(
            children: [
              _numField('Corner radius', sel.style.cornerRadius, (v) {
                _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(cornerRadius: math.max(0, v))));
              }, objectId: sel.id),
            ],
          ),
        if (canHoldMedia) ...[
          const Divider(height: 24),
          _inspectorSectionTitle('PICTURE / CONTENT'),
          if (sel.media == null)
            const Text('Nothing inserted. Use Insert > Picture, PDF, Audio/Video or File with this object selected.',
                style: TextStyle(fontSize: 11, color: Colors.grey))
          else ...[
            Row(
              children: [
                Icon(switch (sel.media!.kind) {
                  'image' => Icons.image_outlined,
                  'pdf' => Icons.picture_as_pdf_outlined,
                  'video' => Icons.movie_outlined,
                  'audio' => Icons.audiotrack_outlined,
                  _ => Icons.insert_drive_file_outlined,
                }, size: 16, color: Colors.blueGrey),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(sel.media!.name, style: const TextStyle(fontSize: 11), overflow: TextOverflow.ellipsis),
                ),
                IconButton(
                  tooltip: 'Remove',
                  icon: const Icon(Icons.delete_outline, size: 16, color: Colors.red),
                  onPressed: () {
                    _pushUndoState();
                    _editSelected((sel) => sel.copyWith(clearMedia: true));
                  },
                ),
              ],
            ),
            if (sel.media!.isImage)
              DropdownButtonFormField<String>(
                initialValue: sel.media!.fit,
                decoration: const InputDecoration(labelText: 'Fit', border: OutlineInputBorder(), isDense: true),
                items: const [
                  DropdownMenuItem(value: 'contain', child: Text('Fit inside (keep proportions)', style: TextStyle(fontSize: 11))),
                  DropdownMenuItem(value: 'cover', child: Text('Fill and crop', style: TextStyle(fontSize: 11))),
                  DropdownMenuItem(value: 'fill', child: Text('Stretch', style: TextStyle(fontSize: 11))),
                ],
                onChanged: (v) {
                  if (v != null) _editSelected((sel) => sel.copyWith(media: sel.media!.copyWith(fit: v)));
                },
              ),
          ],
          const SizedBox(height: 8),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              _actionBtn(Icons.image_outlined, 'Picture...', () => insertMedia('image')),
              _actionBtn(Icons.picture_as_pdf_outlined, 'PDF...', () => insertMedia('pdf')),
              _actionBtn(Icons.movie_outlined, 'Audio/Video...', () => insertMedia('video')),
              _actionBtn(Icons.attach_file, 'File...', () => insertMedia('file')),
            ],
          ),
        ],
      ],
    );
  }

  /// Color swatches plus a hex field. [onPick] receives `#RRGGBB`, or null
  /// for "none" when [allowNone] is set.
  Widget _colorPicker({
    required String key,
    required String ownerId,
    required String? current,
    required ValueChanged<String?> onPick,
    bool allowNone = false,
  }) {
    final normalized = current == null ? null : normalizeLayoutColor(current);
    Widget swatch(String? hex, String tooltip) {
      final isSelected = normalized == hex;
      return Tooltip(
        message: tooltip,
        child: InkWell(
          onTap: () => onPick(hex),
          customBorder: const CircleBorder(),
          child: Container(
            width: 22,
            height: 22,
            decoration: BoxDecoration(
              color: hex != null ? parseLayoutColor(hex) : Colors.transparent,
              shape: BoxShape.circle,
              border: Border.all(
                color: isSelected ? const Color(0xFF1E88E5) : Colors.black26,
                width: isSelected ? 2.5 : 1,
              ),
            ),
            child: hex == null ? const Icon(Icons.block, size: 13, color: Colors.red) : null,
          ),
        ),
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            if (allowNone) swatch(null, 'None / Transparent'),
            for (final e in _palette.entries) swatch(e.key, e.value),
          ],
        ),
        const SizedBox(height: 8),
        _InspectorTextField(
          key: ValueKey('$ownerId-$key-hex'),
          value: current ?? '',
          label: 'Hex (#RRGGBB)',
          onSubmitted: (v) {
            if (v.trim().isEmpty) {
              if (allowNone) onPick(null);
              return;
            }
            final c = normalizeLayoutColor(v);
            if (c != null) {
              onPick(c);
            } else {
              ScaffoldMessenger.of(context).showSnackBar(
                SnackBar(content: Text('"$v" is not a color. Use #RRGGBB, e.g. #1E88E5.')),
              );
            }
          },
        ),
      ],
    );
  }

  // Tab 2: Data — field binding (fields), action (buttons), tab order (tab stops)
  /// Which value list fills the control, shown only for a style that needs
  /// one (#31). A style with no list falls back to an edit box in Browse mode,
  /// so the inspector says so rather than letting it look configured.
  List<Widget> _valueListPicker(LayoutObjectModel sel) {
    final binding = sel.fieldBinding;
    if (binding == null || !FieldControlStyle.needsValueList(binding.controlStyle)) {
      return const [];
    }

    final selected = binding.valueListId;
    final known = _valueLists.any((l) => l.id == selected);
    return [
      const SizedBox(height: 12),
      const Text('Values from:', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
      const SizedBox(height: 4),
      DropdownButtonFormField<String>(
        key: const ValueKey('inspector-value-list'),
        initialValue: known ? selected : null,
        decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
        hint: const Text('Choose a value list', style: TextStyle(fontSize: 11)),
        items: [
          for (final list in _valueLists)
            DropdownMenuItem(
              value: list.id,
              child: Text(list.name, style: const TextStyle(fontSize: 11)),
            ),
        ],
        onChanged: (id) {
          if (id == null) return;
          _editSelected((sel) => sel.copyWith(
                fieldBinding: sel.fieldBinding!.copyWith(valueListId: id),
              ));
        },
      ),
      if (_valueLists.isEmpty)
        const Padding(
          padding: EdgeInsets.only(top: 6),
          child: Text(
            'No value lists yet. Make one in File > Manage > Value Lists.',
            style: TextStyle(fontSize: 10, color: Colors.orange),
          ),
        )
      else if (!known)
        const Padding(
          padding: EdgeInsets.only(top: 6),
          child: Text(
            'Until a list is chosen this field is a plain edit box in Browse mode.',
            style: TextStyle(fontSize: 10, color: Colors.orange),
          ),
        ),
    ];
  }

  /// Identifies one entry of the Table Occurrence picker. The layout's own
  /// table is the empty string; a related occurrence is its relationship and
  /// its occurrence, because the same two tables can be joined more than once.
  /// A relationship joining an occurrence to itself is reachable at both of
  /// its ends, which only the end tells apart.
  static String _targetKey(RelatedTarget t) => '${t.relationship.id}|${t.occurrence.id}|${t.side}';

  static String _targetLabel(RelatedTarget t) {
    final label = '${t.occurrence.name}  ·  through "${t.relationship.name}"';
    return t.requestSide == null ? label : '$label, ${t.side} end';
  }

  List<Widget> _fieldBindingSection(LayoutObjectModel sel, bool isDark) {
    final binding = sel.fieldBinding;
    final targets = _relatedTargets;
    final related = _targetOf(binding?.relationshipId, binding?.tableOccurrence, side: binding?.relationshipSide);

    // A field is read from the record in hand, from a related record (#36),
    // or from the first record along an occurrence path, and that decides
    // which table's fields it can be bound to. A path keeps its end's
    // fields: picking one of this layout's would still read it along the
    // path, from another table.
    final alongPath = binding?.isAlongPath ?? false;
    final cols = related?.table.columns ??
        (alongPath ? (_endOfPathTable(binding!.occurrencePath)?.columns ?? const <ColumnModel>[]) : _currentTable.columns);
    final selectedTarget = related == null ? '' : _targetKey(related);
    final danglingRelationship = (binding?.isRelated ?? false) && related == null;

    return [
        _inspectorSectionTitle('FIELD BINDING'),
        const Text('Table Occurrence:', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
        const SizedBox(height: 4),
        DropdownButtonFormField<String>(
          key: const ValueKey('inspector-field-occurrence'),
          initialValue: danglingRelationship || alongPath ? null : selectedTarget,
          decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
          hint: const Text('Choose an occurrence', style: TextStyle(fontSize: 11)),
          items: [
            DropdownMenuItem(
              value: '',
              child: Text('${widget.externalOccurrence?.name ?? _currentTable.displayName} (this layout)',
                  style: const TextStyle(fontSize: 11)),
            ),
            for (final t in targets)
              DropdownMenuItem(
                value: _targetKey(t),
                child: Text(_targetLabel(t), style: const TextStyle(fontSize: 11)),
              ),
          ],
          onChanged: (key) {
            if (key == null) return;
            final existing = sel.fieldBinding ?? const FieldBindingModel(fieldName: '');
            if (key.isEmpty) {
              _editSelected((sel) => sel.copyWith(
                fieldBinding: existing.copyWith(
                  clearRelationship: true,
                  tableOccurrence: _ownOccurrence,
                ),
              ));
              return;
            }
            final target = targets.where((t) => _targetKey(t) == key).firstOrNull;
            if (target == null) return;
            // The field it was bound to belongs to the table it came from, so
            // it is re-pointed at the related table's first field.
            final keepsField = target.table.columns.any((c) => c.name == existing.fieldName);
            _editSelected((sel) => sel.copyWith(
              fieldBinding: existing.copyWith(clearRelationship: true).copyWith(
                relationshipId: target.relationship.id,
                tableOccurrence: target.occurrence.name,
                relationshipSide: target.requestSide,
                fieldName: keepsField
                    ? existing.fieldName
                    : (target.table.columns.firstOrNull?.name ?? existing.fieldName),
              ),
            ));
          },
        ),
        if (alongPath)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text(
              'Reads the first record reached through ${binding!.occurrencePath.join(' → ')}. '
              'Pick an occurrence to read the field from this layout or one relationship away instead.',
              key: const ValueKey('field-occurrence-path'),
              style: const TextStyle(fontSize: 10, color: Colors.grey),
            ),
          ),
        if (danglingRelationship)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text(
              'This field was read through a relationship that is no longer there. '
              'Pick an occurrence again.',
              style: TextStyle(fontSize: 10, color: Colors.orange.shade800),
            ),
          )
        else if (related != null)
          const Padding(
            padding: EdgeInsets.only(top: 6),
            child: Text(
              'A related field shows the first matching record. Put the field in a portal '
              'to edit related records.',
              style: TextStyle(fontSize: 10, color: Colors.grey),
            ),
          )
        else if (widget.externalOccurrence != null)
          const Padding(
            padding: EdgeInsets.only(top: 6),
            child: Text(
              'This layout shows a table of another solution: its fields are bound here, related '
              'fields are not offered from it yet.',
              style: TextStyle(fontSize: 10, color: Colors.grey),
            ),
          )
        else if (targets.isEmpty)
          const Padding(
            padding: EdgeInsets.only(top: 6),
            child: Text(
              'No relationships reach this table yet. Draw one in File > Manage > Database > Relationships.',
              style: TextStyle(fontSize: 10, color: Colors.grey),
            ),
          ),
        const SizedBox(height: 12),

        const Text('Bound Column:', style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
        const SizedBox(height: 4),
        DropdownButtonFormField<String>(
          key: const ValueKey('inspector-field-column'),
          initialValue: cols.any((c) => c.name == binding?.fieldName) ? binding?.fieldName : null,
          decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
          items: cols.map((c) {
            return DropdownMenuItem<String>(
              value: c.name,
              child: Text('${c.displayName} (${c.fieldType})', style: const TextStyle(fontSize: 11)),
            );
          }).toList(),
          onChanged: (f) {
            if (f != null) {
              final existing = sel.fieldBinding ?? const FieldBindingModel(fieldName: '');
              _editSelected((sel) => sel.copyWith(
                fieldBinding: existing.copyWith(
                  // A field along a path stays on the path's end.
                  tableOccurrence: related?.occurrence.name ?? (alongPath ? existing.tableOccurrence : _ownOccurrence),
                  fieldName: f,
                ),
              ));
            }
          },
        ),

        const Divider(height: 24),
        _inspectorSectionTitle('CONTROL STYLE'),
        DropdownButtonFormField<String>(
          initialValue: sel.fieldBinding?.controlStyle ?? FieldControlStyle.editBox,
          decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
          items: [
            for (final entry in FieldControlStyle.labels.entries)
              DropdownMenuItem(value: entry.key, child: Text(entry.value)),
          ],
          onChanged: (style) {
            if (style != null && sel.fieldBinding != null) {
              _editSelected((sel) => sel.copyWith(
                fieldBinding: sel.fieldBinding!.copyWith(
                  controlStyle: style,
                  clearValueList: !FieldControlStyle.needsValueList(style),
                ),
              ));
            }
          },
        ),
        ..._valueListPicker(sel),

        const Divider(height: 24),
        _inspectorSectionTitle('BEHAVIOR & ENTRY OPTIONS'),
        CheckboxListTile(
          title: const Text('Allow Browse mode entry', style: TextStyle(fontSize: 11)),
          value: sel.fieldBinding?.allowBrowseEntry ?? true,
          dense: true,
          contentPadding: EdgeInsets.zero,
          onChanged: (v) {
            if (sel.fieldBinding != null) {
              // copyWith, not a fresh binding: rebuilding it dropped the
              // value list (#31) and the relationship (#36).
              _editSelected((sel) => sel.copyWith(
                fieldBinding: sel.fieldBinding!.copyWith(allowBrowseEntry: v ?? true),
              ));
            }
          },
        ),
        CheckboxListTile(
          title: const Text('Allow Find mode entry', style: TextStyle(fontSize: 11)),
          value: sel.fieldBinding?.allowFindEntry ?? true,
          dense: true,
          contentPadding: EdgeInsets.zero,
          onChanged: (v) {
            if (sel.fieldBinding != null) {
              _editSelected((sel) => sel.copyWith(
                fieldBinding: sel.fieldBinding!.copyWith(allowFindEntry: v ?? true),
              ));
            }
          },
        ),
    ];
  }

  /// Portal Setup (#36): which related records the rows show, how many rows,
  /// and whether a row can be added or removed.
  List<Widget> _portalSetupSection(LayoutObjectModel sel, bool isDark) {
    final config = sel.portal;
    // A relationship joining an occurrence to itself is listed once: which of
    // its ends the rows show is chosen below.
    final targets = [
      for (final t in _portalTargets)
        if (t.requestSide == null || t.side == RelationshipSide.right) t,
    ];
    String keyOf(RelatedTarget t) => t.isAlongPath
        ? 'path|${t.path.join('\u0000')}'
        : '${t.relationship.id}|${t.occurrence.id}';
    // A portal along a path is shown by the target whose path it follows.
    final alongTarget = config.isAlongPath
        ? targets.where((t) => t.isAlongPath && t.path.join('\u0000') == config.occurrencePath.join('\u0000'))
            .firstOrNull
        : null;
    final target = _targetOf(config.relationshipId, config.occurrence, side: config.relationshipSide) ?? alongTarget;
    // A portal along a path keeps it until another occurrence is picked.
    final dangling = config.isBound && !config.isAlongPath && target == null;

    void edit(PortalConfigModel Function(PortalConfigModel) change) {
      _editSelected((sel) => sel.copyWith(portalConfig: change(sel.portal).toJson()));
    }

    return [
      _inspectorSectionTitle('PORTAL SETUP'),
      const Text('Show related records from:',
          style: TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
      const SizedBox(height: 4),
      DropdownButtonFormField<String>(
        key: const ValueKey('inspector-portal-relationship'),
        isExpanded: true,
        initialValue: dangling || target == null ? null : keyOf(target),
        decoration: const InputDecoration(border: OutlineInputBorder(), isDense: true),
        hint: const Text('Choose an occurrence', style: TextStyle(fontSize: 11)),
        items: [
          for (final t in targets)
            DropdownMenuItem(
              value: keyOf(t),
              child: Text(
                  t.isAlongPath
                      ? '${t.occurrence.name}  ·  via ${t.path.join(' → ')}'
                      : '${t.occurrence.name}  ·  through "${t.relationship.name}"',
                  style: const TextStyle(fontSize: 11),
                  overflow: TextOverflow.ellipsis),
            ),
        ],
        onChanged: (key) {
          final picked = targets.where((t) => keyOf(t) == key).firstOrNull;
          if (picked == null) return;
          // The one already shown keeps its end; another relationship starts
          // from its default end.
          if (target != null && keyOf(target) == key) return;
          if (picked.isAlongPath) {
            // Several relationships away: the portal follows the path, and no
            // relationship is shown (#194).
            edit((c) => c.copyWith(clearRelationship: true).copyWith(
                  occurrencePath: picked.path,
                  occurrence: picked.occurrence.name,
                ));
            return;
          }
          edit((c) => c.copyWith(clearRelationship: true).copyWith(
                relationshipId: picked.relationship.id,
                occurrence: picked.occurrence.name,
              ));
        },
      ),
      if (target != null && target.requestSide != null) ...[
        const SizedBox(height: 10),
        Text('"${target.relationship.name}" joins ${target.occurrence.name} to itself. Show the records at its:',
            style: const TextStyle(fontSize: 11, fontWeight: FontWeight.bold)),
        const SizedBox(height: 4),
        SegmentedButton<String>(
          key: const ValueKey('portal-relationship-side'),
          segments: const [
            ButtonSegment(value: RelationshipSide.left, label: Text('Left end', style: TextStyle(fontSize: 11))),
            ButtonSegment(value: RelationshipSide.right, label: Text('Right end', style: TextStyle(fontSize: 11))),
          ],
          selected: {target.side},
          showSelectedIcon: false,
          onSelectionChanged: (picked) => edit((c) => c.copyWith(relationshipSide: picked.first)),
        ),
        Padding(
          padding: const EdgeInsets.only(top: 4),
          child: Text(
            target.side == RelationshipSide.left
                ? "The rows are the records whose left-hand match fields match this record's right-hand ones."
                : "The rows are the records whose right-hand match fields match this record's left-hand ones.",
            style: const TextStyle(fontSize: 10, color: Colors.grey),
          ),
        ),
      ],
      if (config.isAlongPath)
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Text(
            'Shows every record reached through ${config.occurrencePath.join(' → ')}. '
            'No record is created from it. Pick an occurrence to show one relationship away instead.',
            key: const ValueKey('portal-occurrence-path'),
            style: const TextStyle(fontSize: 10, color: Colors.grey),
          ),
        ),
      if (dangling)
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Text(
            'This portal showed a relationship that is no longer there. Pick an occurrence again.',
            style: TextStyle(fontSize: 10, color: Colors.orange.shade800),
          ),
        )
      else if (targets.isEmpty)
        const Padding(
          padding: EdgeInsets.only(top: 6),
          child: Text(
            'No relationships reach this table yet. Draw one in File > Manage > Database > Relationships.',
            style: TextStyle(fontSize: 10, color: Colors.grey),
          ),
        )
      else if (target != null)
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Text(
            'Put fields of ${target.table.displayName} inside the portal: the first row is the '
            'band they are drawn in, and every row repeats it.',
            style: const TextStyle(fontSize: 10, color: Colors.grey),
          ),
        ),

      const Divider(height: 24),
      Row(
        children: [
          Expanded(
            child: TextFormField(
              key: ValueKey('portal-initial-row-${sel.id}'),
              initialValue: config.initialRow.toString(),
              decoration: const InputDecoration(
                labelText: 'Initial row',
                border: OutlineInputBorder(),
                isDense: true,
              ),
              style: const TextStyle(fontSize: 11),
              keyboardType: TextInputType.number,
              onChanged: (v) {
                final n = int.tryParse(v.trim());
                if (n != null && n >= 1) edit((c) => c.copyWith(initialRow: n));
              },
            ),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: TextFormField(
              key: ValueKey('portal-row-count-${sel.id}'),
              initialValue: config.rowCount.toString(),
              decoration: const InputDecoration(
                labelText: 'Rows',
                border: OutlineInputBorder(),
                isDense: true,
              ),
              style: const TextStyle(fontSize: 11),
              keyboardType: TextInputType.number,
              onChanged: (v) {
                final n = int.tryParse(v.trim());
                if (n != null && n >= 1) edit((c) => c.copyWith(rowCount: n));
              },
            ),
          ),
        ],
      ),
      const SizedBox(height: 10),
      TextFormField(
        key: ValueKey('portal-sort-${sel.id}'),
        initialValue: config.sort,
        decoration: const InputDecoration(
          labelText: 'Sort rows by',
          hintText: 'last_name, -fee_paid',
          border: OutlineInputBorder(),
          isDense: true,
        ),
        style: const TextStyle(fontSize: 11),
        onChanged: (v) => edit((c) => c.copyWith(sort: v.trim())),
      ),
      const Padding(
        padding: EdgeInsets.only(top: 4),
        child: Text(
          'Field names in the order they sort, "-" for descending. Empty uses the '
          'relationship\'s own "Sort related records".',
          style: TextStyle(fontSize: 10, color: Colors.grey),
        ),
      ),
      const SizedBox(height: 4),
      Material(
        type: MaterialType.transparency,
        child: CheckboxListTile(
          key: const ValueKey('portal-show-scroll-bar'),
          title: const Text('Show vertical scroll bar', style: TextStyle(fontSize: 11)),
          value: config.showScrollBar,
          dense: true,
          contentPadding: EdgeInsets.zero,
          onChanged: (v) => edit((c) => c.copyWith(showScrollBar: v ?? true)),
        ),
      ),
      Material(
        type: MaterialType.transparency,
        child: CheckboxListTile(
          key: const ValueKey('portal-allow-creation'),
          title: const Text('Allow creation of records in this portal',
              style: TextStyle(fontSize: 11)),
          subtitle: Text(
            target != null && !target.allowsCreation
                ? 'The relationship "${target.relationship.name}" does not allow creating records '
                    'in ${target.occurrence.name} yet, so the portal offers no row for it. '
                    'Turn it on for ${target.occurrence.name} in Specify Relationship.'
                : 'An empty row at the end creates a related record.',
            style: TextStyle(
              fontSize: 10,
              color: target != null && !target.allowsCreation
                  ? Colors.orange.shade800
                  : Colors.grey,
            ),
          ),
          value: config.allowCreation,
          dense: true,
          contentPadding: EdgeInsets.zero,
          onChanged: (v) => edit((c) => c.copyWith(allowCreation: v ?? false)),
        ),
      ),
      Material(
        type: MaterialType.transparency,
        child: CheckboxListTile(
          key: const ValueKey('portal-allow-deletion'),
          title: const Text('Allow deletion of records in this portal',
              style: TextStyle(fontSize: 11)),
          value: config.allowDeletion,
          dense: true,
          contentPadding: EdgeInsets.zero,
          onChanged: (v) => edit((c) => c.copyWith(allowDeletion: v ?? false)),
        ),
      ),
      const SizedBox(height: 4),
      // FileMaker's "Filter portal records": a calculation evaluated from
      // the portal's occurrence against each related record.
      _calculationRow(
        field: _InspectorTextField(
          key: ValueKey('${sel.id}-portal-filter'),
          value: config.filter,
          label: 'Filter portal records',
          onSubmitted: (v) => edit((c) => c.copyWith(filter: v.trim())),
        ),
        key: ValueKey('${sel.id}-portal-filter-calc'),
        initial: config.filter,
        context: target?.occurrence.name ?? config.occurrence,
        onChosen: (v) => edit((c) => c.copyWith(filter: v.trim())),
      ),
    ];
  }

  /// [field], with a button opening the calculation editor on [initial],
  /// from the occurrence [context] (the layout's by default); what it gives
  /// back goes to [onChosen].
  Widget _calculationRow({
    required Widget field,
    required Key key,
    required String initial,
    required ValueChanged<String> onChosen,
    String? context,
  }) {
    return Row(
      children: [
        Expanded(child: field),
        IconButton(
          key: key,
          tooltip: 'Specify Calculation',
          iconSize: 16,
          visualDensity: VisualDensity.compact,
          icon: const Icon(Icons.functions),
          onPressed: () async {
            final formula = await _editCalculation(initial, occurrence: context);
            if (formula != null && mounted) onChosen(formula);
          },
        ),
      ],
    );
  }

  /// [_editCalculation] from the layout's occurrence, for the Format menu's
  /// conditional formatting dialog.
  Future<String?> editCalculation(String initial) => _editCalculation(initial);

  /// Opens the calculation editor with the fields of every occurrence, from
  /// [occurrence] or the layout's.
  Future<String?> _editCalculation(String initial, {String? occurrence}) {
    final tablesById = {for (final t in widget.tables) t.id: t};
    final fields = <String, List<String>>{
      for (final o in _occurrences.values)
        if (tablesById[o.baseTableId] != null) o.name: [for (final c in tablesById[o.baseTableId]!.columns) c.name],
    };
    final own = _occurrences[_layout.tableOccurrence]?.name ??
        _occurrences.values.where((o) => o.name.toLowerCase() == _layout.tableOccurrence.toLowerCase()).firstOrNull?.name ??
        _currentTable.name;
    fields.putIfAbsent(own, () => [for (final c in _currentTable.columns) c.name]);
    return CalculationBuilderDialog.show(
      context,
      initialFormula: initial,
      contextTable: occurrence ?? own,
      availableTables: fields.keys.toList(),
      fieldsByTable: fields,
    );
  }

  /// The inspector's way in to Chart Setup, with what the chart draws now.
  List<Widget> _chartSetupSection(LayoutObjectModel sel) {
    final chart = sel.chart;
    final category = _currentTable.columns.where((c) => c.name == chart.categoryField).firstOrNull;

    return [
      _inspectorSectionTitle('CHART'),
      Text(
        chart.isBound
            ? '${ChartType.label(chart.chartType)} chart of '
                '${chart.drawnSeries.map((s) => s.label.isEmpty ? s.field : s.label).join(', ')} '
                'by ${category?.displayName ?? chart.categoryField}'
            : 'This chart draws nothing yet.',
        style: const TextStyle(fontSize: 11.5),
      ),
      const SizedBox(height: 8),
      FilledButton.tonalIcon(
        key: const ValueKey('inspector-chart-setup'),
        icon: const Icon(Icons.tune, size: 16),
        label: const Text('Chart Setup...', style: TextStyle(fontSize: 12)),
        onPressed: () => unawaited(_showChartSetup(sel)),
      ),
      const Padding(
        padding: EdgeInsets.only(top: 6),
        child: Text(
          'A chart draws figures worked out over the found set, grouped by the field you '
          'choose. Double-click the chart on the canvas to set it up.',
          style: TextStyle(fontSize: 10.5, color: Colors.grey),
        ),
      ),
    ];
  }

  /// The inspector's controls for a Web Viewer's URL template or formula (#192).
  List<Widget> _webViewerSetupSection(LayoutObjectModel sel, bool isDark) {
    return [
      _inspectorSectionTitle('WEB VIEWER'),
      TextFormField(
        key: ValueKey('wv-url-${sel.id}-${sel.text}'),
        initialValue: sel.text,
        style: const TextStyle(fontSize: 12, fontFamily: 'monospace'),
        decoration: const InputDecoration(
          labelText: 'Web address (supports <<field>>)',
          hintText: 'https://example.org/<<Site>>',
          isDense: true,
          border: OutlineInputBorder(),
        ),
        onChanged: (v) {
          _pushUndoState();
          _updateSelected(sel.copyWith(text: v));
        },
      ),
      const SizedBox(height: 10),
      TextFormField(
        key: ValueKey('wv-formula-${sel.id}-${sel.urlFormula ?? ''}'),
        initialValue: sel.urlFormula ?? '',
        maxLines: 2,
        style: const TextStyle(fontSize: 12, fontFamily: 'monospace'),
        decoration: const InputDecoration(
          labelText: 'Calculated URL formula (optional)',
          hintText: '"https://example.org/" & GetAsURLEncoded ( Site )',
          isDense: true,
          border: OutlineInputBorder(),
        ),
        onChanged: (v) {
          _pushUndoState();
          final trimmed = v.trim();
          _updateSelected(trimmed.isEmpty
              ? sel.copyWith(clearUrlFormula: true)
              : sel.copyWith(urlFormula: trimmed));
        },
      ),
      const Padding(
        padding: EdgeInsets.only(top: 6),
        child: Text(
          'Give the Web Viewer an Object Name in Position/Name to target it with Set Web Viewer.',
          style: TextStyle(fontSize: 10.5, color: Colors.grey),
        ),
      ),
    ];
  }

  Widget _buildDataTab(LayoutObjectModel sel, bool isDark) {
    final isButton = sel.type == 'button' || sel.type == 'popover_button';
    return ListView(
      padding: const EdgeInsets.all(12),
      children: [
        if (sel.type == 'field') ..._fieldBindingSection(sel, isDark),
        if (sel.type == 'portal') ..._portalSetupSection(sel, isDark),
        if (sel.type == 'chart') ..._chartSetupSection(sel),
        if (sel.type == 'web_viewer') ..._webViewerSetupSection(sel, isDark),
        if (isButton) ..._buttonActionSection(sel, isDark),
        ..._objectTriggersSection(sel),
        if (sel.isTabStop) ...[
          const Divider(height: 24),
          _inspectorSectionTitle('TAB ORDER'),
          Row(
            children: [
              _numField('Tab order', (sel.tabOrder ?? 0).toDouble(), (v) {
                _pushUndoState();
                _updateSelected(v < 1 ? sel.copyWith(clearTabOrder: true) : sel.copyWith(tabOrder: v.round()));
              }, objectId: sel.id),
              const SizedBox(width: 6),
              Tooltip(
                message: 'Set the whole sequence by clicking objects',
                child: IconButton(
                  icon: const Icon(Icons.keyboard_tab, size: 18, color: Color(0xFF1E88E5)),
                  onPressed: () => _setTool(LayoutTool.tabOrder),
                ),
              ),
            ],
          ),
          Text(
            sel.tabOrder == null
                ? 'Not set: visited in reading order after the numbered objects. 0 clears it.'
                : 'Position ${_orderedTabStops.indexWhere((o) => o.id == sel.id) + 1} of ${_tabStops.length} in the Tab key sequence. 0 clears it.',
            style: const TextStyle(fontSize: 10, color: Colors.grey),
          ),
        ],
        if (!isButton && sel.type != 'field')
          const Padding(
            padding: EdgeInsets.only(top: 8),
            child: Text('This object has no data binding or action.', style: TextStyle(fontSize: 11, color: Colors.grey)),
          ),
      ],
    );
  }

  List<Widget> _buttonActionSection(LayoutObjectModel sel, bool isDark) {
    final action = sel.action;
    return [
      _inspectorSectionTitle('BUTTON ACTION'),
      Container(
        padding: const EdgeInsets.all(10),
        decoration: BoxDecoration(
          color: action == null
              ? (isDark ? const Color(0xFF2C323D) : Colors.grey.shade100)
              : const Color(0xFF1E88E5).withValues(alpha: 0.10),
          borderRadius: BorderRadius.circular(6),
          border: Border.all(color: action == null ? Colors.black12 : const Color(0xFF90CAF9)),
        ),
        child: Row(
          children: [
            Icon(action == null ? Icons.touch_app_outlined : Icons.play_arrow,
                size: 18, color: action == null ? Colors.grey : const Color(0xFF1565C0)),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                action == null ? 'Clicking this button does nothing yet.' : describeButtonAction(action),
                style: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600),
              ),
            ),
          ],
        ),
      ),
      const SizedBox(height: 10),
      FilledButton.icon(
        icon: const Icon(Icons.smart_button, size: 16),
        label: const Text('Button Setup...'),
        onPressed: () => _openButtonSetup(sel),
      ),
      const SizedBox(height: 6),
      const Text('Assign a script or a step. Also: double click the button, or right click > Button Setup.',
          style: TextStyle(fontSize: 10, color: Colors.grey)),
    ];
  }

  // Tab 3: Typography & Text
  Widget _buildTypographyTab(LayoutObjectModel sel, bool isDark) {
    return ListView(
      padding: const EdgeInsets.all(12),
      children: [
        _inspectorSectionTitle('TEXT CONTENT'),
        if (sel.hasEditableText) ...[
          _InspectorTextField(
            key: ValueKey('${sel.id}-text'),
            value: sel.text,
            label: 'Text',
            multiline: sel.type != 'button' && sel.type != 'popover_button',
            onChanged: (v) => _editSelected((sel) => sel.copyWith(text: v)),
          ),
          const SizedBox(height: 6),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              _actionBtn(Icons.edit, 'Edit on canvas', () => _startInlineEdit(sel)),
              _actionBtn(Icons.data_object, 'Merge field...', insertMergeField),
              _actionBtn(Icons.today, 'Date', () => insertText(LayoutMergeSymbols.currentDate)),
              _actionBtn(Icons.person_outline, 'User', () => insertText(LayoutMergeSymbols.currentUser)),
            ],
          ),
          const SizedBox(height: 4),
          const Text('Double click the object (or press Enter) to type directly on the canvas. '
              '{{field}} symbols show the record value in Browse mode.',
              style: TextStyle(fontSize: 10, color: Colors.grey)),
        ] else
          const Text('This object has no text of its own.', style: TextStyle(fontSize: 11, color: Colors.grey)),

        const Divider(height: 24),
        _inspectorSectionTitle('FONT & SIZE'),
        Row(
          children: [
            _numField('Font Size (pt)', sel.style.fontSize, (v) {
              _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(fontSize: v.clamp(6.0, 72.0))));
            }, objectId: sel.id),
            const SizedBox(width: 8),
            ChoiceChip(
              label: const Text('Bold', style: TextStyle(fontSize: 11)),
              selected: sel.style.fontWeight == 'bold',
              onSelected: (b) {
                _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(fontWeight: b ? 'bold' : 'normal')));
              },
            ),
          ],
        ),

        const SizedBox(height: 12),
        _inspectorSectionTitle('TEXT COLOR'),
        _colorPicker(
          key: 'text',
          ownerId: sel.id,
          current: sel.style.textColor,
          allowNone: true,
          onPick: (c) => _editSelected((sel) => sel.copyWith(
            style: c == null ? sel.style.copyWith(clearTextColor: true) : sel.style.copyWith(textColor: c),
          )),
        ),

        const SizedBox(height: 12),
        _inspectorSectionTitle('ALIGNMENT'),
        Row(
          children: [
            _alignChoice(sel, 'left', Icons.format_align_left),
            _alignChoice(sel, 'center', Icons.format_align_center),
            _alignChoice(sel, 'right', Icons.format_align_right),
            _alignChoice(sel, 'justify', Icons.format_align_justify),
          ],
        ),
      ],
    );
  }

  Widget _alignChoice(LayoutObjectModel sel, String align, IconData icon) {
    final isSel = sel.style.textAlign == align;
    return Expanded(
      child: IconButton(
        icon: Icon(icon, color: isSel ? const Color(0xFF1E88E5) : Colors.grey, size: 18),
        onPressed: () => _editSelected((sel) => sel.copyWith(style: sel.style.copyWith(textAlign: align))),
      ),
    );
  }

  /// The layout's OnLayoutEnter / OnLayoutExit triggers with an on/off
  /// switch, then its stored triggers, those a migration imported switched
  /// off among them (#26). Switching one on moves it where it runs.
  List<Widget> _storedLayoutTriggers(Set<String>? scriptIds) {
    final stored = _layout.layoutLevelTriggers;
    final objectCount = _layout.scriptTriggers.length - stored.length;
    final hasSlot = _layout.onLayoutEnter != null || _layout.onLayoutExit != null;
    if (stored.isEmpty && objectCount == 0 && !hasSlot) return const [];
    return [
      const SizedBox(height: 8),
      for (final (enter, current) in [(true, _layout.onLayoutEnter), (false, _layout.onLayoutExit)])
        if (current != null)
          _triggerSwitchTile(
            key: 'slot-${enter ? 'enter' : 'exit'}',
            event: enter ? 'OnLayoutEnter' : 'OnLayoutExit',
            script: current.scriptName ?? '',
            status: current.enabled ? 'Enabled' : 'Disabled',
            on: current.enabled,
            why: widget.canSwitchScriptTriggers ? null : _switchRefused,
            onChanged: !widget.canSwitchScriptTriggers
                ? null
                : (on) => _switchScriptTrigger(
                    current.triggerId ?? '${_layout.id}:${enter ? 'on_layout_enter' : 'on_layout_exit'}', on: on),
          ),
      for (final t in stored) _storedTriggerTile('stored-${t.triggerId}', t, scriptIds),
      if (objectCount > 0)
        Padding(
          padding: const EdgeInsets.only(top: 4),
          child: Text('$objectCount more set on objects of this layout: select an object to see its triggers.',
              style: const TextStyle(color: Colors.grey, fontSize: 10)),
        ),
      if (widget.onReviewScriptTriggers != null && _layout.scriptTriggers.isNotEmpty)
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            key: const ValueKey('review-script-triggers'),
            icon: const Icon(Icons.bolt, size: 14),
            label: const Text('Review All Script Triggers...', style: TextStyle(fontSize: 11)),
            onPressed: () => widget.onReviewScriptTriggers!(_layout.id),
          ),
        ),
    ];
  }

  static const _switchRefused = 'Only an owner or an administrator can switch a script trigger.';

  /// Switches the trigger [id] through the trigger review: the layout is
  /// saved first, then the trigger switched where it is stored, then read
  /// back, so that nothing this designer holds writes over it.
  Future<void> _switchScriptTrigger(String id, {required bool on}) async {
    if (!_isPersisted) return;
    await commitAndSave();
    String? refused;
    try {
      await widget.apiClient.setScriptTriggersEnabled([id], enabled: on);
    } on ApiException catch (e) {
      refused = e.detail;
    } on Object catch (e) {
      refused = e.toString();
    }
    try {
      final fresh = await widget.apiClient.getLayout(_layout.id);
      if (!mounted) return;
      adoptScriptTriggers(LayoutDefinitionModel.fromJson(fresh.definition).copyWith(id: _layout.id));
    } on Object catch (_) {
      // Read again with the layout list.
    }
    if (!mounted) return;
    if (refused != null) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('The trigger was not switched: $refused'), backgroundColor: Colors.orange.shade800),
      );
      return;
    }
    widget.onScriptTriggersChanged?.call(_layout.id);
  }

  /// A trigger of the list, with its switch: an owner or an administrator
  /// switches it on when File4Base can run it, and off at any time.
  Widget _storedTriggerTile(String key, ButtonActionModel t, Set<String>? scriptIds) {
    final on = t.extra['enabled'] == true;
    final why = (on ? null : _layout.whyTriggerCannotRun(t, scriptIds: scriptIds)) ??
        (widget.canSwitchScriptTriggers ? null : _switchRefused);
    final parameter = (t.parameter ?? '').isEmpty ? '' : ' (${t.parameter})';
    return _triggerSwitchTile(
      key: key,
      event: t.event,
      script: (t.scriptName ?? '') + parameter,
      status: on ? 'Enabled' : (t.quarantinedByMigration ? 'Disabled by migration' : 'Disabled'),
      on: on,
      why: why,
      onChanged: why != null || t.triggerId == null ? null : (v) => _switchScriptTrigger(t.triggerId!, on: v),
    );
  }

  /// The triggers set on the selected object (#26). File4Base runs the
  /// OnObject… triggers of a field; an owner or an administrator adds,
  /// changes, removes and switches them here.
  List<Widget> _objectTriggersSection(LayoutObjectModel sel) {
    final triggers = _layout.triggersOfObject(sel.id);
    final canEdit = widget.canSwitchScriptTriggers && sel.type == 'field';
    if (triggers.isEmpty && !canEdit) return const [];
    return [
      const Divider(height: 24),
      _inspectorSectionTitle('SCRIPT TRIGGERS'),
      for (final t in triggers)
        Row(
          children: [
            Expanded(child: _storedTriggerTile('object-${t.triggerId}', t, null)),
            if (canEdit) ...[
              IconButton(
                key: ValueKey('object-trigger-edit-${t.triggerId}'),
                tooltip: 'Change the trigger',
                iconSize: 16,
                visualDensity: VisualDensity.compact,
                icon: const Icon(Icons.edit_outlined),
                onPressed: () => _editObjectTrigger(sel, t),
              ),
              IconButton(
                key: ValueKey('object-trigger-remove-${t.triggerId}'),
                tooltip: 'Remove the trigger',
                iconSize: 16,
                visualDensity: VisualDensity.compact,
                icon: const Icon(Icons.delete_outline),
                onPressed: () => _editLayout((l) => l.copyWith(scriptTriggers: [
                      for (final other in l.scriptTriggers)
                        if (other.triggerId != t.triggerId) other,
                    ])),
              ),
            ],
          ],
        ),
      if (canEdit)
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            key: const ValueKey('add-object-trigger'),
            icon: const Icon(Icons.add, size: 14),
            label: const Text('Add Script Trigger...', style: TextStyle(fontSize: 11)),
            onPressed: () => _editObjectTrigger(sel, null),
          ),
        ),
      if (widget.onReviewScriptTriggers != null && triggers.isNotEmpty)
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            icon: const Icon(Icons.bolt, size: 14),
            label: const Text('Review All Script Triggers...', style: TextStyle(fontSize: 11)),
            onPressed: () => widget.onReviewScriptTriggers!(_layout.id),
          ),
        ),
    ];
  }

  /// Sets a trigger on the field [sel], or changes [existing]: its event,
  /// the script it performs and the script parameter. It is enabled when
  /// File4Base can run it, and saved with the layout.
  Future<void> _editObjectTrigger(LayoutObjectModel sel, ButtonActionModel? existing) async {
    final scripts = await (_scriptsFuture ??= widget.apiClient.listScripts().catchError((_) => <ScriptModel>[]));
    if (!mounted) return;
    final taken = {
      for (final t in _layout.triggersOfObject(sel.id))
        if (t.triggerId != existing?.triggerId) t.event.toLowerCase(),
    };
    final events = [
      for (final e in kObjectTriggerEvents)
        if (!taken.contains(e.toLowerCase())) e,
    ];
    if (events.isEmpty || scripts.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(
        content: Text(scripts.isEmpty
            ? 'Create a script first: a trigger performs a script.'
            : 'This field has a trigger for every event File4Base runs.'),
      ));
      return;
    }
    var event = events.firstWhere((e) => e.toLowerCase() == existing?.event.toLowerCase(), orElse: () => events.first);
    var scriptId = scripts.any((sc) => sc.id == existing?.scriptId) ? existing!.scriptId! : scripts.first.id;
    final parameter = TextEditingController(text: existing?.parameter ?? '');
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDialog) => AlertDialog(
          title: Text(existing == null ? 'Add Script Trigger' : 'Change Script Trigger'),
          content: SizedBox(
            width: 380,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                DropdownButtonFormField<String>(
                  key: const ValueKey('object-trigger-event'),
                  initialValue: event,
                  decoration: const InputDecoration(labelText: 'Event', border: OutlineInputBorder(), isDense: true),
                  items: [for (final e in events) DropdownMenuItem(value: e, child: Text(e))],
                  onChanged: (v) => setDialog(() => event = v ?? event),
                ),
                const SizedBox(height: 4),
                Text('Runs ${describeTriggerEvent(event)}.', style: const TextStyle(fontSize: 11, color: Colors.grey)),
                const SizedBox(height: 12),
                DropdownButtonFormField<String>(
                  key: const ValueKey('object-trigger-script'),
                  initialValue: scriptId,
                  decoration: const InputDecoration(labelText: 'Script', border: OutlineInputBorder(), isDense: true),
                  items: [for (final sc in scripts) DropdownMenuItem(value: sc.id, child: Text(sc.name))],
                  onChanged: (v) => setDialog(() => scriptId = v ?? scriptId),
                ),
                const SizedBox(height: 12),
                TextField(
                  key: const ValueKey('object-trigger-parameter'),
                  controller: parameter,
                  decoration: const InputDecoration(
                    labelText: 'Script parameter (optional calculation)',
                    border: OutlineInputBorder(),
                    isDense: true,
                  ),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Cancel')),
            FilledButton(
              key: const ValueKey('object-trigger-ok'),
              onPressed: () => Navigator.of(ctx).pop(true),
              child: const Text('OK'),
            ),
          ],
        ),
      ),
    );
    final text = parameter.text.trim();
    parameter.dispose();
    if (ok != true || !mounted) return;
    final script = scripts.firstWhere((sc) => sc.id == scriptId);
    // A trigger set here is reviewed: what a migration noted about it no
    // longer holds.
    const dropped = {'quarantined_by_migration', 'parameter_problem', 'file_reference', 'object', 'parameter'};
    final entry = ButtonActionModel.fromJson({
      if (existing != null)
        for (final e in existing.toJson().entries)
          if (!dropped.contains(e.key)) e.key: e.value,
      'id': existing?.triggerId ?? 'trigger_${DateTime.now().microsecondsSinceEpoch}',
      'event': event,
      'type': 'perform_script',
      'script_id': script.id,
      'script_name': script.name,
      if (text.isNotEmpty) 'parameter': text,
      'object_id': sel.id,
      'enabled': false,
    });
    _editLayout((l) {
      final rest = [
        for (final t in l.scriptTriggers)
          if (t.triggerId != existing?.triggerId) t,
      ];
      final off = l.copyWith(scriptTriggers: [...rest, entry]);
      final runs = off.whyTriggerCannotRun(entry, scriptIds: {for (final sc in scripts) sc.id}) == null;
      return l.copyWith(scriptTriggers: [
        for (final t in l.scriptTriggers)
          if (t.triggerId == existing?.triggerId) runs ? entry.withEnabled(on: true) : entry else t,
        if (existing == null) runs ? entry.withEnabled(on: true) : entry,
      ]);
    });
  }

  Widget _triggerSwitchTile({
    required String key,
    required String event,
    required String script,
    required String status,
    required bool on,
    required ValueChanged<bool>? onChanged,
    String? why,
  }) {
    return Tooltip(
      message: why ?? '',
      child: Row(
        key: ValueKey('trigger-tile-$key'),
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('$event → ${script.isEmpty ? '(no script)' : script}',
                    overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 11)),
                Text(why == null ? status : '$status · $why',
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 10, color: why == null ? Colors.grey : Colors.orange.shade800)),
              ],
            ),
          ),
          Switch(
            key: ValueKey('trigger-switch-$key'),
            value: on,
            onChanged: onChanged,
          ),
        ],
      ),
    );
  }

  Widget _inspectorSectionTitle(String title) => Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: Text(
          title,
          style: const TextStyle(fontSize: 10, fontWeight: FontWeight.bold, color: Colors.grey, letterSpacing: 0.5),
        ),
      );

  Widget _numField(String label, double value, ValueChanged<double> onChanged, {String? objectId}) {
    final shown = value == value.roundToDouble() ? value.round().toString() : value.toStringAsFixed(1);
    return Expanded(
      child: _InspectorTextField(
        key: ValueKey('${objectId ?? _selectedObjectId}-num-$label'),
        value: shown,
        label: label,
        numeric: true,
        onSubmitted: (val) {
          final n = double.tryParse(val.replaceAll(',', '.'));
          if (n != null) onChanged(n);
        },
      ),
    );
  }

  Widget _actionBtn(IconData icon, String label, VoidCallback onPressed) {
    return OutlinedButton.icon(
      icon: Icon(icon, size: 12),
      label: Text(label, style: const TextStyle(fontSize: 10)),
      style: OutlinedButton.styleFrom(
        visualDensity: VisualDensity.compact,
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
      ),
      onPressed: onPressed,
    );
  }

  /// Applies [change] to the current version of the selected object. Using
  /// the current version (not the one captured when the inspector was built)
  /// keeps quick consecutive edits, e.g. a color then a width, from undoing
  /// each other.
  void _editSelected(LayoutObjectModel Function(LayoutObjectModel current) change) {
    final current = _selectedObject;
    if (current == null) return;
    _updateSelected(change(current));
  }

  void _updateSelected(LayoutObjectModel updated) {
    setState(() {
      _layout = _layout.copyWith(
        objects: _layout.objects.map((o) => o.id == updated.id ? updated : o).toList(),
      );
    });
    _markLayoutDirty();
  }

  Widget _buildAutoSaveIndicator() {
    final (color, icon, tip) = switch (_autoSaveStatus) {
      _LayoutSaveStatus.saving => (Colors.blue, Icons.sync, 'Saving layout...'),
      _LayoutSaveStatus.saved => (Colors.green, Icons.cloud_done_outlined, 'Layout auto-saved'),
      _LayoutSaveStatus.dirty => (Colors.orange, Icons.edit_note_outlined, 'Unsaved changes'),
      _LayoutSaveStatus.error => (Colors.red, Icons.cloud_off_outlined, 'Auto-save failed — click Save'),
      _LayoutSaveStatus.idle => (Colors.grey, Icons.cloud_done_outlined, 'Layout saved'),
    };

    return Tooltip(
      message: tip,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (_autoSaveStatus == _LayoutSaveStatus.saving)
            const SizedBox(
              width: 12,
              height: 12,
              child: CircularProgressIndicator(strokeWidth: 1.5, color: Colors.blue),
            )
          else
            Icon(icon, size: 14, color: color),
          const SizedBox(width: 4),
          Text(
            switch (_autoSaveStatus) {
              _LayoutSaveStatus.saving => 'Saving...',
              _LayoutSaveStatus.saved => 'Saved',
              _LayoutSaveStatus.dirty => 'Unsaved',
              _LayoutSaveStatus.error => 'Error',
              _LayoutSaveStatus.idle => 'Saved',
            },
            style: TextStyle(fontSize: 10, color: color, fontWeight: FontWeight.bold),
          ),
        ],
      ),
    );
  }
}

// ─── Grid Painter ─────────────────────────────────────────────────────────────

class _GridPainter extends CustomPainter {
  _GridPainter({required this.isDark});
  final bool isDark;

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()
      ..color = isDark ? Colors.white.withValues(alpha: 0.04) : Colors.black.withValues(alpha: 0.05)
      ..strokeWidth = 0.5;

    for (double x = 0; x < size.width; x += 16) {
      canvas.drawLine(Offset(x, 0), Offset(x, size.height), paint);
    }
    for (double y = 0; y < size.height; y += 16) {
      canvas.drawLine(Offset(0, y), Offset(size.width, y), paint);
    }
  }

  @override
  bool shouldRepaint(covariant CustomPainter oldDelegate) => false;
}

// ─── Inspector text field ─────────────────────────────────────────────────────

/// Text field for the inspector that owns its controller, so rebuilding the
/// inspector (auto-save, selection changes) neither loses what is being typed
/// nor moves the cursor. External changes to [value] are shown while the
/// field is not being edited. [onSubmitted] also runs when focus leaves.
class _InspectorTextField extends StatefulWidget {

  const _InspectorTextField({
    required this.value, required this.label, super.key,
    this.multiline = false,
    this.numeric = false,
    this.onChanged,
    this.onSubmitted,
  });
  final String value;
  final String label;
  final bool multiline;
  final bool numeric;
  final ValueChanged<String>? onChanged;
  final ValueChanged<String>? onSubmitted;

  @override
  State<_InspectorTextField> createState() => _InspectorTextFieldState();
}

class _InspectorTextFieldState extends State<_InspectorTextField> {
  late final TextEditingController _ctrl = TextEditingController(text: widget.value);
  final FocusNode _focus = FocusNode();

  @override
  void initState() {
    super.initState();
    _focus.addListener(() {
      if (!_focus.hasFocus && _ctrl.text != widget.value) widget.onSubmitted?.call(_ctrl.text);
    });
  }

  @override
  void didUpdateWidget(covariant _InspectorTextField old) {
    super.didUpdateWidget(old);
    if (!_focus.hasFocus && widget.value != _ctrl.text) _ctrl.text = widget.value;
  }

  @override
  void dispose() {
    _ctrl.dispose();
    _focus.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return TextField(
      controller: _ctrl,
      focusNode: _focus,
      keyboardType: widget.numeric
          ? const TextInputType.numberWithOptions(decimal: true)
          : (widget.multiline ? TextInputType.multiline : TextInputType.text),
      minLines: widget.multiline ? 2 : 1,
      maxLines: widget.multiline ? 6 : 1,
      style: const TextStyle(fontSize: 12),
      decoration: InputDecoration(labelText: widget.label, isDense: true, border: const OutlineInputBorder()),
      onChanged: widget.onChanged,
      onSubmitted: widget.onSubmitted,
    );
  }
}

/// Draws a portal's row boundaries on the layout canvas, so it is clear which
/// band the fields inside it are drawn in (#36).
class _PortalRowsPainter extends CustomPainter {

  const _PortalRowsPainter({required this.rowHeight});
  final double rowHeight;

  @override
  void paint(Canvas canvas, Size size) {
    if (rowHeight <= 0) return;
    final line = Paint()
      ..color = Colors.indigo.withValues(alpha: 0.25)
      ..strokeWidth = 1;
    for (var y = rowHeight; y < size.height; y += rowHeight) {
      canvas.drawLine(Offset(0, y), Offset(size.width, y), line);
    }
  }

  @override
  bool shouldRepaint(_PortalRowsPainter old) => old.rowHeight != rowHeight;
}
