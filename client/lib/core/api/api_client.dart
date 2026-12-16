import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;
import 'dart:typed_data';

import 'package:file4base_client/core/crypto/payload_cipher.dart';
import 'package:file4base_client/core/models/file_reference_models.dart';
import 'package:file4base_client/core/models/script_models.dart';
import 'package:file4base_client/core/models/script_trigger_models.dart';
import 'package:file4base_client/core/models/transfer_models.dart';
import 'package:file4base_client/features/layout_engine/script_files.dart';
import 'package:flutter/foundation.dart' show immutable;
import 'package:http/http.dart' as http;

export '../crypto/payload_cipher.dart';
export '../models/file_reference_models.dart';
export '../models/script_models.dart';
export '../models/script_trigger_models.dart';
export '../models/transfer_models.dart';

/// A page of related records, and whether more of them go on past it: exact,
/// as the server reads one record past each page to say so (#206).
typedef RelatedRowsPage = ({List<Map<String, dynamic>> records, bool more});

/// Whether the solution's scripts can send mail through SMTP (#133).
@immutable
class MailStatus {
  const MailStatus({this.configured = false, this.scope = '', this.fromName = '', this.fromAddress = '', this.maxBatch = 100});

  factory MailStatus.fromJson(Map<String, dynamic> json) => MailStatus(
        configured: json['smtp_configured'] == true,
        scope: json['scope']?.toString() ?? '',
        fromName: json['from_name']?.toString() ?? '',
        fromAddress: json['from_address']?.toString() ?? '',
        maxBatch: json['max_batch'] is int && (json['max_batch'] as int) > 0 ? json['max_batch'] as int : 100,
      );

  final bool configured;

  /// `solution` or `server`: whose profile it is.
  final String scope;
  final String fromName;
  final String fromAddress;

  /// The most messages one send request carries.
  final int maxBatch;

  /// "Name <address>", as the compose window shows the sender.
  String get fromLabel => fromName.isEmpty ? fromAddress : '$fromName <$fromAddress>';
}

/// One message of a Send Mail step, its calculations evaluated.
@immutable
class OutgoingMail {
  const OutgoingMail({this.to = '', this.cc = '', this.bcc = '', this.subject = '', this.message = ''});
  final String to;
  final String cc;
  final String bcc;
  final String subject;
  final String message;

  bool get hasRecipient => '$to$cc$bcc'.trim().isNotEmpty;

  Map<String, dynamic> toJson() => {'to': to, 'cc': cc, 'bcc': bcc, 'subject': subject, 'message': message};
}

/// A file attached to a Send Mail step.
@immutable
class MailAttachment {
  const MailAttachment({required this.name, required this.bytes, this.contentType = ''});
  final String name;
  final Uint8List bytes;
  final String contentType;

  Map<String, dynamic> toJson() => {
        'name': name,
        if (contentType.isNotEmpty) 'content_type': contentType,
        'data': base64Encode(bytes),
      };
}

/// A write to the first related record along a path was refused because that
/// record is another one now (#206). [current] is the record there, or null
/// when there is none; nothing was saved.
class RelatedChangedException implements Exception {
  RelatedChangedException(this.current);

  final Map<String, dynamic>? current;

  @override
  String toString() => 'the related record changed since it was shown; nothing was saved';
}

/// RFC 9457 Problem Details Exception
class ApiException implements Exception {

  ApiException({
    required this.statusCode,
    required this.title,
    required this.detail,
    this.type,
    this.instance,
    this.traceId,
    this.raw = const {},
  });

  factory ApiException.fromResponse(http.Response response) {
    var title = 'HTTP ${response.statusCode} Error';
    var detail = response.body;
    String? type;
    String? instance;
    var traceId = response.headers['x-trace-id'];
    var raw = <String, dynamic>{};

    if (response.body.isNotEmpty) {
      try {
        final decoded = jsonDecode(response.body);
        if (decoded is Map<String, dynamic>) {
          raw = decoded;
          title = decoded['title'] as String? ?? title;
          detail = decoded['detail'] as String? ?? detail;
          type = decoded['type'] as String?;
          instance = decoded['instance'] as String?;
          traceId = decoded['trace_id'] as String? ?? traceId;
        }
      } catch (_) {}
    }

    return ApiException(
      statusCode: response.statusCode,
      title: title,
      detail: detail,
      type: type,
      instance: instance,
      traceId: traceId,
      raw: raw,
    );
  }
  final int statusCode;
  final String title;
  final String detail;
  final String? type;
  final String? instance;
  final String? traceId;
  final Map<String, dynamic> raw;

  @override
  String toString() {
    final tid = traceId != null ? ' [Trace ID: $traceId]' : '';
    return 'ApiException ($statusCode): $title - $detail$tid';
  }
}

/// Why the records of another solution's table could not be read through an
/// external occurrence (#107): the server's 424 `external_unavailable`.
class ExternalUnavailable {
  const ExternalUnavailable({
    required this.reason,
    this.reference = '',
    this.database = '',
    this.detail = '',
  });

  /// The 424 of an external occurrence, or null for any other error.
  static ExternalUnavailable? of(Object error) {
    if (error is! ApiException || error.statusCode != 424 || error.raw['code'] != 'external_unavailable') {
      return null;
    }
    return ExternalUnavailable(
      reason: error.raw['reason'] as String? ?? missing,
      reference: error.raw['reference'] as String? ?? '',
      database: error.raw['database'] as String? ?? '',
      detail: error.detail,
    );
  }

  /// The reasons the server gives.
  static const missing = 'missing';
  static const notSignedIn = 'not_signed_in';
  static const noAccess = 'no_access';
  static const schemaMismatch = 'schema_mismatch';

  final String reason;

  /// The file reference and the solution it is mapped to.
  final String reference;
  final String database;
  final String detail;

  bool get isNotSignedIn => reason == notSignedIn;

  /// What is wrong and what to do about it, in a sentence a user can act on.
  String get message {
    final source = reference.isEmpty ? 'another solution' : '"$reference"';
    final solution = database.isEmpty ? source : '"$database" (through $source)';
    switch (reason) {
      case notSignedIn:
        return 'Not signed in to $solution. Sign in to it to show these records.';
      case noAccess:
        return 'Your account in $solution may not read these records. Ask its administrator for access.';
      case schemaMismatch:
        return 'The table or a field read through $source is no longer in $solution. '
            'Verify the file reference in File > Manage > File References.';
      default:
        if (database.isEmpty) {
          return 'The file reference $source is not mapped to a solution. Map it in File > Manage > File References.';
        }
        return detail.isNotEmpty ? detail : 'The solution $solution is not available on this server.';
    }
  }
}

/// W3C TraceContext implementation (W3C Recommendation / OpenTelemetry compliant)
class TraceContext {

  TraceContext({required this.traceId, required this.spanId});

  factory TraceContext.create() {
    return TraceContext(
      traceId: _generateHex(16), // 16 bytes = 32 hex chars
      spanId: _generateHex(8),   // 8 bytes = 16 hex chars
    );
  }
  final String traceId;
  final String spanId;

  static String _generateHex(int byteCount) {
    math.Random rng;
    try {
      rng = math.Random.secure();
    } catch (_) {
      rng = math.Random();
    }
    final buffer = StringBuffer();
    for (var i = 0; i < byteCount; i++) {
      buffer.write(rng.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }

  String get traceparent => '00-$traceId-$spanId-01';

  Map<String, String> toHeaders() => {
    'traceparent': traceparent,
    'X-Trace-ID': traceId,
  };
}

class TableModel {

  const TableModel({
    required this.id,
    required this.name,
    required this.displayName,
    this.description,
    this.columns = const [],
    this.privileges,
  });

  factory TableModel.fromJson(Map<String, dynamic> json) {
    final rawCols = json['columns'] as List<dynamic>? ?? [];
    final privileges = json['privileges'];
    return TableModel(
      id: json['id'] as String,
      name: json['name'] as String,
      displayName: json['display_name'] as String,
      description: json['description'] as String?,
      columns: rawCols.map((c) => ColumnModel.fromJson(c as Map<String, dynamic>)).toList(),
      privileges: privileges is Map<String, dynamic> ? RecordPrivileges.fromJson(privileges) : null,
    );
  }
  final String id;
  final String name;
  final String displayName;
  final String? description;
  final List<ColumnModel> columns;

  /// What the session may do with the table's records, as the table of an
  /// occurrence says (GET /occurrences/{id}/table). For another solution's
  /// table, it is what the account the session holds there may do (#107).
  /// Null when the server did not say.
  final RecordPrivileges? privileges;
}

/// What an account may do with the records of a table.
class RecordPrivileges {
  const RecordPrivileges({this.read = false, this.create = false, this.edit = false, this.delete = false});

  factory RecordPrivileges.fromJson(Map<String, dynamic> json) => RecordPrivileges(
        read: json['read'] as bool? ?? false,
        create: json['create'] as bool? ?? false,
        edit: json['edit'] as bool? ?? false,
        delete: json['delete'] as bool? ?? false,
      );

  /// Every privilege: what a table of the session's own solution is given
  /// when nothing else says, its writes being authorized by the server.
  static const all = RecordPrivileges(read: true, create: true, edit: true, delete: true);

  final bool read;
  final bool create;
  final bool edit;
  final bool delete;
}

class ColumnModel {

  const ColumnModel({
    required this.id,
    required this.tableId,
    required this.name,
    required this.displayName,
    required this.fieldType,
    this.isNullable = true,
    this.isPrimaryKey = false,
    this.defaultValue,
    this.calculationFormula,
    this.validationRules,
    this.maxRepetitions = 1,
    this.sourceFieldId,
  });

  factory ColumnModel.fromJson(Map<String, dynamic> json) {
    return ColumnModel(
      id: json['id'] as String,
      tableId: json['table_id'] as String,
      name: json['name'] as String,
      displayName: json['display_name'] as String,
      fieldType: json['field_type'] as String,
      isNullable: json['is_nullable'] as bool? ?? true,
      isPrimaryKey: json['is_primary_key'] as bool? ?? false,
      defaultValue: json['default_value'] as String?,
      calculationFormula: json['calculation_formula'] as String?,
      validationRules: json['validation_rules'] as String?,
      maxRepetitions: (json['max_repetitions'] as num?)?.toInt() ?? 1,
      sourceFieldId: json['source_field_id'] as String?,
    );
  }

  /// The FileMaker id of the field a migrated column comes from (#107), by
  /// which a field another solution's migration knew only by id is found.
  final String? sourceFieldId;

  /// Whether [name], a field of another solution's table, is the marker
  /// `#<id>` of a field the migration knew only by its FileMaker id.
  static bool isFieldMarker(String? name) => name != null && RegExp(r'^#[0-9]+$').hasMatch(name);

  /// The field of [columns] a name of another solution's field stands for
  /// (#107): the field of that name, or for a marker the one field migrated
  /// with its id, as the server resolves it. Null when there is none, or
  /// several: the stored name is then kept as it is, never replaced by
  /// another field.
  static ColumnModel? externalField(List<ColumnModel> columns, String? name) {
    if (name == null || name.isEmpty) return null;
    if (!isFieldMarker(name)) return columns.where((c) => c.name == name).firstOrNull;
    final found = columns.where((c) => c.sourceFieldId == name.substring(1)).toList();
    return found.length == 1 ? found.single : null;
  }

  /// How a stored name of another solution's field no field answers is
  /// shown.
  static String unresolvedLabel(String name) =>
      isFieldMarker(name) ? 'field $name (unresolved)' : '$name (not in that table)';

  /// The largest maximum number of repetitions a field may have, as in
  /// FileMaker.
  static const int repetitionsLimit = 32000;

  final String id;
  final String tableId;
  final String name;
  final String displayName;
  final String fieldType;
  final bool isNullable;
  final bool isPrimaryKey;
  final String? defaultValue;
  final String? calculationFormula;
  final String? validationRules;

  /// How many repetitions the field has: 1 when it does not repeat. A
  /// record carries repetition n (from 2) under the key [repetitionKey].
  final int maxRepetitions;

  bool get isRepeating => maxRepetitions > 1;

  /// The field's auto-enter and storage options, kept as a JSON object in
  /// [defaultValue]; empty when it holds none (or an older plain text).
  Map<String, dynamic> get fieldOptions {
    final raw = defaultValue;
    if (raw == null || raw.isEmpty || !raw.trimLeft().startsWith('{')) return const {};
    try {
      final decoded = jsonDecode(raw);
      return decoded is Map<String, dynamic> ? decoded : const {};
    } on FormatException {
      return const {};
    }
  }

  /// Whether the auto-enter options prohibit modifying the value during data
  /// entry: Browse mode shows the field read-only, and only a script's write
  /// may set it.
  bool get prohibitsModification => fieldOptions['prohibit_modification'] == true;

  /// The record key of repetition [n] of the field [name]: the field itself
  /// for the first, `name[n]` for the others.
  static String repetitionKey(String name, int n) => n <= 1 ? name : '$name[$n]';

  /// What the column physically stores, which is its own type except for a
  /// calculation, held as whatever its formula produces. A numeric
  /// calculation sorts, compares and totals like a number (#30, #32), and a
  /// container result reads, and is shown, like a container field.
  String get storageType {
    if (fieldType != 'CALCULATION' || calculationFormula == null) return fieldType;
    try {
      final raw = jsonDecode(calculationFormula!);
      if (raw is! Map) return 'TEXT';
      final result = (raw['result_type'] as String? ?? 'Text').toLowerCase();
      return switch (result) {
        'number' => 'NUMBER',
        'date' => 'DATE',
        'time' || 'timestamp' => 'TIMESTAMP',
        'boolean' => 'BOOLEAN',
        'container' => 'CONTAINER',
        _ => 'TEXT',
      };
    } catch (_) {
      return 'TEXT';
    }
  }

  /// Why a value list cannot take its values from this field, or null when
  /// it can. FileMaker refuses a field it cannot index, and so does the
  /// server: an unstored calculation is computed only when it is shown, and a
  /// summary field has no value in a record, so a list of either would always
  /// be empty.
  String? get unindexableReason {
    if (fieldType == 'SUMMARY') return 'it is a summary field, which has no value in a record';
    if (fieldType != 'CALCULATION' || calculationFormula == null) return null;
    try {
      final raw = jsonDecode(calculationFormula!);
      if (raw is Map && raw['stored'] == false) {
        return 'it is an unstored calculation, computed only when it is shown; '
            'store its result (Field Options > Storage) or choose another field';
      }
    } on FormatException {
      // A formula kept as plain text is stored.
    }
    return null;
  }

  ColumnModel copyWith({
    String? id,
    String? tableId,
    String? name,
    String? displayName,
    String? fieldType,
    bool? isNullable,
    bool? isPrimaryKey,
    String? defaultValue,
    String? calculationFormula,
    String? validationRules,
    int? maxRepetitions,
  }) {
    return ColumnModel(
      id: id ?? this.id,
      tableId: tableId ?? this.tableId,
      name: name ?? this.name,
      displayName: displayName ?? this.displayName,
      fieldType: fieldType ?? this.fieldType,
      isNullable: isNullable ?? this.isNullable,
      isPrimaryKey: isPrimaryKey ?? this.isPrimaryKey,
      defaultValue: defaultValue ?? this.defaultValue,
      calculationFormula: calculationFormula ?? this.calculationFormula,
      validationRules: validationRules ?? this.validationRules,
      maxRepetitions: maxRepetitions ?? this.maxRepetitions,
      sourceFieldId: sourceFieldId,
    );
  }
}

/// A named set of values a field can be filled from (#31).
///
/// A value list only decides what a field *offers*. It does not restrict what
/// can be stored: that is the "existing value" validation rule.
class ValueListModel {

  const ValueListModel({
    required this.id,
    required this.name,
    this.kind = kindCustom,
    this.customValues = '',
    this.sourceTableId,
    this.sourceColumnId,
    this.secondColumnId,
    this.showSecondOnly = false,
    this.sortBy = sortFirst,
    this.sourceOccurrenceId,
    this.relatedOccurrenceId,
    this.sourceColumnName,
    this.secondColumnName,
  });

  factory ValueListModel.fromJson(Map<String, dynamic> json) => ValueListModel(
        id: json['id'] as String,
        name: json['name'] as String? ?? '',
        kind: json['kind'] as String? ?? kindCustom,
        customValues: json['custom_values'] as String? ?? '',
        sourceTableId: json['source_table_id'] as String?,
        sourceColumnId: json['source_column_id'] as String?,
        secondColumnId: json['second_column_id'] as String?,
        showSecondOnly: json['show_second_only'] as bool? ?? false,
        sortBy: json['sort_by'] as String? ?? sortFirst,
        sourceOccurrenceId: json['source_occurrence_id'] as String?,
        relatedOccurrenceId: json['related_occurrence_id'] as String?,
        sourceColumnName: json['source_column_name'] as String?,
        secondColumnName: json['second_column_name'] as String?,
      );
  /// A fixed list the designer typed.
  static const String kindCustom = 'custom';

  /// The values a field already holds, so the list grows with the data.
  static const String kindFromField = 'field';

  /// What a list taken from a field is sorted by.
  static const String sortFirst = 'first';
  static const String sortSecond = 'second';

  final String id;
  final String name;
  final String kind;

  /// One value per line, for a custom list.
  final String customValues;

  final String? sourceTableId;
  final String? sourceColumnId;

  /// A second field of the same table, shown beside the first one, or in its
  /// place with [showSecondOnly]. Choosing an entry still stores the first
  /// field's value.
  final String? secondColumnId;
  final bool showSecondOnly;

  /// [sortFirst] or [sortSecond].
  final String sortBy;

  /// With [relatedOccurrenceId], the list offers only the values of the
  /// records related to the current record of that occurrence, read through
  /// [sourceOccurrenceId], an occurrence of the list's table.
  final String? sourceOccurrenceId;
  final String? relatedOccurrenceId;

  /// For a list taken from a field of another solution's table, through
  /// [sourceOccurrenceId], an external occurrence (#107): its field and its
  /// second field, by name, since this solution's catalog has no id for
  /// them.
  final String? sourceColumnName;
  final String? secondColumnName;

  bool get isFromField => kind == kindFromField;

  /// True when what the list offers depends on the record it is shown on.
  bool get isRelated => isFromField && relatedOccurrenceId != null;

  /// The values of a custom list, in order, without blanks or repeats. A list
  /// taken from a field is resolved by the server instead.
  List<String> get customValueList {
    final seen = <String>{};
    final values = <String>[];
    for (final line in customValues.replaceAll('\r\n', '\n').split('\n')) {
      final value = line.trim();
      if (value.isEmpty || !seen.add(value)) continue;
      values.add(value);
    }
    return values;
  }

  Map<String, dynamic> toJson() => {
        'name': name,
        'kind': kind,
        'custom_values': customValues,
        'source_table_id': sourceTableId,
        'source_column_id': sourceColumnId,
        'second_column_id': secondColumnId,
        'show_second_only': showSecondOnly,
        'sort_by': sortBy,
        'source_occurrence_id': sourceOccurrenceId,
        'related_occurrence_id': relatedOccurrenceId,
        'source_column_name': ?sourceColumnName,
        'second_column_name': ?secondColumnName,
      };

  ValueListModel copyWith({
    String? name,
    String? kind,
    String? customValues,
    String? sourceTableId,
    String? sourceColumnId,
    String? secondColumnId,
    bool? showSecondOnly,
    String? sortBy,
    String? sourceOccurrenceId,
    String? relatedOccurrenceId,
    String? sourceColumnName,
    String? secondColumnName,
  }) =>
      ValueListModel(
        id: id,
        name: name ?? this.name,
        kind: kind ?? this.kind,
        customValues: customValues ?? this.customValues,
        sourceTableId: sourceTableId ?? this.sourceTableId,
        sourceColumnId: sourceColumnId ?? this.sourceColumnId,
        secondColumnId: secondColumnId ?? this.secondColumnId,
        showSecondOnly: showSecondOnly ?? this.showSecondOnly,
        sortBy: sortBy ?? this.sortBy,
        sourceOccurrenceId: sourceOccurrenceId ?? this.sourceOccurrenceId,
        relatedOccurrenceId: relatedOccurrenceId ?? this.relatedOccurrenceId,
        sourceColumnName: sourceColumnName ?? this.sourceColumnName,
        secondColumnName: secondColumnName ?? this.secondColumnName,
      );
}

/// One entry a value list offers: the [value] choosing it stores and, for a
/// list with a second field, that field's value on the same record.
class ValueListItem {
  const ValueListItem(this.value, {this.second});

  factory ValueListItem.fromJson(Map<String, dynamic> json) => ValueListItem(
        json['value']?.toString() ?? '',
        second: json['second']?.toString(),
      );

  final String value;
  final String? second;

  /// What the entry shows when the list shows only its second field.
  String get secondText => second ?? '';
}

/// The entries a value list offers now; `truncated` is true when it has more
/// than the server gives.
typedef ValueListOffer = ({List<ValueListItem> items, bool truncated});

/// Where an external table occurrence's records live: a file reference
/// (FileMaker's external data source) and the table of the solution it is
/// mapped to. The table is empty until the reference is bound.
@immutable
class ExternalOccurrenceModel {

  const ExternalOccurrenceModel({
    required this.fileReferenceId,
    required this.fileReference,
    this.table = '',
    this.database = '',
  });

  factory ExternalOccurrenceModel.fromJson(Map<String, dynamic> json) {
    return ExternalOccurrenceModel(
      fileReferenceId: json['file_reference_id'] as String? ?? '',
      fileReference: json['file_reference'] as String? ?? '',
      table: json['table'] as String? ?? '',
      database: json['database'] as String? ?? '',
    );
  }
  final String fileReferenceId;

  /// The data source name, as FileMaker shows it in the graph.
  final String fileReference;

  /// The table in the other solution, or empty while unbound.
  final String table;

  /// The solution the reference is mapped to, or empty while unmapped.
  final String database;

  Map<String, dynamic> toJson() => {
    'file_reference_id': fileReferenceId,
    'file_reference': fileReference,
    if (table.isNotEmpty) 'table': table,
    if (database.isNotEmpty) 'database': database,
  };
}

class TableOccurrenceModel {

  const TableOccurrenceModel({
    required this.id,
    required this.baseTableId,
    required this.name,
    required this.xPos,
    required this.yPos,
    this.external,
  });

  factory TableOccurrenceModel.fromJson(Map<String, dynamic> json) {
    final external = json['external'];
    return TableOccurrenceModel(
      id: json['id'] as String,
      baseTableId: json['base_table_id'] as String?,
      name: json['name'] as String? ?? '',
      xPos: (json['x_pos'] as num?)?.toDouble() ?? 100.0,
      yPos: (json['y_pos'] as num?)?.toDouble() ?? 100.0,
      external: external is Map<String, dynamic> ? ExternalOccurrenceModel.fromJson(external) : null,
    );
  }
  final String id;

  /// The local base table, or null for an occurrence of another solution's
  /// table ([external]).
  final String? baseTableId;
  final String name;
  final double xPos;
  final double yPos;
  final ExternalOccurrenceModel? external;

  /// Whether the occurrence's records live in another solution.
  bool get isExternal => external != null;

  Map<String, dynamic> toJson() => {
    'id': id,
    if (baseTableId != null) 'base_table_id': baseTableId,
    'name': name,
    'x_pos': xPos,
    'y_pos': yPos,
    if (external != null) 'external': external!.toJson(),
  };

  TableOccurrenceModel copyWith({
    String? id,
    String? baseTableId,
    String? name,
    double? xPos,
    double? yPos,
  }) {
    return TableOccurrenceModel(
      id: id ?? this.id,
      baseTableId: baseTableId ?? this.baseTableId,
      name: name ?? this.name,
      xPos: xPos ?? this.xPos,
      yPos: yPos ?? this.yPos,
      external: external,
    );
  }
}

/// One match criterion of a relationship: a left field, a comparison and a
/// right field. A record is related when it meets every criterion.
@immutable
class RelationshipPredicateModel {

  const RelationshipPredicateModel({
    required this.leftColumnId,
    required this.rightColumnId,
    this.operator = '=',
    this.leftColumnName,
    this.rightColumnName,
  });

  factory RelationshipPredicateModel.fromJson(Map<String, dynamic> json) {
    return RelationshipPredicateModel(
      leftColumnId: json['left_column_id'] as String? ?? '',
      rightColumnId: json['right_column_id'] as String? ?? '',
      operator: json['operator'] as String? ?? '=',
      leftColumnName: json['left_column_name'] as String?,
      rightColumnName: json['right_column_name'] as String?,
    );
  }
  final String leftColumnId;
  final String rightColumnId;
  final String operator;
  final String? leftColumnName;
  final String? rightColumnName;

  RelationshipPredicateModel copyWith({String? leftColumnId, String? rightColumnId, String? operator}) {
    return RelationshipPredicateModel(
      leftColumnId: leftColumnId ?? this.leftColumnId,
      rightColumnId: rightColumnId ?? this.rightColumnId,
      operator: operator ?? this.operator,
      leftColumnName: leftColumnId == null ? leftColumnName : null,
      rightColumnName: rightColumnId == null ? rightColumnName : null,
    );
  }

  /// A side on an occurrence of another solution's table has no local field
  /// id: it is sent by its field name, which the server resolves there.
  Map<String, dynamic> toJson() => {
    'left_column_id': leftColumnId,
    if (leftColumnId.isEmpty && leftColumnName != null) 'left_column_name': leftColumnName,
    'operator': operator,
    'right_column_id': rightColumnId,
    if (rightColumnId.isEmpty && rightColumnName != null) 'right_column_name': rightColumnName,
  };

  /// What names each side: its field id, or its field name on an external
  /// occurrence, which has no local id.
  String get _leftKey => leftColumnId.isEmpty ? '::${leftColumnName ?? ''}' : leftColumnId;
  String get _rightKey => rightColumnId.isEmpty ? '::${rightColumnName ?? ''}' : rightColumnId;

  @override
  bool operator ==(Object other) =>
      other is RelationshipPredicateModel &&
      other._leftKey == _leftKey &&
      other._rightKey == _rightKey &&
      other.operator == operator;

  @override
  int get hashCode => Object.hash(_leftKey, operator, _rightKey);
}

class RelationshipModel {

  const RelationshipModel({
    required this.id,
    required this.name,
    required this.leftOccurrenceId,
    required this.leftColumnId,
    required this.rightOccurrenceId,
    required this.rightColumnId,
    this.operator = '=',
    this.allowCreation = false,
    this.cascadeDelete = false,
    this.sortRelated,
    this.leftAllowCreation = false,
    this.leftCascadeDelete = false,
    this.leftSortRelated,
    this._predicates,
  });

  factory RelationshipModel.fromJson(Map<String, dynamic> json) {
    final rawPredicates = json['predicates'] as List<dynamic>?;
    return RelationshipModel(
      id: json['id'] as String,
      name: json['name'] as String? ?? '',
      leftOccurrenceId: json['left_occurrence_id'] as String,
      leftColumnId: json['left_column_id'] as String? ?? '',
      rightOccurrenceId: json['right_occurrence_id'] as String,
      rightColumnId: json['right_column_id'] as String? ?? '',
      operator: json['operator'] as String? ?? '=',
      allowCreation: json['allow_creation'] as bool? ?? false,
      cascadeDelete: json['cascade_delete'] as bool? ?? false,
      sortRelated: json['sort_related'] as String?,
      leftAllowCreation: json['left_allow_creation'] as bool? ?? false,
      leftCascadeDelete: json['left_cascade_delete'] as bool? ?? false,
      leftSortRelated: json['left_sort_related'] as String?,
      predicates: rawPredicates == null || rawPredicates.isEmpty
          ? null
          : rawPredicates
              .map((item) => RelationshipPredicateModel.fromJson(item as Map<String, dynamic>))
              .toList(),
    );
  }
  final String id;
  final String name;
  final String leftOccurrenceId;
  final String leftColumnId;
  final String rightOccurrenceId;
  final String rightColumnId;
  final String operator;

  /// The right side's options, as FileMaker sets them on the side they act
  /// on: records of the right side are created from a record of the left,
  /// deleted with it, and read from it in this order.
  final bool allowCreation;
  final bool cascadeDelete;
  final String? sortRelated;

  /// The left side's options, which act the other way round.
  final bool leftAllowCreation;
  final bool leftCascadeDelete;
  final String? leftSortRelated;

  final List<RelationshipPredicateModel>? _predicates;

  /// Whether records of [occurrenceId], one of the two sides, may be created
  /// through the relationship from a record of the other side.
  bool allowsCreationIn(String occurrenceId) =>
      occurrenceId == rightOccurrenceId ? allowCreation : occurrenceId == leftOccurrenceId && leftAllowCreation;

  /// Every match criterion in order. The first is the relationship's own
  /// left field, operator and right field; a server that predates multiple
  /// criteria sends only that pair.
  List<RelationshipPredicateModel> get predicates =>
      _predicates ??
      [RelationshipPredicateModel(leftColumnId: leftColumnId, rightColumnId: rightColumnId, operator: operator)];

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'left_occurrence_id': leftOccurrenceId,
    'left_column_id': leftColumnId,
    'right_occurrence_id': rightOccurrenceId,
    'right_column_id': rightColumnId,
    'operator': operator,
    'allow_creation': allowCreation,
    'cascade_delete': cascadeDelete,
    if (sortRelated != null) 'sort_related': sortRelated,
    'left_allow_creation': leftAllowCreation,
    'left_cascade_delete': leftCascadeDelete,
    if (leftSortRelated != null) 'left_sort_related': leftSortRelated,
    'predicates': predicates.map((p) => p.toJson()).toList(),
  };
}

class LayoutModel {

  const LayoutModel({
    required this.id,
    required this.name,
    required this.tableOccurrenceId,
    required this.definition,
  });

  factory LayoutModel.fromJson(Map<String, dynamic> json) {
    final rawDef = json['definition'];
    var defMap = <String, dynamic>{};
    if (rawDef is Map<String, dynamic>) {
      defMap = rawDef;
    } else if (rawDef is String) {
      try {
        defMap = jsonDecode(rawDef) as Map<String, dynamic>;
      } catch (_) {}
    }
    return LayoutModel(
      id: json['id'] as String,
      name: json['name'] as String,
      tableOccurrenceId: json['table_occurrence_id'] as String? ?? '',
      definition: defMap,
    );
  }
  final String id;
  final String name;
  final String tableOccurrenceId;
  final Map<String, dynamic> definition;
}

class UserLayoutPermissionModel { // 'read_write', 'read_only', 'none'

  const UserLayoutPermissionModel({
    required this.id,
    required this.userId,
    required this.layoutId,
    this.layoutName = '',
    this.accessLevel = 'read_write',
  });

  factory UserLayoutPermissionModel.fromJson(Map<String, dynamic> json) {
    return UserLayoutPermissionModel(
      id: json['id'] as String? ?? '',
      userId: json['user_id'] as String? ?? '',
      layoutId: json['layout_id'] as String? ?? '',
      layoutName: json['layout_name'] as String? ?? '',
      accessLevel: json['access_level'] as String? ?? 'read_write',
    );
  }
  final String id;
  final String userId;
  final String layoutId;
  final String layoutName;
  final String accessLevel;

  Map<String, dynamic> toJson() => {
        'id': id,
        'user_id': userId,
        'layout_id': layoutId,
        'access_level': accessLevel,
      };
}

class UserTablePermissionModel {

  const UserTablePermissionModel({
    required this.tableName, this.id = '',
    this.userId = '',
    this.accessLevel = 'read_write',
    this.canCreate = true,
    this.canEdit = true,
    this.canDelete = true,
    this.canModifySchema = false,
  });

  factory UserTablePermissionModel.fromJson(Map<String, dynamic> json) {
    final access = json['access_level'] as String? ?? 'read_write';
    final defaultWrite = access == 'read_write';
    return UserTablePermissionModel(
      id: json['id'] as String? ?? '',
      userId: json['user_id'] as String? ?? '',
      tableName: json['table_name'] as String? ?? '',
      accessLevel: access,
      canCreate: json['can_create'] as bool? ?? defaultWrite,
      canEdit: json['can_edit'] as bool? ?? defaultWrite,
      canDelete: json['can_delete'] as bool? ?? defaultWrite,
      canModifySchema: json['can_modify_schema'] as bool? ?? false,
    );
  }
  final String id;
  final String userId;
  final String tableName;
  final String accessLevel; // 'read_write', 'read_only', 'none'
  final bool canCreate;
  final bool canEdit;
  final bool canDelete;
  final bool canModifySchema;

  UserTablePermissionModel copyWith({
    String? id,
    String? userId,
    String? tableName,
    String? accessLevel,
    bool? canCreate,
    bool? canEdit,
    bool? canDelete,
    bool? canModifySchema,
  }) {
    return UserTablePermissionModel(
      id: id ?? this.id,
      userId: userId ?? this.userId,
      tableName: tableName ?? this.tableName,
      accessLevel: accessLevel ?? this.accessLevel,
      canCreate: canCreate ?? this.canCreate,
      canEdit: canEdit ?? this.canEdit,
      canDelete: canDelete ?? this.canDelete,
      canModifySchema: canModifySchema ?? this.canModifySchema,
    );
  }

  Map<String, dynamic> toJson() => {
        if (id.isNotEmpty) 'id': id,
        if (userId.isNotEmpty) 'user_id': userId,
        'table_name': tableName,
        'access_level': accessLevel,
        'can_create': canCreate,
        'can_edit': canEdit,
        'can_delete': canDelete,
        'can_modify_schema': canModifySchema,
      };
}

class MfaSetupModel {

  const MfaSetupModel({
    required this.userId,
    required this.username,
    required this.secret,
    required this.otpAuthUri,
    required this.issuer,
    this.mfaEnabled = false,
  });

  factory MfaSetupModel.fromJson(Map<String, dynamic> json) {
    return MfaSetupModel(
      userId: json['user_id'] as String? ?? '',
      username: json['username'] as String? ?? '',
      secret: json['secret'] as String? ?? '',
      otpAuthUri: json['otpauth_uri'] as String? ?? '',
      issuer: json['issuer'] as String? ?? 'File4Base',
      mfaEnabled: json['mfa_enabled'] as bool? ?? false,
    );
  }
  final String userId;
  final String username;
  final String secret;
  final String otpAuthUri;
  final String issuer;
  final bool mfaEnabled;
}

class UserModel {

  const UserModel({
    required this.id,
    required this.username,
    required this.role,
    this.isActive = true,
    this.mfaEnabled = false,
    this.superOwner = false,
    this.passwordPending = false,
    this.createdAt,
    this.updatedAt,
    this.permissions = const [],
    this.tablePermissions = const [],
  });

  factory UserModel.fromJson(Map<String, dynamic> json) {
    final rawPerms = json['permissions'];
    var perms = <UserLayoutPermissionModel>[];
    if (rawPerms is List) {
      perms = rawPerms
          .whereType<Map>()
          .map((p) => UserLayoutPermissionModel.fromJson(Map<String, dynamic>.from(p)))
          .toList();
    }
    final rawTablePerms = json['table_permissions'];
    var tblPerms = <UserTablePermissionModel>[];
    if (rawTablePerms is List) {
      tblPerms = rawTablePerms
          .whereType<Map>()
          .map((p) => UserTablePermissionModel.fromJson(Map<String, dynamic>.from(p)))
          .toList();
    }

    return UserModel(
      id: json['id'] as String? ?? '',
      username: json['username'] as String? ?? '',
      role: json['role'] as String? ?? 'user',
      isActive: json['is_active'] as bool? ?? true,
      mfaEnabled: json['mfa_enabled'] as bool? ?? false,
      superOwner: json['super_owner'] as bool? ?? false,
      passwordPending: json['password_pending'] as bool? ?? false,
      createdAt: json['created_at'] != null ? DateTime.tryParse(json['created_at'].toString()) : null,
      updatedAt: json['updated_at'] != null ? DateTime.tryParse(json['updated_at'].toString()) : null,
      permissions: perms,
      tablePermissions: tblPerms,
    );
  }
  final String id;
  final String username;
  final String role; // 'owner', 'admin', 'user'
  final bool isActive;
  final bool mfaEnabled;
  final bool superOwner;

  /// Created by a solution import or a FileMaker migration without a usable
  /// password (#198): the account cannot sign in until one is set.
  final bool passwordPending;
  final DateTime? createdAt;
  final DateTime? updatedAt;
  final List<UserLayoutPermissionModel> permissions;
  final List<UserTablePermissionModel> tablePermissions;

  bool get isOwner => role == 'owner';
  bool get isAdmin => role == 'admin' || role == 'owner';

  UserModel copyWith({
    String? id,
    String? username,
    String? role,
    bool? isActive,
    bool? mfaEnabled,
    bool? superOwner,
    bool? passwordPending,
    DateTime? createdAt,
    DateTime? updatedAt,
    List<UserLayoutPermissionModel>? permissions,
    List<UserTablePermissionModel>? tablePermissions,
  }) {
    return UserModel(
      id: id ?? this.id,
      username: username ?? this.username,
      role: role ?? this.role,
      isActive: isActive ?? this.isActive,
      mfaEnabled: mfaEnabled ?? this.mfaEnabled,
      superOwner: superOwner ?? this.superOwner,
      passwordPending: passwordPending ?? this.passwordPending,
      createdAt: createdAt ?? this.createdAt,
      updatedAt: updatedAt ?? this.updatedAt,
      permissions: permissions ?? this.permissions,
      tablePermissions: tablePermissions ?? this.tablePermissions,
    );
  }

  Map<String, dynamic> toJson() => {
    'id': id,
    'username': username,
    'role': role,
    'is_active': isActive,
    'mfa_enabled': mfaEnabled,
    'super_owner': superOwner,
    'password_pending': passwordPending,
    if (createdAt != null) 'created_at': createdAt!.toIso8601String(),
    if (updatedAt != null) 'updated_at': updatedAt!.toIso8601String(),
    'permissions': permissions.map((p) => p.toJson()).toList(),
    'table_permissions': tablePermissions.map((p) => p.toJson()).toList(),
  };
}

/// A custom function of the solution: a name, its parameters, and a formula
/// over them, which every formula of the solution may call.
class CustomFunctionModel {
  const CustomFunctionModel({
    required this.name,
    this.id = '',
    this.parameters = const [],
    this.formula = '',
    this.access = 'all',
  });

  factory CustomFunctionModel.fromJson(Map<String, dynamic> json) => CustomFunctionModel(
        id: json['id'] as String? ?? '',
        name: json['name'] as String? ?? '',
        parameters: (json['parameters'] as List<dynamic>? ?? const []).map((p) => '$p').toList(),
        formula: json['formula'] as String? ?? '',
        access: json['access'] as String? ?? 'all',
      );

  final String id;
  final String name;
  final List<String> parameters;
  final String formula;

  /// `all`, or `full_access` for a function only full-access accounts see.
  final String access;

  bool get fullAccessOnly => access == 'full_access';

  /// How the calculation editor shows it: `Name ( a ; b )`, or the name
  /// alone for a function without parameters.
  String get signature => parameters.isEmpty ? name : '$name ( ${parameters.join(' ; ')} )';

  CustomFunctionModel copyWith({String? id, String? name, List<String>? parameters, String? formula, String? access}) =>
      CustomFunctionModel(
        id: id ?? this.id,
        name: name ?? this.name,
        parameters: parameters ?? this.parameters,
        formula: formula ?? this.formula,
        access: access ?? this.access,
      );

  Map<String, dynamic> toJson() => {
        'name': name,
        'parameters': parameters,
        'formula': formula,
        'access': access,
      };
}

/// A formula that calls a custom function: of a field (`calculation`,
/// `auto_enter`, `validation`), of another custom function, of a script step,
/// or of a layout's button or trigger.
class CustomFunctionUsage {
  const CustomFunctionUsage({
    required this.kind,
    required this.id,
    required this.name,
    this.detail = '',
  });

  factory CustomFunctionUsage.fromJson(Map<String, dynamic> json) => CustomFunctionUsage(
        kind: json['kind'] as String? ?? '',
        id: json['id'] as String? ?? '',
        name: json['name'] as String? ?? '',
        detail: json['detail'] as String? ?? '',
      );

  static List<CustomFunctionUsage> listFrom(Object? raw) => (raw as List<dynamic>? ?? const [])
      .whereType<Map<String, dynamic>>()
      .map(CustomFunctionUsage.fromJson)
      .toList();

  final String kind;
  final String id;
  final String name;
  final String detail;

  String get describe {
    final what = switch (kind) {
      'calculation' => 'Calculation field',
      'auto_enter' => 'Auto-enter calculation',
      'validation' => 'Validation formula',
      'custom_function' => 'Custom function',
      'script_step' => 'Script',
      'layout' => 'Layout',
      _ => kind,
    };
    return detail.isEmpty ? '$what: $name' : '$what: $name ($detail)';
  }
}

/// What the server says of a formula being written.
class FormulaCheckModel {
  const FormulaCheckModel({required this.valid, this.message = '', this.position, this.unknownFields = const []});

  factory FormulaCheckModel.fromJson(Map<String, dynamic> json) => FormulaCheckModel(
        valid: json['valid'] as bool? ?? false,
        message: json['message'] as String? ?? '',
        position: (json['position'] as num?)?.toInt(),
        unknownFields: (json['unknown_fields'] as List<dynamic>? ?? const []).map((f) => '$f').toList(),
      );

  final bool valid;
  final String message;
  final int? position;
  final List<String> unknownFields;
}

/// What Self reads in a condition of a layout object: the field the object
/// shows, of the record evaluated ([occurrence] null) or of a related
/// occurrence, by name, in the repetition the object shows; or, for a text
/// or a button, the [text] it shows, which is its Self in FileMaker.
class ConditionSelf {
  const ConditionSelf(this.field, {this.occurrence, this.repetition = 1}) : text = null;

  /// The Self of a text or a button: the text it shows.
  const ConditionSelf.text(String this.text)
      : field = '',
        occurrence = null,
        repetition = 1;

  final String field;
  final String? occurrence;
  final int repetition;
  final String? text;

  Map<String, dynamic> toJson() => text != null
      ? {'text': text}
      : {
          'field': field,
          if (occurrence != null && occurrence!.isNotEmpty) 'occurrence': occurrence,
          if (repetition > 1) 'repetition': repetition,
        };
}

/// The record of a layout a portal's rows are evaluated in: the layout's
/// occurrence (its id or name) and the record's id. FileMaker evaluates a
/// portal row's conditions and the portal's filter from the layout, with the
/// row as the current record of the portal's occurrence: a field of the
/// layout's occurrence reads this record, never one read back from the row.
typedef EvaluationContext = ({String occurrence, String recordId});

/// What one watched expression came to (#50): a value, or the reason it has
/// none.
class EvaluationModel {

  const EvaluationModel({
    required this.expression,
    this.text = '',
    this.resultType = '',
    this.fields = const [],
    this.unknownFields = const [],
    this.error = '',
    this.variables = const {},
  });

  factory EvaluationModel.fromJson(Map<String, dynamic> json) {
    List<String> strings(String key) =>
        (json[key] as List<dynamic>? ?? const []).whereType<String>().toList();
    return EvaluationModel(
      expression: json['expression'] as String? ?? '',
      text: json['text'] as String? ?? '',
      resultType: json['result_type'] as String? ?? '',
      fields: strings('fields'),
      unknownFields: strings('unknown_fields'),
      error: json['error'] as String? ?? '',
      variables: {
        for (final e in (json['variables'] as Map<String, dynamic>? ?? const {}).entries) e.key: '${e.value}',
      },
    );
  }
  final String expression;
  final String text;
  final String resultType;
  final List<String> fields;
  final List<String> unknownFields;
  final String error;

  /// The $ and $$ variables the expression set with Let, by lower-case
  /// name, as text: a script keeps them.
  final Map<String, String> variables;

  bool get failed => error.isNotEmpty;

  /// True when the expression came to nothing, which is not a failure: an
  /// empty field read as empty.
  bool get isEmpty => !failed && text.isEmpty;
}

/// A registered connection to another SQL database records can be imported
/// from (#47). It holds no password: one is given per read, or taken from an
/// environment variable of the server.
class DataSourceModel {

  const DataSourceModel({
    required this.id,
    required this.name,
    required this.engine,
    required this.host,
    this.port = 0,
    this.database = '',
    this.username = '',
    this.schema = '',
    this.tls = false,
    this.passwordEnv = '',
  });

  factory DataSourceModel.fromJson(Map<String, dynamic> json) {
    return DataSourceModel(
      id: json['id'] as String? ?? '',
      name: json['name'] as String? ?? '',
      engine: json['engine'] as String? ?? '',
      host: json['host'] as String? ?? '',
      port: (json['port'] as num?)?.toInt() ?? 0,
      database: json['database'] as String? ?? '',
      username: json['username'] as String? ?? '',
      schema: json['schema'] as String? ?? '',
      tls: json['tls'] as bool? ?? false,
      passwordEnv: json['password_env'] as String? ?? '',
    );
  }
  final String id;
  final String name;
  final String engine;
  final String host;
  final int port;
  final String database;
  final String username;
  final String schema;
  final bool tls;
  final String passwordEnv;

  Map<String, dynamic> toJson() => {
        'name': name,
        'engine': engine,
        'host': host,
        'port': port,
        'database': database,
        'username': username,
        'schema': schema,
        'tls': tls,
        'password_env': passwordEnv,
      };

  /// How the engine is written in the interface.
  String get engineLabel {
    switch (engine) {
      case 'postgres':
        return 'PostgreSQL';
      case 'mysql':
        return 'MySQL / MariaDB';
      case 'sqlserver':
        return 'Microsoft SQL Server';
      default:
        return engine;
    }
  }

  /// Where it points, in one line.
  String get summary {
    final where = port > 0 ? '$host:$port' : host;
    final parts = [engineLabel, where, if (database.isNotEmpty) database];
    return parts.join(' · ');
  }
}

/// The engines an external data source can use, as the server reports them.
class DataSourceEngine {

  const DataSourceEngine({required this.engine, required this.label, required this.defaultPort});

  factory DataSourceEngine.fromJson(Map<String, dynamic> json) => DataSourceEngine(
        engine: json['engine'] as String? ?? '',
        label: json['label'] as String? ?? '',
        defaultPort: (json['default_port'] as num?)?.toInt() ?? 0,
      );
  final String engine;
  final String label;
  final int defaultPort;
}

/// Where an import reads from: a registered data source, a table or a
/// statement, and the password for this read only.
class ExternalSourceRef {

  const ExternalSourceRef({
    required this.id,
    this.table = '',
    this.query = '',
    this.password = '',
  });
  final String id;
  final String table;
  final String query;
  final String password;

  Map<String, dynamic> toJson() => {
        'id': id,
        if (table.isNotEmpty) 'table': table,
        if (query.isNotEmpty) 'query': query,
        if (password.isNotEmpty) 'password': password,
      };
}

/// One request of a saved find: what was typed into each field, and whether
/// the request omits what it matches (#34).
class SavedFindRequestModel {

  const SavedFindRequestModel({required this.values, this.omit = false});

  factory SavedFindRequestModel.fromJson(Map<String, dynamic> json) {
    final raw = json['values'] as Map<String, dynamic>? ?? const {};
    return SavedFindRequestModel(
      values: {for (final e in raw.entries) e.key: '${e.value}'},
      omit: json['omit'] as bool? ?? false,
    );
  }
  final Map<String, String> values;
  final bool omit;

  Map<String, dynamic> toJson() => {'values': values, 'omit': omit};
}

/// A named set of find requests on one table, stored in the database and
/// carried in the solution file (#34).
class SavedFindModel {

  const SavedFindModel({
    required this.id,
    required this.name,
    required this.tableName,
    required this.requests,
    this.createdBy = '',
  });

  factory SavedFindModel.fromJson(Map<String, dynamic> json) {
    final raw = json['requests'] as List<dynamic>? ?? const [];
    return SavedFindModel(
      id: json['id'] as String? ?? '',
      name: json['name'] as String? ?? '',
      tableName: json['table_name'] as String? ?? '',
      requests: raw
          .whereType<Map<String, dynamic>>()
          .map(SavedFindRequestModel.fromJson)
          .toList(),
      createdBy: json['created_by'] as String? ?? '',
    );
  }
  final String id;
  final String name;
  final String tableName;
  final List<SavedFindRequestModel> requests;

  /// The account that saved it; empty for a find that came from a solution
  /// file. Only that account, or an admin, may rename or delete it.
  final String createdBy;

  /// A one-line summary of what the find searches, for a menu or a list.
  String get summary {
    final parts = <String>[];
    for (final request in requests) {
      final criteria = request.values.entries.map((e) => '${e.key} ${e.value}').join(', ');
      parts.add(request.omit ? 'omit $criteria' : criteria);
    }
    return parts.join('  •  ');
  }
}

/// Capabilities an owner can grant to or withhold from an account role (#39).
/// They are actions the server performs, so the server is what enforces them;
/// a client only uses them to say what an account may do before it tries.
class Capability {

  const Capability._();
  static const String bulkExport = 'bulk_export';
  static const String bulkImport = 'bulk_import';

  /// Access through the FileMaker Data API at /fmi/data: FileMaker's fmrest
  /// extended privilege. Owners hold it; other roles once an owner grants it.
  static const String fmRest = 'fmrest';

  static const List<String> all = [bulkExport, bulkImport, fmRest];

  /// The name shown in the interface for a capability.
  static String label(String capability) {
    switch (capability) {
      case bulkExport:
        return 'Bulk record export';
      case bulkImport:
        return 'Bulk record import';
      case fmRest:
        return 'Access via FileMaker Data API';
      default:
        return capability;
    }
  }

  /// What the capability covers, in one sentence.
  static String description(String capability) {
    switch (capability) {
      case bulkExport:
        return 'Export a table or found set as CSV, tab-separated text or an Excel '
            'workbook, and write the .f4data data file.';
      case bulkImport:
        return 'Bring records in from CSV, tab-separated text, Excel or XML, and '
            'read back a .f4data data file.';
      case fmRest:
        return 'Sign in to the FileMaker Data API at /fmi/data, when the server '
            'serves it for this database. Off until granted.';
      default:
        return '';
    }
  }
}

/// The capabilities one account role holds.
class RolePrivilegesModel {

  const RolePrivilegesModel({
    required this.role,
    this.bulkExport = true,
    this.bulkImport = true,
    this.fmRest = false,
  });

  factory RolePrivilegesModel.fromJson(Map<String, dynamic> json) {
    return RolePrivilegesModel(
      role: json['role'] as String? ?? '',
      bulkExport: json['bulk_export'] as bool? ?? true,
      bulkImport: json['bulk_import'] as bool? ?? true,
      // A server from before fmrest reports nothing: no role but the owner
      // may use a Data API it does not have.
      fmRest: json['fmrest'] as bool? ?? json['role'] == 'owner',
    );
  }
  final String role;
  final bool bulkExport;
  final bool bulkImport;
  final bool fmRest;

  bool allows(String capability) {
    switch (capability) {
      case Capability.bulkExport:
        return bulkExport;
      case Capability.bulkImport:
        return bulkImport;
      case Capability.fmRest:
        return fmRest;
      default:
        return false;
    }
  }

  RolePrivilegesModel withCapability(String capability, bool allowed) {
    return RolePrivilegesModel(
      role: role,
      bulkExport: capability == Capability.bulkExport ? allowed : bulkExport,
      bulkImport: capability == Capability.bulkImport ? allowed : bulkImport,
      fmRest: capability == Capability.fmRest ? allowed : fmRest,
    );
  }

  Map<String, dynamic> toJson() => {
        'role': role,
        'bulk_export': bulkExport,
        'bulk_import': bulkImport,
        'fmrest': fmRest,
      };
}

class AuthResult {

  const AuthResult({
    required this.status,
    required this.database,
    required this.user,
    this.capabilities = Capability.all,
    this.token,
    this.fileName,
    this.solutionName,
    this.fileOptions,
    this.pageSetup,
    this.directoryRef,
    this.linked = const [],
  });

  factory AuthResult.fromJson(Map<String, dynamic> json) {
    final rawFileOpts = json['file_options'];
    final rawPageSetup = json['page_setup'];
    return AuthResult(
      status: json['status'] as String? ?? 'ok',
      database: json['database'] as String? ?? '',
      user: UserModel.fromJson(json['user'] as Map<String, dynamic>),
      // A server from before #39 reports nothing, and restricts nothing.
      capabilities: (json['capabilities'] as List<dynamic>?)?.whereType<String>().toList() ?? Capability.all,
      token: json['token'] as String?,
      fileName: json['file_name'] as String?,
      solutionName: json['solution_name'] as String?,
      fileOptions: rawFileOpts is Map ? Map<String, dynamic>.from(rawFileOpts) : null,
      pageSetup: rawPageSetup is Map ? Map<String, dynamic>.from(rawPageSetup) : null,
      linked: [
        for (final l in json['linked'] as List<dynamic>? ?? const [])
          if (l is Map) LinkedSolutionModel.fromJson(Map<String, dynamic>.from(l)),
      ],
    );
  }
  final String status;
  final String database;
  final UserModel user;

  /// The solutions this sign-in reached for the one signed in to (#107),
  /// with the same account: linked, or why not.
  final List<LinkedSolutionModel> linked;

  /// What the account's role may do, as the server reports it at sign-in.
  final List<String> capabilities;

  /// Bearer token of the session opened by the server for this sign-in.
  final String? token;
  final String? fileName;
  final String? solutionName;
  final Map<String, dynamic>? fileOptions;
  final Map<String, dynamic>? pageSetup;
  final dynamic directoryRef;

  AuthResult copyWith({
    String? status,
    String? database,
    UserModel? user,
    List<String>? capabilities,
    String? token,
    String? fileName,
    String? solutionName,
    Map<String, dynamic>? fileOptions,
    Map<String, dynamic>? pageSetup,
    dynamic directoryRef,
  }) {
    return AuthResult(
      status: status ?? this.status,
      database: database ?? this.database,
      user: user ?? this.user,
      capabilities: capabilities ?? this.capabilities,
      token: token ?? this.token,
      fileName: fileName ?? this.fileName,
      solutionName: solutionName ?? this.solutionName,
      fileOptions: fileOptions ?? this.fileOptions,
      pageSetup: pageSetup ?? this.pageSetup,
      directoryRef: directoryRef ?? this.directoryRef,
      linked: linked,
    );
  }
}

/// What a summary field works out over the found set (#32).
class SummaryType {
  static const String total = 'total';
  static const String average = 'average';
  static const String count = 'count';
  static const String minimum = 'minimum';
  static const String maximum = 'maximum';
  static const String standardDeviation = 'standard_deviation';
  static const String fractionOfTotal = 'fraction_of_total';

  /// The kinds offered, with the label each one shows.
  static const Map<String, String> labels = {
    total: 'Total of',
    average: 'Average of',
    count: 'Count of',
    minimum: 'Minimum of',
    maximum: 'Maximum of',
    standardDeviation: 'Standard deviation of',
    fractionOfTotal: 'Fraction of total of',
  };

  /// Kinds that can only be taken over a field holding numbers.
  static bool needsNumber(String type) =>
      type == total || type == average || type == standardDeviation || type == fractionOfTotal;

  static String label(String type) => labels[type] ?? type;
}

/// A summary field's definition, as it is stored in the field's formula.
class SummarySpecModel {

  const SummarySpecModel({
    required this.summaryType,
    required this.field,
    this.running = false,
  });
  final String summaryType;
  final String field;
  final bool running;

  /// Reads a stored definition, or null when there is none to read.
  ///
  /// The shape saved before summary fields were computed named a SQL aggregate
  /// and a target column; it is read rather than ignored, so a field defined
  /// then works now.
  static SummarySpecModel? tryParse(String? stored) {
    if (stored == null || stored.trim().isEmpty) return null;
    try {
      final raw = jsonDecode(stored);
      if (raw is! Map) return null;
      final map = Map<String, dynamic>.from(raw);
      const legacy = {
        'SUM': SummaryType.total,
        'AVG': SummaryType.average,
        'COUNT': SummaryType.count,
        'MIN': SummaryType.minimum,
        'MAX': SummaryType.maximum,
        'STDDEV': SummaryType.standardDeviation,
      };
      final type = (map['summary_type'] as String?)?.toLowerCase() ??
          legacy[(map['operation'] as String?)?.toUpperCase()];
      final field = (map['field'] as String?) ?? (map['target_column'] as String?);
      if (type == null || field == null || field.isEmpty) return null;
      return SummarySpecModel(
        summaryType: type,
        field: field,
        running: (map['running'] as bool?) ?? (map['running_total'] as bool?) ?? false,
      );
    } catch (_) {
      return null;
    }
  }

  Map<String, dynamic> toJson() => {
        'summary_type': summaryType,
        'field': field,
        'running': running,
      };
}

/// One group of a report: the values its break fields hold, how many records
/// are in it, and what each summary field comes to over them.
class SummaryGroupModel {

  const SummaryGroupModel({
    required this.values,
    required this.count,
    required this.summaries,
  });

  factory SummaryGroupModel.fromJson(Map<String, dynamic> json) => SummaryGroupModel(
        values: Map<String, dynamic>.from(json['values'] as Map? ?? const {}),
        count: (json['count'] as num?)?.toInt() ?? 0,
        summaries: Map<String, dynamic>.from(json['summaries'] as Map? ?? const {}),
      );
  final Map<String, dynamic> values;
  final int count;
  final Map<String, dynamic> summaries;
}

/// The figures of a report: one per summary field over the whole found set,
/// and one per group.
class SummaryResultModel {

  const SummaryResultModel({
    this.count = 0,
    this.grand = const {},
    this.groupBy = const [],
    this.groups = const [],
  });

  factory SummaryResultModel.fromJson(Map<String, dynamic> json) => SummaryResultModel(
        count: (json['count'] as num?)?.toInt() ?? 0,
        grand: Map<String, dynamic>.from(json['grand'] as Map? ?? const {}),
        groupBy: [for (final f in (json['group_by'] as List? ?? const [])) f as String],
        groups: [
          for (final g in (json['groups'] as List? ?? const []))
            SummaryGroupModel.fromJson(Map<String, dynamic>.from(g as Map)),
        ],
      );
  final int count;
  final Map<String, dynamic> grand;
  final List<String> groupBy;
  final List<SummaryGroupModel> groups;

  /// The key that identifies a group among the records: its break values in
  /// the order the report groups by.
  static String groupKey(Map<String, dynamic> values, List<String> groupBy) =>
      groupBy.map((f) => values[f]?.toString() ?? '').join('\u0000');

  /// The group a record belongs to, or null when the report is not grouped or
  /// the record falls outside it.
  SummaryGroupModel? groupOf(Map<String, dynamic> record) {
    if (groupBy.isEmpty) return null;
    final key = groupKey(record, groupBy);
    for (final group in groups) {
      if (groupKey(group.values, groupBy) == key) return group;
    }
    return null;
  }
}

/// What a file holds, read without writing anything (#38).
class ImportPreviewModel {

  const ImportPreviewModel({
    this.columns = const [],
    this.sheets = const [],
    this.rows = const [],
    this.rowCount = 0,
    this.truncated = false,
  });

  factory ImportPreviewModel.fromJson(Map<String, dynamic> json) => ImportPreviewModel(
        columns: [for (final c in (json['columns'] as List? ?? const [])) c as String],
        sheets: [for (final s in (json['sheets'] as List? ?? const [])) s as String],
        rows: [
          for (final row in (json['rows'] as List? ?? const []))
            [for (final cell in (row as List? ?? const [])) cell?.toString() ?? ''],
        ],
        rowCount: (json['row_count'] as num?)?.toInt() ?? 0,
        truncated: json['truncated'] as bool? ?? false,
      );
  final List<String> columns;

  /// The sheets of a workbook, so another one can be chosen.
  final List<String> sheets;

  /// The first rows, for showing what is about to be brought in.
  final List<List<String>> rows;

  final int rowCount;

  /// True when the file held more rows than the limit allowed.
  final bool truncated;

  /// The value at a position, or "" when the row is short.
  String cell(int row, int column) {
    if (row < 0 || row >= rows.length) return '';
    final cells = rows[row];
    return column < 0 || column >= cells.length ? '' : cells[column];
  }
}

/// What an import did.
class ImportReportModel {

  const ImportReportModel({
    this.rows = 0,
    this.added = 0,
    this.updated = 0,
    this.skipped = 0,
    this.fields = const [],
    this.truncated = false,
    this.skippedErrors = 0,
    this.fieldsSkipped = 0,
    this.problems = const [],
  });

  factory ImportReportModel.fromJson(Map<String, dynamic> json) => ImportReportModel(
        rows: (json['rows'] as num?)?.toInt() ?? 0,
        added: (json['added'] as num?)?.toInt() ?? 0,
        updated: (json['updated'] as num?)?.toInt() ?? 0,
        skipped: (json['skipped'] as num?)?.toInt() ?? 0,
        fields: [for (final f in (json['fields'] as List? ?? const [])) f as String],
        truncated: json['truncated'] as bool? ?? false,
        skippedErrors: (json['skipped_errors'] as num?)?.toInt() ?? 0,
        fieldsSkipped: (json['fields_skipped'] as num?)?.toInt() ?? 0,
        problems: [
          for (final p in (json['problems'] as List? ?? const []))
            ImportProblemModel.fromJson(Map<String, dynamic>.from(p as Map)),
        ],
      );
  final int rows;
  final int added;
  final int updated;

  /// Rows passed over without an error: an update's rows matching nothing.
  final int skipped;
  final List<String> fields;
  final bool truncated;

  /// Records skipped due to errors, and values left out of the records
  /// imported: the two counts of FileMaker's Import Summary (#231).
  final int skippedErrors;
  final int fieldsSkipped;

  /// Each record skipped and value left out, in row order.
  final List<ImportProblemModel> problems;
}

/// A record an import skipped, or a value it left out, and why (#231).
class ImportProblemModel {
  const ImportProblemModel({
    required this.row,
    required this.field,
    required this.rule,
    this.value = '',
    this.message = '',
    this.recordSkipped = false,
  });

  factory ImportProblemModel.fromJson(Map<String, dynamic> json) => ImportProblemModel(
        row: (json['row'] as num?)?.toInt() ?? 0,
        field: json['field'] as String? ?? '',
        rule: json['rule'] as String? ?? '',
        value: json['value'] as String? ?? '',
        message: json['message'] as String? ?? '',
        recordSkipped: json['record_skipped'] as bool? ?? false,
      );

  /// The 1-based row of the source.
  final int row;
  final String field;

  /// `type` for a value the field's type cannot hold, otherwise the
  /// validation rule broken.
  final String rule;

  /// The text left out, as the source had it.
  final String value;
  final String message;

  /// Whether the whole record was skipped, not only the value.
  final bool recordSkipped;

  /// The rule as the Import Summary names it.
  String get ruleLabel => importRuleLabel(rule);
}

/// How the Import Summary names a rule an import skipped a record or a value
/// for.
String importRuleLabel(String rule) => switch (rule) {
      'type' => 'wrong type',
      'not_empty' => 'not empty',
      'calculation' => 'validation calculation',
      'strict_type' => 'strict data type',
      'max_length' => 'maximum length',
      'range' => 'range',
      'unique' => 'unique',
      'existing_value' => 'existing value',
      _ => rule.replaceAll('_', ' '),
    };

/// Transparent HTTP client wrapper that negotiates AES-256-GCM envelope
/// encryption (`Accept-Encryption: aes-256-gcm` / `X-File4Base-Encrypted`)
/// between the Web/Desktop client and `file4base-api`.
class _EncryptedHttpClient extends http.BaseClient {

  _EncryptedHttpClient(
    this._inner, {
    required this.cipher,
    this.encryptRequests = false,
  });
  final http.Client _inner;
  PayloadCipher cipher;
  bool encryptRequests;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    request.headers.putIfAbsent(PayloadCipher.headerAcceptEncryption, () => PayloadCipher.cipherName);

    var outgoing = request;
    if (encryptRequests && request is http.Request && request.bodyBytes.isNotEmpty) {
      final sealed = cipher.encrypt(request.bodyBytes);
      final encReq = http.Request(request.method, request.url)
        ..followRedirects = request.followRedirects
        ..maxRedirects = request.maxRedirects
        ..persistentConnection = request.persistentConnection
        ..headers.addAll(request.headers)
        ..bodyBytes = sealed;
      encReq.headers[PayloadCipher.headerEncrypted] = PayloadCipher.cipherName;
      outgoing = encReq;
    }

    final streamed = await _inner.send(outgoing);
    final rawBytes = await streamed.stream.toBytes();

    final isHeaderEncrypted =
        streamed.headers[PayloadCipher.headerEncrypted.toLowerCase()]?.toLowerCase() ==
            PayloadCipher.cipherName ||
        streamed.headers[PayloadCipher.headerEncrypted]?.toLowerCase() ==
            PayloadCipher.cipherName;

    if (rawBytes.isNotEmpty && (isHeaderEncrypted || PayloadCipher.isEncryptedEnvelope(rawBytes))) {
      final decrypted = cipher.decrypt(rawBytes);
      final newHeaders = Map<String, String>.from(streamed.headers);
      newHeaders.remove(PayloadCipher.headerEncrypted.toLowerCase());
      newHeaders.remove(PayloadCipher.headerEncrypted);
      final origCt = newHeaders.remove(PayloadCipher.headerOriginalContentType.toLowerCase()) ??
          newHeaders.remove(PayloadCipher.headerOriginalContentType);
      if (origCt != null && origCt.isNotEmpty) {
        newHeaders['content-type'] = origCt;
      }
      newHeaders['content-length'] = decrypted.length.toString();
      return http.StreamedResponse(
        Stream<List<int>>.value(decrypted),
        streamed.statusCode,
        contentLength: decrypted.length,
        request: streamed.request,
        headers: newHeaders,
        isRedirect: streamed.isRedirect,
        persistentConnection: streamed.persistentConnection,
        reasonPhrase: streamed.reasonPhrase,
      );
    }

    return http.StreamedResponse(
      Stream<List<int>>.value(rawBytes),
      streamed.statusCode,
      contentLength: rawBytes.length,
      request: streamed.request,
      headers: streamed.headers,
      isRedirect: streamed.isRedirect,
      persistentConnection: streamed.persistentConnection,
      reasonPhrase: streamed.reasonPhrase,
    );
  }

  @override
  void close() => _inner.close();
}

class ApiClient {

  ApiClient({
    this.baseUrl = 'http://127.0.0.1:8080',
    http.Client? httpClient,
    String channelSecret = '',
    bool encryptRequests = false,
  }) {
    _httpClient = _EncryptedHttpClient(
      httpClient ?? http.Client(),
      cipher: PayloadCipher(secret: channelSecret),
      encryptRequests: encryptRequests,
    );
  }
  /// A client for a session opened in another solution (#107): the same
  /// server, the same transport and the same payload cipher, but every
  /// request carries [token] instead of this client's own session.
  ///
  /// It has no [onUnauthorized] hook on purpose. A 401 from the other
  /// solution means *that* session ended; it must not sign the user out of
  /// the solution they are working in.
  ApiClient._peer(this.baseUrl, _EncryptedHttpClient transport, String token) {
    _httpClient = transport;
    _authToken = token;
  }

  /// A client that speaks to another solution on a session opened there.
  ApiClient forPeerSession(String token) => ApiClient._peer(baseUrl, _httpClient, token);

  /// A client whose record calls read the records of a table occurrence
  /// (#107): `/api/v1/occurrences/{occurrence}/records` in place of
  /// `/api/v1/data/{table}`. For an occurrence of another solution's table
  /// the server reads them there, as the account this session is signed in
  /// with in that solution. It is this session: a 401 signs out as any
  /// other request does.
  ApiClient forOccurrence(String occurrenceId) =>
      ApiClient._peer(baseUrl, _httpClient, _authToken ?? '')
        .._occurrence = occurrenceId
        ..onUnauthorized = onUnauthorized;

  /// The occurrence whose records this client's record calls read, or null
  /// for the data API's tables.
  String? _occurrence;

  /// Where the record calls on [table] go.
  String _records(String table) => _occurrence == null
      ? '$baseUrl/api/v1/data/$table'
      : '$baseUrl/api/v1/occurrences/${Uri.encodeComponent(_occurrence!)}/records';

  String baseUrl;
  late final _EncryptedHttpClient _httpClient;

  /// Bearer token of the current server session (set by [login]).
  /// It is kept in memory only and sent on every request.
  String? _authToken;

  // Peer clients for one authenticated session share its script globals;
  // another solution or sign-in has a different token and independent state.
  // These keys and values remain in memory and are cleared with the session.
  static final Map<(String, String), Map<String, String>> _scriptGlobals = {};

  // The sessions this session opened in other solutions (#107), by the
  // exact database name (on PostgreSQL `Sales` and `sales` are two
  // solutions, as the server matches them), keyed like the globals so every client of the
  // session sees them. Their tokens stay in memory, and go with the session.
  static final Map<(String, String), Map<String, LinkedSolutionModel>> _linked = {};

  Map<String, LinkedSolutionModel>? get _linkedOfSession {
    final token = _authToken;
    if (token == null || token.isEmpty) return null;
    final server = baseUrl.trim().replaceAll(RegExp(r'/+$'), '');
    return _linked.putIfAbsent((server, token), () => <String, LinkedSolutionModel>{});
  }

  void _keepLinked(LinkedSolutionModel linked) {
    if (!linked.isLinked) return;
    _linkedOfSession?[linked.database.trim()] = linked;
  }

  /// The token of the session this one opened in [database], at sign-in or
  /// with [linkSolution], or null when it is not signed in there.
  String? linkedToken(String database) {
    final linked = _linkedOfSession?[database.trim()];
    if (linked == null) return null;
    final expires = linked.expiresAt;
    if (expires != null && expires.isBefore(DateTime.now())) return null;
    return linked.token;
  }

  /// What the last sign-in reached besides the solution signed in to: the
  /// solutions linked with the same account, and those it could not be,
  /// with why (#107). Empty until a sign-in, and after the session ends.
  List<LinkedSolutionModel> get signInLinks => _signInLinks;
  List<LinkedSolutionModel> _signInLinks = const [];

  /// Forgets the session opened in [database], once it is known to have
  /// ended (a 401 there).
  void forgetLinked(String database) => _linkedOfSession?.remove(database.trim());
  final Map<String, String> _anonymousScriptGlobals = {};

  Map<String, String> get scriptGlobalVariables {
    final token = _authToken;
    if (token == null || token.isEmpty) return _anonymousScriptGlobals;
    final server = baseUrl.trim().replaceAll(RegExp(r'/+$'), '');
    return _scriptGlobals.putIfAbsent((server, token), () => <String, String>{});
  }

  /// Invoked when the server answers 401 to a request other than sign-in,
  /// i.e. the session expired or was revoked and the user must sign in again.
  void Function()? onUnauthorized;

  /// Updates the AES-256-GCM channel secret used to encrypt/decrypt API payloads.
  void setChannelSecret(String secret, {bool? encryptRequests}) {
    _httpClient.cipher = PayloadCipher(secret: secret);
    if (encryptRequests != null) {
      _httpClient.encryptRequests = encryptRequests;
    }
  }

  /// Active AES-256-GCM payload cipher.
  PayloadCipher get payloadCipher => _httpClient.cipher;

  /// Updates the target API server URL and clears any active session token if
  /// the server address changed.
  void updateBaseUrl(String newUrl) {
    final normalized = newUrl.trim().replaceAll(RegExp(r'/+$'), '');
    if (normalized.isEmpty || normalized == baseUrl) return;
    clearSession();
    baseUrl = normalized;
  }

  /// Whether this client currently holds a session token.
  bool get isAuthenticated => _authToken != null && _authToken!.isNotEmpty;

  /// The current session token, if any.
  String? get authToken => _authToken;

  /// Drops the session token locally without contacting the server.
  void clearSession() {
    final token = _authToken;
    if (token != null && token.isNotEmpty) {
      final server = baseUrl.trim().replaceAll(RegExp(r'/+$'), '');
      _scriptGlobals.remove((server, token))?.clear();
      _linked.remove((server, token));
    }
    _signInLinks = const [];
    _anonymousScriptGlobals.clear();
    // The files scripts of this session made are not the next account's.
    unawaited(ScriptFileStore.forgetSession());
    _authToken = null;
  }

  Map<String, String> _headers({Map<String, String>? extra, String? contentType}) {
    final trace = TraceContext.create();
    final headers = <String, String>{
      'Accept': 'application/json',
      PayloadCipher.headerAcceptEncryption: PayloadCipher.cipherName,
      ...trace.toHeaders(),
    };
    final token = _authToken;
    if (token != null && token.isNotEmpty) {
      headers['Authorization'] = 'Bearer $token';
    }
    if (contentType != null) {
      headers['Content-Type'] = contentType;
    }
    if (extra != null) {
      headers.addAll(extra);
    }
    return headers;
  }

  void _checkResponse(http.Response response, {bool isSignIn = false}) {
    if (response.statusCode == 401 && !isSignIn) {
      // The session expired or was revoked on the server
      clearSession();
      onUnauthorized?.call();
    }
    if (response.statusCode >= 400) {
      throw ApiException.fromResponse(response);
    }
  }

  /// Diagnostic Health Check (/healthz - IETF draft format + backward-compatible fields)
  Future<Map<String, dynamic>> checkHealth() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/healthz'),
      headers: _headers(),
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  /// Cloud-native Kubernetes Liveness probe (/healthz/liveness or /livez)
  Future<bool> checkLiveness() async {
    try {
      final response = await _httpClient.get(
        Uri.parse('$baseUrl/healthz/liveness'),
        headers: _headers(),
      );
      return response.statusCode == 200;
    } catch (_) {
      return false;
    }
  }

  /// Cloud-native Kubernetes Readiness probe (/healthz/readiness or /readyz)
  Future<bool> checkReadiness() async {
    try {
      final response = await _httpClient.get(
        Uri.parse('$baseUrl/healthz/readiness'),
        headers: _headers(),
      );
      return response.statusCode == 200;
    } catch (_) {
      return false;
    }
  }

  /// Cloud-native Kubernetes Startup probe (/healthz/startup or /startupz)
  Future<bool> checkStartup() async {
    try {
      final response = await _httpClient.get(
        Uri.parse('$baseUrl/healthz/startup'),
        headers: _headers(),
      );
      return response.statusCode == 200;
    } catch (_) {
      return false;
    }
  }

  Future<List<TableModel>> listTables() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/tables'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => TableModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<TableModel> createTable(String displayName, {String? customName}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/tables'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'display_name': displayName,
        if (customName != null && customName.isNotEmpty) 'custom_name': customName,
      }),
    );
    _checkResponse(response);
    return TableModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteTable(String tableId) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<TableModel> renameTable(String tableId, String newDisplayName) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/rename'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'display_name': newDisplayName}),
    );
    _checkResponse(response);
    return TableModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<TableModel> duplicateTable(String tableId) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/duplicate'),
      headers: _headers(),
    );
    _checkResponse(response);
    return TableModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> truncateTable(String tableId) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/truncate'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<ColumnModel> addColumn(String tableId, {
    required String name,
    required String displayName,
    required String fieldType,
    bool isNullable = true,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/columns'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': name,
        'display_name': displayName,
        'field_type': fieldType,
        'is_nullable': isNullable,
      }),
    );
    _checkResponse(response);
    return ColumnModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<ColumnModel> updateColumn(
    String tableId,
    String columnId, {
    required String displayName,
    String? defaultValue,
    bool updateDefaultValue = false,
    String? calculationFormula,
    bool updateCalculationFormula = false,
    String? validationRules,
    bool updateValidationRules = false,
    int? maxRepetitions,
  }) async {
    final payload = <String, dynamic>{
      'display_name': displayName,
    };
    if (maxRepetitions != null) {
      payload['max_repetitions'] = maxRepetitions;
    }
    if (updateDefaultValue) {
      payload['default_value'] = defaultValue;
    }
    if (updateCalculationFormula) {
      payload['calculation_formula'] = calculationFormula;
    }
    if (updateValidationRules) {
      payload['validation_rules'] = validationRules;
    }

    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/columns/$columnId'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(payload),
    );
    _checkResponse(response);
    return ColumnModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteColumn(String tableId, String columnId) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/tables/$tableId/columns/$columnId'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// Lists rows. [sort] orders by each entry in turn, outermost first, in the
  /// form the data API takes: `last_name` ascending, `-fee_paid` descending.
  /// [sortBy]/[sortAsc] are the single-field form and are ignored when [sort]
  /// is given.
  Future<List<Map<String, dynamic>>> listRows(String table,
      {int limit = 100, int offset = 0, String? sortBy, bool sortAsc = true, List<String>? sort}) async {
    final uri = Uri.parse(_records(table)).replace(queryParameters: {
      'limit': limit.toString(),
      'offset': offset.toString(),
      'sort_by': ?sortBy,
      'sort_asc': sortAsc.toString(),
      if (sort != null && sort.isNotEmpty) 'sort': sort.join(','),
    });

    final response = await _httpClient.get(uri, headers: _headers());
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => Map<String, dynamic>.from(item as Map)).toList();
  }

  /// Largest page the server returns for [listRows] (`limit` is clamped to it).
  static const maxPageSize = 1000;

  /// Every row of [table], fetched page by page in the order the records were
  /// created, the server's order when nothing sorts them, which is stable.
  /// Throws if any page fails, so callers never get a silently partial set.
  /// [onProgress] receives the number of rows fetched so far.
  Future<List<Map<String, dynamic>>> listAllRows(String table, {void Function(int fetched)? onProgress}) async {
    final all = <Map<String, dynamic>>[];
    while (true) {
      final page = await listRows(table, limit: maxPageSize, offset: all.length);
      all.addAll(page);
      onProgress?.call(all.length);
      if (page.length < maxPageSize) return all;
    }
  }

  /// One row of [table], read again from the server.
  Future<Map<String, dynamic>> getRow(String table, String id) async {
    final response = await _httpClient.get(
      Uri.parse('${_records(table)}/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// The header a script step's write carries: such a write may set a field
  /// whose auto-enter options prohibit modification during data entry, as a
  /// FileMaker script may. It is a data-entry rule, not a privilege.
  static const entryHeader = 'X-File4Base-Entry';

  /// The header a write sent again carries when the person chose to keep
  /// values that break validation rules allowing them to (FileMaker's "Allow
  /// user to override during data entry"); the other rules still apply.
  static const validationHeader = 'X-File4Base-Validation';

  Map<String, String> _entry({required bool script, bool overrideValidation = false}) => {
        if (script) entryHeader: 'script',
        if (overrideValidation) validationHeader: 'override',
      };

  /// Creates a record. [script] marks the write as a script step's
  /// ([entryHeader]); without it, it is data entry. [overrideValidation]
  /// keeps values the person was told break a rule they may override.
  Future<Map<String, dynamic>> insertRow(
    String table,
    Map<String, dynamic> record, {
    bool script = false,
    bool overrideValidation = false,
  }) async {
    final response = await _httpClient.post(
      Uri.parse(_records(table)),
      headers: _headers(
        extra: _entry(script: script, overrideValidation: overrideValidation),
        contentType: 'application/json',
      ),
      body: jsonEncode(record),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Changes a record. [script] marks the write as a script step's
  /// ([entryHeader]); without it, it is data entry. [overrideValidation]
  /// keeps values the person was told break a rule they may override.
  Future<Map<String, dynamic>> updateRow(
    String table,
    String id,
    Map<String, dynamic> updates, {
    bool script = false,
    bool overrideValidation = false,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('${_records(table)}/$id'),
      headers: _headers(
        extra: _entry(script: script, overrideValidation: overrideValidation),
        contentType: 'application/json',
      ),
      body: jsonEncode(updates),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Whether this client's record calls read a table occurrence
  /// ([forOccurrence]) rather than the data API's tables.
  bool get readsOccurrence => _occurrence != null;

  /// Duplicates the record [id] of [table], as FileMaker's Duplicate Record:
  /// the stored fields are copied and the auto-enter options enter new values
  /// (serial numbers, creation stamps). Returns the new record.
  ///
  /// On a client of another solution's occurrence ([forOccurrence]) that
  /// solution duplicates it, as the account signed in there, with its own
  /// serial numbers and stamps.
  Future<Map<String, dynamic>> duplicateRow(String table, String id) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/${Uri.encodeComponent(id)}/duplicate'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  String _serialsUrl(String table, String field) => '${_records(table)}/serials/${Uri.encodeComponent(field)}';

  /// The value the next record gets in the serial number [field] of [table]
  /// (FileMaker's GetNextSerialValue).
  Future<String> getNextSerialValue(String table, String field) async {
    final response = await _httpClient.get(Uri.parse(_serialsUrl(table, field)), headers: _headers());
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return body['next_value']?.toString() ?? '';
  }

  /// Sets the value the next record gets in the serial number [field] of
  /// [table] (FileMaker's Set Next Serial Value). Returns the value set.
  Future<String> setNextSerialValue(String table, String field, String nextValue) async {
    final response = await _httpClient.put(
      Uri.parse(_serialsUrl(table, field)),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'next_value': nextValue}),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return body['next_value']?.toString() ?? nextValue;
  }

  /// Copies again the looked-up values of the records [recordIds] of
  /// [table] whose lookups start from the match field [matchField]
  /// (FileMaker's Relookup Field Contents). Returns how many records changed,
  /// and each of them as it is now.
  Future<({int updated, List<Map<String, dynamic>> records})> relookupFieldContents(
      String table, String matchField, List<String> recordIds) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/relookup'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'field': matchField, 'record_ids': recordIds}),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (
      updated: (body['updated'] as num?)?.toInt() ?? 0,
      records: [
        for (final r in (body['records'] as List?) ?? const []) Map<String, dynamic>.from(r as Map),
      ],
    );
  }

  Future<void> deleteRow(String table, String id) async {
    final response = await _httpClient.delete(
      Uri.parse('${_records(table)}/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<List<Map<String, dynamic>>> executeFind(
    String table,
    List<Map<String, dynamic>> requests, {
    int limit = 500,
    int offset = 0,
    String? sortBy,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/find'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'requests': requests,
        'options': {
          'limit': limit,
          'offset': offset,
          'sort_by': ?sortBy,
          'sort_asc': true,
        },
      }),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => Map<String, dynamic>.from(item as Map)).toList();
  }

  /// Every record a find returns, fetched page by page in a stable order.
  ///
  /// A report has to cover the whole found set, not the first page of it, or
  /// its totals would not match the rows under them (#32).
  Future<List<Map<String, dynamic>>> executeFindAll(
    String table,
    List<Map<String, dynamic>> requests,
  ) async {
    final all = <Map<String, dynamic>>[];
    while (true) {
      // Paged in the server's order for an unsorted found set, the order the
      // records were created, which is stable: a record is neither skipped
      // nor read twice as the pages advance.
      final page = await executeFind(table, requests, limit: maxPageSize, offset: all.length);
      all.addAll(page);
      if (page.length < maxPageSize) return all;
    }
  }

  // ─── Value lists (#31) ─────────────────────────────────────────────────────

  Future<List<ValueListModel>> listValueLists() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/value-lists'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => ValueListModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  /// The values a list offers right now: the lines of a custom list, or the
  /// distinct values the field it reads holds.
  /// The entries a value list offers now. A list that includes only related
  /// values needs the record it is shown on ([table] and [recordId]) and
  /// offers nothing without it.
  Future<ValueListOffer> valueListItems(String id, {String? table, String? recordId}) async {
    final query = <String, String>{
      'table': ?table,
      'record_id': ?recordId,
    };
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/value-lists/$id/values')
          .replace(queryParameters: query.isEmpty ? null : query),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    final items = body['items'] as List<dynamic>?;
    return (
      items: items != null
          ? [for (final item in items) ValueListItem.fromJson(item as Map<String, dynamic>)]
          : [for (final v in body['values'] as List<dynamic>? ?? []) ValueListItem(v.toString())],
      truncated: body['truncated'] == true,
    );
  }

  Future<ValueListModel> createValueList(ValueListModel list) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/value-lists'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(list.toJson()),
    );
    _checkResponse(response);
    return ValueListModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<ValueListModel> updateValueList(ValueListModel list) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/value-lists/${list.id}'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(list.toJson()),
    );
    _checkResponse(response);
    return ValueListModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteValueList(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/value-lists/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  // ─── Custom functions (File > Manage > Custom Functions) ──────────────────

  /// The solution's custom functions, in name order. An account without full
  /// access does not get the ones kept for full access.
  Future<List<CustomFunctionModel>> listCustomFunctions() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/custom-functions'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['custom_functions'] as List<dynamic>? ?? const [])
        .map((item) => CustomFunctionModel.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  Future<CustomFunctionModel> createCustomFunction(CustomFunctionModel fn) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/custom-functions'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(fn.toJson()),
    );
    _checkResponse(response);
    return CustomFunctionModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Saves a custom function. A new name is written into every formula that
  /// calls it by the server. A conflict (409) lists the formulas the change
  /// would break, in [ApiException.raw] `usages`; [force] saves it anyway.
  Future<CustomFunctionModel> updateCustomFunction(CustomFunctionModel fn, {bool force = false}) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/custom-functions/${fn.id}${force ? '?force=true' : ''}'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(fn.toJson()),
    );
    _checkResponse(response);
    return CustomFunctionModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteCustomFunction(String id, {bool force = false}) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/custom-functions/$id${force ? '?force=true' : ''}'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// The formulas that call a custom function.
  Future<List<CustomFunctionUsage>> customFunctionUsages(String id) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/custom-functions/$id/usages'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return CustomFunctionUsage.listFrom(body['usages']);
  }

  /// Checks a formula being written with the server: [table] lists the
  /// fields it reads that the table does not have; [function] and
  /// [parameters] check a custom function's own formula.
  Future<FormulaCheckModel> checkFormula(
    String formula, {
    String? table,
    String? function,
    List<String>? parameters,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/formulas/check'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'formula': formula,
        if (table != null && table.isNotEmpty) 'table': table,
        if (function != null && function.isNotEmpty) 'function': function,
        if (parameters != null && parameters.isNotEmpty) 'parameters': parameters,
      }),
    );
    _checkResponse(response);
    return FormulaCheckModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Reads an uploaded file and reports what is in it, without writing
  /// anything: the columns, the sheets a workbook holds, and the first rows,
  /// so the import dialog can show what is about to be brought in (#38).
  Future<ImportPreviewModel> previewImport(
    String table, {
    String fileName = '',
    Uint8List? bytes,
    String? format,
    bool hasHeader = true,
    String? delimiter,
    String? sheet,
    String? recordElement,
    ExternalSourceRef? dataSource,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data/$table/import/preview'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'file_name': fileName,
        if (bytes != null) 'content': base64Encode(bytes),
        'format': ?format,
        'has_header': hasHeader,
        'delimiter': ?delimiter,
        'sheet': ?sheet,
        'record_element': ?recordElement,
        if (dataSource != null) 'data_source': dataSource.toJson(),
      }),
    );
    _checkResponse(response);
    return ImportPreviewModel.fromJson(Map<String, dynamic>.from(jsonDecode(response.body) as Map));
  }

  /// Brings the records of a file into a table (#38).
  ///
  /// One transaction: the first row that cannot be read takes the whole file
  /// with it, and the error says which row it was.
  Future<ImportReportModel> importRecords(
    String table, {
    required Map<String, dynamic> options, String fileName = '',
    Uint8List? bytes,
    String? format,
    bool hasHeader = true,
    String? delimiter,
    String? sheet,
    String? recordElement,
    ExternalSourceRef? dataSource,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data/$table/import'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'file_name': fileName,
        if (bytes != null) 'content': base64Encode(bytes),
        'format': ?format,
        'has_header': hasHeader,
        'delimiter': ?delimiter,
        'sheet': ?sheet,
        'record_element': ?recordElement,
        if (dataSource != null) 'data_source': dataSource.toJson(),
        'options': options,
      }),
    );
    _checkResponse(response);
    return ImportReportModel.fromJson(Map<String, dynamic>.from(jsonDecode(response.body) as Map));
  }

  /// Writes a found set out as CSV, tab-separated text or a workbook, and
  /// hands back the bytes to save (#38).
  Future<Uint8List> exportRecords(
    String table, {
    String format = 'csv',
    String? name,
    List<Map<String, dynamic>> requests = const [],
    List<String> fields = const [],
    List<String> headings = const [],
    List<String> sort = const [],
    bool firstRepetitionOnly = false,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data/$table/export'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'format': format,
        'name': ?name,
        'requests': requests,
        'fields': fields,
        'headings': headings,
        if (firstRepetitionOnly) 'first_repetition_only': true,
        'sort': [
          for (final field in sort)
            field.startsWith('-')
                ? {'field': field.substring(1), 'descending': true}
                : {'field': field, 'descending': false},
        ],
      }),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  /// Works out the figures of a report over a found set (#32).
  ///
  /// [requests] is the found set in the same form a find takes, so a report
  /// totals the records the find returned; empty means every record.
  /// [fields] are the summary fields wanted, empty meaning all of them, and
  /// [groupBy] the break fields, outermost first.
  Future<SummaryResultModel> summarize(
    String table, {
    List<Map<String, dynamic>> requests = const [],
    List<String> fields = const [],
    List<String> groupBy = const [],
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/summary'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'requests': requests,
        'fields': fields,
        'group_by': groupBy,
      }),
    );
    _checkResponse(response);
    return SummaryResultModel.fromJson(Map<String, dynamic>.from(jsonDecode(response.body) as Map));
  }

  /// The records of a related table that match [id] in [table]: what a portal
  /// shows and what a related field on a layout reads (#36).
  ///
  /// [occurrence] names the side whose records are wanted. It may be left out
  /// unless the relationship joins a table to itself, where there is no other
  /// side to infer. [side] (`left` or `right`) names the end instead, which a
  /// relationship joining an occurrence to itself needs. [sort] takes the
  /// same form as in [listRows]; without it the side's own "Sort records"
  /// applies. The page says whether related records go on past it (the
  /// server's X-More-Records header).
  Future<RelatedRowsPage> listRelatedRows(
    String table,
    String id, {
    required String relationshipId,
    String? occurrence,
    String? side,
    List<String>? sort,
    int limit = 100,
    int offset = 0,
  }) async {
    final uri = Uri.parse('${_records(table)}/$id/related').replace(queryParameters: {
      'relationship': relationshipId,
      if (occurrence != null && occurrence.isNotEmpty) 'occurrence': occurrence,
      'side': ?side,
      'limit': limit.toString(),
      'offset': offset.toString(),
      if (sort != null && sort.isNotEmpty) 'sort': sort.join(','),
    });

    final response = await _httpClient.get(uri, headers: _headers());
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return (
      records: [for (final item in list) Map<String, dynamic>.from(item as Map)],
      more: response.headers.entries.any((h) => h.key.toLowerCase() == 'x-more-records' && h.value == 'true'),
    );
  }

  /// Creates a record on the other side of a relationship, with its match
  /// field filled from [id] so the new record belongs to it (#36).
  ///
  /// The server refuses this unless the relationship allows records to be
  /// created through it on that side. [side] is as in [listRelatedRows].
  Future<Map<String, dynamic>> createRelatedRow(
    String table,
    String id, {
    required String relationshipId,
    String? occurrence,
    String? side,
    Map<String, dynamic> values = const {},
  }) async {
    final uri = Uri.parse('${_records(table)}/$id/related').replace(queryParameters: {
      'relationship': relationshipId,
      if (occurrence != null && occurrence.isNotEmpty) 'occurrence': occurrence,
      'side': ?side,
    });

    final response = await _httpClient.post(
      uri,
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(values),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Most records [listRelatedRowsBatch] reads at once.
  static const maxRelatedBatch = 100;

  /// For each of [ids], records of [table] seen from the occurrence
  /// [context] (a layout's), the first record of the last occurrence of
  /// [path] related to it, each occurrence of [path] reached from the one
  /// before: what a field several relationships away from a layout shows.
  /// A record with nothing related has null.
  Future<Map<String, Map<String, dynamic>?>> firstRelatedAlong(
    String table,
    List<String> ids, {
    required List<String> path,
    String? context,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/related-first'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (context != null && context.isNotEmpty) 'context': context,
        'path': path,
        'record_ids': ids,
      }),
    );
    _checkResponse(response);
    final records = (jsonDecode(response.body) as Map<String, dynamic>)['records'] as Map<String, dynamic>? ?? const {};
    return {
      for (final e in records.entries)
        e.key: e.value is Map ? Map<String, dynamic>.from(e.value as Map) : null,
    };
  }

  /// Writes [record] to the first record at the end of [path] related to
  /// [recordId], seen from the occurrence [context], provided that record is
  /// [expectId], the one the person saw. The server reads and writes it in one
  /// transaction (#206). Throws [RelatedChangedException], with the record
  /// there now, when another record is first.
  Future<Map<String, dynamic>> updateFirstRelatedAlong(
    String table, {
    required String recordId,
    required String expectId,
    required List<String> path,
    required Map<String, dynamic> record,
    String? context,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/related-first/update'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (context != null && context.isNotEmpty) 'context': context,
        'path': path,
        'record_id': recordId,
        'expect_id': expectId,
        'record': record,
      }),
    );
    if (response.statusCode == 409) {
      final error = ApiException.fromResponse(response);
      if (error.type == 'related_changed') {
        final current = error.raw['current'];
        throw RelatedChangedException(current is Map ? Map<String, dynamic>.from(current) : null);
      }
    }
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Most records [listRelatedAlong] returns.
  static const maxRecordsAlong = 1000;

  /// Every record of the last occurrence of [path] related to the record [id]
  /// of [table] seen from the occurrence [context] (a layout's), each
  /// occurrence of [path] reached from the one before: what a portal several
  /// relationships away from its layout lists (#26). [sort] orders them
  /// (`field`, `-field`); `more` says whether there were more than
  /// [maxRecordsAlong].
  Future<({List<Map<String, dynamic>> records, bool more})> listRelatedAlong(
    String table,
    String id, {
    required List<String> path,
    String? context,
    List<String>? sort,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/related-along'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (context != null && context.isNotEmpty) 'context': context,
        'path': path,
        'record_id': id,
        if (sort != null && sort.isNotEmpty) 'sort': sort,
      }),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (
      records: [
        for (final r in body['records'] as List? ?? const [])
          if (r is Map) Map<String, dynamic>.from(r),
      ],
      more: body['more'] == true,
    );
  }

  /// [listRelatedRows] for several records of [table] in one request: what a
  /// list showing a related field needs, without a request per record. Every
  /// record asked for has an entry, empty and not more when nothing is related
  /// to it; each page says whether its own records go on past it.
  Future<Map<String, RelatedRowsPage>> listRelatedRowsBatch(
    String table,
    List<String> ids, {
    required String relationshipId,
    String? occurrence,
    String? side,
    List<String>? sort,
    int limit = 100,
  }) async {
    // The same order a single read takes as ?sort=a,-b, as the body's
    // {field, descending} entries.
    final order = <Map<String, Object>>[];
    for (final part in (sort ?? const <String>[]).expand((spec) => spec.split(','))) {
      final term = part.trim();
      final field = term.replaceFirst(RegExp('^[-+]'), '').trim();
      if (field.isNotEmpty) order.add({'field': field, 'descending': term.startsWith('-')});
    }
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/related'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'relationship': relationshipId,
        if (occurrence != null && occurrence.isNotEmpty) 'occurrence': occurrence,
        'side': ?side,
        'record_ids': ids,
        'limit': limit,
        if (order.isNotEmpty) 'sort': order,
      }),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    final records = body['records'] as Map<String, dynamic>? ?? {};
    final more = body['more'] as Map<String, dynamic>? ?? {};
    return {
      for (final e in records.entries)
        e.key: (
          records: [for (final row in e.value as List<dynamic>) Map<String, dynamic>.from(row as Map)],
          more: more[e.key] == true,
        ),
    };
  }

  /// The table of an occurrence, with its fields, read from the solution the
  /// table is in: for an occurrence of another solution's table, the one this
  /// solution's catalog does not hold (#107).
  Future<TableModel> getOccurrenceTable(String occurrenceId) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/occurrences/${Uri.encodeComponent(occurrenceId)}/table'),
      headers: _headers(),
    );
    _checkResponse(response);
    return TableModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Signs this session in to [database], a solution its external
  /// occurrences, file references or transfers reach (#107), with an
  /// account of that solution. The session then reads that solution as that
  /// account, and [linkedToken] answers the session opened there.
  Future<LinkedSolutionModel> linkSolution({
    required String database,
    required String username,
    required String password,
    String? totpCode,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/auth/link'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'database': database,
        'username': username,
        'password': password,
        if (totpCode != null && totpCode.trim().isNotEmpty) 'totp_code': totpCode.trim(),
      }),
    );
    // A refused password is about the other solution, not this session.
    _checkResponse(response, isSignIn: true);
    final linked = LinkedSolutionModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
    _keepLinked(linked);
    return linked;
  }

  Future<List<TableOccurrenceModel>> listOccurrences() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/occurrences'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => TableOccurrenceModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  /// Adds an occurrence of [baseTableId], a table of this solution, or, with
  /// [externalReference] and [externalTable], of the table of that name in
  /// the solution the file reference is mapped to (#107).
  Future<TableOccurrenceModel> createOccurrence({
    required String name,
    String baseTableId = '',
    String? externalReference,
    String? externalTable,
    double xPos = 100.0,
    double yPos = 100.0,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/occurrences'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (externalReference == null) 'base_table_id': baseTableId,
        if (externalReference != null)
          'external': {'file_reference': externalReference, 'table': externalTable ?? ''},
        'name': name,
        'x_pos': xPos,
        'y_pos': yPos,
      }),
    );
    _checkResponse(response);
    return TableOccurrenceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<TableOccurrenceModel> updateOccurrence(
    String id, {
    String? name,
    double? xPos,
    double? yPos,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/occurrences/$id'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': ?name,
        'x_pos': ?xPos,
        'y_pos': ?yPos,
      }),
    );
    _checkResponse(response);
    return TableOccurrenceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteOccurrence(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/occurrences/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<List<RelationshipModel>> listRelationships() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/relationships'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => RelationshipModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<RelationshipModel> createRelationship({
    required String leftOccurrenceId,
    required String leftColumnId,
    required String rightOccurrenceId,
    required String rightColumnId,
    String operator = '=',
    String? name,
    bool allowCreation = false,
    bool cascadeDelete = false,
    String? sortRelated,
    bool leftAllowCreation = false,
    bool leftCascadeDelete = false,
    String? leftSortRelated,
    List<RelationshipPredicateModel>? predicates,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/relationships'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'left_occurrence_id': leftOccurrenceId,
        'left_column_id': leftColumnId,
        'right_occurrence_id': rightOccurrenceId,
        'right_column_id': rightColumnId,
        'operator': operator,
        'name': ?name,
        'allow_creation': allowCreation,
        'cascade_delete': cascadeDelete,
        'sort_related': ?sortRelated,
        'left_allow_creation': leftAllowCreation,
        'left_cascade_delete': leftCascadeDelete,
        'left_sort_related': ?leftSortRelated,
        if (predicates != null) 'predicates': predicates.map((p) => p.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return RelationshipModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Updates a relationship. [predicates], when given, replaces every match
  /// criterion; otherwise the criteria are left as they are.
  Future<RelationshipModel> updateRelationship(
    String id, {
    String? name,
    String? operator,
    bool? allowCreation,
    bool? cascadeDelete,
    String? sortRelated,
    bool? leftAllowCreation,
    bool? leftCascadeDelete,
    String? leftSortRelated,
    List<RelationshipPredicateModel>? predicates,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/relationships/$id'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': ?name,
        'operator': ?operator,
        'allow_creation': ?allowCreation,
        'cascade_delete': ?cascadeDelete,
        'sort_related': ?sortRelated,
        'left_allow_creation': ?leftAllowCreation,
        'left_cascade_delete': ?leftCascadeDelete,
        'left_sort_related': ?leftSortRelated,
        if (predicates != null) 'predicates': predicates.map((p) => p.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return RelationshipModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteRelationship(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/relationships/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<List<LayoutModel>> listLayouts() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/layouts'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => LayoutModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<LayoutModel> getLayout(String id) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/layouts/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
    return LayoutModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<LayoutModel> createLayout(String name, {String? toId, Map<String, dynamic>? definition}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/layouts'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': name,
        'table_occurrence_id': toId ?? '',
        'definition': definition ?? {},
      }),
    );
    _checkResponse(response);
    return LayoutModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<LayoutModel> updateLayout(String id, String name, Map<String, dynamic> definition) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/layouts/$id'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': name,
        'definition': definition,
      }),
    );
    _checkResponse(response);
    return LayoutModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteLayout(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/layouts/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// Whether the server is set up: it has a server administrator
  /// (`GET /api/v1/server/setup`, no session needed). Until then the client
  /// shows no sign-in and sends the user to the console's first-run setup.
  Future<bool> isServerSetUp() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/setup'),
      headers: _headers(),
    );
    _checkResponse(response, isSignIn: true);
    final body = jsonDecode(response.body);
    if (body is! Map<String, dynamic> || body['set_up'] is! bool) {
      throw const FormatException('Unexpected answer from /api/v1/server/setup');
    }
    return body['set_up'] as bool;
  }

  Future<Map<String, dynamic>> listDatabases() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/databases'),
      headers: _headers(),
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  /// Creates a database and its first owner. [setupCode] is the code the
  /// server prints at startup, needed for a database reserved for its
  /// administrators when the caller is not a super-owner (#236).
  Future<Map<String, dynamic>> createDatabase(String name, {String? user, String? password, String? setupCode}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/databases'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'database': name,
        if (user != null && user.isNotEmpty) 'user': user,
        if (password != null && password.isNotEmpty) 'password': password,
        if (setupCode != null && setupCode.trim().isNotEmpty) 'setup_code': setupCode.trim(),
      }),
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  Future<Map<String, dynamic>> switchDatabase(String name) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/databases/switch'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'database': name}),
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  /// Drops a database. Unless the current session is an owner session on that
  /// same database, the server requires the credentials of one of its owners.
  Future<Map<String, dynamic>> deleteDatabase(String name, {String? ownerUsername, String? ownerPassword}) async {
    final hasCredentials = ownerUsername != null && ownerUsername.isNotEmpty && ownerPassword != null && ownerPassword.isNotEmpty;
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/databases/${Uri.encodeComponent(name)}'),
      headers: _headers(contentType: hasCredentials ? 'application/json' : null),
      body: hasCredentials ? jsonEncode({'username': ownerUsername, 'password': ownerPassword}) : null,
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  /// The solution file (.f4p) of the signed-in database, written by the
  /// server (docs/specs/solution_bundle_format.md). [fileOptions] and
  /// [pageSetup] are client settings stored in the file; passwords are never
  /// included.
  Future<Uint8List> exportSolution({
    required String solutionName,
    Map<String, dynamic>? fileOptions,
    Map<String, dynamic>? pageSetup,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/export'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'solution_name': solutionName,
        'file_options': ?fileOptions,
        'page_setup': ?pageSetup,
      }),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  Future<Map<String, dynamic>> importSolution(Uint8List bytes) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/import'),
      headers: _headers(contentType: 'application/x-msgpack'),
      body: bytes,
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  Future<Uint8List> exportDatabaseData() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/solutions/export-data'),
      headers: _headers(),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  Future<Map<String, dynamic>> importDatabaseData(Uint8List bytes) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/import-data'),
      headers: _headers(contentType: 'application/x-msgpack'),
      body: bytes,
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  // ─── Security & Authentication ─────────────────────────────────────────────

  Future<AuthResult> login({
    required String username,
    required String password,
    String? database,
    String? totpCode,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/auth/login'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'username': username,
        'password': password,
        'database': database ?? '',
        if (totpCode != null && totpCode.trim().isNotEmpty)
          'totp_code': totpCode.trim(),
      }),
    );
    _checkResponse(response, isSignIn: true);
    final result = AuthResult.fromJson(jsonDecode(response.body) as Map<String, dynamic>);

    // Every later request runs under the session that was just opened. A
    // session replaced by a new sign-in is closed on the server as well.
    final previousToken = _authToken;
    if (previousToken != result.token) clearSession();
    _authToken = result.token;
    if (previousToken != null && previousToken.isNotEmpty && previousToken != result.token) {
      unawaited(_revokeToken(previousToken));
    }
    result.linked.forEach(_keepLinked);
    _signInLinks = result.linked;
    return result;
  }

  /// Generates a Google Authenticator TOTP secret and otpauth:// URI for [userId].
  Future<MfaSetupModel> setupUserMfa(String userId) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/mfa/setup'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return MfaSetupModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Verifies [code] (6 digits from Google Authenticator) and enables MFA on [userId].
  /// Self-service re-enrollment over active MFA also supplies [currentPassword]
  /// and [currentCode].
  Future<void> enableUserMfa(
    String userId, {
    required String code,
    String? secret,
    String? currentPassword,
    String? currentCode,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/mfa/enable'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'code': code.trim(),
        if (secret != null && secret.trim().isNotEmpty) 'secret': secret.trim(),
        if (currentPassword != null && currentPassword.isNotEmpty) 'current_password': currentPassword,
        if (currentCode != null && currentCode.trim().isNotEmpty) 'current_code': currentCode.trim(),
      }),
    );
    _checkResponse(response);
  }

  /// Disables MFA and clears the TOTP secret on [userId].
  /// Self-service deactivation requires [currentPassword] and [code].
  Future<void> disableUserMfa(
    String userId, {
    String? currentPassword,
    String? code,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/mfa/disable'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (currentPassword != null && currentPassword.isNotEmpty) 'current_password': currentPassword,
        if (code != null && code.trim().isNotEmpty) 'code': code.trim(),
      }),
    );
    _checkResponse(response);
  }

  // ─── Server Tools & Administration (/api/v1/server) ────────────────────────

  /// Which Server Tools this session may use: `server_admin` (owner of the
  /// server administration database: every tool), `database_tools` (backups
  /// and maintenance of its own database) and `admin_database_configured`.
  Future<Map<String, dynamic>> getServerAccess() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/access'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> getServerTelemetry({int minutes = 30}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/telemetry?minutes=$minutes'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> listServerContainers({bool refresh = false}) async {
    final uri = refresh
        ? Uri.parse('$baseUrl/api/v1/server/containers?refresh=true')
        : Uri.parse('$baseUrl/api/v1/server/containers');
    final response = await _httpClient.get(
      uri,
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> checkServerContainerUpdates({
    String simulateLatestVersion = '',
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/containers/check-updates'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(<String, dynamic>{
        'simulate_latest_version': simulateLatestVersion,
      }),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Asks the server whether a newer **desktop client** is published for
  /// [platform], and where to download it.
  ///
  /// This is the client axis of updating, not the container stack one: it needs
  /// no session and no administrator role, because an installed build too old
  /// to sign in must still be able to find its own update.
  Future<Map<String, dynamic>> fetchDesktopUpdate({
    required String platform,
    required String clientVersion,
  }) async {
    final uri = Uri.parse('$baseUrl/api/v1/updates/desktop').replace(
      queryParameters: <String, String>{
        'platform': platform,
        'client_version': clientVersion,
      },
    );
    final response = await _httpClient.get(uri, headers: _headers());
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> applyServerContainerUpdate({
    String container = 'file4base-stack',
    String? database,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/containers/update'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(<String, dynamic>{
        'container': container,
        if (database != null) 'database': database,
      }),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> restartServerContainer(String name) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/containers/${Uri.encodeComponent(name)}/restart'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<List<String>> getServerContainerLogs(String name) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/containers/${Uri.encodeComponent(name)}/logs'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['lines'] as List<dynamic>? ?? const []).whereType<String>().toList();
  }

  Future<List<Map<String, dynamic>>> listServerBackups() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/backups'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['backups'] as List<dynamic>? ?? const [])
        .whereType<Map>()
        .map(Map<String, dynamic>.from)
        .toList();
  }

  Future<Map<String, dynamic>> createServerBackup({
    String? database,
    String notes = '',
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/backups'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (database != null && database.isNotEmpty) 'database': database,
        'notes': notes,
        'type': 'manual',
      }),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<String> downloadServerBackup(String id) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/backups/${Uri.encodeComponent(id)}/download'),
      headers: _headers(),
    );
    _checkResponse(response);
    return response.body;
  }

  /// Downloads a backup as a gzip-compressed tar (`tar xzf` → the snapshot
  /// JSON), for saving to disk.
  Future<Uint8List> downloadServerBackupArchive(String id) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/backups/${Uri.encodeComponent(id)}/download?format=targz'),
      headers: _headers(),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  /// Uploads a backup file (a `.tar.gz` from download, or a raw `.f4b.json`)
  /// and stores it as a server-side backup that can then be restored.
  Future<Map<String, dynamic>> uploadServerBackup(Uint8List bytes, {bool gzip = true}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/backups/upload'),
      headers: _headers(contentType: gzip ? 'application/gzip' : 'application/json'),
      body: bytes,
    );
    _checkResponse(response);
    return jsonDecode(response.body) as Map<String, dynamic>;
  }

  Future<Map<String, dynamic>> restoreServerBackup(String id) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/backups/${Uri.encodeComponent(id)}/restore'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<void> deleteServerBackup(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/server/backups/${Uri.encodeComponent(id)}'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<Map<String, dynamic>> getServerTlsConfig() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/tls'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> updateServerTlsConfig(Map<String, dynamic> config) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/server/tls'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(config),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Downloads the public certificate of the File4Base Local CA, the
  /// authority that signed the certificate this server serves. Installing it
  /// once in a machine's trust store makes every certificate the server
  /// reissues later trusted too. The authority's private key stays on the
  /// server and is never part of the response.
  Future<Uint8List> downloadServerCaCertificate() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/tls/ca.crt'),
      headers: _headers(),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  /// Downloads the served certificate followed by the local authority, for a
  /// reverse proxy that terminates TLS itself. Contains no private key.
  Future<Uint8List> downloadServerCertificateBundle() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/tls/bundle.pem'),
      headers: _headers(),
    );
    _checkResponse(response);
    return response.bodyBytes;
  }

  Future<Map<String, dynamic>> renewServerTlsCertificate() async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/tls/renew'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<List<Map<String, dynamic>>> listServerSessions() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/sessions'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['sessions'] as List<dynamic>? ?? const [])
        .whereType<Map>()
        .map(Map<String, dynamic>.from)
        .toList();
  }

  Future<void> revokeServerSession(String sessionId) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/server/sessions/${Uri.encodeComponent(sessionId)}'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// The server schedules, with `schedules`, the server `time_zone` and
  /// whether this server process runs them (`scheduler_running`).
  Future<Map<String, dynamic>> listServerSchedules() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/schedules'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// The latest runs of a schedule, newest first.
  Future<List<Map<String, dynamic>>> listServerScheduleRuns(String id) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/schedules/${Uri.encodeComponent(id)}/runs'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['runs'] as List<dynamic>? ?? const [])
        .whereType<Map>()
        .map(Map<String, dynamic>.from)
        .toList();
  }

  Future<Map<String, dynamic>> createServerSchedule(Map<String, dynamic> schedule) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/schedules'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(schedule),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> updateServerSchedule(String id, Map<String, dynamic> patch) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/server/schedules/${Uri.encodeComponent(id)}'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(patch),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> runServerScheduleNow(String id) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/schedules/${Uri.encodeComponent(id)}/run'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<void> deleteServerSchedule(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/server/schedules/${Uri.encodeComponent(id)}'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<List<Map<String, dynamic>>> listServerAuditLogs() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/audit-logs'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['events'] as List<dynamic>? ?? const [])
        .whereType<Map>()
        .map(Map<String, dynamic>.from)
        .toList();
  }

  Future<void> clearServerAuditLogs() async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/server/audit-logs'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  Future<Map<String, dynamic>> getServerDatabaseMaintenance({String? database}) async {
    final query = (database != null && database.isNotEmpty)
        ? '?database=${Uri.encodeComponent(database)}'
        : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/maintenance$query'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> runServerDatabaseOptimize({
    String? database,
    String operation = 'vacuum_analyze',
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/maintenance/optimize'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (database != null && database.isNotEmpty) 'database': database,
        'operation': operation,
      }),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> getServerNotifications() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/server/notifications'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> updateServerNotifications(Map<String, dynamic> config) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/server/notifications'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(config),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> testServerNotification() async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/notifications/test'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(const <String, dynamic>{}),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  // ─── Send Mail through SMTP (#133) ─────────────────────────────────────────

  /// SMTP profiles (server administrators): the server-wide one has an
  /// empty `solution`. A profile never carries its password, only the name
  /// of the server variable holding it and whether that variable is set.
  Future<Map<String, dynamic>> listMailProfiles() async {
    final response = await _httpClient.get(Uri.parse('$baseUrl/api/v1/server/mail-profiles'), headers: _headers());
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<Map<String, dynamic>> putMailProfile(Map<String, dynamic> profile) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/server/mail-profiles'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(profile),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<void> deleteMailProfile({String solution = ''}) async {
    final query = solution.isEmpty ? '' : '?solution=${Uri.encodeQueryComponent(solution)}';
    final response = await _httpClient.delete(Uri.parse('$baseUrl/api/v1/server/mail-profiles$query'), headers: _headers());
    _checkResponse(response);
  }

  /// Lets a solution send through the server profile, or withdraws it: no
  /// solution may until a server administrator allows it.
  Future<void> setServerMailAccess({required String solution, required bool allowed}) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/server/mail-profiles/server-access'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'solution': solution, 'allowed': allowed}),
    );
    _checkResponse(response);
  }

  Future<void> testMailProfile({required String to, String solution = ''}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/server/mail-profiles/test'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'solution': solution, 'to': to}),
    );
    _checkResponse(response);
  }

  /// Whether this solution's scripts can send through SMTP, and as whom.
  Future<MailStatus> mailStatus() async {
    final response = await _httpClient.get(Uri.parse('$baseUrl/api/v1/mail/status'), headers: _headers());
    _checkResponse(response);
    return MailStatus.fromJson(Map<String, dynamic>.from(jsonDecode(response.body) as Map));
  }

  /// Sends [messages] through this solution's SMTP profile, with the same
  /// sender and attachments; answers how many were sent. A refusal is an
  /// [ApiException] whose `raw['filemaker_error']` is the step's error.
  Future<int> sendMail({
    required List<OutgoingMail> messages,
    List<MailAttachment> attachments = const [],
    String fromName = '',
    String from = '',
    String replyTo = '',
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/mail/send'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        if (fromName.isNotEmpty) 'from_name': fromName,
        if (from.isNotEmpty) 'from': from,
        if (replyTo.isNotEmpty) 'reply_to': replyTo,
        if (attachments.isNotEmpty) 'attachments': [for (final a in attachments) a.toJson()],
        'messages': [for (final m in messages) m.toJson()],
      }),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body);
    return body is Map && body['sent'] is int ? body['sent'] as int : messages.length;
  }

  /// Signs out: closes the server session and any linked-solution sessions,
  /// then forgets all session tokens.
  Future<void> logout() async {
    final token = _authToken;
    final linkedTokens = _linkedOfSession?.values
            .map((l) => l.token)
            .whereType<String>()
            .where((t) => t.isNotEmpty)
            .toSet() ??
        const <String>{};
    clearSession();
    final tokensToRevoke = <String>{
      if (token != null && token.isNotEmpty) token,
      ...linkedTokens,
    };
    for (final tok in tokensToRevoke) {
      await _revokeToken(tok);
    }
  }

  Future<void> _revokeToken(String token) async {
    try {
      final trace = TraceContext.create();
      await _httpClient.post(
        Uri.parse('$baseUrl/api/v1/auth/logout'),
        headers: <String, String>{
          'Accept': 'application/json',
          'Authorization': 'Bearer $token',
          ...trace.toHeaders(),
        },
      );
    } catch (_) {
      // Best effort: the session also expires on its own
    }
  }

  Future<List<UserModel>> listUsers({String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/security/users$query'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => UserModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<UserModel> createUser({
    required String username,
    required String password,
    required String role,
    bool isActive = true,
    String? database,
  }) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/security/users$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode({
        'database': database ?? '',
        'username': username,
        'password': password,
        'role': role,
        'is_active': isActive,
      }),
    );
    _checkResponse(response);
    return UserModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Updates an account. [currentPassword] is required by the server when the
  /// account is the caller's own and [password] changes it.
  Future<void> updateUser(
    String id, {
    required String role, String? password,
    String? currentPassword,
    bool? isActive,
    String? database,
  }) async {
    final body = <String, dynamic>{'role': role};
    if (database != null && database.isNotEmpty) {
      body['database'] = database;
    }
    if (password != null && password.isNotEmpty) {
      body['password'] = password;
      if (currentPassword != null && currentPassword.isNotEmpty) {
        body['current_password'] = currentPassword;
      }
    }
    if (isActive != null) {
      body['is_active'] = isActive;
    }

    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/security/users/$id$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode(body),
    );
    _checkResponse(response);
  }

  Future<void> deleteUser(String id, {String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/security/users/$id$query'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
  }

  /// Grants or revokes the server-wide super-owner privilege of an account.
  /// Only a super-owner may call this; the target must be an owner.
  Future<void> setUserSuperOwner(String id, bool superOwner, {String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/security/users/$id/super-owner$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode({'super_owner': superOwner}),
    );
    _checkResponse(response);
  }

  Future<List<UserLayoutPermissionModel>> getUserPermissions(String userId, {String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/permissions$query'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => UserLayoutPermissionModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<void> setUserPermissions(String userId, List<Map<String, String>> permissions, {String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/permissions$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode({
        'database': database ?? '',
        'permissions': permissions,
      }),
    );
    _checkResponse(response);
  }

  Future<List<UserTablePermissionModel>> getUserTablePermissions(String userId, {String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/table-permissions$query'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list
        .whereType<Map>()
        .map((item) => UserTablePermissionModel.fromJson(Map<String, dynamic>.from(item)))
        .toList();
  }

  Future<void> setUserTablePermissions(
    String userId,
    List<UserTablePermissionModel> permissions, {
    String? database,
  }) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/security/users/$userId/table-permissions$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode({
        'database': database ?? '',
        'permissions': permissions.map((p) => p.toJson()).toList(),
      }),
    );
    _checkResponse(response);
  }

  // ─── Data Viewer (#50) ─────────────────────────────────────────────────────

  /// Evaluates expressions against a record with the engine the calculation
  /// fields use, so the viewer and the field agree. It only reads.
  ///
  /// One expression that does not parse does not stop the others: each
  /// result carries either a value or its own error.
  ///
  /// A script step gives its [variables] ($ and $$, by name) and the answers
  /// to the Get functions only the client knows ([get], by selector, such as
  /// `ScriptParameter`), so the server evaluates what the client cannot with
  /// the solution's custom functions in one request.
  ///
  /// [occurrence] is the occurrence (id or name) the record is seen from, a
  /// layout's; [portalRow] the active portal row on it (`occurrence` and
  /// `record_id`), whose record a reference to the portal's occurrence then
  /// reads, as FileMaker's scripts do while a portal row is active (#237).
  Future<List<EvaluationModel>> evaluateExpressions(
    String table, {
    required List<String> expressions,
    String? recordId,
    String resultType = 'Text',
    Map<String, String>? variables,
    Map<String, Object?>? get,
    Map<String, Object?>? values,
    String? occurrence,
    Map<String, String>? portalRow,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data/$table/evaluate'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'expressions': expressions,
        if (recordId != null && recordId.isNotEmpty) 'record_id': recordId,
        'result_type': resultType,
        if (variables != null && variables.isNotEmpty) 'variables': variables,
        if (get != null && get.isNotEmpty) 'get': get,
        if (values != null && values.isNotEmpty) 'values': values,
        if (occurrence != null && occurrence.isNotEmpty) 'occurrence': occurrence,
        if (portalRow != null) 'portal_row': portalRow,
      }),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['results'] as List<dynamic>? ?? const [])
        .map((item) => EvaluationModel.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  /// Most records [evaluateForRecords] evaluates at once.
  static const maxEvaluatedRecords = 100;

  /// Evaluates every expression against each of [recordIds], records of
  /// [table] seen from the occurrence [occurrence] (a layout's, by id or
  /// name): what a list whose layout hides objects by a calculation asks,
  /// in one request. A record not there any more has no answers.
  ///
  /// [self] gives, for the expression at the same index, the field Self
  /// reads: the one a layout object shows, whose conditions FileMaker
  /// evaluates with Self as the object's value. Null leaves Self unknown.
  ///
  /// [context] is, for the rows of a portal, the layout's record they are
  /// evaluated in. On a client of an occurrence ([forOccurrence]) the
  /// records are that occurrence's: another solution's are read there, as
  /// the account this session holds there, and are only evaluated with a
  /// context.
  Future<Map<String, List<EvaluationModel>?>> evaluateForRecords(
    String table, {
    required List<String> expressions,
    required List<String> recordIds,
    String? occurrence,
    String resultType = 'Text',
    List<ConditionSelf?>? self,
    EvaluationContext? context,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('${_records(table)}/evaluate'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'expressions': expressions,
        'record_ids': recordIds,
        if (occurrence != null && occurrence.isNotEmpty) 'occurrence': occurrence,
        'result_type': resultType,
        if (self != null && self.any((s) => s != null)) 'self': [for (final s in self) s?.toJson()],
        if (context != null) 'context': {'occurrence': context.occurrence, 'record_id': context.recordId},
      }),
    );
    _checkResponse(response);
    final records = (jsonDecode(response.body) as Map<String, dynamic>)['records'] as Map<String, dynamic>? ?? const {};
    return {
      for (final e in records.entries)
        e.key: e.value is List
            ? [for (final item in e.value as List) EvaluationModel.fromJson(Map<String, dynamic>.from(item as Map))]
            : null,
    };
  }

  // ─── Design report (#49) ───────────────────────────────────────────────────

  /// Reads the solution's design: `html` for the report to read, `xml` or
  /// `json` for the design as text. Answers the document and the name to
  /// save it under.
  Future<({Uint8List bytes, String fileName})> designReport({
    required String format,
    String? solution,
  }) async {
    final query = <String>[
      'format=${Uri.encodeComponent(format)}',
      if (solution != null && solution.isNotEmpty) 'solution=${Uri.encodeComponent(solution)}',
    ].join('&');
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/solutions/design-report?$query'),
      headers: _headers(),
    );
    _checkResponse(response);

    // The server names the file; the header is the one place that knows both
    // the solution's name and the format.
    var name = 'solution_design.$format';
    final disposition = response.headers['content-disposition'] ?? '';
    final match = RegExp('filename="([^"]+)"').firstMatch(disposition);
    if (match != null) name = match.group(1)!;
    return (bytes: response.bodyBytes, fileName: name);
  }

  // ─── External SQL data sources (#47) ───────────────────────────────────────

  /// Lists the registered connections and the engines File4Base can read.
  Future<({List<DataSourceModel> sources, List<DataSourceEngine> engines})> listDataSources() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/data-sources'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (
      sources: (body['sources'] as List<dynamic>? ?? const [])
          .map((item) => DataSourceModel.fromJson(item as Map<String, dynamic>))
          .toList(),
      engines: (body['engines'] as List<dynamic>? ?? const [])
          .map((item) => DataSourceEngine.fromJson(item as Map<String, dynamic>))
          .toList(),
    );
  }

  Future<DataSourceModel> createDataSource(DataSourceModel source) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data-sources'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(source.toJson()),
    );
    _checkResponse(response);
    return DataSourceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<DataSourceModel> updateDataSource(String id, DataSourceModel source) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/data-sources/$id'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode(source.toJson()),
    );
    _checkResponse(response);
    return DataSourceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteDataSource(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/data-sources/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// Connects to the source and answers its tables. This is also how a
  /// connection is tested: one that lists its tables can be read. The
  /// password is used for this request only.
  Future<List<String>> listDataSourceTables(String id, {String password = ''}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/data-sources/$id/tables'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'password': password}),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['tables'] as List<dynamic>? ?? const []).whereType<String>().toList();
  }

  // ─── Saved finds (#34) ─────────────────────────────────────────────────────

  /// Lists the saved finds of one table, or of every table the account can
  /// reach when [table] is null.
  Future<List<SavedFindModel>> listSavedFinds({String? table}) async {
    final query = (table != null && table.isNotEmpty) ? '?table=${Uri.encodeComponent(table)}' : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/saved-finds$query'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => SavedFindModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<SavedFindModel> createSavedFind({
    required String name,
    required String table,
    required List<SavedFindRequestModel> requests,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/saved-finds'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': name,
        'table_name': table,
        'requests': requests.map((r) => r.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return SavedFindModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<SavedFindModel> updateSavedFind(
    String id, {
    required String name,
    required List<SavedFindRequestModel> requests,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/saved-finds/$id'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'name': name,
        'requests': requests.map((r) => r.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return SavedFindModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteSavedFind(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/saved-finds/$id'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// Reads what the caller's own session may do: the capabilities its role
  /// holds (#39). A server without them answers nothing, which means no
  /// restriction.
  Future<List<String>> sessionCapabilities({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/auth/session'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return (body['capabilities'] as List<dynamic>?)?.whereType<String>().toList() ?? Capability.all;
  }

  /// Reads the capabilities each account role holds (#39).
  Future<List<RolePrivilegesModel>> listRolePrivileges({String? database}) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/security/privileges$query'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    final list = body['privileges'] as List<dynamic>? ?? const [];
    return list.map((item) => RolePrivilegesModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  /// Replaces the capabilities of the roles given. Only an owner may call it,
  /// and the owner's own role always keeps every capability.
  Future<List<RolePrivilegesModel>> setRolePrivileges(
    List<RolePrivilegesModel> privileges, {
    String? database,
  }) async {
    final query = (database != null && database.isNotEmpty) ? '?database=${Uri.encodeComponent(database)}' : '';
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/security/privileges$query'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode({'privileges': privileges.map((p) => p.toJson()).toList()}),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    final list = body['privileges'] as List<dynamic>? ?? const [];
    return list.map((item) => RolePrivilegesModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  // ==========================================
  // Script Workspace API
  // ==========================================

  Future<List<ScriptModel>> listScripts({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/scripts'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list.map((item) => ScriptModel.fromJson(item as Map<String, dynamic>)).toList();
  }

  Future<ScriptModel> getScript(String id, {String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/scripts/$id'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return ScriptModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<ScriptModel> createScript(Map<String, dynamic> data, {String? database}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/scripts'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode(data),
    );
    _checkResponse(response);
    return ScriptModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<ScriptModel> updateScript(String id, Map<String, dynamic> data, {String? database}) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/scripts/$id'),
      headers: _headers(contentType: 'application/json', extra: database != null ? {'X-Database-Name': database} : null),
      body: jsonEncode(data),
    );
    _checkResponse(response);
    return ScriptModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  Future<void> deleteScript(String id, {String? database}) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/schemas/scripts/$id'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
  }

  Future<ScriptModel> duplicateScript(String id, {String? database}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/schemas/scripts/$id/duplicate'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return ScriptModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  // ==========================================
  // File references API (#107)
  // ==========================================

  /// This solution's file references, by name.
  Future<List<FileReferenceModel>> listFileReferences() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/file-references'),
      headers: _headers(),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>? ?? const [];
    return [for (final item in list) FileReferenceModel.fromJson(item as Map<String, dynamic>)];
  }

  /// Every script trigger of the solution's layouts and layout objects, with
  /// what keeps each one from running (#26). Owners and administrators only.
  Future<List<ScriptTriggerModel>> listScriptTriggers() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/schemas/script-triggers'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>? ?? const {};
    return [
      for (final item in body['triggers'] as List? ?? const [])
        ScriptTriggerModel.fromJson(item as Map<String, dynamic>),
    ];
  }

  /// Switches the triggers [ids] on or off, all of them or none: the server
  /// refuses (409) to enable one that cannot run, and changes nothing then.
  Future<ScriptTriggerUpdate> setScriptTriggersEnabled(List<String> ids, {required bool enabled}) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/schemas/script-triggers'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'ids': ids, 'enabled': enabled}),
    );
    _checkResponse(response);
    return ScriptTriggerUpdate.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Saves a new file reference; [database] empty leaves it unmapped.
  Future<FileReferenceModel> createFileReference({
    required String name,
    String database = '',
    List<String> paths = const [],
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/file-references'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'name': name, 'database': database, if (paths.isNotEmpty) 'paths': paths}),
    );
    _checkResponse(response);
    return FileReferenceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Renames or remaps a file reference. [paths] left null keeps its paths.
  Future<FileReferenceModel> updateFileReference(
    String id, {
    required String name,
    String database = '',
    List<String>? paths,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/file-references/${Uri.encodeComponent(id)}'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'name': name, 'database': database, 'paths': ?paths}),
    );
    _checkResponse(response);
    return FileReferenceModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Deletes a file reference. The server refuses (409) while an occurrence
  /// goes through it.
  Future<void> deleteFileReference(String id) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/file-references/${Uri.encodeComponent(id)}'),
      headers: _headers(),
    );
    _checkResponse(response);
  }

  /// Maps a file reference to [database] and resolves the table of every
  /// occurrence through it, reading that solution's catalog on [peerToken],
  /// a session there of an owner or an administrator. [tables] names the
  /// table of an occurrence, by occurrence name, that its fields do not
  /// single out.
  Future<ExternalBindingReport> bindFileReference(
    String id, {
    required String database,
    required String peerToken,
    Map<String, String> tables = const {},
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/file-references/${Uri.encodeComponent(id)}/bind'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'database': database,
        'peer_token': peerToken,
        if (tables.isNotEmpty) 'tables': tables,
      }),
    );
    _checkResponse(response);
    return ExternalBindingReport.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Checks every occurrence through a file reference against the solution
  /// it is mapped to, writing nothing. An unmapped reference needs no
  /// [peerToken].
  Future<ExternalBindingReport> verifyFileReference(String id, {String? peerToken}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/file-references/${Uri.encodeComponent(id)}/verify'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'peer_token': ?peerToken}),
    );
    _checkResponse(response);
    return ExternalBindingReport.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Where the file reference [name] goes. An unmapped reference (409) or an
  /// unknown one (404) throws, and a `Perform Script` step stops on either.
  Future<FileReferenceResolution> resolveFileReference(String name) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/file-references/${Uri.encodeComponent(name)}/resolve'),
      headers: _headers(),
    );
    _checkResponse(response);
    return FileReferenceResolution.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  // ==========================================
  // Transfers between solutions API (#96)
  // ==========================================

  /// The solution's transfer definitions, by name.
  Future<List<TransferDefinitionModel>> listTransfers({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/transfers'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    final list = jsonDecode(response.body) as List<dynamic>;
    return list
        .map((item) => TransferDefinitionModel.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  /// One transfer definition, by id or by name. A script step names the
  /// transfer it runs, so the name is the usual way in.
  Future<TransferDefinitionModel> getTransfer(String idOrName, {String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/transfers/${Uri.encodeComponent(idOrName)}'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return TransferDefinitionModel.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Runs one transfer definition and answers its report.
  ///
  /// [peerToken] is a session token for the end of the transfer that is not
  /// this session's solution; the server refuses the run without one rather
  /// than reaching into a solution nobody signed in to.
  ///
  /// A refused transfer is not an exception: the server answers 422 with the
  /// same report, carrying `committed: false` and the rejected rows, because
  /// that report is exactly what the caller needs in order to act. Only a
  /// request that never reached a verdict — no such transfer, no
  /// authorization — throws.
  ///
  /// [destinationFoundSet] is the found set of the destination table, in its
  /// order, as the window running an Import Records step holds it (#191);
  /// [returnRecordIds] asks for the records written.
  Future<TransferRunReport> runTransfer(
    String idOrName, {
    String? peerToken,
    String? database,
    List<String>? destinationFoundSet,
    bool returnRecordIds = false,
  }) async {
    final body = <String, dynamic>{};
    if (peerToken != null && peerToken.isNotEmpty) {
      body['peer_token'] = peerToken;
    }
    if (destinationFoundSet != null) {
      body['destination_found_set'] = destinationFoundSet;
    }
    if (returnRecordIds) {
      body['return_record_ids'] = true;
    }
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/transfers/${Uri.encodeComponent(idOrName)}/run'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode(body),
    );
    if (response.statusCode == 200 || response.statusCode == 422) {
      return TransferRunReport.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
    }
    _checkResponse(response);
    throw ApiException.fromResponse(response);
  }

  /// The migrated Import Records steps that wait for a transfer (#191).
  Future<List<ImportStepModel>> listImportSteps() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/transfers/import-steps'),
      headers: _headers(),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return ((body['steps'] as List<dynamic>?) ?? const [])
        .map((item) => ImportStepModel.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  /// Which table of [sourceDatabase] (empty: this solution) each step read.
  /// Another solution is read only with [peerToken], a session of its own.
  Future<ImportStepsInferResult> inferImportSteps({
    required String sourceDatabase,
    required List<String> stepIds,
    String? peerToken,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/transfers/import-steps/infer'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'source_database': sourceDatabase,
        'step_ids': stepIds,
        if (peerToken != null && peerToken.isNotEmpty) 'peer_token': peerToken,
      }),
    );
    _checkResponse(response);
    return ImportStepsInferResult.fromJson(jsonDecode(response.body) as Map<String, dynamic>);
  }

  /// Creates the transfer of each confirmed step and names it in the step.
  /// [peerTokens] sign in to the other solutions, by database name.
  Future<List<ImportStepOutcome>> confirmImportSteps(
    List<ImportStepChoice> items, {
    Map<String, String> peerTokens = const {},
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/transfers/import-steps/confirm'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'items': items.map((item) => item.toJson()).toList(),
        if (peerTokens.isNotEmpty) 'peer_tokens': peerTokens,
      }),
    );
    _checkResponse(response);
    final body = jsonDecode(response.body) as Map<String, dynamic>;
    return ((body['steps'] as List<dynamic>?) ?? const [])
        .map((item) => ImportStepOutcome.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  // ==========================================
  // Custom Menu Sets API (#52)
  // ==========================================

  Future<MenuSetsListingModel> listMenuSets({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/menu-sets'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return MenuSetsListingModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<MenuSetModel> createMenuSet({
    required String name,
    required List<CustomMenuModel> menus,
    bool isDefault = false,
    String? database,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/menu-sets'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        'name': name,
        'is_default': isDefault,
        'menus': menus.map((m) => m.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return MenuSetModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<MenuSetModel> updateMenuSet(
    String id, {
    required String name,
    required List<CustomMenuModel> menus,
    bool isDefault = false,
    String? database,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/menu-sets/$id'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        'name': name,
        'is_default': isDefault,
        'menus': menus.map((m) => m.toJson()).toList(),
      }),
    );
    _checkResponse(response);
    return MenuSetModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<void> deleteMenuSet(String id, {String? database}) async {
    final response = await _httpClient.delete(
      Uri.parse('$baseUrl/api/v1/menu-sets/$id'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
  }

  // ==========================================
  // Developer Utilities API (#53)
  // ==========================================

  Future<SolutionMetaModel> getSolutionMeta({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/solutions/meta'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return SolutionMetaModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  /// Reads the project options (`file_options`, `page_setup`) stored by the API
  /// in its SQLite control store for the active database.
  Future<SolutionMetaModel> getSolutionOptions({String? database}) async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/solutions/options'),
      headers: _headers(extra: database != null ? {'X-Database-Name': database} : null),
    );
    _checkResponse(response);
    return SolutionMetaModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  /// Persists project options (`file_options`, `page_setup`, `solution_name`)
  /// in the API's SQLite control store.
  Future<SolutionMetaModel> updateSolutionOptions({
    String? solutionName,
    Map<String, dynamic>? fileOptions,
    Map<String, dynamic>? pageSetup,
    String? database,
  }) async {
    final response = await _httpClient.put(
      Uri.parse('$baseUrl/api/v1/solutions/options'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        if (solutionName != null && solutionName.trim().isNotEmpty) 'solution_name': solutionName.trim(),
        'file_options': ?fileOptions,
        'page_setup': ?pageSetup,
      }),
    );
    _checkResponse(response);
    return SolutionMetaModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  /// Lists the projects and database relationships registered in the API's
  /// SQLite control store (`GET /api/v1/projects`).
  Future<Map<String, dynamic>> listProjects() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/projects'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  /// Queries `GET /api/v1/crypto/handshake` to verify the server's active
  /// payload cipher (`aes-256-gcm`), key fingerprint, and TLS status.
  Future<Map<String, dynamic>> cryptoHandshake() async {
    final response = await _httpClient.get(
      Uri.parse('$baseUrl/api/v1/crypto/handshake'),
      headers: _headers(),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<CloneResultModel> cloneSolution({
    required String targetDatabase,
    String? solutionName,
    bool lockDesign = false,
    String? ownerUser,
    String? ownerPassword,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/clone'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({
        'target_database': targetDatabase,
        if (solutionName != null && solutionName.trim().isNotEmpty)
          'solution_name': solutionName.trim(),
        'lock_design': lockDesign,
        if (ownerUser != null && ownerUser.trim().isNotEmpty)
          'owner_user': ownerUser.trim(),
        if (ownerPassword != null && ownerPassword.isNotEmpty)
          'owner_password': ownerPassword,
      }),
    );
    _checkResponse(response);
    return CloneResultModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<SolutionMetaModel> renameSolution(String solutionName) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/rename'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'solution_name': solutionName.trim()}),
    );
    _checkResponse(response);
    return SolutionMetaModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<SolutionMetaModel> lockSolutionDesign({bool confirm = true}) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/lock-design'),
      headers: _headers(contentType: 'application/json'),
      body: jsonEncode({'confirm': confirm}),
    );
    _checkResponse(response);
    return SolutionMetaModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  // ==========================================
  // Structure Clipboard API (#54)
  // ==========================================

  Future<Map<String, dynamic>> copyStructure({
    required String kind,
    String? tableId,
    List<String>? columnIds,
    String? layoutId,
    String? scriptId,
    String? database,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/clipboard/copy'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        'kind': kind,
        'table_id': ?tableId,
        'column_ids': ?columnIds,
        'layout_id': ?layoutId,
        'script_id': ?scriptId,
      }),
    );
    _checkResponse(response);
    return Map<String, dynamic>.from(jsonDecode(response.body) as Map);
  }

  Future<ClipboardPreviewModel> previewStructureClipboard({
    required Map<String, dynamic> envelope,
    String? targetTableId,
    String? database,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/clipboard/preview'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        'envelope': envelope,
        'target_table_id': ?targetTableId,
      }),
    );
    _checkResponse(response);
    return ClipboardPreviewModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  Future<ClipboardPasteReportModel> pasteStructureClipboard({
    required Map<String, dynamic> envelope,
    String? targetTableId,
    String onCollision = 'rename',
    String? database,
  }) async {
    final response = await _httpClient.post(
      Uri.parse('$baseUrl/api/v1/solutions/clipboard/paste'),
      headers: _headers(
        contentType: 'application/json',
        extra: database != null ? {'X-Database-Name': database} : null,
      ),
      body: jsonEncode({
        'envelope': envelope,
        'target_table_id': ?targetTableId,
        'on_collision': onCollision,
      }),
    );
    _checkResponse(response);
    return ClipboardPasteReportModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  /// Runs a read-only dry-run preflight conversion of a FileMaker DDR / XML / HTML
  /// design document and optional FMPXMLRESULT / .fmp12 data files (#26).
  ///
  /// A native copy ([fmp12Bytes]) is uploaded as `multipart/form-data` rather
  /// than as base64 inside JSON, which the server limits to 64 MiB (#126).
  ///
  /// [sourceLocale] names the locale the source file writes numbers and dates
  /// in (one of [migrationSourceLocales]). With it, permissive values such as
  /// "12-A" in a Number field migrate with their original text instead of
  /// being refused (#124).
  Future<MigrationReportModel> migratePreflight({
    required String designXml,
    String? solutionName,
    Map<String, String> dataFiles = const {},
    Uint8List? fmp12Bytes,
    String? fmp12FileName,
    String? sourceLocale,
  }) async {
    final response = await _postMigration(
      '/api/v1/solutions/migrate/preflight',
      designXml: designXml,
      fields: {
        if (solutionName != null && solutionName.trim().isNotEmpty)
          'solution_name': solutionName.trim(),
        if (dataFiles.isNotEmpty) 'data_files': dataFiles,
        if (sourceLocale != null && sourceLocale.trim().isNotEmpty)
          'source_locale': sourceLocale.trim(),
      },
      fmp12Bytes: fmp12Bytes,
      fmp12FileName: fmp12FileName,
    );
    _checkResponse(response);
    final decoded = Map<String, dynamic>.from(jsonDecode(response.body) as Map);
    final rawReport = decoded['report'];
    return MigrationReportModel.fromJson(
      rawReport is Map ? Map<String, dynamic>.from(rawReport) : decoded,
    );
  }

  /// Applies an assisted FileMaker DDR / XML / HTML + FMPXMLRESULT / .fmp12 migration into the
  /// current database or a newly created isolated target database (#26).
  /// A native copy is uploaded as in [migratePreflight].
  Future<MigrationApplyResultModel> migrateApply({
    required String designXml,
    String? solutionName,
    Map<String, String> dataFiles = const {},
    Uint8List? fmp12Bytes,
    String? fmp12FileName,
    String? sourceLocale,
    String? targetDatabase,
    String? ownerUser,
    String? ownerPassword,
  }) async {
    final response = await _postMigration(
      '/api/v1/solutions/migrate/apply',
      designXml: designXml,
      fields: {
        if (solutionName != null && solutionName.trim().isNotEmpty)
          'solution_name': solutionName.trim(),
        if (dataFiles.isNotEmpty) 'data_files': dataFiles,
        if (sourceLocale != null && sourceLocale.trim().isNotEmpty)
          'source_locale': sourceLocale.trim(),
        if (targetDatabase != null && targetDatabase.trim().isNotEmpty)
          'target_database': targetDatabase.trim(),
        if (ownerUser != null && ownerUser.trim().isNotEmpty)
          'owner_user': ownerUser.trim(),
        if (ownerPassword != null && ownerPassword.isNotEmpty)
          'owner_password': ownerPassword,
      },
      fmp12Bytes: fmp12Bytes,
      fmp12FileName: fmp12FileName,
    );
    _checkResponse(response);
    return MigrationApplyResultModel.fromJson(
      Map<String, dynamic>.from(jsonDecode(response.body) as Map),
    );
  }

  /// The source locales a FileMaker migration accepts (`source_locale`), as
  /// the server lists them (migration.SupportedSourceLocales).
  static const migrationSourceLocales = [
    'ca-ES', 'de-AT', 'de-DE', 'en-AU', 'en-GB', 'en-IE', 'en-NZ', 'en-US',
    'es-ES', 'fr-BE', 'fr-FR', 'it-IT', 'nl-BE', 'nl-NL', 'pt-BR', 'pt-PT',
  ];

  /// Sends a migration request. Without a native copy it is the JSON form.
  /// With one, it is a multipart upload: the JSON fields as the `request`
  /// part, the design as the `design` part and the raw copy as the `native`
  /// part, so neither has to fit in the 64 MiB JSON ceiling. The upload is not
  /// wrapped in the payload-encryption channel, whose bodies the server holds
  /// in memory; it relies on TLS like any other upload.
  Future<http.Response> _postMigration(
    String path, {
    required String designXml,
    required Map<String, dynamic> fields,
    Uint8List? fmp12Bytes,
    String? fmp12FileName,
  }) async {
    final uri = Uri.parse('$baseUrl$path');
    if (fmp12Bytes == null || fmp12Bytes.isEmpty) {
      return _httpClient.post(
        uri,
        headers: _headers(contentType: 'application/json'),
        body: jsonEncode({'design_xml': designXml, ...fields}),
      );
    }
    final name = fmp12FileName?.trim() ?? '';
    final request = http.MultipartRequest('POST', uri)
      ..headers.addAll(_headers())
      ..fields['request'] = jsonEncode(fields)
      ..files.add(http.MultipartFile.fromBytes(
        'design',
        utf8.encode(designXml),
        filename: 'design.xml',
      ))
      ..files.add(http.MultipartFile.fromBytes(
        'native',
        fmp12Bytes,
        filename: name.isEmpty ? 'source.fmp12' : name,
      ));
    return http.Response.fromStream(await _httpClient.send(request));
  }

  void close() {
    clearSession();
    _httpClient.close();
  }
}

/// One entry of a custom menu (#52).
class CustomMenuItemModel {

  const CustomMenuItemModel({
    this.title = '',
    this.shortcut = '',
    this.action = const {},
    this.separator = false,
  });

  factory CustomMenuItemModel.fromJson(Map<String, dynamic> json) {
    final rawAction = json['action'];
    return CustomMenuItemModel(
      title: json['title'] as String? ?? '',
      shortcut: json['shortcut'] as String? ?? '',
      action: rawAction is Map ? Map<String, dynamic>.from(rawAction) : const {},
      separator: json['separator'] as bool? ?? false,
    );
  }
  final String title;
  final String shortcut;
  final Map<String, dynamic> action;
  final bool separator;

  Map<String, dynamic> toJson() {
    if (separator) {
      return {'separator': true};
    }
    return {
      'title': title,
      if (shortcut.trim().isNotEmpty) 'shortcut': shortcut.trim(),
      'action': action,
    };
  }
}

/// One menu of the bar, as a solution redefines it (#52).
class CustomMenuModel {

  const CustomMenuModel({
    required this.menu,
    this.mode = 'extend',
    this.items = const [],
  });

  factory CustomMenuModel.fromJson(Map<String, dynamic> json) {
    final rawItems = json['items'] as List<dynamic>? ?? const [];
    return CustomMenuModel(
      menu: json['menu'] as String? ?? '',
      mode: json['mode'] as String? ?? 'extend',
      items: rawItems
          .whereType<Map>()
          .map((e) => CustomMenuItemModel.fromJson(Map<String, dynamic>.from(e)))
          .toList(),
    );
  }
  final String menu;
  final String mode;
  final List<CustomMenuItemModel> items;

  Map<String, dynamic> toJson() => {
        'menu': menu,
        'mode': mode,
        'items': items.map((e) => e.toJson()).toList(),
      };
}

/// A named set of custom menus stored in `sys_menu_sets` (#52).
class MenuSetModel {

  const MenuSetModel({
    required this.id,
    required this.name,
    this.isDefault = false,
    this.menus = const [],
  });

  factory MenuSetModel.fromJson(Map<String, dynamic> json) {
    final rawMenus = json['menus'] as List<dynamic>? ?? const [];
    return MenuSetModel(
      id: json['id'] as String? ?? '',
      name: json['name'] as String? ?? '',
      isDefault: json['is_default'] as bool? ?? false,
      menus: rawMenus
          .whereType<Map>()
          .map((e) => CustomMenuModel.fromJson(Map<String, dynamic>.from(e)))
          .toList(),
    );
  }
  final String id;
  final String name;
  final bool isDefault;
  final List<CustomMenuModel> menus;

  CustomMenuModel? menuFor(String name) {
    final lower = name.toLowerCase();
    for (final m in menus) {
      if (m.menu.toLowerCase() == lower) {
        return m;
      }
    }
    return null;
  }

  Map<String, dynamic> toJson() => {
        'id': id,
        'name': name,
        'is_default': isDefault,
        'menus': menus.map((m) => m.toJson()).toList(),
      };
}

/// Response from `GET /api/v1/menu-sets` (#52).
class MenuSetsListingModel {

  const MenuSetsListingModel({
    this.menus = const [
      'File',
      'Edit',
      'View',
      'Insert',
      'Format',
      'Records',
      'Requests',
      'Scripts',
      'Tools',
      'Window',
    ],
    this.extendOnly = const ['File'],
    this.menuSets = const [],
  });

  factory MenuSetsListingModel.fromJson(Map<String, dynamic> json) {
    final rawMenus = json['menus'] as List<dynamic>?;
    final rawExtend = json['extend_only'] as List<dynamic>?;
    final rawSets = json['menu_sets'] as List<dynamic>? ?? const [];
    return MenuSetsListingModel(
      menus: rawMenus?.whereType<String>().toList() ??
          const [
            'File',
            'Edit',
            'View',
            'Insert',
            'Format',
            'Records',
            'Requests',
            'Scripts',
            'Tools',
            'Window',
          ],
      extendOnly: rawExtend?.whereType<String>().toList() ?? const ['File'],
      menuSets: rawSets
          .whereType<Map>()
          .map((e) => MenuSetModel.fromJson(Map<String, dynamic>.from(e)))
          .toList(),
    );
  }
  final List<String> menus;
  final List<String> extendOnly;
  final List<MenuSetModel> menuSets;
}

/// Solution metadata, design lock state, and project options (#53).
class SolutionMetaModel {

  const SolutionMetaModel({
    required this.database,
    required this.solutionName,
    this.designLocked = false,
    this.fileOptions,
    this.pageSetup,
  });

  factory SolutionMetaModel.fromJson(Map<String, dynamic> json) {
    final rawFileOpts = json['file_options'];
    final rawPageSetup = json['page_setup'];
    return SolutionMetaModel(
      database: json['database'] as String? ?? '',
      solutionName: json['solution_name'] as String? ?? '',
      designLocked: json['design_locked'] as bool? ?? false,
      fileOptions: rawFileOpts is Map ? Map<String, dynamic>.from(rawFileOpts) : null,
      pageSetup: rawPageSetup is Map ? Map<String, dynamic>.from(rawPageSetup) : null,
    );
  }
  final String database;
  final String solutionName;
  final bool designLocked;
  final Map<String, dynamic>? fileOptions;
  final Map<String, dynamic>? pageSetup;
}

/// Response from `POST /api/v1/solutions/clone` (#53).
class CloneResultModel {

  const CloneResultModel({
    required this.status,
    required this.database,
    required this.solutionName,
    this.designLocked = false,
    this.ownerUser = '',
    this.tablesCreated = 0,
    this.layoutsCreated = 0,
    this.scriptsCreated = 0,
  });

  factory CloneResultModel.fromJson(Map<String, dynamic> json) {
    return CloneResultModel(
      status: json['status'] as String? ?? 'cloned',
      database: json['database'] as String? ?? '',
      solutionName: json['solution_name'] as String? ?? '',
      designLocked: json['design_locked'] as bool? ?? false,
      ownerUser: json['owner_user'] as String? ?? '',
      tablesCreated: (json['tables_created'] as num?)?.toInt() ?? 0,
      layoutsCreated: (json['layouts_created'] as num?)?.toInt() ?? 0,
      scriptsCreated: (json['scripts_created'] as num?)?.toInt() ?? 0,
    );
  }
  final String status;
  final String database;
  final String solutionName;
  final bool designLocked;
  final String ownerUser;
  final int tablesCreated;
  final int layoutsCreated;
  final int scriptsCreated;
}

/// Missing dependency reported when previewing or pasting structure (#54).
class ClipboardDependencyModel {

  const ClipboardDependencyModel({
    required this.kind,
    required this.name,
    required this.detail,
  });

  factory ClipboardDependencyModel.fromJson(Map<String, dynamic> json) {
    return ClipboardDependencyModel(
      kind: json['kind'] as String? ?? '',
      name: json['name'] as String? ?? '',
      detail: json['detail'] as String? ?? '',
    );
  }
  final String kind;
  final String name;
  final String detail;
}

/// Response from `POST /api/v1/solutions/clipboard/preview` (#54).
class ClipboardPreviewModel {

  const ClipboardPreviewModel({
    required this.kind,
    required this.objectName,
    this.hasCollision = false,
    this.collisions = const [],
    this.missingDependencies = const [],
  });

  factory ClipboardPreviewModel.fromJson(Map<String, dynamic> json) {
    final rawCollisions = json['collisions'] as List<dynamic>? ?? const [];
    final rawDeps = json['missing_dependencies'] as List<dynamic>? ?? const [];
    return ClipboardPreviewModel(
      kind: json['kind'] as String? ?? '',
      objectName: json['object_name'] as String? ?? '',
      hasCollision: json['has_collision'] as bool? ?? false,
      collisions: rawCollisions.whereType<String>().toList(),
      missingDependencies: rawDeps
          .whereType<Map>()
          .map((e) => ClipboardDependencyModel.fromJson(Map<String, dynamic>.from(e)))
          .toList(),
    );
  }
  final String kind;
  final String objectName;
  final bool hasCollision;
  final List<String> collisions;
  final List<ClipboardDependencyModel> missingDependencies;
}

/// Response from `POST /api/v1/solutions/clipboard/paste` (#54).
class ClipboardPasteReportModel {

  const ClipboardPasteReportModel({
    required this.kind,
    required this.createdName, this.createdId = '',
    this.createdCount = 1,
    this.collisionResolved = '',
    this.missingDependencies = const [],
  });

  factory ClipboardPasteReportModel.fromJson(Map<String, dynamic> json) {
    final rawDeps = json['missing_dependencies'] as List<dynamic>? ?? const [];
    return ClipboardPasteReportModel(
      kind: json['kind'] as String? ?? '',
      createdId: json['created_id'] as String? ?? '',
      createdName: json['created_name'] as String? ?? '',
      createdCount: (json['created_count'] as num?)?.toInt() ?? 1,
      collisionResolved: json['collision_resolved'] as String? ?? '',
      missingDependencies: rawDeps
          .whereType<Map>()
          .map((e) => ClipboardDependencyModel.fromJson(Map<String, dynamic>.from(e)))
          .toList(),
    );
  }
  final String kind;
  final String createdId;
  final String createdName;
  final int createdCount;
  final String collisionResolved;
  final List<ClipboardDependencyModel> missingDependencies;
}

/// One item in a FileMaker conversion report (#26).
class MigrationReportItemModel {

  const MigrationReportItemModel({
    required this.category,
    required this.domain,
    required this.sourceName,
    required this.detail, this.targetName = '',
  });

  factory MigrationReportItemModel.fromJson(Map<String, dynamic> json) {
    return MigrationReportItemModel(
      category: json['category'] as String? ?? '',
      domain: json['domain'] as String? ?? '',
      sourceName: json['source_name'] as String? ?? '',
      targetName: json['target_name'] as String? ?? '',
      detail: json['detail'] as String? ?? '',
    );
  }
  final String category;
  final String domain;
  final String sourceName;
  final String targetName;
  final String detail;
}

/// Conversion report returned by FileMaker migration preflight and apply (#26).
class MigrationReportModel {

  const MigrationReportModel({
    required this.sourceFormat,
    required this.solutionName,
    this.triggersQuarantined = true,
    this.accountsDisabled = true,
    this.counts = const {},
    this.preserved = const [],
    this.translated = const [],
    this.unsupported = const [],
    this.rejected = const [],
    this.manualActionRequired = const [],
  });

  factory MigrationReportModel.fromJson(Map<String, dynamic> json) {
    final rawCounts = json['counts'];
    final countsMap = <String, int>{};
    if (rawCounts is Map) {
      for (final entry in rawCounts.entries) {
        if (entry.value is num) {
          countsMap[entry.key.toString()] = (entry.value as num).toInt();
        }
      }
    }
    return MigrationReportModel(
      sourceFormat: json['source_format'] as String? ?? 'filemaker_ddr_xml',
      solutionName: json['solution_name'] as String? ?? '',
      triggersQuarantined: json['triggers_quarantined'] as bool? ?? true,
      accountsDisabled: json['accounts_disabled'] as bool? ?? true,
      counts: countsMap,
      preserved: _parseList(json['preserved']),
      translated: _parseList(json['translated']),
      unsupported: _parseList(json['unsupported']),
      rejected: _parseList(json['rejected']),
      manualActionRequired: _parseList(json['manual_action_required']),
    );
  }
  final String sourceFormat;
  final String solutionName;
  final bool triggersQuarantined;
  final bool accountsDisabled;
  final Map<String, int> counts;
  final List<MigrationReportItemModel> preserved;
  final List<MigrationReportItemModel> translated;
  final List<MigrationReportItemModel> unsupported;
  final List<MigrationReportItemModel> rejected;
  final List<MigrationReportItemModel> manualActionRequired;

  static List<MigrationReportItemModel> _parseList(dynamic raw) {
    if (raw is! List) return const [];
    return raw
        .whereType<Map>()
        .map((e) => MigrationReportItemModel.fromJson(Map<String, dynamic>.from(e)))
        .toList();
  }
}

/// Response from `POST /api/v1/solutions/migrate/apply` (#26).
class MigrationApplyResultModel {

  const MigrationApplyResultModel({
    required this.status,
    required this.database,
    required this.recordsInserted,
    required this.report,
    this.importReport = const MigrationImportReportModel(),
  });

  factory MigrationApplyResultModel.fromJson(Map<String, dynamic> json) {
    final rawReport = json['report'];
    final rawImport = json['import_report'];
    return MigrationApplyResultModel(
      status: json['status'] as String? ?? 'migrated',
      database: json['database'] as String? ?? '',
      recordsInserted: (json['records_inserted'] as num?)?.toInt() ?? 0,
      report: MigrationReportModel.fromJson(
        rawReport is Map ? Map<String, dynamic>.from(rawReport) : const {},
      ),
      importReport: rawImport is Map
          ? MigrationImportReportModel.fromJson(Map<String, dynamic>.from(rawImport))
          : const MigrationImportReportModel(),
    );
  }
  final String status;
  final String database;
  final int recordsInserted;
  final MigrationReportModel report;

  /// What the import of the converted solution created (#198).
  final MigrationImportReportModel importReport;
}

/// The `import_report` of a migration: what writing the converted solution
/// into the database created, the accounts it left without a usable password
/// and what it restored that does not work yet (#198).
class MigrationImportReportModel {
  const MigrationImportReportModel({
    this.counts = const {},
    this.accountsPendingPassword = const [],
    this.warnings = const [],
  });

  factory MigrationImportReportModel.fromJson(Map<String, dynamic> json) {
    final counts = <String, int>{};
    for (final entry in json.entries) {
      final value = entry.value;
      if (value is num && (entry.key.endsWith('_created') || entry.key.endsWith('_updated'))) {
        counts[entry.key] = value.toInt();
      }
    }
    List<String> strings(dynamic raw) =>
        raw is List ? raw.whereType<String>().where((s) => s.trim().isNotEmpty).toList() : const [];
    return MigrationImportReportModel(
      counts: counts,
      accountsPendingPassword: strings(json['accounts_pending_password']),
      warnings: strings(json['warnings']),
    );
  }

  /// `tables_created`, `layouts_updated`... as the server names them.
  final Map<String, int> counts;

  /// The usernames created disabled, without a usable password.
  final List<String> accountsPendingPassword;

  /// Objects restored as saved that do not work yet.
  final List<String> warnings;
}

