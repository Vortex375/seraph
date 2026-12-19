import 'package:get/get.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/gallery_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';

/// What one [GallerySearchController.ask] made of a typed query, for the
/// caller (the search bar) to report.
class GalleryAskResult {
  const GalleryAskResult({
    this.searchedAsPlainText = false,
    this.succeeded = true,

    /// True when a newer ask took over while this one was still waiting: the
    /// caller must then report nothing, because its answer is not the state
    /// on screen any more.
    this.superseded = false,
    this.unresolvedPeople = const [],
    this.unresolvedPlace,
    this.ambiguousPeople = const [],
  });

  /// FR-015: the query could not be understood, so the whole of it went in as
  /// one text pill. The user has to be told (FR-015, US1 scenario 6).
  final bool searchedAsPlainText;

  /// False when the search itself failed - the filter is left as it was.
  final bool succeeded;
  final bool superseded;

  /// Names the server could not resolve, by the name the user typed
  /// (FR-002, US4). Nothing here is dropped in silence.
  final List<String> unresolvedPeople;
  final String? unresolvedPlace;

  /// Typed names that matched more than one Person (FR-002): the Persons
  /// are already applied as pills, and the caller shows this warning next
  /// to the unresolved names in the same message.
  final List<GalleryAmbiguousName> ambiguousPeople;
}

/// State behind AI search in Gallery Mode: whether the server offers AI, the people and analysis status, and applying the AI filter.
class GallerySearchController extends GetxController {
  GallerySearchController(this.service, this.mirror);

  final GalleryService service;
  final GalleryMirror mirror;

  /// null until probed; false when the server answered `ai-unavailable`.
  final Rxn<bool> available = Rxn<bool>();
  final RxList<GalleryPerson> people = <GalleryPerson>[].obs;
  final Rx<GalleryAnalysisStatus> status = const GalleryAnalysisStatus().obs;

  /// Bumped by every call that changes the AI part, so a slow answer that
  /// lands after a newer one is dropped instead of overwriting it.
  int _generation = 0;

  /// Probes the AI endpoints once per call: the entry is shown only when the
  /// answer is not `ai-unavailable`. Call on every Gallery Mode open.
  Future<void> probe() async {
    try {
      status.value = await service.analysisStatus();
      available.value = true;
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {
      // transient failure: leave the previous answer in place
    }
  }

  /// Loads the people (for the People screen and dialog) and the analysis progress.
  Future<void> loadChips() async {
    try {
      status.value = await service.analysisStatus();
      people.value = await service.people();
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {}
  }

  /// Renames a person; the shared [people] list drives the People grid
  /// and dialog. Returns false on failure.
  Future<bool> renamePerson(String id, String name) async {
    try {
      final updated = await service.renamePerson(id, name.trim());
      people.value = [
        for (final p in people) p.id == id ? p.withName(updated.name) : p
      ];
      return true;
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {}
    return false;
  }

  /// Assigns a face (see [GalleryService.assignFace]) and refreshes the shared
  /// [people] list so the People screen follows. Returns false
  /// on failure.
  Future<bool> assignFace(String faceId,
      {String? personId, String? newPersonName}) async {
    try {
      await service.assignFace(faceId,
          personId: personId, newPersonName: newPersonName);
      people.value = await service.people();
      return true;
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {}
    return false;
  }

  /// Understands one typed query and applies it as the AI part of [grid]'s
  /// filter: the text, the people, the Place and the Capture Date range the
  /// server resolved it to, one pill each (FR-012).
  ///
  /// When the query cannot be understood - no answer in time, a failure, or an
  /// answer with nothing usable in it - the WHOLE query goes in as one text
  /// pill, which is how search worked before this feature, and the result says
  /// so (FR-015).
  ///
  /// A query replaces the Place and the date range it does not name, exactly
  /// as it replaces the text, people and tag: the pills have to show what this
  /// query means, not what the last one meant.
  ///
  /// Two things it cannot promise. A query that names nothing the server
  /// searches by - a Place and dates only - leaves no AI part at all, so the
  /// local filter does the work and the typed query is not remembered. And a
  /// search that fails after a successful parse leaves the new Place and dates
  /// against the previous hit list; the caller is told the search failed.
  Future<GalleryAskResult> ask(GalleryGridController grid, String query) async {
    final generation = ++_generation;
    GalleryParsedQuery? parsed;
    try {
      parsed = await service.parseQuery(query);
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {
      // A timeout, a 5xx, an unusable answer: the same thing to the gallery -
      // understand nothing, and search the query as text.
    }
    if (generation != _generation) {
      return const GalleryAskResult(superseded: true);
    }
    if (parsed == null || parsed.isEmpty) {
      final ok = await applyAi(grid, text: query, query: query);
      // An answer with nothing usable in it can still name what could not be
      // resolved - "photos of Zoe in Atlantis" resolves to nothing at all -
      // and those names are reported either way (FR-002, US4).
      return GalleryAskResult(
        searchedAsPlainText: true,
        succeeded: ok,
        unresolvedPeople: parsed?.unresolvedPeople ?? const [],
        unresolvedPlace: parsed?.unresolvedPlace,
        ambiguousPeople: parsed?.ambiguousPeople ?? const [],
      );
    }

    // Place and dates land on the filter BEFORE the search, because
    // [applyAi] sends whatever the filter holds - that is what keeps the
    // server's hit list the intersection of every pill rather than of the
    // visual part alone (FR-006, FR-007).
    final current = grid.filter.value;
    await grid.setFilter(GalleryFilter(
      availability: current.availability,
      capturedFrom: parsed.capturedFrom,
      capturedTo: parsed.capturedTo,
      place: parsed.place,
      // The old hit list stays until the new search answers, so the grid
      // never flashes the whole gallery in between.
      ai: current.ai,
    ));

    final ok = await applyAi(
      grid,
      text: parsed.text,
      tag: parsed.tag,
      persons: parsed.persons,
      query: query,
    );
    return GalleryAskResult(
      succeeded: ok,
      unresolvedPeople: parsed.unresolvedPeople,
      unresolvedPlace: parsed.unresolvedPlace,
      ambiguousPeople: parsed.ambiguousPeople,
    );
  }

  /// Sets the AI part of [grid]'s filter to the full combination of [text],
  /// [tag], [persons] and the typed [query] (the caller passes them all,
  /// changed in one place): ONE server request carrying every non-null part,
  /// because the server combines them.
  ///
  /// The grid filter's own Place and Capture Date range go with the search,
  /// since the pills on screen are an intersection and the hit list has to be
  /// too; without them the server would answer for photos outside the range
  /// and dates the grid then throws away, silently shortening the result.
  ///
  /// With nothing left to search by the part is simply cleared, no request.
  /// Returns false on failure (the filter is left as it was); a call
  /// superseded by a newer one returns true and changes nothing.
  Future<bool> applyAi(GalleryGridController grid,
      {String? text,
      String? tag,
      List<GalleryPerson>? persons,
      String? query}) async {
    final generation = ++_generation;
    final wanted = persons ?? const <GalleryPerson>[];
    if (text == null && tag == null && wanted.isEmpty) {
      await grid.setFilter(grid.filter.value.copyWith(clearAi: true));
      return true;
    }
    try {
      final filter = grid.filter.value;
      final hasRange = filter.capturedFrom != null || filter.capturedTo != null;
      // ponytail: capped at 1000 hits (search max limit); page the search or send the local filter if a library exceeds it
      final hits = await service.search(
        q: text ?? '',
        tag: tag,
        personIds: [for (final p in wanted) p.id],
        from: filter.capturedFrom,
        to: filter.capturedTo,
        // The device's offset stands in for photos whose capture offset is
        // unknown - the same value the mirror's own date filter uses, so the
        // two ranges agree to the day.
        utcOffset: hasRange ? mirror.deviceOffsetSeconds() : null,
        country: filter.place?.countryCode,
        admin1: filter.place?.admin1Code,
        locality: filter.place?.localityId,
        limit: 1000,
      );
      if (generation != _generation) return true;
      await grid.setFilter(grid.filter.value.copyWith(
          ai: GalleryAiFilter(
              text: text,
              tag: tag,
              persons: wanted,
              query: query,
              keys: [for (final h in hits) (h.providerId, h.path)],
              // the sort-order pill survives other parts changing, and goes
              // with the text
              byRelevance: text != null &&
                  (grid.filter.value.ai?.byRelevance ?? false))));
      return true;
    } on GalleryAiUnavailableException {
      available.value = false;
    } catch (_) {}
    return false;
  }
}