import 'dart:async';

import 'package:get/get.dart';
import 'package:seraph_app/src/gallery/local/local_scan_service.dart';
import 'package:seraph_app/src/gallery/local/local_source.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_erase_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';
import 'package:seraph_app/src/gallery/gallery_item_display.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_sync_service.dart';

/// The gallery's list, as the grid and the full-screen viewer both see it.
///
/// Everything here is answered from the local mirror. The delta-feed sync
/// runs beside it, never in front of it: opening Gallery Mode reads the
/// mirror and paints, and whatever the server has to say arrives later and
/// refreshes what is already on screen. That is what makes scrolling back
/// through thousands of photos a sequence of indexed SQLite reads rather than
/// a sequence of round trips, and what makes the view open at the same speed
/// on the first launch after an update as on the hundredth.
///
/// Two properties the grid depends on, and why they are here rather than in
/// the widget:
///
/// - **The item count is taken once and then held.** The grid builds
///   [totalCount] tiles from the moment it opens, so a page arriving does not
///   change the list's length or its scroll extent - nothing shifts under the
///   user's thumb. A count only moves on an explicit [reload].
/// - **Pages are sparse, tiles are not.** An index whose page has not loaded
///   yet returns null from [itemAt] and renders as a placeholder of exactly
///   the same size as a loaded tile, so filling it in changes pixels and
///   never geometry.
///
/// **Ticket 30's sync cadence** lives entirely in [syncNow] and the private
/// helpers it calls, because this is the one place both the cloud poll and
/// the Local Source scan are already orchestrated together:
///
/// - [syncNow] itself is throttled ([syncThrottleWindow]) so that GetX's
///   `fenix: true` recreating this controller on every navigation back to
///   the gallery (see `initial_binding.dart`) does not mean every navigation
///   re-runs a full sync - the mirror is already current from the last one.
/// - Underneath that throttle, the Local Source scan is [LocalScanService.
///   incrementalScan] rather than [LocalScanService.scan] unless a full scan
///   has never run, is overdue by [fullScanBackstopInterval], or the caller
///   asked for one - see [_fullScanIsDue]'s doc for why those three
///   conditions and no others.
class GalleryGridController extends GetxController {
  GalleryGridController({
    required this.mirror,
    this.syncService,
    this.localScanService,
    this.eraseService,
    this.pageSize = 120,
    DateTime Function()? now,
  }) : _now = now ?? DateTime.now;

  final GalleryMirror mirror;

  /// Ticket 27: performs Erase. Null where erasing is not wired up.
  final GalleryEraseService? eraseService;

  /// Ticket 30's clock seam: everything below that reasons about elapsed
  /// time (the sync throttle, the full-scan backstop) reads this instead of
  /// calling [DateTime.now] directly, so a test can drive both without
  /// actually waiting out a 60-second throttle or a 6-hour backstop.
  final DateTime Function() _now;

  /// How long a completed [syncNow] suppresses the next unforced one -
  /// ticket 30's throttle. 60 seconds is short enough that a user who
  /// genuinely wants to check again (the refresh button, which always
  /// forces) never feels blocked, and long enough that GetX recreating this
  /// controller on every navigation back to the gallery does not turn
  /// "glance at another tab and come back" into another full round trip.
  static const Duration syncThrottleWindow = Duration(seconds: 60);

  /// How long a full Local Source scan is allowed to go un-repeated before
  /// [syncNow] forces one anyway, throttle or no - ticket 30's backstop.
  /// See [_fullScanIsDue]'s doc for the tradeoff this interval is the
  /// visible cost of.
  static const Duration fullScanBackstopInterval = Duration(hours: 6);

  /// Optional: a gallery that is only ever read (a test, or a device with no
  /// server configured) works without one.
  final GallerySyncService? syncService;

  /// Optional: drives one full Local Source scan into the mirror alongside
  /// the cloud sync (ticket 15). Null on a platform with no Local Source, or
  /// in a test that has nothing to do with device photos - the device half
  /// of the merged gallery is then simply absent, not broken.
  final LocalScanService? localScanService;

  /// How many items one mirror read pulls in. Comfortably more than a screen
  /// of tiles, so a fast flick usually lands inside an already-loaded page.
  final int pageSize;

  /// Number of items in the gallery, as of the last [reload]. The grid's
  /// item count.
  final RxInt totalCount = 0.obs;

  /// True until the first mirror read completes - a handful of milliseconds,
  /// not a network round trip.
  final RxBool isLoading = true.obs;

  /// True while a delta-feed poll is running in the background.
  final RxBool isSyncing = false.obs;

  /// Set when the last background sync failed. The gallery keeps working from
  /// the mirror regardless - this is information, not an error state.
  final Rxn<String> syncError = Rxn<String>();

  /// The filter currently applied to [totalCount] and every loaded page:
  /// Availability (ticket 15's "filtered to items that are not backed up,
  /// and to Cloud only items"), plus the gallery-metadata feature's optional
  /// capture-date range and Place. Ordering is never affected by any of
  /// them; only membership.
  final Rx<GalleryFilter> filter = Rx<GalleryFilter>(const GalleryFilter());

  /// How many items are Device only, Synced and Cloud only, over the WHOLE
  /// gallery regardless of [filter] - the "one number to trust" summary.
  final Rx<GalleryAvailabilitySummary> summary = Rx<GalleryAvailabilitySummary>(
    const GalleryAvailabilitySummary(deviceOnly: 0, synced: 0, cloudOnly: 0),
  );

  /// The device photo-access grant, as of the last [reload] - ticket 16's
  /// degraded-mode state. [LocalPermissionStatus.unsupported] when there is
  /// no [localScanService] at all, which is every platform without a Local
  /// Source and every test that has nothing to do with device photos; the
  /// view shows no permission UI in that case, exactly as before this
  /// ticket.
  final Rx<LocalPermissionStatus> localPermission =
      Rx<LocalPermissionStatus>(LocalPermissionStatus.unsupported);

  /// Bumped whenever loaded items change, so views can rebuild without the
  /// item map itself having to be observable.
  final RxInt revision = 0.obs;

  final Map<int, GalleryItem> _items = {};
  final Set<int> _loadedPages = {};
  final Set<int> _pagesInFlight = {};

  /// One entry in the month-boundary map [reload] builds from the mirror's
  /// `capturedAt` column: the zero-based [startIndex] at which a given
  /// (year, month) first begins, plus that year and month. Binary-searched by
  /// [knownDateAt] in O(log months) for an instant, synchronous answer to
  /// "what month is under the thumb" - no per-drag async lookup, no page load
  /// required.
  ///
  /// Built in local time (the same `DateTime.fromMillisecondsSinceEpoch(
  /// v * 1000)` conversion the displayed label uses), so a photo taken just
  /// past midnight local on the first of a new month is grouped into that new
  /// month exactly as its label renders it. Empty for a collection not yet
  /// loaded or genuinely empty.
  final List<_MonthBoundary> _boundaries = [];

  /// In-memory cache of [GalleryMirror.lastSyncedAt], primed once by [open]
  /// and kept current by [syncNow] itself. This exists solely so [syncNow]'s
  /// throttle check can be synchronous: [open] fires [syncNow] with
  /// `unawaited`, precisely so opening the gallery never blocks on a sync
  /// (see that call site's own comment), and [isSyncing] must still flip to
  /// `true` before [open] itself returns, exactly as it did before ticket 30
  /// - a caller awaiting [open] and immediately checking [isSyncing]
  /// (`gallery_grid_controller_test.dart`'s "opening does not wait for the
  /// delta feed") must keep seeing that. An `await` on the throttle's own
  /// mirror read, sitting between the call and that flip, would reintroduce
  /// exactly the race this cache exists to close - reading it from memory
  /// instead keeps the decision, and the flip, synchronous.
  int? _cachedLastSyncedAtMillis;

  @override
  void onInit() {
    super.onInit();
    unawaited(open());
  }

  /// Reads the mirror and paints. Does not touch the network; [syncNow] does
  /// that, afterwards.
  Future<void> open() async {
    await reload();
    isLoading.value = false;
    // Primes the throttle cache - see [_cachedLastSyncedAtMillis]'s doc for
    // why this has to happen here, awaited, rather than inside [syncNow]
    // itself. One more indexed, local read alongside everything [reload]
    // already does; nothing here touches the network.
    _cachedLastSyncedAtMillis ??= await mirror.lastSyncedAt();
    // Ticket 17: the content-observer trigger only ever needs to be armed
    // once per controller lifetime, and [open] - unlike [onInit] - is what
    // both production (via [onInit]) and every mirror-seam test actually
    // call, so this is where it lives rather than in [onInit] itself.
    // [LocalScanService.watchForChanges] is idempotent, so a second [open]
    // (there is not one today, but nothing here relies on that) would not
    // double-subscribe.
    localScanService?.watchForChanges(() => unawaited(reload()));
    unawaited(syncNow());
  }

  @override
  void onClose() {
    // Releases ticket 17's observer subscription with this controller's own
    // lifecycle, so it never outlives the grid that asked for it - see
    // [LocalScanService.stopWatchingForChanges]'s doc for why leaving this
    // subscribed would be a leak.
    localScanService?.stopWatchingForChanges();
    super.onClose();
  }

  /// Grid multi-select: ids of the items the user has picked (long-press to
  /// start, tap to add or remove). Keyed on the mirror row id, which is
  /// stable across reloads, so a selection survives scrolling and syncs.
  final RxSet<int> selected = <int>{}.obs;

  /// The subset of [selected] that is an erased Device only row (ticket 27),
  /// which is what decides whether "Back up again" is offered.
  final RxSet<int> selectedErased = <int>{}.obs;

  bool get isSelecting => selected.isNotEmpty;

  void toggleSelected(GalleryItem item) {
    if (selected.remove(item.id)) {
      selectedErased.remove(item.id);
      return;
    }
    selected.add(item.id);
    if (item.erased) {
      selectedErased.add(item.id);
    }
  }

  void clearSelection() {
    selected.clear();
    selectedErased.clear();
  }

  /// The [GalleryItem]s of the current grid selection, resolved through
  /// the mirror by row id. The selection is keyed on the stable row id and
  /// outlives page loads and syncs - which drop the loaded-page cache - so
  /// the cache alone cannot answer this (T044's Share needs every chosen
  /// photo, wherever its page currently sits). In pick order, which the
  /// refine button numbers its pictures by.
  Future<List<GalleryItem>> selectedItems() async {
    final ids = selected.toList();
    final byId = {
      for (final item in await mirror.itemsByIds(ids)) item.id: item
    };
    return [
      for (final id in ids)
        if (byId[id] case final item?) item
    ];
  }

  /// Ticket 27: erases the selection from Seraph and the device. See
  /// [GalleryEraseService.erase].
  Future<EraseResult?> eraseSelected() async {
    final result = await eraseService?.erase(selected.toList());
    clearSelection();
    await reload();
    return result;
  }

  /// Ticket 27: the explicit "back this up again" for erased photos in the
  /// selection. Returns how many were released for upload.
  Future<int> backUpAgainSelected() async {
    final count = await mirror.backUpAgain(selectedErased.toList());
    clearSelection();
    await reload();
    return count;
  }

  /// Ticket 26: how many photos could be freed right now and how many bytes
  /// that reclaims - what the confirmation dialog shows before the user
  /// commits. Null count/zero bytes when there is nothing to free.
  ///
  /// [only] narrows the answer to those item ids (the grid selection); ids
  /// that are not Synced are simply absent from the result.
  Future<({List<int> ids, int bytes})> freeUpPreview(
      {Iterable<int>? only}) async {
    if (localScanService?.localSource == null) {
      return (ids: <int>[], bytes: 0);
    }
    final rows = await mirror.freeableItems(ids: only);
    return (
      ids: [for (final r in rows) r.id],
      bytes: rows.fold<int>(0, (sum, r) => sum + (r.localSize ?? 0)),
    );
  }

  /// Frees [ids] via [LocalScanService.freeUpSpace] (which re-checks that each
  /// is still Synced) and repaints.
  Future<FreeUpResult?> freeUpSpace(List<int> ids) async {
    final result = await localScanService?.freeUpSpace(ids);
    selected.removeAll(ids);
    selectedErased.removeAll(ids);
    await reload();
    return result;
  }

  /// Re-reads the item count and drops every loaded page, so the next build
  /// re-reads what it needs. Called after a sync, or when the set of Gallery
  /// Source Folders changes.
  ///
  /// Named `reload` rather than `refresh` because [GetxController] already has
  /// a `refresh()` that means "rebuild the widgets bound to me" - a different
  /// thing, and one this must not quietly replace.
  Future<void> reload() async {
    final filterValue = filter.value;
    final count = await mirror.totalCount(filter: filterValue);
    _items.clear();
    _loadedPages.clear();
    totalCount.value = count;
    // Build the month-boundary map from the same column the slider's length
    // is derived from, so the scrubber can answer "what month is here"
    // synchronously for every index - including ones whose page has not
    // loaded - with no per-drag async work. See [_boundaries]'s doc for why
    // the local-time conversion happens here in Dart, not in SQL.
    // A ranked (text search) grid is not in date order: no boundaries.
    _boundaries
      ..clear()
      ..addAll(filterValue.ranked
          ? const <_MonthBoundary>[]
          : await _buildMonthBoundaries(filterValue));
    summary.value = await mirror.availabilitySummary();
    localPermission.value = await localScanService?.permissionStatus() ??
        LocalPermissionStatus.unsupported;
    revision.value++;
    await _loadPage(0);
  }

  /// Walks the mirror's `capturedAt` (+ offset) columns once, converting
  /// each value to the capture WALL TIME with the identical conversion the
  /// displayed label uses ([galleryCaptureWallTime] - ADR 0003), and emits a
  /// [_MonthBoundary] whenever the (year, month) changes from the previous
  /// item. Empty for an empty collection; a single entry at index 0 for a
  /// single-month collection.
  Future<List<_MonthBoundary>> _buildMonthBoundaries(
      GalleryFilter filterValue) async {
    final column = await mirror.capturedAtColumn(filter: filterValue);
    final boundaries = <_MonthBoundary>[];
    for (var i = 0; i < column.length; i++) {
      final date = galleryCaptureWallTime(column[i].$1, column[i].$2);
      final last = boundaries.isEmpty ? null : boundaries.last;
      if (last == null || last.year != date.year || last.month != date.month) {
        boundaries.add(
            _MonthBoundary(startIndex: i, year: date.year, month: date.month));
      }
    }
    return boundaries;
  }

  /// Replaces the whole filter and reloads. A no-op if [value] is already
  /// the active filter, so a repeated tap on the same filter chip does not
  /// re-read the mirror for nothing.
  Future<void> setFilter(GalleryFilter value) async {
    if (filter.value == value) {
      return;
    }
    filter.value = value;
    await reload();
  }

  /// Changes only the Availability half of the filter and reloads - what
  /// the app bar's Availability menu does. The date range and Place (the
  /// gallery-metadata feature) are left untouched, since they combine.
  Future<void> setAvailability(GalleryAvailabilityFilter value) async {
    if (filter.value.availability == value) {
      return;
    }
    filter.value = filter.value.copyWith(availability: value);
    await reload();
  }

  /// Sets the capture-date range (inclusive whole days, in capture wall
  /// time - ADR 0003) and reloads. Either end may be null for an open-ended
  /// range; passing both null clears it.
  Future<void> setDateRange(DateTime? from, DateTime? to) async {
    if (from == null && to == null) {
      return clearDateRange();
    }
    filter.value = filter.value
        .copyWith(capturedFrom: from, capturedTo: to, clearDateRange: false);
    await reload();
  }

  /// Removes the date range and reloads.
  Future<void> clearDateRange() async {
    if (filter.value.capturedFrom == null && filter.value.capturedTo == null) {
      return;
    }
    filter.value = filter.value.copyWith(clearDateRange: true);
    await reload();
  }

  /// Sets the Place filter (ticket 06) and reloads.
  Future<void> setPlace(GalleryPlaceFilter place) async {
    if (filter.value.place == place) {
      return;
    }
    filter.value = filter.value.copyWith(place: place);
    await reload();
  }

  /// Removes the Place filter and reloads.
  Future<void> clearPlace() async {
    if (filter.value.place == null) {
      return;
    }
    filter.value = filter.value.copyWith(clearPlace: true);
    await reload();
  }

  /// Clears every part of the filter at once - the "clear filters" action
  /// of the empty-filtered state, restoring the full gallery exactly the
  /// way clearing the Availability filter always has.
  Future<void> clearFilters() async {
    if (!filter.value.isActive) {
      return;
    }
    filter.value = const GalleryFilter();
    await reload();
  }

  /// Runs one delta-feed poll and one Local Source scan, then refreshes from
  /// the mirror. The two run side by side - neither waits on the other - and
  /// each fails independently: a local scan error (permission revoked
  /// mid-run, a platform-channel failure) must not stop the cloud sync or
  /// crash the gallery, and vice versa.
  ///
  /// Failure is not fatal and deliberately not thrown: a gallery with no
  /// network, or no device access, shows what the mirror holds, which is the
  /// whole point of there being a mirror.
  ///
  /// **Ticket 30's throttle:** unless [force] is set, a call within
  /// [syncThrottleWindow] of the last completed sync returns immediately -
  /// no cloud request, no Local Source touched, [isSyncing] never flips.
  /// This is what makes GetX recreating this controller on every navigation
  /// back to the gallery (`fenix: true`, see the class doc) cheap: the
  /// mirror is already current, and re-reading it in [reload] is a fast
  /// indexed query regardless, but a *new* poll and scan on every glance
  /// back at the gallery is exactly the 30-second stall this ticket exists
  /// to remove. [force] is for the two callers that must bypass this
  /// unconditionally: the app bar's refresh button and
  /// [requestLocalPermission] (a newly granted or widened selection must
  /// show up immediately, never wait out the window).
  ///
  /// Forcing also always runs a full Local Source scan rather than
  /// [LocalScanService.incrementalScan] - see [_fullScanIsDue]'s doc for why
  /// "the caller asked for a fresh look" belongs on that list alongside cold
  /// start and the backstop interval.
  Future<void> syncNow({bool force = false}) async {
    final service = syncService;
    final scanner = localScanService;
    if ((service == null && scanner == null) || isSyncing.value) {
      return;
    }

    final now = _now();
    if (!force) {
      // Reads the in-memory cache, never the mirror directly - see
      // [_cachedLastSyncedAtMillis]'s doc for why this decision must stay
      // synchronous. [open] primes it before this can ever run unset; the
      // fallback below only matters for a [syncNow] called on a controller
      // that was somehow never opened, which is not a path production takes.
      final lastSyncedAt =
          _cachedLastSyncedAtMillis ??= await mirror.lastSyncedAt();
      final elapsed = now.millisecondsSinceEpoch - lastSyncedAt;
      if (lastSyncedAt != 0 && elapsed < syncThrottleWindow.inMilliseconds) {
        return;
      }
    }

    isSyncing.value = true;
    try {
      final runFullScan = force || await _fullScanIsDue(scanner);
      await Future.wait([
        _runCloudSync(service),
        _runLocalScan(scanner, full: runFullScan),
      ]);
      // Reading the mirror back and persisting the throttle watermark are
      // themselves guarded, on top of [_runCloudSync]/[_runLocalScan] each
      // already guarding their own work: this method's whole contract is
      // "failure is not fatal and deliberately not thrown" (see the class
      // doc above), and an unawaited [syncNow] (exactly how [open] calls it)
      // has no caller left to catch an exception escaping here - it would
      // surface as an unhandled error with nothing to show for it, rather
      // than the mirror simply keeping whatever the cloud/local steps above
      // just produced.
      try {
        await reload();
        await mirror.recordSyncedAt(now.millisecondsSinceEpoch);
        _cachedLastSyncedAtMillis = now.millisecondsSinceEpoch;
      } catch (_) {
        // Next call's throttle check falls back to whatever
        // [_cachedLastSyncedAtMillis] already held (unchanged here), so a
        // transient failure right at this last step costs a sync's worth of
        // one throttle-window latency, never correctness.
      }
    } finally {
      isSyncing.value = false;
    }
  }

  /// Ticket 16's "changing the grant while the app is running is picked up
  /// without requiring a restart", reconciled with ticket 30's throttle:
  /// [GalleryView]'s resume handler calls this instead of [syncNow]
  /// directly, because the throttle alone has no way to know the device
  /// photo-access grant changed while the app was backgrounded - it only
  /// ever looks at elapsed time. This re-reads [LocalScanService.
  /// permissionStatus] itself, compares it against [localPermission] (the
  /// grant as of the last completed sync), and forces - bypassing the
  /// throttle and running a full scan - exactly when they differ. Returning
  /// from system Settings, or the extended-selection picker, with a new
  /// grant is therefore never swallowed by a resume that happens to land
  /// inside the throttle window; a resume with no grant change is throttled
  /// exactly like any other [syncNow] call.
  Future<void> syncOnResume() async {
    final scanner = localScanService;
    if (scanner == null) {
      await syncNow();
      return;
    }
    final currentPermission = await scanner.permissionStatus();
    final permissionChanged = currentPermission != localPermission.value;
    await syncNow(force: permissionChanged);
  }

  /// Whether [syncNow] should run [LocalScanService.scan] (full) rather than
  /// [LocalScanService.incrementalScan] this time - true when, and only
  /// when no full scan has ever completed, or the last one predates
  /// [fullScanBackstopInterval]. [GalleryMirror.lastFullScanAt] answers
  /// both at once: `0` covers a genuine cold start *and* an app upgraded
  /// from before ticket 30's watermark existed (no row at all), and either
  /// way the right answer is "run one now".
  ///
  /// **Deliberately not also checking [GalleryMirror.localGeneration] for
  /// `0`**, even though the ticket this method implements
  /// (`.scratch/gallery-mode/issues/30-gallery-sync-latency-on-open-and-resume.md`)
  /// names that as its cold-start signal: [LocalScanService.scan] primes
  /// that watermark from [LocalSource.currentGeneration] after every full
  /// scan, including the very first one, and nothing about this codebase
  /// guarantees a platform's generation counter is ever non-zero - a fresh
  /// MediaStore instance reporting `0`, or a test's fake source left at its
  /// default, both prime the watermark AT `0` after a full scan that
  /// genuinely happened. Treating `0` there as "never scanned" would then
  /// force a full scan on *every* subsequent sync forever on such a
  /// platform - silently defeating this entire ticket for it. This
  /// ticket's own watermark, set only by a full scan actually completing
  /// (see [GalleryMirror.recordFullScanAt]'s doc), does not have that
  /// failure mode.
  ///
  /// This is ticket 17's governing rule turned into an actual schedule
  /// rather than removed: a full scan is still the only path that ever
  /// removes or demotes a device row (see [GalleryMirror.applyLocalScan]),
  /// so a device photo deleted outside the app can linger in the mirror -
  /// wrongly shown as still present - until whichever of these fires first,
  /// or a forced sync runs one sooner. That staleness window, at most
  /// [fullScanBackstopInterval], is this ticket's accepted tradeoff for not
  /// paying a full MediaStore scan's cost on every gallery open and resume;
  /// [LocalScanService.incrementalScan] cannot see deletions at all (its own
  /// doc explains why), so nothing short of a full scan could ever close
  /// this window to zero without giving up the latency win entirely.
  Future<bool> _fullScanIsDue(LocalScanService? scanner) async {
    if (scanner == null) {
      return false;
    }
    final lastFullScanAt = await mirror.lastFullScanAt();
    if (lastFullScanAt == 0) {
      return true;
    }
    final elapsed = _now().millisecondsSinceEpoch - lastFullScanAt;
    return elapsed >= fullScanBackstopInterval.inMilliseconds;
  }

  Future<void> _runCloudSync(GallerySyncService? service) async {
    if (service == null) {
      return;
    }
    try {
      await service.sync();
      syncError.value = null;
    } catch (e) {
      syncError.value = '$e';
    }
  }

  Future<void> _runLocalScan(LocalScanService? scanner,
      {required bool full}) async {
    if (scanner == null) {
      return;
    }
    try {
      if (full) {
        await scanner.scan();
        await mirror.recordFullScanAt(_now().millisecondsSinceEpoch);
      } else {
        await scanner.incrementalScan();
      }
    } catch (_) {
      // Surfacing this to the user - e.g. "can't see the rest of your
      // photos" under a partial permission grant - is ticket 16's job (see
      // [localPermission]). Here the mirror simply keeps whatever the last
      // successful scan produced. A failed full scan also does not record
      // [GalleryMirror.recordFullScanAt] - see that method's doc for why.
    }
  }

  /// Asks for device photo access - or, under an existing partial grant,
  /// for more of it (Android 14 re-opens its selected-photos picker rather
  /// than the original dialog once some access already exists). A no-op on
  /// a platform with no Local Source.
  ///
  /// The explanation the user is owed (ticket 16's first criterion) is
  /// [GalleryView]'s job, shown before this is ever called - this method is
  /// only the request itself. Always followed by a forced [syncNow], so a
  /// newly granted or widened selection shows up immediately - bypassing
  /// both ticket 30's throttle and its incremental-scan default - rather
  /// than waiting for the next unforced sync.
  Future<void> requestLocalPermission() async {
    final scanner = localScanService;
    if (scanner == null) {
      return;
    }
    localPermission.value = await scanner.requestPermission();
    await syncNow(force: true);
  }

  /// Opens the platform's settings screen for this app's permissions - the
  /// only reliable route from a partial grant to full access on Android. A
  /// no-op on a platform with no Local Source.
  Future<void> openLocalPermissionSettings() async {
    final scanner = localScanService;
    if (scanner == null) {
      return;
    }
    await scanner.openAppSettings();
  }

  /// The item at [index] in Capture Date order, newest first - or null if its
  /// page has not been read yet. Asking for a missing index schedules the
  /// read; the caller is expected to rebuild on [revision].
  GalleryItem? itemAt(int index) {
    final item = _items[index];
    if (item == null) {
      ensureLoaded(index);
    }
    return item;
  }

  /// Schedules a read of the page containing [index], if it is not loaded or
  /// already being read. Safe to call from a build method.
  void ensureLoaded(int index) {
    if (index < 0 || index >= totalCount.value) {
      return;
    }
    final page = index ~/ pageSize;
    if (_loadedPages.contains(page) || _pagesInFlight.contains(page)) {
      return;
    }
    unawaited(_loadPage(page));
  }

  /// Schedules reads covering every index in [first]..[last] inclusive, so a
  /// visible range spanning a page boundary loads both halves.
  void ensureRangeLoaded(int first, int last) {
    if (last < first) {
      return;
    }
    final firstPage = (first < 0 ? 0 : first) ~/ pageSize;
    final lastPage =
        (last >= totalCount.value ? totalCount.value - 1 : last) ~/ pageSize;
    for (var page = firstPage; page <= lastPage; page++) {
      ensureLoaded(page * pageSize);
    }
  }

  Future<void> _loadPage(int page) async {
    if (_pagesInFlight.contains(page)) {
      return;
    }
    _pagesInFlight.add(page);
    try {
      final offset = page * pageSize;
      final rows = await mirror.queryItems(
        offset: offset,
        limit: pageSize,
        filter: filter.value,
      );
      for (var i = 0; i < rows.length; i++) {
        _items[offset + i] = rows[i];
      }
      _loadedPages.add(page);
      revision.value++;
    } finally {
      _pagesInFlight.remove(page);
    }
  }

  /// The Capture Date (month granularity) at [index] in the grid's order,
  /// answered synchronously from the month-boundary map [reload] built - or
  /// null before the first reload completes, for an empty collection, or for
  /// an index outside `[0, totalCount)`.
  ///
  /// This is what the date scrubber and the floating month heading ask: the
  /// user is dragging through thousands of items and wants to know where in
  /// history they are, instantly, with no `…` placeholder and no page load.
  /// The boundary map is built in local time so the answer can never disagree
  /// with the label a tile at that index would render.
  DateTime? knownDateAt(int index) {
    if (index < 0 || index >= totalCount.value) {
      return null;
    }
    final boundaries = _boundaries;
    if (boundaries.isEmpty) {
      return null;
    }
    // Binary search for the largest startIndex <= index.
    var lo = 0;
    var hi = boundaries.length - 1;
    while (lo < hi) {
      final mid = lo + (hi - lo + 1) ~/ 2;
      if (boundaries[mid].startIndex <= index) {
        lo = mid;
      } else {
        hi = mid - 1;
      }
    }
    final b = boundaries[lo];
    return DateTime(b.year, b.month);
  }
}

/// The month-boundary record [GalleryGridController._boundaries] holds - see
/// [GalleryGridController.knownDateAt] for the contract.
class _MonthBoundary {
  const _MonthBoundary({
    required this.startIndex,
    required this.year,
    required this.month,
  });

  final int startIndex;
  final int year;
  final int month;
}
