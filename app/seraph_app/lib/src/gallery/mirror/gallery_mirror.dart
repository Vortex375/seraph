import 'dart:convert';
import 'dart:math';

import 'package:drift/drift.dart';
import 'package:flutter/foundation.dart' show listEquals;
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/local/local_media_item.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_delta_models.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';

/// The name of the (currently only) delta-feed source, used as the key into
/// [SyncCursors]. Kept as a named constant rather than a literal scattered
/// across the sync service and its tests, and because a second source
/// (unrelated to device items, which live in [GalleryItems] itself) is not
/// unthinkable.
const String gallerySyncSource = 'server';

/// [GalleryItems.origin] values. Plain strings on the row (see the column's
/// own doc for why), named here so the mirror and its tests never spell them
/// as bare literals.
const String _originCloud = 'cloud';
const String _originDevice = 'device';
const String _originBoth = 'both';

/// [GalleryItems.uploadState] values (ticket 20) - named here for the same
/// reason the origin values above are. See the column's own doc for what
/// each one means; [GalleryItemDisplay.isAwaitingVerification] in
/// `gallery_item_display.dart` and [GalleryUploadService.retryMismatchedUpload]
/// in `gallery_upload_service.dart` read these same raw strings back (raw
/// literals there too, matching how those files already read [origin]'s raw
/// values rather than importing private constants across files).
///
/// Two pairs, not two values: which pending state a row is in when the
/// upload succeeded is tracked separately from which pending state it moves
/// to on a contradicting feed length, because the two require different
/// recovery actions (ticket 20's rework) - a real PUT can safely have its
/// remote file deleted and retried, but the "assume it is ours" shortcut
/// must never delete a file this device did not write, only fall back to
/// disambiguation.
const String _uploadStateUploaded = 'uploaded';
const String _uploadStateAssumed = 'assumed';
const String _uploadStateMismatch = 'mismatch';
const String _uploadStateAssumedMismatch = 'assumedMismatch';

/// [GalleryItems.uploadFailureBucket] value (ticket 25) - named here for the
/// same reason the [uploadState] values above are. Only one value exists
/// today - see that column's own doc in `gallery_mirror_database.dart` for
/// why it is still plain text rather than a bool.
const String _uploadFailureBucketPermanent = 'permanent';

/// `baseDelay * 2^(attempts-1)`, capped at [maxDelay] - ticket 25's
/// exponential-backoff shape, shared by [GalleryMirror.
/// recordTransientUploadFailure] (the per-item schedule) and
/// [GallerySyncEngine]'s own global-backoff computation (`../sync/
/// gallery_sync_engine.dart`, the per-run schedule), so both are the same
/// formula with different constants rather than two independently-invented
/// ones.
int cappedExponentialBackoffMillis({
  required int attempts,
  required Duration baseDelay,
  required Duration maxDelay,
}) {
  if (attempts <= 0) {
    return 0;
  }
  // `attempts` is never large enough in practice to overflow a double via
  // 2^(attempts-1) before the min() below caps it - the same "guarded
  // against but never realistically hit" spirit as
  // [GalleryUploadService.maxDisambiguationAttempts].
  final raw = baseDelay.inMilliseconds * pow(2, attempts - 1);
  final capped = min(raw, maxDelay.inMilliseconds.toDouble());
  return capped.round();
}

/// Ticket 22: the fixed id of [SyncRunState]'s single row - see that table's
/// class doc for why there is only ever one.
const String syncRunStateId = 'default';

/// [SyncRunState.status] values - named here for the same reason [origin]'s
/// and [uploadState]'s values are (see those constants' own doc), and read
/// back by [GallerySyncEngine] (`../sync/gallery_sync_engine.dart`) and
/// [GalleryDataSyncController] (`../sync/gallery_data_sync_controller.dart`)
/// as raw strings, matching how those files already read [origin] and
/// [uploadState].
///
/// No `interrupted` value: a `running` row a process did not survive to
/// clear reads back as [syncStatusPaused] once
/// [GalleryDataSyncController]'s startup reconciliation corrects it (see
/// that method's doc) - `paused` is already exactly "not running, but
/// resumable", so a fifth status would only duplicate it.
const String syncStatusIdle = 'idle';
const String syncStatusRunning = 'running';
const String syncStatusPaused = 'paused';
const String syncStatusCompleted = 'completed';
const String syncStatusError = 'error';

/// Ticket 25: written instead of [syncStatusRunning]/[syncStatusCompleted]
/// when [GallerySyncEngine.run] declines to attempt anything at all because
/// [SyncRunState.globalBackoffUntil] has not passed yet - distinct from
/// [syncStatusPaused] (a user asked to stop) and [syncStatusError] (an
/// unrecoverable, one-off failure like "not signed in") because a backoff is
/// neither: nothing is wrong with the configuration, and no one asked for
/// this to stop - it is actively, automatically going to retry on its own,
/// which is what the Backup card (`gallery_source_folders_view.dart`) tells
/// the user rather than leaving them to guess from a generic "Paused".
const String syncStatusBackoff = 'backoff';

/// Ticket 23: the fixed id of [TokenRefreshLock]'s single row - see that
/// table's class doc for why there is only ever one.
const String tokenRefreshLockId = 'default';

/// Ticket 24: the fixed id of [SyncRunLock]'s single row - the same
/// single-well-known-row shape [tokenRefreshLockId] uses, for the same
/// reason: there is only ever one sync run worth serialising against.
const String syncRunLockId = 'default';

/// [SyncCursors.source] value for ticket 17's device-side incremental-scan
/// watermark - the highest MediaStore generation already applied. Reuses the
/// same tiny table the delta feed's [GalleryMirror.since]/[pendingCursor]
/// live in: both are exactly "how far has this device gotten through a
/// change feed", just two different feeds, so a second table would only
/// duplicate [SyncCursors]' shape for no reason.
const String localMediaSource = 'local-media';

/// [SyncCursors.source] value for ticket 30's full-scan cadence: epoch
/// milliseconds at which [GalleryMirror.recordFullScanAt] last recorded a
/// completed full Local Source scan. A third borrower of [SyncCursors]'
/// shape, for the same reason [localMediaSource] is - this is "how far has
/// this device gotten", just measured in wall-clock time rather than a feed
/// position, so a purpose-built table would only duplicate what this one
/// already provides.
const String localFullScanSource = 'local-full-scan';

/// [SyncCursors.source] value for ticket 30's sync throttle: epoch
/// milliseconds at which the last (non-throttled) [GalleryGridController.
/// syncNow] completed. Persisted rather than held in memory because the
/// throttle must survive [GalleryGridController] itself being torn down and
/// recreated - GetX's `fenix: true` rebuilds it on every navigation back to
/// the gallery (see the class doc on [GalleryGridController] for why that
/// registration exists) - and an in-memory-only throttle would reset itself
/// on exactly the navigation pattern it exists to guard against.
const String syncThrottleSource = 'sync-throttle';

/// D21/ticket 29's first-run default: a folder under `DCIM` is selected,
/// every other folder is not - applied only where [LocalFolderSelections] has
/// no explicit row for the folder (see [GalleryMirror.listLocalFolders]'s
/// doc for why that is what makes the seed apply once and never re-derive a
/// choice the user has already made).
bool _defaultFolderSelected(String folderPath) =>
    folderPath == 'DCIM' || folderPath.startsWith('DCIM/');

/// One configured Sync Pair (ticket 18), as the *Sync Pairs* section of the
/// Gallery folders screen shows it - what it maps to and how many photos it
/// currently covers (user story: "the pairs list shows what each pair maps
/// to and how many photos it covers").
///
/// Deliberately a different, richer shape than the database's own
/// `SyncPairRow` (see `@DataClassName` on `SyncPairs` in
/// `gallery_mirror_database.dart`): this is the seam's public model, the raw
/// row is a storage detail.
class SyncPair {
  const SyncPair({
    required this.id,
    required this.localFolderPath,
    required this.spaceProviderId,
    required this.path,
    required this.photoCount,
  });

  final int id;

  /// The device-side Local Source - on Android, MediaStore's `RELATIVE_PATH`
  /// for the folder (e.g. `DCIM/Camera/`), exactly [LocalFolder.path]'s
  /// format, so the same folder identifier means the same thing everywhere
  /// in the mirror.
  final String localFolderPath;

  /// The Seraph folder side, in Space terms - the same
  /// (spaceProviderId, path) pair `GallerySourceFolder` uses, since this
  /// folder IS one (ticket 18's rule: a Sync Pair's Seraph folder
  /// automatically becomes a Gallery Source Folder).
  final String spaceProviderId;
  final String path;

  /// How many gallery items - Device only or Synced alike - currently sit
  /// under [localFolderPath], regardless of whether creating this specific
  /// pair is what matched any of them.
  final int photoCount;

  /// The Seraph side, spelled the way the file browser spells it - space
  /// provider followed by the path inside it.
  String get seraphDisplayPath =>
      path == '/' ? '/$spaceProviderId' : '/$spaceProviderId$path';
}

/// Thrown by [GalleryMirror.createSyncPair] when [localFolderPath] overlaps
/// an existing Sync Pair's Local Source - equal to, a parent of, or a child
/// of it. Ticket 18's rule: **a Local Source may appear in at most one Sync
/// Pair**, because otherwise a photo would have two remote paths and two
/// verification states, and the remote path would stop being a pure function
/// (CONTEXT.md, D18 in `docs/gallery-mode-design-notes.md`). Overlap, not
/// just exact equality, is refused: a pair on `DCIM/` and a second on
/// `DCIM/Camera/` would let the same file be covered by both.
class SyncPairConflictException implements Exception {
  const SyncPairConflictException(
      this.localFolderPath, this.conflictingFolderPath);

  final String localFolderPath;
  final String conflictingFolderPath;

  @override
  String toString() =>
      '"$localFolderPath" is already covered by the Sync Pair for '
      '"$conflictingFolderPath" - a device folder can only be in one Sync '
      'Pair.';
}

/// One folder on the device, as ticket 29's *On this device* section shows
/// it.
class LocalFolder {
  const LocalFolder({
    required this.path,
    required this.photoCount,
    required this.selected,
  });

  /// The device's own folder identifier - on Android, MediaStore's
  /// `RELATIVE_PATH` (e.g. `DCIM/Camera/`), exactly what
  /// [GalleryItems.localRelativePath] stores.
  final String path;

  /// How many device photos currently sit in this folder, regardless of
  /// whether it is selected - user story 106, "choosing from evidence rather
  /// than from a folder name".
  final int photoCount;

  /// Whether this folder's photos currently feed the gallery - an explicit
  /// row in [LocalFolderSelections] if the user has ever toggled this
  /// folder, else [_defaultFolderSelected]. The exact predicate every read
  /// in this class applies, so this can never disagree with what the grid
  /// does with the folder's photos.
  final bool selected;
}

/// How a mirror query is restricted by Availability - the filter ticket 15
/// asks for ("filtered to items that are not backed up, and to Cloud only
/// items"), never affecting ordering, only membership.
enum GalleryAvailabilityFilter {
  /// No restriction - every item, any Availability.
  all,

  /// Device only: photos the device holds that Seraph does not (yet).
  /// "backed up" in the product's language always means Seraph independently
  /// vouching for a copy (D6/D19), which is [_originCloud] or [_originBoth]
  /// here - this filter is everything else.
  notBackedUp,

  /// Cloud only: photos Seraph holds that this device does not (any more, or
  /// never did).
  cloudOnly,
}

/// Which Place level a [GalleryPlaceFilter] (and a place suggestion) names.
enum GalleryPlaceLevel { country, admin1, locality }

/// The Place half of [GalleryFilter]: exactly one of country / region /
/// city, identified the way the mirror stores them - country and region by
/// code ([placeCountryCode], and [placeAdmin1Code] in the GeoNames
/// "CC.code" form), city by GeoNames id ([placeLocalityId]). The ids/codes
/// are exactly what the mirror's place columns hold, so the predicate is a
/// plain indexed equality - photos without a Place (null columns) never
/// match.
///
/// [label] is display-only - the filter chip's text - carried so the UI
/// does not have to re-derive a name it already showed as a suggestion.
class GalleryPlaceFilter {
  const GalleryPlaceFilter({
    required this.level,
    this.label = '',
    this.countryCode,
    this.admin1Code,
    this.localityId,
  });

  const GalleryPlaceFilter.country(String code, {String label = ''})
      : this(level: GalleryPlaceLevel.country, label: label, countryCode: code);

  const GalleryPlaceFilter.admin1(String code, {String label = ''})
      : this(level: GalleryPlaceLevel.admin1, label: label, admin1Code: code);

  const GalleryPlaceFilter.locality(int id, {String label = ''})
      : this(level: GalleryPlaceLevel.locality, label: label, localityId: id);

  final GalleryPlaceLevel level;

  /// Display-only name for the filter chip.
  final String label;
  final String? countryCode;
  final String? admin1Code;
  final int? localityId;

  @override
  bool operator ==(Object other) =>
      other is GalleryPlaceFilter &&
      other.level == level &&
      other.countryCode == countryCode &&
      other.admin1Code == admin1Code &&
      other.localityId == localityId;

  @override
  int get hashCode => Object.hash(level, countryCode, admin1Code, localityId);
}

/// The AI half of [GalleryFilter]: the free text, tag and people the server
/// answered together in ONE search call (it combines them), plus the Space
/// keys (providerId, path) of the hits in the server's score order.
class GalleryAiFilter {
  const GalleryAiFilter(
      {this.text,
      this.tag,
      this.persons = const [],
      this.query,
      this.label,
      this.keys = const [],
      this.byRelevance = false});

  final String? text;
  final String? tag;

  /// Every person the search requires - all of them must appear in a photo
  /// (FR-006, FR-017). One pill each, so removing one leaves the rest.
  final List<GalleryPerson> persons;

  /// The query exactly as the user typed it, kept so reopening the search
  /// field shows it again ready to edit (FR-014). Distinct from [text], which
  /// is only the visual description the parse left over.
  final String? query;

  /// What to call this result set when it has no text, tag or people of its
  /// own to show: "From chat" for a set the chat agent found.
  final String? label;

  final List<(String, String)> keys;

  /// The sort-order pill: with [text], order by [keys] (best match first)
  /// instead of Capture Date. Meaningless without text.
  final bool byRelevance;

  GalleryAiFilter withRelevance(bool value) => GalleryAiFilter(
      text: text,
      tag: tag,
      persons: persons,
      query: query,
      label: label,
      keys: keys,
      byRelevance: value);

  @override
  bool operator ==(Object other) =>
      other is GalleryAiFilter &&
      other.text == text &&
      other.tag == tag &&
      _sameIds(other.persons, persons) &&
      other.query == query &&
      other.label == label &&
      other.byRelevance == byRelevance &&
      listEquals(other.keys, keys);

  @override
  int get hashCode => Object.hashAll([
        text,
        tag,
        query,
        label,
        byRelevance,
        for (final p in persons) p.id,
        keys.length,
      ]);
}

/// Whether two people lists name the same people in the same order - by id,
/// since that is what identifies a Person everywhere else and what the search
/// sends. [GalleryPerson] has no value equality of its own.
bool _sameIds(List<GalleryPerson> a, List<GalleryPerson> b) =>
    a.length == b.length &&
    [for (final p in a) p.id].join('\u001f') ==
        [for (final p in b) p.id].join('\u001f');

/// What the server made of one typed query (`POST /api/v1/photos/query`, see
/// contracts/http.md), already in the app's own filter vocabulary.
///
/// It lives here rather than beside the other wire models in
/// `gallery_models.dart` because every field lands on [GalleryFilter]
/// unchanged - [place] is a [GalleryPlaceFilter] - and that file cannot see
/// this one.
class GalleryParsedQuery {
  const GalleryParsedQuery({
    this.text,
    this.tag,
    this.persons = const [],
    this.place,
    this.capturedFrom,
    this.capturedTo,
    this.unresolvedPeople = const [],
    this.unresolvedPlace,
    this.ambiguousPeople = const [],
  });

  /// The visual description only: people, places and dates are removed, so
  /// those words cannot distort the match (FR-004).
  final String? text;
  final String? tag;

  /// The named people, resolved against the user's own Persons.
  final List<GalleryPerson> persons;

  final GalleryPlaceFilter? place;

  /// Inclusive whole capture WALL days (ADR 0003), the same shape
  /// [GalleryFilter.capturedFrom]/`To` take.
  final DateTime? capturedFrom;
  final DateTime? capturedTo;

  /// What could not be resolved, by the name the user typed (FR-002, US4):
  /// people with no matching Person, and a place with no matching Place.
  /// Reported to the user, never dropped in silence.
  final List<String> unresolvedPeople;
  final String? unresolvedPlace;

  /// Typed names that matched more than one Person (FR-002), read from the
  /// answer's `ambiguous`: the user is warned which Persons a name matched,
  /// and removes the pills they did not mean. Every listed person is also
  /// in [persons]. An absent field and an empty list mean the same - older
  /// answers simply do not carry it (contracts/http.md).
  final List<GalleryAmbiguousName> ambiguousPeople;

  /// True when nothing usable came back - no text, people, Place or dates.
  /// That is the "search the whole query as plain text" case (FR-015); an
  /// answer that only reports unresolved names is equally empty, since there
  /// is still nothing to filter by and the user is told about them either way.
  bool get isEmpty =>
      text == null &&
      tag == null &&
      persons.isEmpty &&
      place == null &&
      capturedFrom == null &&
      capturedTo == null;

  factory GalleryParsedQuery.fromJson(Map<String, dynamic>? json) {
    final unresolved = json?['unresolved'];
    final rawPersons = json?['persons'];
    final rawAmbiguous = json?['ambiguous'];
    return GalleryParsedQuery(
      text: _jsonText(json?['text']),
      tag: _jsonText(json?['tag']),
      persons: rawPersons is List
          ? [
              for (final p in rawPersons.whereType<Map<String, dynamic>>())
                // A resolved person carries no photo count or cover: the
                // server sends {id, name} only.
                GalleryPerson(
                  id: p['id'] as String? ?? '',
                  name: p['name'] as String? ?? '',
                  photoCount: 0,
                ),
            ]
          : const [],
      place: json?['place'] is Map<String, dynamic>
          ? _jsonPlace(json?['place'] as Map<String, dynamic>)
          : null,
      capturedFrom: _jsonWallDay(json?['capturedFrom']),
      capturedTo: _jsonWallDay(json?['capturedTo']),
      unresolvedPeople: unresolved is Map
          ? [
              for (final name
                  in (unresolved['people'] as List?)?.whereType<String>() ??
                      const <String>[])
                name,
            ]
          : const [],
      unresolvedPlace: _jsonText(unresolved is Map ? unresolved['place'] : null),
      ambiguousPeople: rawAmbiguous is List
          ? [
              for (final entry
                  in rawAmbiguous.whereType<Map<String, dynamic>>())
                (
                  name: entry['name'] as String? ?? '',
                  persons: [
                    for (final p in (entry['persons'] as List?)
                            ?.whereType<Map<String, dynamic>>() ??
                        const <Map<String, dynamic>>[])
                      p['name'] as String? ?? '',
                  ],
                ),
            ]
          : const [],
    );
  }
}

/// One typed name that matched more than one Person (FR-002, US4): the name
/// as the user typed it, and the full names of the Persons it matched, in
/// the order the server listed them.
typedef GalleryAmbiguousName = ({String name, List<String> persons});

String? _jsonText(Object? value) =>
    value is String && value.isNotEmpty ? value : null;

/// A `YYYY-MM-DD` capture wall day, as whole UTC days - only the year, month
/// and day of it are ever read ([GalleryFilter]'s date range compares those).
DateTime? _jsonWallDay(Object? value) {
  final parsed = value is String ? DateTime.tryParse(value) : null;
  return parsed == null
      ? null
      : DateTime.utc(parsed.year, parsed.month, parsed.day);
}

/// The most specific level the answer actually carries, and no Place at all
/// when there is not even a country code. The country code is kept at every
/// level, as the contract promises, so a country filter over the answer is
/// possible without re-reading it.
GalleryPlaceFilter? _jsonPlace(Map<String, dynamic> json) {
  final country = json['countryCode'] as String?;
  if (country == null) {
    return null;
  }
  final admin1 = json['admin1Code'] as String?;
  final locality = json['localityId'];
  return GalleryPlaceFilter(
    level: switch (json['level']) {
      'locality' when locality is int => GalleryPlaceLevel.locality,
      'admin1' when admin1 != null => GalleryPlaceLevel.admin1,
      _ => GalleryPlaceLevel.country,
    },
    label: json['label'] as String? ?? '',
    countryCode: country,
    admin1Code: admin1,
    localityId: locality is int ? locality : null,
  );
}

/// `lhs IN (SELECT value FROM json_each(?))`: membership in a JSON array
/// bound as ONE parameter, so the size of the set never meets SQLite's
/// bound-variable limit (999 on old builds). json_each is built into every
/// SQLite since 3.38 (the sqlite3 package's native and wasm builds).
class _InJsonArray extends Expression<bool> {
  _InJsonArray(this.lhs, this.json);

  final Expression<String> lhs;
  final String json;

  @override
  Precedence get precedence => Precedence.comparisonEq;

  @override
  void writeInto(GenerationContext context) {
    lhs.writeInto(context);
    context.buffer.write(' IN (SELECT value FROM json_each(');
    Variable<String>(json).writeInto(context);
    context.buffer.write('))');
  }
}

/// `(SELECT key FROM json_each(?) WHERE value = provider_id || '\u001f' || path)`:
/// the position of a row's Space key in a JSON array bound as ONE parameter
/// (json_each's `key` is the array index) - its relevance rank. NULL when
/// absent. The columns are table-qualified: json_each has its own `path` and
/// `id` columns that would otherwise shadow ours.
class _SpaceKeyRank extends Expression<int> {
  _SpaceKeyRank(this.t, this.json);

  final $GalleryItemsTable t;
  final String json;

  @override
  Precedence get precedence => Precedence.primary;

  @override
  void writeInto(GenerationContext context) {
    final table = t.aliasedName;
    context.buffer.write('(SELECT key FROM json_each(');
    Variable<String>(json).writeInto(context);
    context.buffer.write(') WHERE value = $table.${t.providerId.name} || '
        "'\u001f'"
        ' || $table.${t.path.name})');
  }
}

/// The ONE filter value object the gallery's read path takes
/// (the gallery-metadata feature): Availability, an optional inclusive date
/// range in capture wall time, and an optional Place - combinable in any
/// mix, membership-only (ordering stays Capture Date unless [ranked]). Replaces the bare
/// [GalleryAvailabilityFilter] the read path took before.
class GalleryFilter {
  const GalleryFilter({
    this.availability = GalleryAvailabilityFilter.all,
    this.capturedFrom,
    this.capturedTo,
    this.place,
    this.ai,
  });

  const GalleryFilter.all() : this();

  final GalleryAvailabilityFilter availability;

  /// Inclusive whole days, in CAPTURE WALL TIME (ADR 0003): a photo taken
  /// at 23:30 in +02:00 belongs to the wall day it shows the user, not to
  /// whatever UTC instant that is.
  final DateTime? capturedFrom;
  final DateTime? capturedTo;

  final GalleryPlaceFilter? place;

  final GalleryAiFilter? ai;

  /// True while a free-text search is sorted by relevance
  /// ([GalleryAiFilter.byRelevance]): the grid is then ordered by the
  /// server's score ([GalleryAiFilter.keys]) instead of Capture Date, and
  /// has no month boundaries. Tag and people are plain membership.
  bool get ranked => ai?.text != null && ai!.byRelevance;

  /// True when anything at all is being filtered - what the UI uses to
  /// switch to the "no photos match this filter" empty state and to decide
  /// whether filter chips are shown.
  bool get isActive =>
      availability != GalleryAvailabilityFilter.all ||
      capturedFrom != null ||
      capturedTo != null ||
      place != null ||
      ai != null;

  GalleryFilter copyWith({
    GalleryAvailabilityFilter? availability,
    DateTime? capturedFrom,
    DateTime? capturedTo,
    GalleryPlaceFilter? place,
    GalleryAiFilter? ai,
    bool clearDateRange = false,
    bool clearPlace = false,
    bool clearAi = false,
  }) =>
      GalleryFilter(
        availability: availability ?? this.availability,
        capturedFrom:
            clearDateRange ? null : (capturedFrom ?? this.capturedFrom),
        capturedTo: clearDateRange ? null : (capturedTo ?? this.capturedTo),
        place: clearPlace ? null : (place ?? this.place),
        ai: clearAi ? null : (ai ?? this.ai),
      );

  /// How many of the filters are on (Availability, date range, Place, and
  /// the AI text, tag and each person) - the filter menu's badge.
  int get activeCount =>
      (availability != GalleryAvailabilityFilter.all ? 1 : 0) +
      (capturedFrom != null || capturedTo != null ? 1 : 0) +
      (place != null ? 1 : 0) +
      (ai?.text != null ? 1 : 0) +
      (ai?.tag != null ? 1 : 0) +
      (ai?.persons.length ?? 0);

  @override
  bool operator ==(Object other) =>
      other is GalleryFilter &&
      other.availability == availability &&
      other.capturedFrom == capturedFrom &&
      other.capturedTo == capturedTo &&
      other.place == place &&
      other.ai == ai;

  @override
  int get hashCode =>
      Object.hash(availability, capturedFrom, capturedTo, place, ai);
}

/// One place suggestion in the gallery's place search (ticket 06): a
/// country, region or city that occurs in the user's OWN photos, with its
/// photo count - drawn from the mirror under the same Local Folder
/// visibility the grid shows, never from a global gazetteer.
class GalleryPlaceSuggestion {
  const GalleryPlaceSuggestion({
    required this.level,
    required this.filter,
    required this.name,
    required this.parentLabel,
    required this.photoCount,
  });

  final GalleryPlaceLevel level;

  /// The filter picking this suggestion applies.
  final GalleryPlaceFilter filter;

  /// The place's own name ("Portugal", "Bavaria", "Lisbon").
  final String name;

  /// The parent place's name for regions and cities ("Germany", or
  /// "Portugal" for a city) - empty for countries.
  final String parentLabel;

  /// How many of the user's visible photos carry this Place.
  final int photoCount;
}

/// How many Gallery Items are backed up and how many are not - the single
/// number ticket 15 asks the gallery to show ("one number to trust rather
/// than a feeling", user story 17).
///
/// "Backed up" counts Synced and Cloud only alike: both mean Seraph currently
/// holds a copy. Only Device only items are not backed up. (Once Upload and
/// `verified` exist - phase 3 - this will need revisiting: a Synced item
/// today only means "the mirror matched a device photo to a cloud one by
/// content", not that this device uploaded and Seraph confirmed it. That
/// distinction is out of ticket 15's scope; tracked in the implementer
/// report.)
class GalleryAvailabilitySummary {
  const GalleryAvailabilitySummary({
    required this.deviceOnly,
    required this.synced,
    required this.cloudOnly,
  });

  final int deviceOnly;
  final int synced;
  final int cloudOnly;

  int get backedUp => synced + cloudOnly;
  int get notBackedUp => deviceOnly;
  int get total => deviceOnly + synced + cloudOnly;
}

/// One page of the mirror's Capture-Date-ordered query, together with the
/// total row count - what the (future) UI list, date scrubber and scrollbar
/// all need, and why the mirror is one indexed-queryable table rather than a
/// lazily merged pair of sources (see [GalleryMirrorDatabase] doc).
class GalleryMirrorPage {
  const GalleryMirrorPage({required this.items, required this.totalCount});

  final List<GalleryItem> items;
  final int totalCount;
}

/// The mirror seam: applies delta-feed pages to the local database and
/// answers the queries the (future) gallery UI needs, entirely from local
/// data - no network access happens in this class.
///
/// This is deliberately separate from [GallerySyncService] (which owns
/// talking to the HTTP API and the polling loop): this class is what ticket
/// 12's acceptance criteria mean by "driving the mirror and inspecting what
/// it returns" - applying feed pages and reading them back are both here,
/// independent of how the pages arrived over the wire.
class GalleryMirror {
  GalleryMirror(this._db, {int Function()? deviceUtcOffsetSeconds})
      : _deviceUtcOffsetSeconds = deviceUtcOffsetSeconds;

  /// The device's CURRENT UTC offset, in seconds - the COALESCE fallback
  /// for mirror rows whose [GalleryItems.capturedAtOffset] is null (see
  /// [GalleryFilter]'s date range). Injectable so tests can pin it instead
  /// of depending on the test machine's zone.
  final int Function()? _deviceUtcOffsetSeconds;

  int deviceOffsetSeconds() =>
      _deviceUtcOffsetSeconds?.call() ??
      DateTime.now().timeZoneOffset.inSeconds;

  final GalleryMirrorDatabase _db;

  /// The last sequence value fully applied for [source] - `0` if nothing has
  /// ever been synced. This is what a cold start (no row, defaults to 0)
  /// and a subsequent sync (resumes from here) both read.
  Future<int> since({String source = gallerySyncSource}) async {
    final row = await (_db.select(_db.syncCursors)
          ..where((t) => t.source.equals(source)))
        .getSingleOrNull();
    return row?.since ?? 0;
  }

  /// The in-progress page cursor for [source], or null if no poll is
  /// currently mid-page. Persisted so a sync interrupted mid-page can resume
  /// after an app restart instead of restarting its poll from [since].
  Future<String?> pendingCursor({String source = gallerySyncSource}) async {
    final row = await (_db.select(_db.syncCursors)
          ..where((t) => t.source.equals(source)))
        .getSingleOrNull();
    return row?.pendingCursor;
  }

  /// Applies one delta-feed page: upserts non-tombstone items keyed on
  /// (providerId, path), deletes tombstoned ones, and records sync progress
  /// for [source] - all in one transaction, so a crash or interruption
  /// during `applyPage` leaves either the old state or the fully-applied new
  /// state, never a partial write visible to a reader.
  ///
  /// `page.hasMore` decides what progress gets persisted:
  /// - While a poll is still mid-page (`page.hasMore` true), `page.nextCursor`
  ///   is stored as [SyncCursors.pendingCursor] without moving
  ///   [SyncCursors.since] - so if the app is killed right after, the next
  ///   start resumes this same poll's cursor rather than re-requesting from
  ///   the old `since` (which would re-walk pages already applied - harmless,
  ///   since upserts and deletes are idempotent, but wasted work) or, worse,
  ///   than jumping to a `since` that skips whatever was in flight.
  /// - Once the poll finishes (`page.hasMore` false), `page.nextSince`
  ///   becomes the new [SyncCursors.since], with [SyncCursors.pendingCursor]
  ///   cleared.
  ///
  /// **Dedup with device items runs from this side too** (ticket 15): a cloud
  /// item that does not yet have a row here is checked against Device only
  /// rows before it is inserted as a new one, so which side's event arrives
  /// first - the local scan or the delta feed - never decides whether the
  /// merged gallery ends up with one row for a photo or two. See
  /// [applyLocalScan] for the mirror-image case.
  ///
  /// **Ticket 18 changes what "checked against" means.** A Sync Pair makes
  /// the match deterministic: if [item]'s path falls under a pair's Seraph
  /// folder, the Device only row it would have come from is computable by
  /// path alone ([_localIdentityForRemotePath]), and a match there wins
  /// outright - Capture Date is not even consulted, so a disagreeing one
  /// (server-extracted EXIF vs. the device's own) never blocks the merge.
  /// Only when no pair produces a match does the ticket 15 heuristic run,
  /// and even then it skips any Device only row a *different* pair covers -
  /// once a pair covers a device item, the heuristic never gets a vote on it
  /// (see [_coveringSyncPair]'s callers).
  ///
  /// **Ticket 21: Rule 2 is checked against every Sync Pair a Local Source
  /// has EVER had, not only its current one** ([_allSyncPairs], not
  /// [_activeSyncPairs]) - the spec's "current target for writes, all
  /// targets for lookups" rule. A cloud item arriving at an OLD target - a
  /// folder that remains a Gallery Source Folder after a retarget, still
  /// reported by the delta feed - inverts correctly through the (removed)
  /// pair row that produced it, so the matching Device only row is still
  /// found by path alone rather than falling through to the ticket 15
  /// heuristic (or worse, never matching at all and reading as unprotected).
  Future<void> applyPage(
    GalleryDeltaResponse page, {
    String source = gallerySyncSource,
  }) async {
    await _db.transaction(() async {
      final syncPairs = await _allSyncPairs();

      for (final item in page.items) {
        final existing = await (_db.select(_db.galleryItems)
              ..where((t) =>
                  t.providerId.equals(item.providerId) &
                  t.path.equals(item.path)))
            .getSingleOrNull();

        if (item.tombstone) {
          if (existing == null) {
            continue;
          }
          if (existing.origin == _originBoth) {
            // The cloud copy is gone but the device copy is not - demote to
            // Device only rather than deleting the row. Deleting here would
            // make a photo that is still physically on the phone vanish from
            // the gallery, which breaks "a device photo keeps the same
            // position in the timeline whether it is Device only or Synced".
            await (_db.update(_db.galleryItems)
                  ..where((t) => t.id.equals(existing.id)))
                .write(const GalleryItemsCompanion(
              origin: Value(_originDevice),
              providerId: Value(null),
              path: Value(null),
              seq: Value(null),
            ));
          } else {
            await (_db.delete(_db.galleryItems)
                  ..where((t) => t.id.equals(existing.id)))
                .go();
          }
          continue;
        }

        if (existing != null) {
          // Already a row for this (providerId, path) - cloud-only or
          // already merged with a device row. Update the cloud-derived
          // columns in place; [origin] and any local* columns are left
          // untouched, so a Synced item stays Synced.
          await (_db.update(_db.galleryItems)
                ..where((t) => t.id.equals(existing.id)))
              .write(GalleryItemsCompanion(
            seq: Value(item.seq),
            capturedAt: Value(item.capturedAt),
            capturedAtSource: Value(item.capturedAtSource),
            capturedAtOffset: Value(item.capturedAtOffset),
            lat: Value(item.lat),
            lon: Value(item.lon),
            placeCountryCode: Value(_placeText(item.placeCountryCode)),
            placeCountry: Value(_placeText(item.placeCountry)),
            placeAdmin1Code: Value(_placeText(item.placeAdmin1Code)),
            placeAdmin1: Value(_placeText(item.placeAdmin1)),
            placeLocalityId: Value(_placeId(item.placeLocalityId)),
            placeLocality: Value(_placeText(item.placeLocality)),
            width: Value(item.width),
            height: Value(item.height),
            orientation: Value(item.orientation),
            size: Value(item.size),
            mime: Value(item.mime),
            unsupported: Value(item.unsupported),
            metadataPending: Value(item.metadataPending),
          ));
          continue;
        }

        // No row for this (providerId, path) yet.
        //
        // Ticket 20 verification: is there a Device only row with an upload
        // pending confirmation at EXACTLY this (providerId, path)? Checked
        // before Rule 2/3 below because it is the strongest possible signal
        // - the literal path [GalleryUploadService] recorded, not a path
        // Rule 2 would have to re-derive from the Sync Pair (which gets a
        // disambiguated upload's real path wrong - ticket 19's "record the
        // path actually used, not a recipe for deriving it").
        final pendingUpload = await (_db.select(_db.galleryItems)
              ..where((t) =>
                  t.origin.equals(_originDevice) &
                  t.uploadTargetProviderId.equals(item.providerId) &
                  t.uploadTargetPath.equals(item.path))
              ..limit(1))
            .getSingleOrNull();

        if (pendingUpload != null) {
          if (item.size == (pendingUpload.localSize ?? -1)) {
            // Verified: Seraph independently reports a file at the expected
            // path with the expected length (CONTEXT.md's **Verified**).
            // This is the ONLY place [origin] flips to `both` on the back of
            // an upload - never [recordUploaded] itself (ticket 20's "no
            // code path marks an item Verified on the basis of the upload
            // response alone").
            await (_db.update(_db.galleryItems)
                  ..where((t) => t.id.equals(pendingUpload.id)))
                .write(GalleryItemsCompanion(
              origin: const Value(_originBoth),
              providerId: Value(item.providerId),
              path: Value(item.path),
              seq: Value(item.seq),
              capturedAtSource: Value(item.capturedAtSource),
              capturedAtOffset: Value(item.capturedAtOffset),
              lat: Value(item.lat),
              lon: Value(item.lon),
              placeCountryCode: Value(_placeText(item.placeCountryCode)),
              placeCountry: Value(_placeText(item.placeCountry)),
              placeAdmin1Code: Value(_placeText(item.placeAdmin1Code)),
              placeAdmin1: Value(_placeText(item.placeAdmin1)),
              placeLocalityId: Value(_placeId(item.placeLocalityId)),
              placeLocality: Value(_placeText(item.placeLocality)),
              width: Value(item.width),
              height: Value(item.height),
              orientation: Value(item.orientation),
              size: Value(item.size),
              mime: Value(item.mime),
              unsupported: Value(item.unsupported),
              metadataPending: Value(item.metadataPending),
              uploadTargetProviderId: const Value(null),
              uploadTargetPath: const Value(null),
              uploadState: const Value(null),
              // capturedAt deliberately NOT rewritten - same rule as every
              // other merge in this class: the device row that already
              // existed keeps its timeline position. The capture-time
              // offset and the location columns ARE written: they come
              // from the cloud row's own extraction and the device never
              // had anything to contradict them with.
            ));
          } else {
            // Verification CONTRADICTS what this device expected. [origin]
            // stays `device` either way: still visibly not-backed-up, the
            // safe direction, until a retry succeeds. Which pending state
            // this row was in decides what "retry" is allowed to do
            // (ticket 20's rework - see the class-level doc on the
            // [_uploadStateUploaded]/[_uploadStateAssumed] constants):
            //
            // - `_uploadStateUploaded` (a real PUT): the remote file at
            //   this exact path IS this device's own upload, so it can
            //   safely be deleted and retried -
            //   [GalleryUploadService.retryMismatchedUpload] does that.
            // - `_uploadStateAssumed` (the ticket-19 "same size, assume it
            //   is ours" shortcut): this device never wrote that file, so a
            //   contradicting length only proves the ASSUMPTION was wrong,
            //   never permission to delete someone else's content -
            //   [GalleryUploadService.retryMismatchedUpload] falls back to
            //   disambiguation instead, leaving the file exactly as it was.
            final wasAssumed = pendingUpload.uploadState == _uploadStateAssumed;
            await (_db.update(_db.galleryItems)
                  ..where((t) => t.id.equals(pendingUpload.id)))
                .write(GalleryItemsCompanion(
              uploadState: Value(wasAssumed
                  ? _uploadStateAssumedMismatch
                  : _uploadStateMismatch),
            ));
          }
          continue;
        }

        // Rule 2 (ticket 18): a Sync Pair whose Seraph folder covers
        // [item.path] makes the matching Device only row computable by path
        // alone - try every pair whose provider matches, first match wins
        // (create-time overlap checking keeps this to at most one in
        // practice).
        GalleryItem? pairMatch;
        for (final pair in syncPairs) {
          if (pair.spaceProviderId != item.providerId) {
            continue;
          }
          final identity = _localIdentityForRemotePath(pair, item.path);
          if (identity == null) {
            continue;
          }
          pairMatch = await (_db.select(_db.galleryItems)
                ..where((t) =>
                    t.origin.equals(_originDevice) &
                    t.localRelativePath.equals(identity.$1) &
                    t.localDisplayName.equals(identity.$2) &
                    t.size.equals(item.size))
                ..limit(1))
              .getSingleOrNull();
          if (pairMatch != null) {
            break;
          }
        }

        if (pairMatch != null) {
          await (_db.update(_db.galleryItems)
                ..where((t) => t.id.equals(pairMatch!.id)))
              .write(GalleryItemsCompanion(
            origin: const Value(_originBoth),
            providerId: Value(item.providerId),
            path: Value(item.path),
            seq: Value(item.seq),
            capturedAtSource: Value(item.capturedAtSource),
            capturedAtOffset: Value(item.capturedAtOffset),
            lat: Value(item.lat),
            lon: Value(item.lon),
            placeCountryCode: Value(_placeText(item.placeCountryCode)),
            placeCountry: Value(_placeText(item.placeCountry)),
            placeAdmin1Code: Value(_placeText(item.placeAdmin1Code)),
            placeAdmin1: Value(_placeText(item.placeAdmin1)),
            placeLocalityId: Value(_placeId(item.placeLocalityId)),
            placeLocality: Value(_placeText(item.placeLocality)),
            width: Value(item.width),
            height: Value(item.height),
            orientation: Value(item.orientation),
            size: Value(item.size),
            mime: Value(item.mime),
            unsupported: Value(item.unsupported),
            metadataPending: Value(item.metadataPending),
            // capturedAt deliberately NOT rewritten - the path+size match is
            // deterministic regardless of whether the two sides agree on
            // Capture Date (ticket 18's disagreeing-date criterion), and the
            // row must not move either way.
          ));
          continue;
        }

        // Rule 3: the ticket 15 heuristic, but only among Device only rows
        // no Sync Pair covers - a covered row already had its one chance at
        // rule 2 above and must not be handed a second, looser one.
        final heuristicCandidates = await (_db.select(_db.galleryItems)
              ..where((t) =>
                  t.origin.equals(_originDevice) &
                  t.size.equals(item.size) &
                  t.capturedAt.equals(item.capturedAt)))
            .get();
        GalleryItem? deviceMatch;
        for (final candidate in heuristicCandidates) {
          if (_coveringSyncPair(syncPairs, candidate.localRelativePath ?? '') ==
              null) {
            deviceMatch = candidate;
            break;
          }
        }

        if (deviceMatch != null) {
          await (_db.update(_db.galleryItems)
                ..where((t) => t.id.equals(deviceMatch!.id)))
              .write(GalleryItemsCompanion(
            origin: const Value(_originBoth),
            providerId: Value(item.providerId),
            path: Value(item.path),
            seq: Value(item.seq),
            capturedAtSource: Value(item.capturedAtSource),
            capturedAtOffset: Value(item.capturedAtOffset),
            lat: Value(item.lat),
            lon: Value(item.lon),
            placeCountryCode: Value(_placeText(item.placeCountryCode)),
            placeCountry: Value(_placeText(item.placeCountry)),
            placeAdmin1Code: Value(_placeText(item.placeAdmin1Code)),
            placeAdmin1: Value(_placeText(item.placeAdmin1)),
            placeLocalityId: Value(_placeId(item.placeLocalityId)),
            placeLocality: Value(_placeText(item.placeLocality)),
            width: Value(item.width),
            height: Value(item.height),
            orientation: Value(item.orientation),
            size: Value(item.size),
            mime: Value(item.mime),
            unsupported: Value(item.unsupported),
            metadataPending: Value(item.metadataPending),
            // capturedAt deliberately NOT rewritten: it already equals
            // item.capturedAt (that is what made this row match), and never
            // touching it here is what keeps a merged item at the same
            // timeline position it already held.
          ));
          continue;
        }

        await _db.into(_db.galleryItems).insert(
              GalleryItemsCompanion.insert(
                origin: const Value(_originCloud),
                providerId: Value(item.providerId),
                path: Value(item.path),
                seq: Value(item.seq),
                capturedAt: item.capturedAt,
                capturedAtSource: Value(item.capturedAtSource),
                capturedAtOffset: Value(item.capturedAtOffset),
                lat: Value(item.lat),
                lon: Value(item.lon),
                placeCountryCode: Value(_placeText(item.placeCountryCode)),
                placeCountry: Value(_placeText(item.placeCountry)),
                placeAdmin1Code: Value(_placeText(item.placeAdmin1Code)),
                placeAdmin1: Value(_placeText(item.placeAdmin1)),
                placeLocalityId: Value(_placeId(item.placeLocalityId)),
                placeLocality: Value(_placeText(item.placeLocality)),
                width: Value(item.width),
                height: Value(item.height),
                orientation: Value(item.orientation),
                size: Value(item.size),
                mime: Value(item.mime),
                unsupported: Value(item.unsupported),
                metadataPending: Value(item.metadataPending),
              ),
            );
      }

      final cursorRow = SyncCursorsCompanion(
        source: Value(source),
        since:
            Value(page.hasMore ? await since(source: source) : page.nextSince),
        pendingCursor: Value(page.hasMore ? page.nextCursor : null),
      );
      await _db.into(_db.syncCursors).insertOnConflictUpdate(cursorRow);
    });
  }

  /// Applies one full Local Source scan (ticket 15's correctness anchor) to
  /// the mirror: every currently-visible device photo is upserted by local
  /// identity, and any row previously backed by the device but absent from
  /// [items] is treated as removed from the device.
  ///
  /// **Matching, in order (ticket 18 inserted the new rule 2; the others are
  /// ticket 15's, renumbered):**
  /// 1. A row already carrying this exact local identity - `(relativePath,
  ///    displayName, size, dateTaken)` - is left alone. This is what makes a
  ///    changed (non-durable) media-store id a no-op: identity, not id,
  ///    decides "have we seen this file before".
  /// 2. Otherwise, if a Sync Pair covers [item]'s folder - **ticket 21:
  ///    checked against every target that Local Source has EVER had, not
  ///    only its current one** - each candidate target's expected remote
  ///    path is a pure function of `(pair, relative path)`, and a Cloud only
  ///    row at that exact path, matching size, is merged onto
  ///    deterministically. This is the item's ONLY remaining chance to
  ///    match: rule 3 below never runs for a covered item, matched or not
  ///    (see [_upsertLocalItem]'s doc). Consulting historical targets too is
  ///    what makes "already backed up" survive a retarget: a device photo
  ///    already sitting at the OLD target must still be recognised as
  ///    already-backed-up rather than merely as one no active pair happens
  ///    to explain (which would both duplicate it and, worse, tell the user
  ///    their library is unprotected when it is not).
  /// 3. Otherwise (no pair covers this item), a Cloud only row matching by
  ///    `(size, capturedAt)` is plausibly the same photo arriving from the
  ///    other side - e.g. a photo already in Seraph (copied over SMB,
  ///    uploaded from the web UI, from another phone) that also happens to
  ///    sit on this device, with no Sync Pair covering it. Merging onto that
  ///    row is what makes "a photo present both on the device and in Seraph
  ///    appears exactly once" true even for photos no Sync Pair will ever
  ///    cover. `(size, capturedAt)` rather than a content hash: D19/the
  ///    spec's "no content hashing anywhere" rule applies here too, and this
  ///    ticket has even less to go on than the upload path's path+size
  ///    reconcile, since an uncovered device item's path is never a Seraph
  ///    path. The false-negative failure mode (two distinct photos of
  ///    identical size taken in the same second) produces a harmless
  ///    duplicate row, not a wrong merge. This is explicitly best-effort -
  ///    see [_upsertLocalItem]'s doc for why rule 2 always outranks it.
  /// 4. Otherwise, a new Device only row.
  ///
  /// A row already known to have a device copy ([_originDevice] or
  /// [_originBoth]) whose identity does not appear in this scan has lost its
  /// device copy since the last scan: a [_originDevice] row is deleted
  /// outright, a [_originBoth] row is demoted to [_originCloud] (Cloud only)
  /// rather than deleted - the cloud copy still exists, and the row stays at
  /// its Capture Date position rather than disappearing and (if the same
  /// photo reappears later) reappearing as a new row elsewhere in scroll
  /// order.
  ///
  /// [nowMillis], if given, is the timestamp a NEW device row's
  /// [GalleryItems.localFirstSeenAt] (ticket 25's priority-class boundary)
  /// is written with, instead of [DateTime.now]'s real value - a test's way
  /// of controlling exactly when a device row was "observed" without racing
  /// real wall-clock resolution between two scans it wants classified into
  /// different priority classes.
  Future<void> applyLocalScan(List<LocalMediaItem> items,
      {int? nowMillis}) async {
    await _db.transaction(() async {
      final syncPairs = await _allSyncPairs();
      final seenIdentities = <String>{};

      for (final item in items) {
        seenIdentities.add(_localIdentityKey(
          relativePath: item.relativePath,
          displayName: item.displayName,
          size: item.size,
          dateTakenMillis: item.dateTakenMillis,
        ));
        await _upsertLocalItem(item, syncPairs, nowMillis: nowMillis);
      }

      final previouslyOnDevice = await (_db.select(_db.galleryItems)
            ..where((t) =>
                t.origin.equals(_originDevice) | t.origin.equals(_originBoth)))
          .get();

      for (final row in previouslyOnDevice) {
        final key = _localIdentityKey(
          relativePath: row.localRelativePath ?? '',
          displayName: row.localDisplayName ?? '',
          size: row.localSize ?? -1,
          dateTakenMillis: row.localDateTaken ?? -1,
        );
        if (seenIdentities.contains(key)) {
          continue;
        }

        if (row.origin == _originDevice) {
          await (_db.delete(_db.galleryItems)
                ..where((t) => t.id.equals(row.id)))
              .go();
        } else {
          await (_db.update(_db.galleryItems)
                ..where((t) => t.id.equals(row.id)))
              .write(const GalleryItemsCompanion(
            origin: Value(_originCloud),
            localRelativePath: Value(null),
            localDisplayName: Value(null),
            localSize: Value(null),
            localDateTaken: Value(null),
          ));
        }
      }
    });
  }

  /// Applies one incremental scan (ticket 17's fast path) to the mirror:
  /// upserts [items] by local identity using exactly [applyLocalScan]'s
  /// matching rules, then persists [generation] as the new watermark.
  ///
  /// **Unlike [applyLocalScan], this never removes or demotes a row.** An
  /// incremental scan only knows what changed since the watermark - it has
  /// no view of the rest of the library, so a row it does not mention says
  /// nothing about whether that photo still exists. Treating "absent from
  /// this batch" as "deleted" would be exactly the mistake the ticket's
  /// governing rule forbids: [applyLocalScan] (the correctness anchor) is
  /// the only place a device photo is ever removed from the mirror.
  ///
  /// [nowMillis]: see [applyLocalScan]'s doc on the same parameter.
  Future<void> applyLocalDelta(
    List<LocalMediaItem> items, {
    required int generation,
    int? nowMillis,
  }) async {
    await _db.transaction(() async {
      final syncPairs = await _allSyncPairs();
      for (final item in items) {
        await _upsertLocalItem(item, syncPairs, nowMillis: nowMillis);
      }
      await _writeLocalGeneration(generation);
    });
  }

  /// The device-side incremental-scan watermark (ticket 17): the highest
  /// MediaStore generation already applied via [applyLocalDelta], or `0` if
  /// no scan has ever primed it - the same "0 means from the beginning"
  /// convention [since] uses for the delta feed. Persisted in [SyncCursors],
  /// so it survives an app restart exactly as the delta feed's cursor does.
  Future<int> localGeneration() => since(source: localMediaSource);

  /// Sets the incremental-scan watermark directly, without applying any
  /// items - used once, right after [applyLocalScan], to prime it at "now"
  /// (see [LocalSource.currentGeneration]'s doc for why) rather than leaving
  /// it at whatever it was before the full scan ran.
  Future<void> primeLocalGeneration(int generation) async {
    await _writeLocalGeneration(generation);
  }

  Future<void> _writeLocalGeneration(int generation) =>
      _writeCursorSince(localMediaSource, generation);

  /// Epoch milliseconds at which a full Local Source scan last completed, or
  /// `0` if one never has - ticket 30's "nothing has ever scanned" and "the
  /// last full scan is older than the backstop interval" checks both read
  /// this, since `0` means the same "from the beginning" thing here that it
  /// does for [since] and [localGeneration].
  Future<int> lastFullScanAt() => since(source: localFullScanSource);

  /// Records [epochMillis] as the moment a full Local Source scan last
  /// completed. Called only after a full scan itself succeeds - a failed
  /// scan must not push this watermark forward, or a device stuck failing
  /// every scan would never be retried once the backstop interval alone
  /// gated it.
  Future<void> recordFullScanAt(int epochMillis) =>
      _writeCursorSince(localFullScanSource, epochMillis);

  /// Epoch milliseconds at which the last (non-throttled) sync completed,
  /// or `0` if none ever has - what the sync throttle's window is measured
  /// from.
  Future<int> lastSyncedAt() => since(source: syncThrottleSource);

  /// Records [epochMillis] as the moment the last (non-throttled) sync
  /// completed - called once, at the end of a sync that actually ran, never
  /// for one the throttle itself skipped (skipping is the whole point:
  /// recording a throttled call's time would push every subsequent call's
  /// throttle window forward for nothing).
  Future<void> recordSyncedAt(int epochMillis) =>
      _writeCursorSince(syncThrottleSource, epochMillis);

  Future<void> _writeCursorSince(String source, int value) async {
    await _db.into(_db.syncCursors).insertOnConflictUpdate(
          SyncCursorsCompanion(
            source: Value(source),
            since: Value(value),
          ),
        );
  }

  /// The matching rules shared by [applyLocalScan] and [applyLocalDelta]:
  /// a row already carrying [item]'s exact local identity is left alone.
  /// Otherwise, ticket 18's rule order decides what happens next:
  ///
  /// - If a Sync Pair in [syncPairs] covers [item]'s folder
  ///   ([_allCoveringSyncPairs]), each covering pair's expected remote path
  ///   is computed ([_expectedRemotePath]) in turn - current target first,
  ///   see that method's doc - and a Cloud only row there, matching size, is
  ///   merged onto as soon as one is found. **Ticket 21: every target the
  ///   folder has EVER had is tried, not only the current one** - a photo
  ///   already sitting at an old, historical target (from before a
  ///   retarget) still merges deterministically instead of silently
  ///   becoming a second, unmatched Device only row. **Whether or not any
  ///   target matches, this is the item's only chance** - a covered item
  ///   never falls through to the heuristic below, so two burst-shot device
  ///   photos of identical size and Capture Date, both covered by the same
  ///   pair, stay two Device only rows rather than colliding onto one (the
  ///   failure the heuristic was always liable to and ticket 18 exists to
  ///   fix for covered items).
  /// - Otherwise (no pair, current or historical, covers [item]), a Cloud
  ///   only row matching by `(size, capturedAt)` is plausibly the same photo
  ///   arriving from the other side - ticket 15's original best-effort
  ///   heuristic, explicitly named as such and never treated as
  ///   authoritative; merged onto if found.
  /// - Otherwise, a new Device only row.
  ///
  /// Never deletes or demotes anything - that determination needs the whole
  /// scan's result set, which only [applyLocalScan] has.
  Future<void> _upsertLocalItem(
    LocalMediaItem item,
    List<SyncPairRow> syncPairs, {
    int? nowMillis,
  }) async {
    final existingByIdentity = await (_db.select(_db.galleryItems)
          ..where((t) =>
              t.localRelativePath.equals(item.relativePath) &
              t.localDisplayName.equals(item.displayName) &
              t.localSize.equals(item.size) &
              t.localDateTaken.equals(item.dateTakenMillis))
          ..limit(1))
        .getSingleOrNull();
    if (existingByIdentity != null) {
      return;
    }

    final capturedAt = _capturedAtSeconds(item);
    final capturedAtSource = item.dateTakenMillis > 0 ? 'exif' : 'modTime';

    // Ticket 27: an erased photo whose device copy is visible again stays on
    // the device only - never merged onto a cloud row, never queued.
    final tombstone = await (_db.select(_db.eraseTombstones)
          ..where((t) =>
              t.relativePath.equals(item.relativePath) &
              t.displayName.equals(item.displayName) &
              t.size.equals(item.size) &
              t.dateTaken.equals(item.dateTakenMillis)))
        .getSingleOrNull();
    if (tombstone != null) {
      await _db.into(_db.galleryItems).insert(
            GalleryItemsCompanion.insert(
              origin: const Value(_originDevice),
              localRelativePath: Value(item.relativePath),
              localDisplayName: Value(item.displayName),
              localSize: Value(item.size),
              localDateTaken: Value(item.dateTakenMillis),
              capturedAt: capturedAt,
              capturedAtSource: Value(capturedAtSource),
              size: Value(item.size),
              erased: const Value(true),
              localFirstSeenAt:
                  Value(nowMillis ?? DateTime.now().millisecondsSinceEpoch),
            ),
          );
      return;
    }

    final coveringPairs = _allCoveringSyncPairs(syncPairs, item.relativePath);

    if (coveringPairs.isNotEmpty) {
      for (final pair in coveringPairs) {
        final expected =
            _expectedRemotePath(pair, item.relativePath, item.displayName);
        final pairMatch = await (_db.select(_db.galleryItems)
              ..where((t) =>
                  t.origin.equals(_originCloud) &
                  t.providerId.equals(expected.$1) &
                  t.path.equals(expected.$2) &
                  t.size.equals(item.size))
              ..limit(1))
            .getSingleOrNull();

        if (pairMatch != null) {
          await (_db.update(_db.galleryItems)
                ..where((t) => t.id.equals(pairMatch.id)))
              .write(GalleryItemsCompanion(
            origin: const Value(_originBoth),
            localRelativePath: Value(item.relativePath),
            localDisplayName: Value(item.displayName),
            localSize: Value(item.size),
            localDateTaken: Value(item.dateTakenMillis),
            // capturedAt deliberately NOT rewritten - the match is on path
            // plus size alone, so a disagreeing Capture Date (ticket 18's
            // criterion) never blocks it, and the row must not move either
            // way.
          ));
          return;
        }
      }

      // Covered (currently or historically) but nothing uploaded to any of
      // those targets yet - a new Device only row. The heuristic below is
      // never reached: once a pair covers an item, it is the only vote
      // (ticket 18, extended by ticket 21 to every target it has ever had).
      await _db.into(_db.galleryItems).insert(
            GalleryItemsCompanion.insert(
              origin: const Value(_originDevice),
              localRelativePath: Value(item.relativePath),
              localDisplayName: Value(item.displayName),
              localSize: Value(item.size),
              localDateTaken: Value(item.dateTakenMillis),
              capturedAt: capturedAt,
              capturedAtSource: Value(capturedAtSource),
              size: Value(item.size),
              localFirstSeenAt:
                  Value(nowMillis ?? DateTime.now().millisecondsSinceEpoch),
            ),
          );
      return;
    }

    // No Sync Pair covers this item - ticket 15's original heuristic,
    // unchanged, and still explicitly best-effort: two distinct photos of
    // identical size taken in the same second can still collide here. That
    // is accepted for items nothing will ever compute a deterministic path
    // for.
    final cloudMatch = await (_db.select(_db.galleryItems)
          ..where((t) =>
              t.origin.equals(_originCloud) &
              t.size.equals(item.size) &
              t.capturedAt.equals(capturedAt))
          ..limit(1))
        .getSingleOrNull();

    if (cloudMatch != null) {
      await (_db.update(_db.galleryItems)
            ..where((t) => t.id.equals(cloudMatch.id)))
          .write(GalleryItemsCompanion(
        origin: const Value(_originBoth),
        localRelativePath: Value(item.relativePath),
        localDisplayName: Value(item.displayName),
        localSize: Value(item.size),
        localDateTaken: Value(item.dateTakenMillis),
        // capturedAt deliberately NOT rewritten - see applyPage's mirror
        // case for why: the row must not move.
      ));
      return;
    }

    await _db.into(_db.galleryItems).insert(
          GalleryItemsCompanion.insert(
            origin: const Value(_originDevice),
            localRelativePath: Value(item.relativePath),
            localDisplayName: Value(item.displayName),
            localSize: Value(item.size),
            localDateTaken: Value(item.dateTakenMillis),
            capturedAt: capturedAt,
            capturedAtSource: Value(capturedAtSource),
            size: Value(item.size),
            localFirstSeenAt:
                Value(nowMillis ?? DateTime.now().millisecondsSinceEpoch),
          ),
        );
  }

  static String _localIdentityKey({
    required String relativePath,
    required String displayName,
    required int size,
    required int dateTakenMillis,
  }) =>
      '$relativePath\x00$displayName\x00$size\x00$dateTakenMillis';

  /// Capture Date in epoch SECONDS, matching the unit [GalleryItems.capturedAt]
  /// stores throughout: `dateTaken` when the platform has one, else
  /// `dateModified` - the device-side mirror of the server's EXIF-then-
  /// modification-time fallback chain.
  static int _capturedAtSeconds(LocalMediaItem item) {
    final millis = item.dateTakenMillis > 0
        ? item.dateTakenMillis
        : item.dateModifiedMillis;
    return millis ~/ 1000;
  }

  // --- Ticket 18: Sync Pairs ---

  /// Every currently ACTIVE Sync Pair ([SyncPairRow.removedAt] null),
  /// unordered - the spec's "current target for writes" half. What decides
  /// where a NEW upload goes ([expectedUploadTarget]), what [createSyncPair]
  /// checks its overlap rule against, and what [listSyncPairs] shows. A
  /// removed pair is never a candidate for any of these three, even though
  /// its row is kept around (see [SyncPairs]' class doc) for
  /// [_allSyncPairs]' sake.
  Future<List<SyncPairRow>> _activeSyncPairs() =>
      (_db.select(_db.syncPairs)..where((t) => t.removedAt.isNull())).get();

  /// Every Sync Pair a Local Source has EVER had - active and removed alike
  /// - the spec's "all targets for lookups" half (ticket 21). What
  /// [_upsertLocalItem] and [applyPage] both check a device or cloud item
  /// against before falling back to the ticket 15 heuristic: a photo already
  /// sitting at an old, historical target must still be recognised as
  /// already-backed-up, not just at whichever target happens to be active
  /// right now. Fetched once per [applyLocalScan]/[applyLocalDelta]/
  /// [applyPage] transaction rather than once per item, since the count is
  /// small (a handful of pairs, plus however many times each has been
  /// retargeted - nowhere near per-photo scale) and re-reading it per item
  /// would only add one more query to every single photo for no benefit.
  Future<List<SyncPairRow>> _allSyncPairs() => _db.select(_db.syncPairs).get();

  /// The first Sync Pair in [pairs] covering [relativePath], or null if none
  /// does - first match wins, though create-time overlap checking
  /// ([createSyncPair], scoped to active pairs) is what actually keeps this
  /// to at most one match when [pairs] is [_activeSyncPairs]. Coverage is a
  /// plain string-prefix test: both a Local Folder's path and a
  /// [LocalMediaItem.relativePath] are always trailing-slash-terminated (the
  /// MediaStore `RELATIVE_PATH` convention this whole seam relies on), so
  /// `DCIM/Camera/` can never falsely prefix-match `DCIM/Camera2/`.
  SyncPairRow? _coveringSyncPair(
    List<SyncPairRow> pairs,
    String relativePath,
  ) {
    for (final pair in pairs) {
      if (relativePath == pair.localFolderPath ||
          relativePath.startsWith(pair.localFolderPath)) {
        return pair;
      }
    }
    return null;
  }

  /// Every Sync Pair in [pairs] covering [relativePath] - the ticket 21
  /// counterpart of [_coveringSyncPair] for lookups over [_allSyncPairs]:
  /// a retargeted Local Source can have more than one pair (one active, any
  /// number removed) whose [SyncPairRow.localFolderPath] covers the same
  /// [relativePath], each with a different target to check. Ordered most
  /// recently created first, so the active pair - normally the most recent,
  /// since retargeting is delete-then-create - is tried before older,
  /// historical ones; this is only a tie-break for the vanishingly unlikely
  /// case where more than one target happens to hold a same-size file at the
  /// exact expected path, not a correctness requirement.
  List<SyncPairRow> _allCoveringSyncPairs(
    List<SyncPairRow> pairs,
    String relativePath,
  ) {
    final matches = pairs
        .where((pair) =>
            relativePath == pair.localFolderPath ||
            relativePath.startsWith(pair.localFolderPath))
        .toList()
      ..sort((a, b) => b.createdAt.compareTo(a.createdAt));
    return matches;
  }

  /// The remote (providerId, path) a device item at [relativePath]/
  /// [displayName] maps to under [pair] - the pure function ticket 18 (and
  /// later ticket 19's actual upload) both rely on: `relativePath` with the
  /// pair's local folder prefix stripped, appended to the pair's Seraph
  /// folder. E.g. `DCIM/Camera/2026/` + `IMG_0001.jpg` under a pair
  /// `DCIM/Camera/ -> /Photos/Phone` yields `/Photos/Phone/2026/IMG_0001.jpg`
  /// - exactly the ticket's own worked example. [pair] may be active or
  /// removed - the function only reads its `(localFolderPath,
  /// spaceProviderId, path)`, so it computes an old, historical target's
  /// expected path exactly as readily as the current one's.
  (String providerId, String path) _expectedRemotePath(
    SyncPairRow pair,
    String relativePath,
    String displayName,
  ) {
    final withinSource = relativePath.startsWith(pair.localFolderPath)
        ? relativePath.substring(pair.localFolderPath.length)
        : '';
    return (
      pair.spaceProviderId,
      _joinSeraphPath(pair.path, '$withinSource$displayName')
    );
  }

  /// The inverse of [_expectedRemotePath]: given a cloud item's [remotePath],
  /// the `(relativePath, displayName)` a device row would need to carry for
  /// [pair] to have produced it - or null if [remotePath] does not fall
  /// under [pair]'s Seraph folder at all. What [applyPage] uses to look up
  /// the matching Device only row directly by its local identity, without
  /// scanning every device row covered by every pair.
  (String relativePath, String displayName)? _localIdentityForRemotePath(
    SyncPairRow pair,
    String remotePath,
  ) {
    final base = pair.path == '/' ? '' : pair.path;
    final prefix = '$base/';
    if (!remotePath.startsWith(prefix)) {
      return null;
    }
    final withinSource = remotePath.substring(prefix.length);
    if (withinSource.isEmpty) {
      return null;
    }
    final slash = withinSource.lastIndexOf('/');
    final displayName =
        slash < 0 ? withinSource : withinSource.substring(slash + 1);
    if (displayName.isEmpty) {
      return null;
    }
    final subDir = slash < 0 ? '' : withinSource.substring(0, slash + 1);
    return ('${pair.localFolderPath}$subDir', displayName);
  }

  /// Joins a Seraph folder [folderPath] (Space terms, e.g. `/Photos/Phone`,
  /// or `/` for the space root) with a [relative] path beneath it, the same
  /// convention [GallerySourceFolder.displayPath] uses for the root case.
  String _joinSeraphPath(String folderPath, String relative) {
    final base = folderPath == '/' ? '' : folderPath;
    return '$base/$relative';
  }

  /// Creates a new Sync Pair mapping [localFolderPath] (a Local Source
  /// identifier - on Android, a folder's MediaStore `RELATIVE_PATH`) to the
  /// Seraph folder ([spaceProviderId], [path]).
  ///
  /// Throws [SyncPairConflictException] if [localFolderPath] overlaps an
  /// existing ACTIVE pair's Local Source (ticket 18's "at most one Sync Pair
  /// per Local Source" rule, scoped by ticket 21 to active pairs only -
  /// [_activeSyncPairs] - so retargeting, a remove immediately followed by a
  /// create for the same folder, is never blocked by the just-removed row it
  /// intentionally leaves behind) - checked and inserted inside the same
  /// transaction, so two concurrent creates can never both pass the check.
  ///
  /// **Does not add the Seraph folder to the user's Gallery Source
  /// Folders.** That is a server-side call (`GalleryService.
  /// addSourceFolder`) this class - which does no network access, see the
  /// class doc - cannot make itself. The caller (the Gallery folders screen)
  /// is responsible for both calls; ticket 18's acceptance criterion is that
  /// the two together leave both true, not that this method alone does.
  ///
  /// **Merges existing counterparts immediately.** Any Device only row
  /// already under [localFolderPath] whose expected remote path (computed
  /// against the pair just created) matches an existing Cloud only row by
  /// path and size is merged onto one Synced row right here - so a Seraph
  /// folder that already held this device's photos, from another client or
  /// a previous install, shows them correctly merged the moment the pair is
  /// configured, without waiting for the next scan or delta poll, and
  /// without any upload happening.
  Future<SyncPair> createSyncPair({
    required String localFolderPath,
    required String spaceProviderId,
    required String path,
  }) async {
    return _db.transaction(() async {
      final existing = await _activeSyncPairs();
      for (final pair in existing) {
        if (localFolderPath == pair.localFolderPath ||
            localFolderPath.startsWith(pair.localFolderPath) ||
            pair.localFolderPath.startsWith(localFolderPath)) {
          throw SyncPairConflictException(
              localFolderPath, pair.localFolderPath);
        }
      }

      final id = await _db.into(_db.syncPairs).insert(
            SyncPairsCompanion.insert(
              localFolderPath: localFolderPath,
              spaceProviderId: spaceProviderId,
              path: path,
              createdAt: Value(DateTime.now().millisecondsSinceEpoch),
            ),
          );
      final row = await (_db.select(_db.syncPairs)
            ..where((t) => t.id.equals(id)))
          .getSingle();

      await _mergeExistingCounterparts(row);

      final photoCount = await _countCoveredByLocalFolder(localFolderPath);
      return SyncPair(
        id: row.id,
        localFolderPath: row.localFolderPath,
        spaceProviderId: row.spaceProviderId,
        path: row.path,
        photoCount: photoCount,
      );
    });
  }

  /// Every currently ACTIVE Sync Pair, oldest first, with each one's current
  /// [SyncPair.photoCount] - what the *Sync Pairs* section of the Gallery
  /// folders screen lists. A removed pair (ticket 21: [removeSyncPair] keeps
  /// its row rather than deleting it) never appears here - it is kept purely
  /// as a historical target for dedup/reconcile, not as something the user
  /// still configures.
  Future<List<SyncPair>> listSyncPairs() async {
    final rows = await (_db.select(_db.syncPairs)
          ..where((t) => t.removedAt.isNull())
          ..orderBy([(t) => OrderingTerm(expression: t.createdAt)]))
        .get();
    final pairs = <SyncPair>[];
    for (final row in rows) {
      final photoCount = await _countCoveredByLocalFolder(row.localFolderPath);
      pairs.add(SyncPair(
        id: row.id,
        localFolderPath: row.localFolderPath,
        spaceProviderId: row.spaceProviderId,
        path: row.path,
        photoCount: photoCount,
      ));
    }
    return pairs;
  }

  /// Retires the Sync Pair with [id]. Ticket 18's lifecycle rule (D18 in
  /// `docs/gallery-mode-design-notes.md`): this stops FUTURE dedup
  /// consideration for NEW uploads through [SyncPairRow.localFolderPath] -
  /// it never touches a [GalleryItems] row itself. Every row already merged
  /// via this pair (Synced, `origin == 'both'`) stays exactly as it is.
  ///
  /// **Ticket 21: the row is kept, marked [SyncPairRow.removedAt], never
  /// deleted.** [_activeSyncPairs] (what [expectedUploadTarget] and
  /// [createSyncPair]'s overlap check read) stops finding it immediately -
  /// no new upload targets this Local Source, and the same local folder can
  /// be given a new active pair right away (retargeting). But [_allSyncPairs]
  /// (what [_upsertLocalItem]/[applyPage]'s dedup and reconcile lookups
  /// read) keeps finding it forever, as one more historical target - a photo
  /// this pair already put in Seraph keeps reading as already-backed-up,
  /// retarget or no retarget, reinstall or no reinstall, and a device item
  /// this pair covered still gets its one deterministic path+size chance
  /// against that historical target before anything falls back to the
  /// ticket 15 (size, capturedAt) heuristic. No row is duplicated or dropped
  /// by the removal itself.
  /// **Never removes the Gallery Source Folder** this pair created - that is
  /// separate, server-side configuration the caller does not touch just
  /// because the pair is gone (D18: "the cloud folder remains a Gallery
  /// Source Folder").
  Future<void> removeSyncPair(int id) async {
    await (_db.update(_db.syncPairs)..where((t) => t.id.equals(id))).write(
      SyncPairsCompanion(
        removedAt: Value(DateTime.now().millisecondsSinceEpoch),
      ),
    );
  }

  // --- Ticket 19: upload ---

  /// The remote (providerId, path) [GalleryUploadService](gallery_upload_service.dart)
  /// would upload [item] to - the exact same pure function
  /// ([_coveringSyncPair] + [_expectedRemotePath]) [applyLocalScan] already
  /// uses to dedup a device item against an existing cloud row, reused here
  /// rather than re-derived, so "the path a photo dedups onto" and "the path
  /// it uploads to" can never disagree.
  ///
  /// Null when [item] carries no local identity (a Cloud only row - nothing
  /// to upload) or no Sync Pair covers its folder. The latter is not an
  /// error: this ticket is the manual, one-photo tracer bullet through the
  /// upload path, not the decision of which items are eligible for it -
  /// deciding whether an uncovered item should ever be offered upload UI at
  /// all is ticket 22's (the engine's) job, not this method's.
  Future<(String providerId, String path)?> expectedUploadTarget(
    GalleryItem item,
  ) async {
    final relativePath = item.localRelativePath;
    final displayName = item.localDisplayName;
    if (relativePath == null || displayName == null) {
      return null;
    }
    final pairs = await _activeSyncPairs();
    final pair = _coveringSyncPair(pairs, relativePath);
    if (pair == null) {
      return null;
    }
    return _expectedRemotePath(pair, relativePath, displayName);
  }

  /// Records that [item]'s upload PUT to ([providerId], [path]) succeeded
  /// ([viaPut] true), or that the target path turned out to already hold
  /// this device's own content (ticket 19's "size matches - assume it is
  /// ours, do not upload" rule - [viaPut] false) - either way, an upload
  /// attempt this device made, now awaiting independent confirmation from
  /// the delta feed (ticket 20).
  ///
  /// **[viaPut] decides what a later contradicting feed length is allowed to
  /// do** (ticket 20's rework): [applyPage] only ever deletes a remote file
  /// this device actually PUT ([viaPut] true); for the "assume it is ours"
  /// shortcut ([viaPut] false), a contradicting length proves the assumption
  /// wrong, not that the file is safe to delete - see
  /// [GalleryUploadService.retryMismatchedUpload].
  ///
  /// **Deliberately does NOT mark the row Synced.** [origin] stays `device`
  /// - the item keeps showing as not backed up, "in progress" rather than
  /// done, until [applyPage] sees this exact (providerId, path) come back
  /// through the feed with a matching length. This is ticket 20's central
  /// rule: "no code path marks an item Verified on the basis of the upload
  /// response alone." What this method DOES do is **is** the "record the
  /// remote path the photo actually went to" criterion from ticket 19:
  /// [path] is whatever path the caller actually used - the original target
  /// or a disambiguated one - stored in [GalleryItems.uploadTargetPath] so
  /// [applyPage] can recognise the feed reporting exactly this file, not a
  /// path re-derived from the Sync Pair (which would get a disambiguated
  /// upload wrong).
  ///
  /// The write is conditioned on [item]'s id AND its local identity still
  /// matching exactly what it was when the caller started - not on the id
  /// alone - so a device row deleted or changed by a full scan that raced
  /// this upload (ticket 19's "deleted or modified on the device mid-upload
  /// is not marked synced" criterion) leaves this a no-op: the identity in
  /// the WHERE clause no longer matches the (deleted, or now-different) row,
  /// zero rows are affected, and the return value tells the caller so.
  /// Returns whether the row was actually updated.
  Future<bool> recordUploaded(
    GalleryItem item,
    String providerId,
    String path, {
    required bool viaPut,
  }) async {
    final rows = await (_db.update(_db.galleryItems)
          ..where((t) =>
              t.id.equals(item.id) &
              t.origin.equals(_originDevice) &
              t.localRelativePath.equals(item.localRelativePath ?? '') &
              t.localDisplayName.equals(item.localDisplayName ?? '') &
              t.localSize.equals(item.localSize ?? -1)))
        .write(GalleryItemsCompanion(
      uploadTargetProviderId: Value(providerId),
      uploadTargetPath: Value(path),
      uploadState: Value(viaPut ? _uploadStateUploaded : _uploadStateAssumed),
    ));
    return rows > 0;
  }

  /// Every Device only row whose most recent upload's verification came back
  /// CONTRADICTING it - a length mismatch [applyPage] recorded as either
  /// [_uploadStateMismatch] (a real PUT) or [_uploadStateAssumedMismatch]
  /// (the ticket-19 "assume it is ours" shortcut) - for
  /// [GalleryUploadService.retryMismatchedUpload] to work through. This
  /// class makes no network calls itself (see the class doc), so it only
  /// surfaces which rows need that done and which of the two flavours each
  /// one is; it never attempts the deletion or the retry.
  ///
  /// **Filtered to rows still covered by an ACTIVE Sync Pair** (ticket 25's
  /// second rework) - the same [_activeSyncPairs] "current target for
  /// writes" rule [itemsPendingUpload]/[expectedUploadTarget] already apply.
  /// This IS a write path (the retry re-derives a target and re-PUTs), so
  /// ticket 21's rule ("current target for writes, all historical targets
  /// for lookups") means active coverage, not [_allSyncPairs], is correct
  /// here - unlike, say, [applyPage]'s verification lookup. Without this, a
  /// row parked here awaiting retry whose Sync Pair was then removed through
  /// the ordinary UI ([removeSyncPair]) would be re-selected forever:
  /// [GalleryUploadService.retryMismatchedUpload]/[upload] would call
  /// [expectedUploadTarget], which correctly returns null for an uncovered
  /// row, giving [GalleryUploadResult.noSyncPair] - a result nothing ever
  /// wrote [uploadState] for, so the row stayed stuck in this query on every
  /// subsequent run.
  Future<List<GalleryItem>> itemsNeedingUploadRetry() async {
    final pairs = await _activeSyncPairs();
    if (pairs.isEmpty) {
      return const [];
    }
    final rows = await (_db.select(_db.galleryItems)
          ..where((t) =>
              t.origin.equals(_originDevice) &
              t.erased.equals(false) &
              (t.uploadState.equals(_uploadStateMismatch) |
                  t.uploadState.equals(_uploadStateAssumedMismatch))))
        .get();
    return [
      for (final row in rows)
        if (_coveringSyncPair(pairs, row.localRelativePath ?? '') != null) row,
    ];
  }

  // --- Ticket 22: headless sync engine ---

  /// Every Device only row [GallerySyncEngine] (`../sync/gallery_sync_engine.dart`)
  /// should attempt to upload right now: no verification already pending
  /// ([uploadState] null - a row [itemsNeedingUploadRetry] would return, or
  /// one already awaiting the delta feed's confirmation, is never a second
  /// upload candidate), and covered by an ACTIVE Sync Pair - the same
  /// [_activeSyncPairs] "current target for writes" rule
  /// [expectedUploadTarget] itself applies, reused here rather than
  /// re-derived so "what the engine will attempt" and "what a single upload
  /// call would actually do" can never disagree. A row covered only by a
  /// removed, historical pair is correctly excluded: [expectedUploadTarget]
  /// would return null for it too (nothing NEW should ever be written to a
  /// retired target), so queuing it here would only produce a queue entry
  /// [GalleryUploadService.upload] immediately reports [GalleryUploadResult.
  /// noSyncPair] for.
  ///
  /// **Ticket 25's two priority classes**, newest first within each: every
  /// row whose [GalleryItems.localFirstSeenAt] is more recent than
  /// [_priorityBaselineMillis] (the spec's "observed after setup, or after
  /// the last completed pass") sorts entirely ahead of every row that is
  /// not, so a photo taken during a large backlog run - or discovered by the
  /// next incremental scan - is never stuck behind thousands of older ones.
  /// Excludes a row currently in the failure list ([uploadFailureBucket] set
  /// - "stop retrying" means exactly that: never silently re-offered) and a
  /// row still inside its own per-item backoff window ([uploadNextRetryAt]
  /// in the future relative to [nowMillis]).
  ///
  /// Filtered in Dart against a fetched row set, the same style
  /// [_countCoveredByLocalFolder]/[_unselectedFolders] already use for a
  /// small, bounded set of Sync Pairs against a larger row set - a purpose-
  /// built SQL `OR` of per-pair prefix conditions would only duplicate what
  /// [_coveringSyncPair] already expresses correctly in Dart. This is a
  /// queue REBUILD, not a per-item probe (D12/the spec's "the queue is
  /// derived state... rebuildable at any time"), so it is expected to run
  /// once per engine run, not once per photo.
  ///
  /// **Why the priority split needs no separate sort pass:** the underlying
  /// SQL query already orders by [GalleryItem.capturedAt] descending, and
  /// class membership here is a threshold on a DIFFERENT, monotonic-in-scan-
  /// order column ([localFirstSeenAt] against a fixed baseline) - so
  /// partitioning that single descending stream into "fresh" and "backlog"
  /// while preserving each sub-list's relative order, then concatenating
  /// fresh-then-backlog, is exactly "newest first within each class" with no
  /// extra ordering logic needed.
  Future<List<GalleryItem>> itemsPendingUpload({
    int? limit,
    int? nowMillis,
  }) async {
    final pairs = await _activeSyncPairs();
    if (pairs.isEmpty) {
      return const [];
    }
    final now = nowMillis ?? DateTime.now().millisecondsSinceEpoch;
    final baseline = await _priorityBaselineMillis();

    final rows = await (_db.select(_db.galleryItems)
          ..where((t) =>
              t.origin.equals(_originDevice) &
              t.erased.equals(false) &
              t.uploadState.isNull() &
              t.uploadFailureBucket.isNull() &
              (t.uploadNextRetryAt.isNull() |
                  t.uploadNextRetryAt.isSmallerOrEqualValue(now)))
          ..orderBy([
            (t) =>
                OrderingTerm(expression: t.capturedAt, mode: OrderingMode.desc)
          ]))
        .get();

    final fresh = <GalleryItem>[];
    final backlog = <GalleryItem>[];
    for (final row in rows) {
      if (_coveringSyncPair(pairs, row.localRelativePath ?? '') == null) {
        continue;
      }
      final seenAt = row.localFirstSeenAt;
      (seenAt != null && seenAt > baseline ? fresh : backlog).add(row);
    }

    final ordered = [...fresh, ...backlog];
    if (limit != null && ordered.length > limit) {
      return ordered.sublist(0, limit);
    }
    return ordered;
  }

  /// The moving boundary [itemsPendingUpload] classifies
  /// [GalleryItems.localFirstSeenAt] against: [SyncRunState.lastSuccessAt]
  /// once at least one pass has ever completed - "after the last completed
  /// pass" advances the boundary forward every time a run finishes, so
  /// whatever backlog remains from an interrupted or still-in-progress
  /// catch-up stays behind anything discovered since. Before any pass has
  /// EVER completed, there is no historical backlog to preempt yet - the
  /// entire pending set (including a first-ever 9,000-photo scan) is, by
  /// definition, everything "observed since setup", so `0` (before every
  /// real [localFirstSeenAt] value) puts it all in one undifferentiated
  /// class rather than arbitrarily splitting a backlog that has never been
  /// touched.
  Future<int> _priorityBaselineMillis() async {
    final state = await syncRunState();
    return state.lastSuccessAt ?? 0;
  }

  /// Ticket 25's visible failure list: every Device only row
  /// [GallerySyncEngine] gave up retrying after a PERMANENT failure -
  /// [GalleryItems.uploadFailureBucket] set - newest [GalleryItem.
  /// capturedAt] first, the same ordering convention every other list in
  /// this seam uses. Never silently dropped (this IS the list that makes it
  /// visible) and never retried automatically ([itemsPendingUpload] excludes
  /// these rows outright) - only [retryFailedUpload] moves a row out of it.
  Future<List<GalleryItem>> failedUploadItems() => (_db.select(_db.galleryItems)
        ..where((t) =>
            t.origin.equals(_originDevice) &
            t.uploadFailureBucket.equals(_uploadFailureBucketPermanent))
        ..orderBy([
          (t) => OrderingTerm(expression: t.capturedAt, mode: OrderingMode.desc)
        ]))
      .get();

  /// The user's retry action on one [failedUploadItems] entry - clears
  /// [GalleryItems.uploadFailureBucket]/[uploadFailureReason] and resets the
  /// per-item backoff bookkeeping, so [itemId] is a completely ordinary
  /// [itemsPendingUpload] candidate again on the very next engine run. This
  /// IS the whole retry - "fixing the underlying cause requires no
  /// reconfiguration" (the ticket's own criterion) because nothing here
  /// touches a Sync Pair, a setting, or anything other than this one row's
  /// own bookkeeping.
  Future<void> retryFailedUpload(int itemId) async {
    await (_db.update(_db.galleryItems)
          ..where((t) =>
              t.id.equals(itemId) &
              t.uploadFailureBucket.equals(_uploadFailureBucketPermanent)))
        .write(const GalleryItemsCompanion(
      uploadFailureBucket: Value(null),
      uploadFailureReason: Value(null),
      uploadAttempts: Value(0),
      uploadNextRetryAt: Value(null),
    ));
  }

  /// The bulk form of [retryFailedUpload]: clears the failure bucket and
  /// per-item backoff bookkeeping on EVERY permanently-failed Device row at
  /// once, so each becomes an ordinary [itemsPendingUpload] candidate again
  /// on the very next engine run. Used by the user-initiated backup button
  /// (`GalleryDataSyncController.startBackup`) - a user pressing "backup"
  /// expects the engine to try everything that has not yet reached Seraph,
  /// including items a prior run gave up on, not only files never attempted.
  /// Permanently-failed rows are otherwise excluded from [itemsPendingUpload]
  /// outright, so without this the button would silently skip them.
  ///
  /// No identity guard (unlike [recordUploadFailure]) because nothing is
  /// being recorded against a snapshot - this only clears bookkeeping on rows
  /// that are already parked, and a row a racing scan has since replaced will
  /// simply not match the `uploadFailureBucket == permanent` clause.
  Future<void> retryAllFailedUploads() async {
    await (_db.update(_db.galleryItems)
          ..where((t) =>
              t.origin.equals(_originDevice) &
              t.uploadFailureBucket.equals(_uploadFailureBucketPermanent)))
        .write(const GalleryItemsCompanion(
      uploadFailureBucket: Value(null),
      uploadFailureReason: Value(null),
      uploadAttempts: Value(0),
      uploadNextRetryAt: Value(null),
    ));
  }

  /// Parks [item] in the visible failure list after a PERMANENT failure -
  /// [GallerySyncEngine] calls this instead of leaving the row to be
  /// silently re-offered forever. Conditioned on [item]'s id AND local
  /// identity still matching, the same guard [recordUploaded] uses, so a row
  /// deleted or changed by a racing scan is left alone rather than recording
  /// a failure for content that no longer exists as this engine last saw it.
  Future<void> recordUploadFailure(GalleryItem item, String reason) async {
    await (_db.update(_db.galleryItems)
          ..where((t) =>
              t.id.equals(item.id) &
              t.origin.equals(_originDevice) &
              t.localRelativePath.equals(item.localRelativePath ?? '') &
              t.localDisplayName.equals(item.localDisplayName ?? '') &
              t.localSize.equals(item.localSize ?? -1)))
        .write(GalleryItemsCompanion(
      uploadFailureBucket: const Value(_uploadFailureBucketPermanent),
      uploadFailureReason: Value(reason),
      uploadAttempts: const Value(0),
      uploadNextRetryAt: const Value(null),
    ));
  }

  /// Records one TRANSIENT failure against [item] - increments
  /// [GalleryItems.uploadAttempts] and sets [uploadNextRetryAt] to an
  /// exponentially growing delay from [nowMillis], capped at
  /// [maxPerItemBackoff] - the spec's "transient failures retry with
  /// increasing per-item delays". Same identity-matching guard as
  /// [recordUploadFailure]/[recordUploaded]. Returns the resulting attempt
  /// count, so a caller (currently only [GallerySyncEngine]'s own tests) can
  /// assert on the schedule without re-deriving it.
  Future<int> recordTransientUploadFailure(
    GalleryItem item, {
    required int nowMillis,
    Duration baseDelay = const Duration(seconds: 30),
    Duration maxDelay = const Duration(hours: 1),
  }) async {
    final attempts = (item.uploadAttempts) + 1;
    final delayMillis = cappedExponentialBackoffMillis(
      attempts: attempts,
      baseDelay: baseDelay,
      maxDelay: maxDelay,
    );
    await (_db.update(_db.galleryItems)
          ..where((t) =>
              t.id.equals(item.id) &
              t.origin.equals(_originDevice) &
              t.localRelativePath.equals(item.localRelativePath ?? '') &
              t.localDisplayName.equals(item.localDisplayName ?? '') &
              t.localSize.equals(item.localSize ?? -1)))
        .write(GalleryItemsCompanion(
      uploadAttempts: Value(attempts),
      uploadNextRetryAt: Value(nowMillis + delayMillis),
    ));
    return attempts;
  }

  /// The single [SyncRunState] row - [GallerySyncEngine]'s only channel to
  /// the UI (see that table's class doc). An idle, all-zero snapshot when no
  /// run has ever happened, so a fresh install and "nothing to report" read
  /// identically rather than the caller having to null-check.
  Future<SyncRunStateData> syncRunState() async {
    final row = await (_db.select(_db.syncRunState)
          ..where((t) => t.id.equals(syncRunStateId)))
        .getSingleOrNull();
    return row ??
        const SyncRunStateData(
          id: syncRunStateId,
          status: syncStatusIdle,
          totalItems: 0,
          completedItems: 0,
          failedItems: 0,
          totalBytes: 0,
          completedBytes: 0,
          lastError: null,
          updatedAt: 0,
          lastSuccessAt: null,
          globalBackoffUntil: null,
          globalBackoffStreak: 0,
        );
  }

  /// Overwrites the single [SyncRunState] row - a snapshot, not a log, per
  /// that table's own doc. Called by [GallerySyncEngine] after every item it
  /// processes (so a kill mid-run leaves the last-known-good progress behind,
  /// never a half-written one - the write itself is a single-row upsert,
  /// atomic by construction) and by [GalleryDataSyncController]'s startup
  /// reconciliation to correct a `running` row the process that wrote it did
  /// not survive to clear.
  ///
  /// [globalBackoffUntilMillis]/[globalBackoffStreak] (ticket 25): when both
  /// are omitted, the previous row's values carry forward untouched - the
  /// same convention [lastSuccessAt] uses below, so a write that has nothing
  /// to do with the global backoff (the UI's stale-`running`-row
  /// reconciliation, in particular) never accidentally clears one in
  /// progress. [clearGlobalBackoff] is the explicit opposite: set true once
  /// a run recovers, to reset both back to "no backoff in effect" - `null`
  /// cannot itself mean that here, since [GallerySyncEngine] also needs to
  /// EXPLICITLY set [globalBackoffUntilMillis] to a real value while leaving
  /// [globalBackoffStreak] to whatever it was, so a bare "pass null to
  /// clear" convention would be ambiguous between the two.
  Future<void> writeSyncRunState({
    required String status,
    required int totalItems,
    required int completedItems,
    required int failedItems,
    required int totalBytes,
    required int completedBytes,
    String? lastError,
    required int updatedAtMillis,
    int? globalBackoffUntilMillis,
    int? globalBackoffStreak,
    bool clearGlobalBackoff = false,
  }) async {
    // Ticket 24: [SyncRunState.lastSuccessAt] only ever moves forward, and
    // only on a write that itself reaches [syncStatusCompleted] - never
    // cleared by a `running`/`paused`/`error` write in between, which is
    // what makes it a record of "the last time backup finished", not "the
    // last time backup was attempted". Read-modify-write rather than a SQL
    // `COALESCE` against the previous row: this table has at most one row
    // ([syncRunStateId]), so the extra read is one indexed lookup, not a
    // scan.
    final previous = await syncRunState();
    final lastSuccessAt = status == syncStatusCompleted
        ? updatedAtMillis
        : previous.lastSuccessAt;
    final resolvedBackoffUntil = clearGlobalBackoff
        ? null
        : (globalBackoffUntilMillis ?? previous.globalBackoffUntil);
    final resolvedBackoffStreak = clearGlobalBackoff
        ? 0
        : (globalBackoffStreak ?? previous.globalBackoffStreak);
    await _db.into(_db.syncRunState).insertOnConflictUpdate(
          SyncRunStateCompanion(
            id: const Value(syncRunStateId),
            status: Value(status),
            totalItems: Value(totalItems),
            completedItems: Value(completedItems),
            failedItems: Value(failedItems),
            totalBytes: Value(totalBytes),
            completedBytes: Value(completedBytes),
            lastError: Value(lastError),
            updatedAt: Value(updatedAtMillis),
            lastSuccessAt: Value(lastSuccessAt),
            globalBackoffUntil: Value(resolvedBackoffUntil),
            globalBackoffStreak: Value(resolvedBackoffStreak),
          ),
        );
  }

  /// Ticket 23: attempts to acquire the cross-isolate token-refresh lock via
  /// a single atomic UPSERT - see [TokenRefreshLock]'s class doc for why a
  /// lease, not an explicit release, is what actually bounds how long a lock
  /// can be held. The UPSERT's own `WHERE` clause (`expires_at <= ?`) is what
  /// makes "check whether the current holder's lease has expired, then take
  /// the lock if it is free or expired" atomic against a concurrent acquire
  /// from the OTHER isolate's own connection to the same file: SQLite
  /// executes the conflict check and the conditional update as one
  /// indivisible statement, so there is no read-then-write window a second
  /// connection's own UPSERT could land inside and win a lock this call
  /// already believes it holds.
  ///
  /// Returns whether THIS call is the one that (now) holds the lock -
  /// `false` means another isolate's unexpired lease is still standing, and
  /// the caller must not run its own refresh (see `refreshTokenWithLock` in
  /// `../sync/token_refresh_coordination.dart`, the only intended caller of
  /// this method and [releaseTokenRefreshLock] together).
  Future<bool> tryAcquireTokenRefreshLock({
    required String holder,
    required int nowMillis,
    required int leaseMillis,
  }) async {
    final changed = await _db.customUpdate(
      'INSERT INTO token_refresh_lock (id, holder, acquired_at, expires_at) '
      'VALUES (?1, ?2, ?3, ?4) '
      'ON CONFLICT(id) DO UPDATE SET '
      'holder = excluded.holder, '
      'acquired_at = excluded.acquired_at, '
      'expires_at = excluded.expires_at '
      'WHERE token_refresh_lock.expires_at <= ?3',
      variables: [
        Variable<String>(tokenRefreshLockId),
        Variable<String>(holder),
        Variable<int>(nowMillis),
        Variable<int>(nowMillis + leaseMillis),
      ],
      updates: {_db.tokenRefreshLock},
    );
    return changed > 0;
  }

  /// Releases the lock THIS [holder] currently holds - a no-op, not an
  /// error, if [holder] is not (or is no longer) the row's holder, which is
  /// exactly what happens when this isolate's own lease already expired and
  /// the other isolate reclaimed the lock before this call ran: releasing
  /// here must never touch a lock this isolate no longer owns. Called from a
  /// `finally` around every refresh an isolate performs while holding the
  /// lock, success or failure alike, so a failed refresh frees the lock
  /// immediately rather than leaving the next attempt to wait out the whole
  /// lease (this ticket's own "a refresh that fails releases the lock, and
  /// the next attempt is not blocked forever" criterion).
  Future<void> releaseTokenRefreshLock({required String holder}) async {
    await (_db.delete(_db.tokenRefreshLock)
          ..where(
              (t) => t.id.equals(tokenRefreshLockId) & t.holder.equals(holder)))
        .go();
  }

  /// Whether the lock is currently held by an unexpired lease - what a
  /// caller that lost [tryAcquireTokenRefreshLock]'s race polls while
  /// waiting for the winner to finish (see `refreshTokenWithLock` in
  /// `../sync/token_refresh_coordination.dart`). `false` covers both "no one
  /// has ever taken the lock" and "the holder's lease has lapsed" - the two
  /// read identically here, matching [tryAcquireTokenRefreshLock]'s own
  /// treatment of an expired row as free.
  Future<bool> tokenRefreshLockHeld({required int nowMillis}) async {
    final row = await (_db.select(_db.tokenRefreshLock)
          ..where((t) => t.id.equals(tokenRefreshLockId)))
        .getSingleOrNull();
    return row != null && row.expiresAt > nowMillis;
  }

  // --- Ticket 24: sync-run mutual exclusion ---

  /// Attempts to acquire (or, if [holder] already holds it, renew) the
  /// single [SyncRunLock] row - `true` on success, `false` if a DIFFERENT
  /// holder currently holds an unexpired lease. One atomic UPSERT, the same
  /// "acquire-if-free-or-expired" shape [tryAcquireTokenRefreshLock] uses,
  /// with one addition: the WHERE clause also matches when [holder] is
  /// already the row's holder, so the SAME caller can extend its own lease
  /// (`runHeadlessGallerySync` does this on a timer for as long as an engine
  /// run is in progress) without first having to release and re-race for it -
  /// something [TokenRefreshLock] never needed, since a token refresh is one
  /// short call, not a run that can span hours.
  ///
  /// This is what makes "background and foreground runs do not both process
  /// the same photo" (ticket 24's own criterion) true: whichever of the
  /// WorkManager-triggered path or ticket 22's foreground-service path calls
  /// this first gets to construct a [GallerySyncEngine] at all; the loser
  /// gets `false` back and must not touch [GalleryMirror.writeSyncRunState]
  /// itself - the winner is already the only thing writing it.
  Future<bool> tryAcquireSyncRunLock({
    required String holder,
    required int nowMillis,
    required int leaseMillis,
  }) async {
    final changed = await _db.customUpdate(
      'INSERT INTO sync_run_lock (id, holder, acquired_at, expires_at) '
      'VALUES (?1, ?2, ?3, ?4) '
      'ON CONFLICT(id) DO UPDATE SET '
      'holder = excluded.holder, '
      'acquired_at = excluded.acquired_at, '
      'expires_at = excluded.expires_at '
      'WHERE sync_run_lock.expires_at <= ?3 OR sync_run_lock.holder = ?2',
      variables: [
        Variable<String>(syncRunLockId),
        Variable<String>(holder),
        Variable<int>(nowMillis),
        Variable<int>(nowMillis + leaseMillis),
      ],
      updates: {_db.syncRunLock},
    );
    return changed > 0;
  }

  /// Releases the lock THIS [holder] currently holds - a no-op, not an
  /// error, if [holder] is not (or is no longer) the row's holder, exactly
  /// like [releaseTokenRefreshLock]'s own reasoning: this isolate's lease
  /// may already have expired and been reclaimed by the other path before
  /// this call runs, and releasing here must never touch a lock this isolate
  /// no longer owns. Called from a `finally` around every engine run
  /// [runHeadlessGallerySync] performs while holding the lock, success or
  /// failure alike.
  Future<void> releaseSyncRunLock({required String holder}) async {
    await (_db.delete(_db.syncRunLock)
          ..where((t) => t.id.equals(syncRunLockId) & t.holder.equals(holder)))
        .go();
  }

  /// Retroactively merges [pair]'s Local Source against the mirror as it
  /// stands right now - called once, from [createSyncPair], never from the
  /// ongoing scan/delta-feed paths (those apply [pair] to items they see
  /// going forward; this applies it to what is already sitting in the
  /// mirror from before the pair existed).
  ///
  /// Walks every Device only row, skips any not under [pair]'s local folder,
  /// and for the rest, merges onto a Cloud only row at the expected remote
  /// path (matching size) if one exists - deleting that Cloud only row and
  /// promoting the device row to Synced. The device row's id and Capture
  /// Date are kept (never the cloud row's) - the same "the row that already
  /// existed keeps its timeline position" rule every other merge in this
  /// class follows.
  Future<void> _mergeExistingCounterparts(SyncPairRow pair) async {
    final deviceRows = await (_db.select(_db.galleryItems)
          ..where((t) => t.origin.equals(_originDevice)))
        .get();

    for (final row in deviceRows) {
      final relativePath = row.localRelativePath ?? '';
      if (relativePath != pair.localFolderPath &&
          !relativePath.startsWith(pair.localFolderPath)) {
        continue;
      }

      final expected =
          _expectedRemotePath(pair, relativePath, row.localDisplayName ?? '');
      final cloudMatch = await (_db.select(_db.galleryItems)
            ..where((t) =>
                t.origin.equals(_originCloud) &
                t.providerId.equals(expected.$1) &
                t.path.equals(expected.$2) &
                t.size.equals(row.localSize ?? -1))
            ..limit(1))
          .getSingleOrNull();
      if (cloudMatch == null) {
        continue;
      }

      // The delete MUST run before the update: [GalleryItems.uniqueKeys]
      // enforces (providerId, path) as a pair, and the update below gives
      // the device row exactly the (providerId, path) [cloudMatch] still
      // holds - doing it the other way round trips that very constraint
      // against a row not yet gone.
      await (_db.delete(_db.galleryItems)
            ..where((t) => t.id.equals(cloudMatch.id)))
          .go();
      await (_db.update(_db.galleryItems)..where((t) => t.id.equals(row.id)))
          .write(GalleryItemsCompanion(
        origin: const Value(_originBoth),
        providerId: Value(cloudMatch.providerId),
        path: Value(cloudMatch.path),
        seq: Value(cloudMatch.seq),
        capturedAtSource: Value(cloudMatch.capturedAtSource),
        width: Value(cloudMatch.width),
        height: Value(cloudMatch.height),
        orientation: Value(cloudMatch.orientation),
        size: Value(cloudMatch.size),
        mime: Value(cloudMatch.mime),
        unsupported: Value(cloudMatch.unsupported),
        metadataPending: Value(cloudMatch.metadataPending),
        // capturedAt deliberately NOT rewritten - the device row (which
        // already existed) keeps its timeline position.
      ));
    }
  }

  /// How many gallery items - Device only or Synced alike - currently sit
  /// under [localFolderPath], for [SyncPair.photoCount]. Computed the same
  /// way [_unselectedFolders] computes its own prefix-matched set: distinct
  /// local folder paths already in the mirror, filtered in Dart by prefix,
  /// then counted with [_countMatching] - bounded by how many distinct
  /// folders actually exist on the device, not by total photo count.
  Future<int> _countCoveredByLocalFolder(String localFolderPath) async {
    final pathColumn = _db.galleryItems.localRelativePath;
    final distinctQuery = _db.selectOnly(_db.galleryItems, distinct: true)
      ..addColumns([pathColumn])
      ..where(pathColumn.isNotNull());
    final rows = await distinctQuery.get();

    final covered = <String>{};
    for (final r in rows) {
      final path = r.read(pathColumn);
      if (path != null &&
          (path == localFolderPath || path.startsWith(localFolderPath))) {
        covered.add(path);
      }
    }
    if (covered.isEmpty) {
      return 0;
    }
    return _countMatching((t) => t.localRelativePath.isIn(covered));
  }

  /// The page order: Capture Date descending, or - while [GalleryFilter.ranked]
  /// - the position of each row's Space key in the AI hits' score order.
  List<OrderClauseGenerator<$GalleryItemsTable>> _pageOrder(
          GalleryFilter filter) =>
      filter.ranked
          ? [
              (t) => OrderingTerm(
                  expression: _SpaceKeyRank(
                      t,
                      jsonEncode([
                        for (final k in filter.ai!.keys) '${k.$1}\u001f${k.$2}'
                      ]))),
              (t) => OrderingTerm(expression: t.id, mode: OrderingMode.desc),
            ]
          : [
              (t) => OrderingTerm(
                  expression: t.capturedAt, mode: OrderingMode.desc),
              (t) => OrderingTerm(expression: t.id, mode: OrderingMode.desc),
            ];

  /// One page of the mirror, Capture Date descending (newest first, matching
  /// the server listing's order), with a total row count. Works with no
  /// network - it is a plain local query.
  ///
  /// [filter] restricts which rows are included - Availability (ticket 15),
  /// an optional capture-date range and an optional Place (the gallery-
  /// metadata feature), combined by [_filterPredicate] - without ever
  /// changing their relative order: filters are membership-only and never
  /// fragment the ordering.
  ///
  /// Ticket 29's Local Folder selection is applied here too, folded into the
  /// same [filter] machinery rather than as a separate step - see
  /// [_visibilityPredicates].
  Future<GalleryMirrorPage> queryPage({
    int offset = 0,
    int limit = 100,
    GalleryFilter filter = const GalleryFilter(),
  }) async {
    final unselectedFolders = await _unselectedFolders();

    final query = _db.select(_db.galleryItems)
      ..orderBy(_pageOrder(filter))
      ..limit(limit, offset: offset)
      ..where((t) => _filterPredicate(t, unselectedFolders, filter));

    final rows = await query.get();
    final items =
        rows.map((r) => _presentedItem(r, unselectedFolders)).toList();
    final totalCount = await this.totalCount(filter: filter);

    return GalleryMirrorPage(items: items, totalCount: totalCount);
  }

  /// Ticket 26: the items whose device copy may be freed - rows currently
  /// [_originBoth] (Synced: Seraph itself reported the file back, see
  /// [applyPage]; never merely "the device believes it uploaded") that still
  /// carry a full local identity. Read from the row, not from any UI state,
  /// so it is what [LocalScanService.freeUpSpace] re-checks at the moment of
  /// freeing and a stale screen cannot widen it. [ids], if given, narrows
  /// the answer to those rows; an id that is not freeable is simply absent.
  Future<List<GalleryItem>> freeableItems({Iterable<int>? ids}) {
    final query = _db.select(_db.galleryItems)
      ..where((t) =>
          t.origin.equals(_originBoth) &
          t.localRelativePath.isNotNull() &
          t.localDisplayName.isNotNull() &
          t.localSize.isNotNull() &
          t.localDateTaken.isNotNull())
      ..orderBy([
        (t) => OrderingTerm(expression: t.capturedAt, mode: OrderingMode.desc),
        (t) => OrderingTerm(expression: t.id, mode: OrderingMode.desc),
      ]);
    if (ids != null) {
      final wanted = ids.toList();
      query.where((t) => t.id.isIn(wanted));
    }
    return query.get();
  }

  // --- Ticket 27: Erase ---

  /// The cloud-backed rows (Synced or Cloud only) for Space coordinates
  /// [keys] as (providerId, path), in the order of [keys]. A key without a
  /// mirror row (not synced yet) is skipped. Device only rows carry no
  /// Space coordinates, so they never match.
  Future<List<GalleryItem>> itemsBySpaceKeys(
      List<(String, String)> keys) async {
    final byKey = <(String, String), GalleryItem>{};
    for (var i = 0; i < keys.length; i += 500) {
      final paths = keys.skip(i).take(500).map((k) => k.$2).toList();
      final rows = await (_db.select(_db.galleryItems)
            ..where((t) => t.path.isIn(paths) & t.providerId.isNotNull()))
          .get();
      for (final row in rows) {
        byKey[(row.providerId!, row.path!)] = row;
      }
    }
    return [
      for (final key in keys)
        if (byKey[key] case final row?) row,
    ];
  }

  /// The rows for [ids], whatever their Availability - everything can be
  /// erased: a Synced or Cloud only row loses its Seraph copy, a Device only
  /// one is merely kept from ever being uploaded.
  Future<List<GalleryItem>> itemsByIds(Iterable<int> ids) {
    final wanted = ids.toList();
    return (_db.select(_db.galleryItems)..where((t) => t.id.isIn(wanted)))
        .get();
  }

  static bool _hasLocalIdentity(GalleryItem row) =>
      row.localRelativePath != null &&
      row.localDisplayName != null &&
      row.localSize != null &&
      row.localDateTaken != null;

  /// Records the erase tombstone for [row]'s device copy (a no-op for a row
  /// with none) - see [EraseTombstones]. Idempotent.
  Future<void> addEraseTombstone(GalleryItem row) async {
    if (!_hasLocalIdentity(row)) {
      return;
    }
    await _db.into(_db.eraseTombstones).insertOnConflictUpdate(
          EraseTombstonesCompanion.insert(
            relativePath: row.localRelativePath!,
            displayName: row.localDisplayName!,
            size: row.localSize!,
            dateTaken: row.localDateTaken!,
          ),
        );
  }

  /// Undoes [addEraseTombstone] - used when the remote deletion failed and
  /// the erase is abandoned.
  Future<void> removeEraseTombstone(GalleryItem row) async {
    if (!_hasLocalIdentity(row)) {
      return;
    }
    await (_db.delete(_db.eraseTombstones)
          ..where((t) =>
              t.relativePath.equals(row.localRelativePath!) &
              t.displayName.equals(row.localDisplayName!) &
              t.size.equals(row.localSize!) &
              t.dateTaken.equals(row.localDateTaken!)))
        .go();
  }

  /// Drops the rows for [ids] after their Seraph copy was erased. A device
  /// copy that is still there reappears at the next scan as an erased
  /// Device only row (see [_upsertLocalItem]).
  Future<void> deleteItems(Iterable<int> ids) {
    final gone = ids.toList();
    return (_db.delete(_db.galleryItems)..where((t) => t.id.isIn(gone))).go();
  }

  /// The user's explicit "back this up again" for erased Device only rows
  /// among [ids]: clears each tombstone and the [GalleryItems.erased] flag,
  /// making the row an ordinary upload candidate again. Returns how many
  /// rows were released.
  Future<int> backUpAgain(Iterable<int> ids) async {
    return _db.transaction(() async {
      final rows = await (_db.select(_db.galleryItems)
            ..where((t) => t.id.isIn(ids.toList()) & t.erased.equals(true)))
          .get();
      for (final row in rows) {
        await removeEraseTombstone(row);
        await (_db.update(_db.galleryItems)..where((t) => t.id.equals(row.id)))
            .write(const GalleryItemsCompanion(erased: Value(false)));
      }
      return rows.length;
    });
  }

  /// One page of the mirror in the same Capture-Date-descending order as
  /// [queryPage], but WITHOUT the total count.
  ///
  /// The grid asks for the count once, when it opens, and then keeps it: the
  /// item count must not move under the user's thumb as pages load, so
  /// re-counting on every page fetch would be both wasted work and a way to
  /// make the list shift. [queryPage] stays as it is for callers that want
  /// both in one go.
  Future<List<GalleryItem>> queryItems({
    int offset = 0,
    int limit = 100,
    GalleryFilter filter = const GalleryFilter(),
  }) async {
    final unselectedFolders = await _unselectedFolders();

    final query = _db.select(_db.galleryItems)
      ..orderBy(_pageOrder(filter))
      ..limit(limit, offset: offset)
      ..where((t) => _filterPredicate(t, unselectedFolders, filter));

    final rows = await query.get();
    return rows.map((r) => _presentedItem(r, unselectedFolders)).toList();
  }

  /// What a caller actually sees for [item]: unchanged, **except** a Synced
  /// row ([_originBoth]) whose device copy sits in a currently-unselected
  /// Local Folder is handed back as Cloud only - [GalleryItem.origin]
  /// rewritten to [_originCloud] and its `local*` columns cleared.
  ///
  /// This is never written back to [GalleryItems] - the full media-store
  /// scan and dedup (`applyLocalScan`/`applyLocalDelta`/`applyPage`) read and
  /// write the table directly, never through this method, so they keep
  /// seeing the row's real origin regardless of any folder selection (ticket
  /// 29's governing rule). It is applied here, in the one place every reader
  /// - the grid, the tile, the viewer, [GalleryItemDisplay.availability] and
  /// [GalleryItemDisplay.hasLocalCopy] in `gallery_item_display.dart`, all of
  /// which read straight off the returned [GalleryItem] - gets its rows from,
  /// which is what makes "one predicate, applied once" true: none of them
  /// need to know Local Folders exist.
  GalleryItem _presentedItem(GalleryItem item, Set<String> unselectedFolders) {
    if (item.origin != _originBoth) {
      return item;
    }
    if (!unselectedFolders.contains(item.localRelativePath)) {
      return item;
    }
    return item.copyWith(
      origin: _originCloud,
      localRelativePath: const Value(null),
      localDisplayName: const Value(null),
      localSize: const Value(null),
      localDateTaken: const Value(null),
    );
  }

  /// The three visibility predicates ticket 29's rule reduces to, built once
  /// per read and reused by [queryPage]/[queryItems] (as a WHERE clause) and
  /// [totalCount]/[availabilitySummary] (as a count) alike - so a row can
  /// never be counted into one bucket while the grid shows it in another.
  ///
  /// - [_Visibility.deviceOnly]: a `device` row whose folder IS selected.
  ///   A `device` row in an unselected folder matches none of the three -
  ///   its device copy is invisible, and the row behaves as though it did
  ///   not exist (ticket 29's rule, in full).
  /// - [_Visibility.synced]: a `both` row whose folder IS selected.
  /// - [_Visibility.cloudOnly]: every `cloud` row, plus a `both` row whose
  ///   folder is NOT selected - the "displays, badges and counts as Cloud
  ///   only" case.
  _Visibility _visibilityPredicates(
    $GalleryItemsTable t,
    Set<String> unselectedFolders,
  ) {
    final folderSelected = t.localRelativePath.isNotIn(unselectedFolders);
    final folderUnselected = t.localRelativePath.isIn(unselectedFolders);
    return _Visibility(
      deviceOnly: t.origin.equals(_originDevice) & folderSelected,
      synced: t.origin.equals(_originBoth) & folderSelected,
      cloudOnly: t.origin.equals(_originCloud) |
          (t.origin.equals(_originBoth) & folderUnselected),
    );
  }

  /// The one predicate the whole read path applies: Local Folder visibility
  /// + Availability + the optional date range + the optional Place of
  /// [filter]. Shared by [queryPage]/[queryItems]/[totalCount]/
  /// [capturedAtColumn] so the grid, the count and the scrubber can never
  /// disagree about what the active filter means.
  Expression<bool> _filterPredicate(
    $GalleryItemsTable t,
    Set<String> unselectedFolders,
    GalleryFilter filter,
  ) {
    var predicate = _visibilityPredicates(t, unselectedFolders)
        .forFilter(filter.availability);
    if (filter.capturedFrom != null || filter.capturedTo != null) {
      predicate = predicate & _dateRangePredicate(t, filter);
    }
    final place = filter.place;
    if (place != null) {
      predicate = predicate & _placePredicate(t, place);
    }
    final ai = filter.ai;
    if (ai != null) {
      predicate = predicate &
          _InJsonArray(t.providerId + Constant<String>('\u001f') + t.path,
              jsonEncode([for (final k in ai.keys) '${k.$1}\u001f${k.$2}']));
    }
    return predicate;
  }

  /// The date-range half of [GalleryFilter]: inclusive whole days in CAPTURE
  /// WALL TIME (ADR 0003) - a photo taken at 23:30 in +02:00 belongs to the
  /// wall day it shows the user, not to whatever UTC instant that is.
  ///
  /// The wall time is computed in SQL as
  /// `captured_at + COALESCE(captured_at_offset, <device's current offset>)`
  /// and compared against the day bounds; [GalleryFilter.capturedFrom]/
  /// [capturedTo] are wall-clock dates whose year/month/day are used (the
  /// range covers every wall moment from the start of [capturedFrom]'s day
  /// to the end of [capturedTo]'s day).
  ///
  /// ponytail: a single device offset (the current one) stands in for
  /// rows whose capture offset is unknown, instead of per-instant DST -
  /// only those rows can be an hour off at a DST boundary; per-row
  /// handling if anyone notices.
  Expression<bool> _dateRangePredicate(
      $GalleryItemsTable t, GalleryFilter filter) {
    final wall = t.capturedAt +
        coalesce<int>([t.capturedAtOffset, Constant(deviceOffsetSeconds())]);
    Expression<bool>? predicate;
    final from = filter.capturedFrom;
    if (from != null) {
      final start = DateTime.utc(from.year, from.month, from.day);
      predicate =
          wall.isBiggerOrEqualValue(start.millisecondsSinceEpoch ~/ 1000);
    }
    final to = filter.capturedTo;
    if (to != null) {
      final end =
          DateTime.utc(to.year, to.month, to.day).add(const Duration(days: 1));
      final endPred =
          wall.isSmallerThanValue(end.millisecondsSinceEpoch ~/ 1000);
      predicate = predicate == null ? endPred : predicate & endPred;
    }
    return predicate!;
  }

  /// The Place half of [GalleryFilter]: an indexed equality on the mirror
  /// column the [GalleryPlaceFilter.level] names - photos without a Place
  /// (null columns) never match, per the filter's contract.
  Expression<bool> _placePredicate(
      $GalleryItemsTable t, GalleryPlaceFilter place) {
    switch (place.level) {
      case GalleryPlaceLevel.country:
        return t.placeCountryCode.equals(place.countryCode!);
      case GalleryPlaceLevel.admin1:
        return t.placeAdmin1Code.equals(place.admin1Code!);
      case GalleryPlaceLevel.locality:
        return t.placeLocalityId.equals(place.localityId!);
    }
  }

  /// Place suggestions for the gallery's place search (ticket 06): the
  /// distinct [level]-places that occur in the user's OWN photos, with a
  /// photo count each - drawn from the mirror under the same Local Folder
  /// visibility the grid shows (never from a global gazetteer), restricted
  /// to rows whose Place is known, matching [query] as a case-insensitive
  /// substring of the place's name, ordered by photo count (then name, for
  /// a deterministic tie-break).
  ///
  /// Regions and cities carry their parent's name in
  /// [GalleryPlaceSuggestion.parentLabel] ("Bavaria, Germany"), which is why
  /// the grouping keys include the parent columns.
  Future<List<GalleryPlaceSuggestion>> placeSuggestions({
    required GalleryPlaceLevel level,
    String query = '',
    int limit = 15,
  }) async {
    final unselectedFolders = await _unselectedFolders();
    final items = _db.galleryItems;
    final countExp = items.id.count();

    final Expression<String> nameExp;
    final Expression<String>? parentExp;
    final List<Expression<Object>> groupKeys;
    switch (level) {
      case GalleryPlaceLevel.country:
        nameExp = items.placeCountry;
        parentExp = null;
        groupKeys = [items.placeCountryCode, nameExp];
      case GalleryPlaceLevel.admin1:
        nameExp = items.placeAdmin1;
        parentExp = items.placeCountry;
        groupKeys = [items.placeAdmin1Code, nameExp, parentExp];
      case GalleryPlaceLevel.locality:
        nameExp = items.placeLocality;
        parentExp = items.placeCountry;
        groupKeys = [
          items.placeLocalityId,
          nameExp,
          items.placeAdmin1,
          parentExp
        ];
    }

    var predicate = _visibilityPredicates(items, unselectedFolders)
        .forFilter(GalleryAvailabilityFilter.all);
    // Only rows with a known Place can suggest one; [_placeText]/[_placeId]
    // never write empty strings or non-positive ids, so a non-null key
    // column means a real Place.
    predicate = predicate &
        switch (level) {
          GalleryPlaceLevel.country => items.placeCountryCode.isNotNull(),
          GalleryPlaceLevel.admin1 => items.placeAdmin1Code.isNotNull(),
          GalleryPlaceLevel.locality => items.placeLocalityId.isNotNull(),
        };
    final text = query.trim();
    if (text.isNotEmpty) {
      // Case-insensitive substring (SQLite's LIKE is ASCII-case-insensitive).
      // Wildcard characters in the typed text are stripped rather than
      // escaped - the suggestion search is a name finder, not a pattern
      // matcher, and LIKE has no ESCAPE clause through drift's API.
      final cleaned = text.replaceAll('%', '').replaceAll('_', '');
      predicate = predicate & nameExp.contains(cleaned);
    }

    final select = _db.selectOnly(items)
      ..addColumns([...groupKeys, countExp])
      ..where(predicate)
      ..groupBy(groupKeys)
      ..orderBy([
        OrderingTerm(expression: countExp, mode: OrderingMode.desc),
        OrderingTerm(expression: nameExp, mode: OrderingMode.asc),
      ])
      ..limit(limit);

    final rows = await select.get();
    final suggestions = <GalleryPlaceSuggestion>[];
    for (final row in rows) {
      final name = row.read(nameExp);
      if (name == null || name.isEmpty) {
        continue;
      }
      final parent = parentExp == null ? '' : (row.read(parentExp) ?? '');
      switch (level) {
        case GalleryPlaceLevel.country:
          final code = row.read(items.placeCountryCode);
          if (code == null || code.isEmpty) {
            continue;
          }
          suggestions.add(GalleryPlaceSuggestion(
            level: level,
            filter: GalleryPlaceFilter.country(code, label: name),
            name: name,
            parentLabel: '',
            photoCount: row.read(countExp) ?? 0,
          ));
        case GalleryPlaceLevel.admin1:
          final code = row.read(items.placeAdmin1Code);
          if (code == null || code.isEmpty) {
            continue;
          }
          suggestions.add(GalleryPlaceSuggestion(
            level: level,
            filter: GalleryPlaceFilter.admin1(code, label: name),
            name: name,
            parentLabel: parent,
            photoCount: row.read(countExp) ?? 0,
          ));
        case GalleryPlaceLevel.locality:
          final id = row.read(items.placeLocalityId);
          if (id == null || id <= 0) {
            continue;
          }
          suggestions.add(GalleryPlaceSuggestion(
            level: level,
            filter: GalleryPlaceFilter.locality(id, label: name),
            name: name,
            parentLabel: parent,
            photoCount: row.read(countExp) ?? 0,
          ));
      }
    }
    return suggestions;
  }

  /// Every visible item's Capture Date - WITH its capture-time offset, so
  /// the caller can apply the wall-time rule (ADR 0003) - in the grid's
  /// exact order (`capturedAt DESC, id DESC`) and under the same visibility
  /// predicate as [queryItems]; the columns the gallery scrubber's
  /// month-boundary map is built from in a single read.
  ///
  /// Returns the raw epoch-seconds int and the offset (null when unknown)
  /// rather than a [DateTime] so the wall-time conversion happens once, in
  /// the controller, with the identical code path as
  /// `GalleryItemDisplay.capturedAtWallTime` ([galleryCaptureWallTime]).
  /// Grouping in SQLite with `strftime(..., 'unixepoch')` would group in
  /// UTC, which can disagree with the label by a month around midnight and
  /// is fragile under DST; reading the int columns and converting in Dart
  /// keeps the boundary map and the label on the same conversion, so they
  /// can never disagree. The read is a scan on the existing
  /// `idx_gallery_items_captured_at_id` index (the column is in the index,
  /// so no table access is needed) and transfers two ints per item.
  Future<List<(int, int?)>> capturedAtColumn({
    GalleryFilter filter = const GalleryFilter(),
  }) async {
    final unselectedFolders = await _unselectedFolders();
    final items = _db.galleryItems;
    final capturedAtExp = items.capturedAt;
    final offsetExp = items.capturedAtOffset;
    final query = _db.selectOnly(items)
      ..addColumns([capturedAtExp, offsetExp])
      ..orderBy([
        OrderingTerm(expression: capturedAtExp, mode: OrderingMode.desc),
        OrderingTerm(expression: items.id, mode: OrderingMode.desc),
      ])
      ..where(_filterPredicate(items, unselectedFolders, filter));
    final rows = await query.get();
    return rows
        .map((r) => (r.read(capturedAtExp)!, r.read(offsetExp)))
        .toList();
  }

  /// The total number of items currently in the mirror, restricted by
  /// [filter] (Availability, date range, Place - the same predicate
  /// [queryPage]/[queryItems] apply, so the count and the grid can never
  /// disagree). Ticket 29's Local Folder selection is already folded into
  /// what "restricted" means - see [_visibilityPredicates].
  Future<int> totalCount({
    GalleryFilter filter = const GalleryFilter(),
  }) async {
    final unselectedFolders = await _unselectedFolders();
    return _countMatching(
        (t) => _filterPredicate(t, unselectedFolders, filter));
  }

  /// How many items are Device only, Synced and Cloud only right now - the
  /// backed-up/not-backed-up summary ticket 15 asks for. Always over the
  /// WHOLE mirror, regardless of any Availability filter a caller has
  /// applied to what it is displaying - the summary is meant to answer "what
  /// would I lose", not "what am I currently looking at".
  ///
  /// Ticket 29: a Device only photo in an unselected folder is not counted
  /// here at all (its device copy is invisible, full stop) and a Synced
  /// photo whose device copy sits in an unselected folder counts as Cloud
  /// only - the exact same [_visibilityPredicates] the grid and the
  /// Availability filter use, so this summary can never disagree with them.
  Future<GalleryAvailabilitySummary> availabilitySummary() async {
    final unselectedFolders = await _unselectedFolders();
    final deviceOnly = await _countMatching(
        (t) => _visibilityPredicates(t, unselectedFolders).deviceOnly);
    final synced = await _countMatching(
        (t) => _visibilityPredicates(t, unselectedFolders).synced);
    final cloudOnly = await _countMatching(
        (t) => _visibilityPredicates(t, unselectedFolders).cloudOnly);
    return GalleryAvailabilitySummary(
      deviceOnly: deviceOnly,
      synced: synced,
      cloudOnly: cloudOnly,
    );
  }

  Future<int> _countMatching(
    Expression<bool> Function($GalleryItemsTable t) predicate,
  ) async {
    final countExp = _db.galleryItems.id.count();
    final query = _db.selectOnly(_db.galleryItems)..addColumns([countExp]);
    query.where(predicate(_db.galleryItems));
    final row = await query.getSingle();
    return row.read(countExp) ?? 0;
  }

  // --- Ticket 29: Local Folder selection ---

  /// The device's photo folders, enumerated from rows already in the mirror
  /// (D21/ticket 29: no second scan, no new platform call) - what the *On
  /// this device* section of the Gallery folders screen lists. Empty on a
  /// platform with no Local Source, since then no row ever carries
  /// [GalleryItems.localRelativePath].
  ///
  /// [LocalFolder.selected] is computed with exactly the same rule
  /// [queryPage]/[queryItems]/[totalCount]/[availabilitySummary] apply on the
  /// read path (an explicit [LocalFolderSelections] row if the user has ever
  /// toggled this folder, else [_defaultFolderSelected]), so a folder never
  /// reports a selection state the grid disagrees with.
  Future<List<LocalFolder>> listLocalFolders() async {
    final pathColumn = _db.galleryItems.localRelativePath;
    final countExp = _db.galleryItems.id.count();
    final query = _db.selectOnly(_db.galleryItems)
      ..addColumns([pathColumn, countExp])
      ..where(pathColumn.isNotNull())
      ..groupBy([pathColumn]);

    final rows = await query.get();
    final overrides = await _folderOverrides();

    final folders = rows.map((row) {
      final path = row.read(pathColumn)!;
      final count = row.read(countExp) ?? 0;
      return LocalFolder(
        path: path,
        photoCount: count,
        selected: overrides[path] ?? _defaultFolderSelected(path),
      );
    }).toList()
      ..sort((a, b) => a.path.compareTo(b.path));
    return folders;
  }

  /// Records the user's explicit choice for [folderPath] - selected or not -
  /// so every subsequent read reflects it immediately: no rescan, no
  /// re-merge, exactly [_presentedItem]/[_visibilityPredicates] re-evaluated
  /// against the new choice. Only ever writes [LocalFolderSelections], never
  /// touches [GalleryItems] - the filter lives entirely on the read path.
  Future<void> setLocalFolderSelected(String folderPath, bool selected) async {
    await _db.into(_db.localFolderSelections).insertOnConflictUpdate(
          LocalFolderSelectionsCompanion(
            folderPath: Value(folderPath),
            selected: Value(selected),
          ),
        );
  }

  Future<Map<String, bool>> _folderOverrides() async {
    final rows = await _db.select(_db.localFolderSelections).get();
    return {for (final row in rows) row.folderPath: row.selected};
  }

  /// Every folder, among folders that currently have at least one device row
  /// in the mirror, that is NOT selected right now - what every read-path
  /// query above excludes ([_Visibility.deviceOnly]) or demotes to Cloud only
  /// ([_Visibility.cloudOnly]).
  ///
  /// Scoped to folders present in the mirror rather than every folder
  /// [LocalFolderSelections] has ever recorded a choice for: a folder with no
  /// device rows left cannot hide anything regardless of its stored choice,
  /// and this keeps the set - and the SQL `IN (...)` list built from it -
  /// bounded by how many folders actually exist on the device right now.
  Future<Set<String>> _unselectedFolders() async {
    final pathColumn = _db.galleryItems.localRelativePath;
    final query = _db.selectOnly(_db.galleryItems, distinct: true)
      ..addColumns([pathColumn])
      ..where(pathColumn.isNotNull());
    final rows = await query.get();
    final overrides = await _folderOverrides();

    final unselected = <String>{};
    for (final row in rows) {
      final path = row.read(pathColumn);
      if (path == null) {
        continue;
      }
      final selected = overrides[path] ?? _defaultFolderSelected(path);
      if (!selected) {
        unselected.add(path);
      }
    }
    return unselected;
  }
}

/// Place fields arrive flattened from the feed with "" / 0 meaning "none";
/// the mirror stores null for none, so the place filter's equality
/// predicates and the suggestions' GROUP BY (ticket 06) see exactly one
/// representation of "no place" - a photo without a Place never matches a
/// place filter and never appears in suggestions.
String? _placeText(String v) => v.isEmpty ? null : v;
int? _placeId(int v) => v <= 0 ? null : v;

/// The three visibility predicates [GalleryMirror._visibilityPredicates]
/// builds for one read - see that method's doc for what each one means and
/// why there are exactly three.
class _Visibility {
  const _Visibility({
    required this.deviceOnly,
    required this.synced,
    required this.cloudOnly,
  });

  final Expression<bool> deviceOnly;
  final Expression<bool> synced;
  final Expression<bool> cloudOnly;

  /// Every row visible under [GalleryAvailabilityFilter.all]: the union of
  /// all three buckets - nothing else exists.
  Expression<bool> get all => deviceOnly | synced | cloudOnly;

  Expression<bool> forFilter(GalleryAvailabilityFilter filter) {
    switch (filter) {
      case GalleryAvailabilityFilter.all:
        return all;
      case GalleryAvailabilityFilter.notBackedUp:
        return deviceOnly;
      case GalleryAvailabilityFilter.cloudOnly:
        return cloudOnly;
    }
  }
}
