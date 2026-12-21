import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_image_loader.dart';
import 'package:seraph_app/src/gallery/gallery_item_display.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_people_view.dart';
import 'package:seraph_app/src/gallery/gallery_search_controller.dart';
import 'package:seraph_app/src/gallery/gallery_source_folders_view.dart';
import 'package:seraph_app/src/gallery/gallery_tile.dart';
import 'package:seraph_app/src/gallery/local/local_image_loader.dart';
import 'package:seraph_app/src/gallery/local/local_source.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

/// Gallery Mode: the user's photos in Seraph, as a grid of thumbnails ordered
/// by Capture Date, newest first, scrolling back through the whole
/// collection.
///
/// Everything on screen comes from the local mirror, so scrolling is a
/// sequence of indexed SQLite reads and never a network round trip. See
/// [GalleryGridController] for why the item count is fixed on open and why
/// unloaded tiles are placeholders of the same size rather than absent.
///
/// There is nothing here to upload with, and no device-side control of any
/// kind: on every platform this build ships to, every Gallery Item is *Cloud
/// only* and nothing can yet put a photo into Seraph from the gallery. An
/// affordance for something the platform cannot do is worse than its absence.
class GalleryView extends StatefulWidget {
  static const routeName = '/gallery';

  const GalleryView({super.key});

  @override
  State<GalleryView> createState() => _GalleryViewState();
}

class _GalleryViewState extends State<GalleryView> with WidgetsBindingObserver {
  static const double _spacing = 2;

  /// Target tile size in logical pixels. The grid picks whatever column count
  /// gets closest to it, so a phone gets three or four columns and a desktop
  /// window gets as many as it has room for.
  static const double _targetTileExtent = 140;

  final GalleryGridController controller = Get.find();
  final GalleryImageLoader loader = Get.find();
  final LocalImageLoader localLoader = Get.find();
  final ScrollController _scroll = ScrollController();

  /// Null where AI search is not wired (tests, builds without it).
  final GallerySearchController? _search =
      Get.isRegistered<GallerySearchController>()
          ? Get.find<GallerySearchController>()
          : null;

  /// Index of the first tile in the topmost visible row - what the date
  /// heading reports on.
  final ValueNotifier<int> _firstVisibleIndex = ValueNotifier<int>(0);

  Worker? _aiWorker;

  /// The app-bar title is the search field while this is true.
  bool _searching = false;
  final TextEditingController _searchText = TextEditingController();

  /// True while a submitted query is being understood (FR-016): the app bar
  /// shows it, so the wait is not a frozen search button.
  bool _understanding = false;

  int _crossAxisCount = 3;
  double _rowExtent = 1;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScroll);
    WidgetsBinding.instance.addObserver(this);
    // Re-probed on every open: hidden again if the server says ai-unavailable.
    _search?.probe();
    // Without AI there is no AI filter: drop it if the server goes away.
    _aiWorker = _search == null
        ? null
        : ever(_search.available, (available) {
            if (available == false) {
              controller
                  .setFilter(controller.filter.value.copyWith(clearAi: true));
            }
          });
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _scroll.removeListener(_onScroll);
    _aiWorker?.dispose();
    _searchText.dispose();
    _scroll.dispose();
    _firstVisibleIndex.dispose();
    super.dispose();
  }

  /// Ticket 16's "changing the grant while the app is running is picked up
  /// without requiring a restart": the only route to changing photo access
  /// mid-session is leaving the app (system Settings, the extended-selection
  /// picker) and coming back, which is exactly a resume. [syncOnResume] -
  /// not [syncNow] directly - is what upholds that under ticket 30's
  /// throttle: it re-checks the grant itself and forces past the throttle
  /// when the grant changed, so a resume landing inside the throttle window
  /// still picks up a permission change instead of being swallowed by it. A
  /// resume with no grant change is throttled exactly like any other call.
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) {
      unawaited(controller.syncOnResume());
    }
  }

  void _onScroll() {
    if (!_scroll.hasClients || _rowExtent <= 0) {
      return;
    }
    final row = (_scroll.offset / _rowExtent).floor().clamp(0, 1 << 30);
    final index = row * _crossAxisCount;
    if (_firstVisibleIndex.value != index) {
      _firstVisibleIndex.value = index;
    }
  }

  void _openFolders() {
    Get.toNamed(GallerySourceFoldersView.routeName);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: seraphAppBar(context,
          name: 'Gallery',
          routeName: GalleryView.routeName,
          title: _searching
              ? Row(
                  children: [
                    Expanded(
                      child: TextField(
                        controller: _searchText,
                        autofocus: true,
                        textInputAction: TextInputAction.search,
                        decoration: const InputDecoration(
                            hintText: 'Search photos',
                            border: InputBorder.none),
                        onSubmitted: _submitSearch,
                      ),
                    ),
                    // FR-016: understanding a query takes a moment, and the
                    // user has to be able to see that it is working.
                    if (_understanding)
                      const Padding(
                        padding: EdgeInsets.only(left: 12),
                        child: SizedBox(
                          width: 18,
                          height: 18,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        ),
                      ),
                  ],
                )
              : null,
          actions: [
            if (_search != null)
              Obx(() => _search.available.value == true
                  ? IconButton(
                      icon: Icon(_searching ? Icons.close : Icons.search),
                      tooltip: _searching ? 'Close search' : 'Search photos',
                      onPressed: () => _searching
                          ? setState(() => _searching = false)
                          : _openSearch(),
                    )
                  : const SizedBox.shrink()),
            Obx(() {
              final filter = controller.filter.value;
              final ai = _search?.available.value == true;
              return PopupMenuButton<String>(
                tooltip: 'Filter',
                icon: Badge(
                  isLabelVisible: filter.activeCount > 0,
                  label: Text('${filter.activeCount}'),
                  child: const Icon(Icons.filter_list),
                ),
                onSelected: (value) => switch (value) {
                  'people' => _pickPerson(),
                  'tag' => _pickTag(),
                  'place' => _pickPlace(),
                  'date' => _pickDateRange(),
                  'backup' => _pickAvailability(),
                  _ => controller.clearFilters(),
                },
                itemBuilder: (context) => [
                  if (ai)
                    const PopupMenuItem(
                        value: 'people', child: Text('People…')),
                  if (ai)
                    const PopupMenuItem(value: 'tag', child: Text('Tag…')),
                  const PopupMenuItem(value: 'place', child: Text('Place…')),
                  const PopupMenuItem(value: 'date', child: Text('Date…')),
                  const PopupMenuItem(
                      value: 'backup', child: Text('Backup status…')),
                  if (filter.isActive)
                    const PopupMenuItem(
                        value: 'clear', child: Text('Clear filters')),
                ],
              );
            }),
            Obx(() {
              final ai = _search?.available.value == true;
              final syncing = controller.isSyncing.value;
              return PopupMenuButton<String>(
                tooltip: 'More',
                icon: syncing
                    ? const SizedBox(
                        width: 18,
                        height: 18,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.more_vert),
                onSelected: (value) => switch (value) {
                  'refresh' =>
                    // Forced (ticket 30): a manual tap is the user explicitly
                    // asking for a fresh look, so this bypasses both the
                    // throttle and the incremental-scan default rather than
                    // possibly doing nothing at all if pressed again soon
                    // after the gallery opened.
                    controller.syncNow(force: true),
                  'folders' => _openFolders(),
                  _ => Get.toNamed(GalleryPeopleView.routeName),
                },
                itemBuilder: (context) => [
                  PopupMenuItem(
                    value: 'refresh',
                    enabled: !syncing,
                    child: Text(syncing
                        ? 'Checking for new photos…'
                        : 'Check for new photos'),
                  ),
                  const PopupMenuItem(
                      value: 'folders', child: Text('Gallery folders')),
                  if (ai)
                    const PopupMenuItem(
                        value: 'people', child: Text('Manage people')),
                ],
              );
            }),
          ]),
      body: Column(
        children: [
          _SelectionBar(
              controller: controller,
              onShare: _shareSelected,
              onFreeUp: _freeUpSelected,
              onErase: _eraseSelected,
              onBackUpAgain: _backUpAgainSelected),
          _LocalPermissionBanner(controller: controller),
          _SummaryBar(controller: controller),
          _FilterChipsBar(
              controller: controller,
              search: _search,
              loader: loader,
              onEditText: _openSearch,
              onDropFilter: _dropFilterAndReSearch),
          Expanded(
            child: Obx(() {
              if (controller.isLoading.value) {
                return const Center(child: CircularProgressIndicator());
              }
              if (controller.totalCount.value == 0) {
                if (controller.filter.value.isActive) {
                  return _EmptyFilterResult(
                    onClearFilter: controller.clearFilters,
                  );
                }
                return _EmptyGallery(
                  isSyncing: controller.isSyncing.value,
                  syncError: controller.syncError.value,
                  onChooseFolders: _openFolders,
                );
              }
              return _buildGrid(context);
            }),
          ),
        ],
      ),
    );
  }

  /// Ticket 27: Erase, behind a warning that says plainly what is
  /// unrecoverable. Deliberately a different dialog, colour and wording from
  /// every other action here - nothing else in the app deletes from Seraph.
  Future<void> _eraseSelected() async {
    final count = controller.selected.length;
    final messenger = ScaffoldMessenger.of(context);
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        icon: Icon(Icons.warning_amber_rounded,
            color: Theme.of(ctx).colorScheme.error),
        title: Text('Erase $count ${count == 1 ? 'photo' : 'photos'}?'),
        content: const Text(
            'This permanently deletes the selected photos from Seraph. '
            'Seraph has no trash - the Seraph copy CANNOT be recovered.\n\n'
            'Copies on this device move to the Android trash, where they can '
            'be restored for 30 days (a restored photo stays on this device '
            'only and is not backed up again unless you ask).'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('Cancel')),
          FilledButton(
              style: FilledButton.styleFrom(
                  backgroundColor: Theme.of(ctx).colorScheme.error,
                  foregroundColor: Theme.of(ctx).colorScheme.onError),
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('Erase permanently')),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    final result = await controller.eraseSelected();
    if (result == null) {
      return;
    }
    final failure = result.failure;
    messenger.showSnackBar(SnackBar(
      content: Text(failure != null
          ? 'Erase stopped after ${result.erased}: $failure'
          : result.cancelled
              ? 'Erased ${result.erased} from Seraph. The device copies '
                  'were kept and will not be backed up again.'
              : 'Erased ${result.erased}.'),
    ));
  }

  /// Ticket 27: "back this up again" for erased photos - confirmed because it
  /// reverses a deliberate Erase and starts uploading to Seraph.
  Future<void> _backUpAgainSelected() async {
    final count = controller.selectedErased.length;
    final messenger = ScaffoldMessenger.of(context);
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('Back up ${count == 1 ? 'this photo' : '$count photos'} '
            'again?'),
        content: const Text(
            'These photos were erased from Seraph and kept on this device. '
            'Backing them up again uploads fresh copies to Seraph.'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('Cancel')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('Back up again')),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    await controller.backUpAgainSelected();
    messenger.showSnackBar(
        const SnackBar(content: Text('Queued for backup at the next sync.')));
  }

  /// The selection bar's Share (T044, FR-016): the Share Sheet for every
  /// selected Gallery Item, targets built as in T023 (the shared builder
  /// [shareTargetForGalleryItem] the photo viewer uses too). A single
  /// selection keeps FR-015's existing-share behaviour. Rows the mirror no
  /// longer holds (erased and dropped elsewhere) resolve to nothing and are
  /// simply not shared.
  Future<void> _shareSelected() async {
    final items = await controller.selectedItems();
    if (!mounted || items.isEmpty) {
      return;
    }
    final shareController = Get.find<ShareController>();
    final targets = items.map(shareTargetForGalleryItem).toList();
    await showShareSheet(
      context,
      targets,
      existingShareId:
          targets.length == 1 && targets.single.serverPath != null
              ? shareController.getShareFor(targets.single.serverPath!)
              : null,
    );
  }

  Future<void> _freeUpSelected() => _freeUpSpace(controller.selected.toSet());

  /// Ticket 26: offers to trash the device copies of every photo Seraph holds,
  /// showing how much space that reclaims before anything happens. The
  /// photos stay in the gallery as Cloud only, and the system trash keeps
  /// them recoverable for thirty days.
  Future<void> _freeUpSpace(Set<int> only) async {
    final preview = await controller.freeUpPreview(only: only);
    if (!mounted) {
      return;
    }
    final messenger = ScaffoldMessenger.of(context);
    if (preview.ids.isEmpty) {
      messenger.showSnackBar(const SnackBar(
          content:
              Text('None of the selected photos is a backed-up photo on this '
                  'device.')));
      return;
    }
    final mb = (preview.bytes / (1024 * 1024)).toStringAsFixed(1);
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Free up space'),
        content: Text(
            'Move ${preview.ids.length} backed-up photos ($mb MB) from this '
            'device to the trash? They stay in your gallery and in Seraph, and '
            'can be restored from the trash for 30 days.'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('Cancel')),
          FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('Free up space')),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    final result = await controller.freeUpSpace(preview.ids);
    if (result != null && result.freed > 0) {
      messenger.showSnackBar(
          SnackBar(content: Text('Freed ${result.freed} photos.')));
    }
  }

  /// The date-range action (the gallery-metadata feature): the year jump
  /// dialog - quick month selection within a chosen year, or Flutter's own
  /// `showDateRangePicker` (via "Custom range…") for an arbitrary range -
  /// storing the picked days as the filter's capture-date range. Reopening
  /// preselects the active range.
  Future<void> _pickDateRange() async {
    final current = controller.filter.value;
    final initial = current.capturedFrom != null && current.capturedTo != null
        ? DateTimeRange(start: current.capturedFrom!, end: current.capturedTo!)
        : null;
    final picked = await showDialog<DateTimeRange>(
      context: context,
      builder: (_) => _DateRangeDialog(initialRange: initial),
    );
    if (picked != null) {
      await controller.setDateRange(picked.start, picked.end);
    }
  }

  /// The backup-status action: the existing Availability options in a dialog,
  /// the active one ticked.
  Future<void> _pickAvailability() async {
    final current = controller.filter.value.availability;
    final picked = await showDialog<GalleryAvailabilityFilter>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('Backup status'),
        children: [
          for (final (value, label) in const [
            (GalleryAvailabilityFilter.all, 'All photos'),
            (GalleryAvailabilityFilter.notBackedUp, 'Not backed up'),
            (GalleryAvailabilityFilter.cloudOnly, 'Cloud only'),
          ])
            ListTile(
              title: Text(label),
              trailing: value == current ? const Icon(Icons.check) : null,
              onTap: () => Navigator.pop(ctx, value),
            ),
        ],
      ),
    );
    if (picked != null) {
      await controller.setAvailability(picked);
    }
  }

  /// The people action: pick a face in the dialog and ADD it to the people
  /// the search already requires - "Anna and Ben" means both, so picking a
  /// second person while one is chosen narrows the search further rather
  /// than swapping who is searched for (US2 scenario 3). Picking an
  /// already-required person changes nothing: no duplicate pill, no re-search.
  /// (The People screen's own tile keeps its single-person behaviour: it sets
  /// exactly that one person.)
  Future<void> _pickPerson() async {
    final search = _search;
    if (search == null) {
      return;
    }
    final picked = await showDialog<GalleryPerson>(
      context: context,
      builder: (_) => _PeopleDialog(search: search, loader: loader),
    );
    if (picked == null) {
      return;
    }
    final ai = controller.filter.value.ai;
    final required = ai?.persons ?? const <GalleryPerson>[];
    if (required.any((p) => p.id == picked.id)) {
      return; // already required: picking changes nothing
    }
    final ok = await search.applyAi(controller,
        text: ai?.text,
        tag: ai?.tag,
        persons: [
          ...required,
          picked,
        ],
        query: ai?.query);
    if (!ok && mounted) {
      ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Could not load that person')));
    }
  }

  /// The tag action: pick a tag in the dialog, then the grid is restricted
  /// to it together with the current text and people.
  Future<void> _pickTag() async {
    final search = _search;
    if (search == null) {
      return;
    }
    final picked = await showDialog<String>(
      context: context,
      builder: (_) => _TagDialog(search: search),
    );
    final ai = controller.filter.value.ai;
    if (picked == null) {
      return;
    }
    final ok = await search.applyAi(
        controller,
        text: ai?.text,
        tag: picked,
        persons: ai?.persons,
        query: ai?.query);
    if (!ok && mounted) {
      ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Could not load that tag')));
    }
  }

  /// Shows the search field in the app bar, prefilled with the query as it
  /// was typed (FR-014) - not with the visual description the parse left over.
  void _openSearch() {
    final ai = controller.filter.value.ai;
    _searchText.text = ai?.query ?? ai?.text ?? '';
    setState(() => _searching = true);
  }

  /// Sends the typed query to be understood and applies what comes back as
  /// pills, or - when it cannot be understood - the whole query as one text
  /// pill (FR-015).
  Future<void> _submitSearch(String value) async {
    final search = _search;
    final query = value.trim();
    if (search == null || query.isEmpty) {
      return;
    }
    setState(() => _understanding = true);
    final result = await search.ask(controller, query);
    if (!mounted) {
      return;
    }
    setState(() => _understanding = false);
    if (result.superseded) {
      // A newer query has taken over; this one is not what is on screen.
      return;
    }
    if (!result.succeeded) {
      ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Could not search photos')));
      return;
    }
    setState(() => _searching = false);
    if (result.searchedAsPlainText) {
      ScaffoldMessenger.of(context).showSnackBar(const SnackBar(
          content: Text('Searched as plain text')));
    }
    // US4 / FR-002: whatever the server could not resolve - and every
    // typed name that matched more than one Person - is told back in ONE
    // message - never dropped in silence. The rest of the search, including
    // the ambiguous Persons' pills, has already applied above.
    final unresolved = _unresolvedMessage(result.unresolvedPeople,
        result.unresolvedPlace, result.ambiguousPeople);
    if (unresolved != null) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(unresolved)));
    }
  }

  /// The US4 report for everything the search could not resolve cleanly:
  /// people as `No person called "Zoe"`, a place as `No photos taken in a
  /// place called "Atlantis"`, and a name that matched several Persons as
  /// `"Anna" matched Anna Smith and Anna Jones` (FR-002) - all in ONE
  /// combined message. Null when there is nothing to report.
  static String? _unresolvedMessage(List<String> people, String? place,
      List<GalleryAmbiguousName> ambiguous) {
    final parts = <String>[
      if (people.isNotEmpty)
        'No person called ${people.map((p) => '"$p"').join(' and ')}',
      if (place != null) 'No photos taken in a place called "$place"',
      for (final a in ambiguous)
        '"${a.name}" matched ${a.persons.join(' and ')}',
    ];
    if (parts.isEmpty) {
      return null;
    }
    // Joined, the later parts read as continuations of one sentence; each
    // part keeps its own wording on its own.
    return [
      parts.first,
      for (final part in parts.skip(1))
        '${part[0].toLowerCase()}${part.substring(1)}',
    ].join(' and ');
  }

  /// Drops one of the plain filters and searches again with what is left, so
  /// the server's hit list stops including what the removed pill excluded
  /// (FR-013: the results follow the pills without retyping anything).
  ///
  /// The filter goes first: [GallerySearchController.applyAi] sends whatever
  /// the filter holds, so searching before the pill is gone would send the
  /// very part the user just removed.
  Future<void> _dropFilterAndReSearch({required bool place}) async {
    final ai = controller.filter.value.ai;
    if (place) {
      await controller.clearPlace();
    } else {
      await controller.clearDateRange();
    }
    final search = _search;
    if (ai == null || search == null) {
      return;
    }
    await search.applyAi(controller,
        text: ai.text,
        tag: ai.tag,
        persons: ai.persons,
        query: ai.query);
  }

  /// The place-search action (ticket 06): opens the suggestion dialog over
  /// the mirror's own places; picking one sets the Place filter.
  Future<void> _pickPlace() async {
    final picked = await showDialog<GalleryPlaceFilter>(
      context: context,
      builder: (_) => _PlaceSearchDialog(mirror: controller.mirror),
    );
    if (picked != null) {
      await controller.setPlace(picked);
    }
  }

  Widget _buildGrid(BuildContext context) {
    return LayoutBuilder(builder: (context, constraints) {
      final cross = _columnsFor(constraints.maxWidth);
      final tileExtent =
          (constraints.maxWidth - _spacing * (cross - 1)) / cross;
      _crossAxisCount = cross;
      _rowExtent = tileExtent + _spacing;

      final decodeWidth =
          (tileExtent * MediaQuery.devicePixelRatioOf(context)).round();

      return Stack(
        children: [
          Obx(() {
            // Reading revision is what makes the grid rebuild when a page of
            // the mirror has been read; the item count deliberately does not
            // change when that happens.
            controller.revision.value;
            // Subscribes the grid to selection changes; the per-tile
            // check is read lazily in itemBuilder, outside this Obx.
            controller.selected.length;
            final total = controller.totalCount.value;
            return GridView.builder(
              controller: _scroll,
              padding: EdgeInsets.zero,
              gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
                crossAxisCount: cross,
                mainAxisSpacing: _spacing,
                crossAxisSpacing: _spacing,
              ),
              itemCount: total,
              itemBuilder: (context, index) {
                final item = controller.itemAt(index);
                return GestureDetector(
                  onTap: () => controller.isSelecting
                      ? (item == null ? null : controller.toggleSelected(item))
                      : _openPhoto(index),
                  onLongPress: item == null
                      ? null
                      : () => controller.toggleSelected(item),
                  child: GalleryTile(
                    item: item,
                    selected:
                        item != null && controller.selected.contains(item.id),
                    loader: loader,
                    localLoader: localLoader,
                    decodeWidth: decodeWidth,
                  ),
                );
              },
            );
          }),
          // A ranked (text search) grid is not in date order: no date to show.
          Obx(() => controller.filter.value.ranked
              ? const SizedBox.shrink()
              : Positioned(
                  top: 8,
                  left: 0,
                  right: 0,
                  child: Center(
                    child: _DateHeading(
                      controller: controller,
                      index: _firstVisibleIndex,
                    ),
                  ),
                )),
          Obx(() => controller.filter.value.ranked
              ? const SizedBox.shrink()
              : Positioned(
                  top: 0,
                  bottom: 0,
                  right: 0,
                  child: GalleryDateScrubber(
                    controller: controller,
                    scrollController: _scroll,
                    indexAtFraction: (fraction) => _indexAtFraction(fraction),
                  ),
                )),
        ],
      );
    });
  }

  int _columnsFor(double width) {
    final columns = (width / _targetTileExtent).round();
    return columns < 2 ? 2 : columns;
  }

  /// Which item a given fraction of the way down the whole grid lands on.
  /// The scrubber needs this to answer "what date is under my thumb" without
  /// waiting for the scroll to happen first.
  int _indexAtFraction(double fraction) {
    final total = controller.totalCount.value;
    if (total <= 0) {
      return 0;
    }
    final rows = (total / _crossAxisCount).ceil();
    final row = (fraction.clamp(0.0, 1.0) * (rows - 1)).round();
    final index = row * _crossAxisCount;
    return index >= total ? total - 1 : index;
  }

  void _openPhoto(int index) {
    Get.toNamed('${GalleryPhotoViewerView.routeName}?index=$index');
  }
}

/// The floating "August 2026" heading. Month granularity: finer churns on
/// every flick, coarser loses a year of resolution.
class _DateHeading extends StatelessWidget {
  const _DateHeading({required this.controller, required this.index});

  final GalleryGridController controller;
  final ValueNotifier<int> index;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return ValueListenableBuilder<int>(
      valueListenable: index,
      builder: (context, value, _) => Obx(() {
        controller.revision.value;
        final date = controller.knownDateAt(value);
        if (date == null) {
          // Before the first reload completes (or an empty gallery): stay out
          // of the way rather than flashing a wrong month. The date is
          // otherwise always available synchronously from the boundary map.
          return const SizedBox.shrink();
        }
        return Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          decoration: BoxDecoration(
            color: theme.colorScheme.surface.withValues(alpha: 0.85),
            borderRadius: BorderRadius.circular(16),
          ),
          child: Text(
            galleryMonthLabel(date),
            style: theme.textTheme.labelLarge,
          ),
        );
      }),
    );
  }
}

/// Jump to a point in time.
///
/// Dragging the handle moves the grid directly rather than animating to it,
/// and reports the month under the thumb as it goes, so reaching photos from
/// three years ago is a gesture rather than three minutes of flicking.
class GalleryDateScrubber extends StatefulWidget {
  const GalleryDateScrubber({
    super.key,
    required this.controller,
    required this.scrollController,
    required this.indexAtFraction,
  });

  final GalleryGridController controller;
  final ScrollController scrollController;
  final int Function(double fraction) indexAtFraction;

  @override
  State<GalleryDateScrubber> createState() => _GalleryDateScrubberState();
}

class _GalleryDateScrubberState extends State<GalleryDateScrubber> {
  static const double _trackWidth = 32;
  static const double _handleHeight = 44;

  bool _dragging = false;
  double _fraction = 0;

  @override
  void initState() {
    super.initState();
    widget.scrollController.addListener(_onScroll);
  }

  @override
  void dispose() {
    widget.scrollController.removeListener(_onScroll);
    super.dispose();
  }

  void _onScroll() {
    if (_dragging || !widget.scrollController.hasClients) {
      return;
    }
    final max = widget.scrollController.position.maxScrollExtent;
    final fraction = max <= 0 ? 0.0 : widget.scrollController.offset / max;
    setState(() => _fraction = fraction.clamp(0.0, 1.0));
  }

  void _jumpTo(double fraction, double trackHeight) {
    final clamped = fraction.clamp(0.0, 1.0);
    setState(() => _fraction = clamped);

    if (widget.scrollController.hasClients) {
      final max = widget.scrollController.position.maxScrollExtent;
      widget.scrollController.jumpTo(clamped * max);
    }
    // The month under the thumb is answered synchronously from the boundary
    // map the controller built on reload - no async lookup, no page load.
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);

    return LayoutBuilder(builder: (context, constraints) {
      final trackHeight = constraints.maxHeight;
      final travel = (trackHeight - _handleHeight).clamp(0.0, double.infinity);
      final top = _fraction * travel;

      return SizedBox(
        width: _trackWidth,
        child: GestureDetector(
          behavior: HitTestBehavior.opaque,
          onVerticalDragStart: (details) {
            setState(() => _dragging = true);
            _jumpTo(
              travel <= 0
                  ? 0
                  : (details.localPosition.dy - _handleHeight / 2) / travel,
              trackHeight,
            );
          },
          onVerticalDragUpdate: (details) {
            _jumpTo(
              travel <= 0
                  ? 0
                  : (details.localPosition.dy - _handleHeight / 2) / travel,
              trackHeight,
            );
          },
          onVerticalDragEnd: (_) => setState(() => _dragging = false),
          onVerticalDragCancel: () => setState(() => _dragging = false),
          child: Stack(
            clipBehavior: Clip.none,
            children: [
              Positioned(
                top: top,
                right: 4,
                child: Semantics(
                  label: 'Jump to a point in time',
                  child: Container(
                    key: const Key('gallery-scrubber-handle'),
                    width: 24,
                    height: _handleHeight,
                    decoration: BoxDecoration(
                      color: theme.colorScheme.secondaryContainer,
                      borderRadius: BorderRadius.circular(12),
                    ),
                    child: Icon(
                      Icons.drag_handle,
                      size: 18,
                      color: theme.colorScheme.onSecondaryContainer,
                    ),
                  ),
                ),
              ),
              if (_dragging)
                Positioned(
                  top: top,
                  right: 36,
                  child: _ScrubberBubble(
                    controller: widget.controller,
                    index: widget.indexAtFraction(_fraction),
                  ),
                ),
            ],
          ),
        ),
      );
    });
  }
}

class _ScrubberBubble extends StatelessWidget {
  const _ScrubberBubble({required this.controller, required this.index});

  final GalleryGridController controller;
  final int index;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Obx(() {
      controller.revision.value;
      final date = controller.knownDateAt(index);
      return Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        decoration: BoxDecoration(
          color: theme.colorScheme.inverseSurface,
          borderRadius: BorderRadius.circular(16),
        ),
        child: Text(
          date == null ? '…' : galleryMonthLabel(date),
          style: theme.textTheme.labelLarge
              ?.copyWith(color: theme.colorScheme.onInverseSurface),
        ),
      );
    });
  }
}

class _EmptyGallery extends StatelessWidget {
  const _EmptyGallery({
    required this.isSyncing,
    required this.syncError,
    required this.onChooseFolders,
  });

  final bool isSyncing;
  final String? syncError;
  final VoidCallback onChooseFolders;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Text(
              'No photos in your gallery yet.\n\n'
              'Choose which folders in Seraph feed Gallery Mode, and the '
              'photos already in them will appear here.',
              textAlign: TextAlign.center,
            ),
            const SizedBox(height: 16),
            FilledButton(
              onPressed: onChooseFolders,
              child: const Text('Choose folders'),
            ),
            if (isSyncing) ...[
              const SizedBox(height: 24),
              const CircularProgressIndicator(),
            ],
            if (syncError != null) ...[
              const SizedBox(height: 24),
              Text(
                'Could not reach Seraph: $syncError',
                textAlign: TextAlign.center,
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ],
        ),
      ),
    );
  }
}

/// "1,234 backed up · 12 not backed up" - the one number to trust, per
/// ticket 15's summary criterion. Always over the whole gallery, independent
/// of any Availability filter currently narrowing what the grid shows below
/// it - hidden entirely once there is nothing in the gallery at all.
///
/// Under a partial photo-access grant (ticket 16), this count can only ever
/// be a count of the photos the app can see - a device photo outside the
/// user's selection is invisible to the scan and cannot be reflected here
/// at all, in either direction. The design's rule ("no summary... states or
/// implies that everything is backed up") is met by saying so directly
/// rather than by trusting the persistent warning banner above it alone.
class _SummaryBar extends StatelessWidget {
  const _SummaryBar({required this.controller});

  final GalleryGridController controller;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Obx(() {
      final summary = controller.summary.value;
      if (summary.total == 0) {
        return const SizedBox.shrink();
      }
      final isPartial =
          controller.localPermission.value == LocalPermissionStatus.partial;
      return Container(
        width: double.infinity,
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
        color: theme.colorScheme.surfaceContainerHighest,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              '${summary.backedUp} backed up · ${summary.notBackedUp} not backed up',
              style: theme.textTheme.bodySmall,
            ),
            if (isPartial)
              Text(
                'Does not count device photos outside your selection - they '
                "are not visible to Seraph and aren't included here.",
                style: theme.textTheme.bodySmall
                    ?.copyWith(color: theme.colorScheme.error),
              ),
          ],
        ),
      );
    });
  }
}

/// Ticket 16's photo-access UI: an explanation-first prompt before the very
/// first request, and a persistent warning while access is only partial.
/// Nothing is shown once access is granted in full, on a platform with no
/// Local Source at all, or (deliberately - see the class body) once access
/// has been explicitly refused, so the cloud-only gallery is never nagged at
/// after an honest "no".
/// Shown while the grid has a selection: the count, a clear button, and the
/// selection-scoped "Free up space" action (only Synced photos among the
/// selection are freed - see [LocalScanService.freeUpSpace]).
class _SelectionBar extends StatelessWidget {
  const _SelectionBar({
    required this.controller,
    required this.onShare,
    required this.onFreeUp,
    required this.onErase,
    required this.onBackUpAgain,
  });

  final GalleryGridController controller;
  final VoidCallback onShare;
  final VoidCallback onFreeUp;
  final VoidCallback onErase;
  final VoidCallback onBackUpAgain;

  @override
  Widget build(BuildContext context) {
    return Obx(() {
      final count = controller.selected.length;
      if (count == 0) {
        return const SizedBox.shrink();
      }
      final canFree =
          controller.localPermission.value == LocalPermissionStatus.granted ||
              controller.localPermission.value == LocalPermissionStatus.partial;
      return Material(
        color: Theme.of(context).colorScheme.secondaryContainer,
        child: Row(
          children: [
            IconButton(
              icon: const Icon(Icons.close),
              tooltip: 'Clear selection',
              onPressed: controller.clearSelection,
            ),
            Expanded(child: Text('$count selected')),
            IconButton(
              icon: const Icon(Icons.share),
              tooltip: 'Share',
              onPressed: onShare,
            ),
            if (controller.selectedErased.isNotEmpty)
              IconButton(
                icon: const Icon(Icons.cloud_upload_outlined),
                tooltip: 'Back up again',
                onPressed: onBackUpAgain,
              ),
            if (canFree)
              IconButton(
                icon: const Icon(Icons.cleaning_services_outlined),
                tooltip: 'Free up space',
                onPressed: onFreeUp,
              ),
            if (controller.eraseService != null)
              IconButton(
                icon: Icon(Icons.delete_forever_outlined,
                    color: Theme.of(context).colorScheme.error),
                tooltip: 'Erase',
                onPressed: onErase,
              ),
          ],
        ),
      );
    });
  }
}

class _LocalPermissionBanner extends StatefulWidget {
  const _LocalPermissionBanner({required this.controller});

  final GalleryGridController controller;

  @override
  State<_LocalPermissionBanner> createState() => _LocalPermissionBannerState();
}

class _LocalPermissionBannerState extends State<_LocalPermissionBanner> {
  // Session-only: Android's permission API cannot tell "never asked" apart
  // from "explicitly denied" (see LocalPermissionStatus.denied), so this
  // banner cannot remember a refusal across a restart without guessing.
  // Dismissing for this open of the gallery is enough to stop it competing
  // with the grid without lying about a decision that never persisted.
  bool _dismissed = false;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Obx(() {
      final status = widget.controller.localPermission.value;
      switch (status) {
        case LocalPermissionStatus.partial:
          return _warningBanner(theme);
        case LocalPermissionStatus.denied:
          if (_dismissed) {
            return const SizedBox.shrink();
          }
          return _promptBanner(theme);
        case LocalPermissionStatus.granted:
        case LocalPermissionStatus.unsupported:
          return const SizedBox.shrink();
      }
    });
  }

  /// Shown before the very first request, and again after an explicit
  /// refusal (until dismissed) so changing one's mind is always one tap
  /// away. Ticket 16's first criterion: the explanation is the banner's own
  /// text, shown before [GalleryGridController.requestLocalPermission] ever
  /// fires the platform's own dialog.
  Widget _promptBanner(ThemeData theme) {
    return Container(
      width: double.infinity,
      color: theme.colorScheme.secondaryContainer,
      padding: const EdgeInsets.fromLTRB(16, 8, 8, 8),
      child: Row(
        children: [
          Icon(Icons.photo_library_outlined,
              color: theme.colorScheme.onSecondaryContainer),
          const SizedBox(width: 12),
          Expanded(
            child: Text(
              'Seraph can include and back up photos on this device, '
              "alongside your Seraph photos. It only reads photos you're "
              "asked about; nothing is uploaded unless you set up backup "
              'separately.',
              style: theme.textTheme.bodySmall
                  ?.copyWith(color: theme.colorScheme.onSecondaryContainer),
            ),
          ),
          const SizedBox(width: 8),
          TextButton(
            onPressed: () => widget.controller.requestLocalPermission(),
            child: const Text('Allow access'),
          ),
          TextButton(
            onPressed: () => setState(() => _dismissed = true),
            child: const Text('Not now'),
          ),
        ],
      ),
    );
  }

  /// Persistent while access is partial (ticket 16: "a persistent,
  /// comprehensible warning that it cannot see the rest") - deliberately has
  /// no dismiss button, unlike [_promptBanner]. Offers both routes out: the
  /// picker for more photos, and Settings for full access.
  Widget _warningBanner(ThemeData theme) {
    return Container(
      key: const Key('gallery-partial-access-banner'),
      width: double.infinity,
      color: theme.colorScheme.errorContainer,
      padding: const EdgeInsets.fromLTRB(16, 8, 8, 8),
      child: Row(
        children: [
          Icon(Icons.warning_amber_outlined,
              color: theme.colorScheme.onErrorContainer),
          const SizedBox(width: 12),
          Expanded(
            child: Text(
              'Limited photo access: Seraph can only see the photos you '
              "selected. This gallery and its summary don't include the "
              'rest of your device photos.',
              style: theme.textTheme.bodySmall
                  ?.copyWith(color: theme.colorScheme.onErrorContainer),
            ),
          ),
          const SizedBox(width: 8),
          TextButton(
            onPressed: () => widget.controller.requestLocalPermission(),
            child: const Text('Choose more photos'),
          ),
          TextButton(
            onPressed: () => widget.controller.openLocalPermissionSettings(),
            child: const Text('Allow full access'),
          ),
        ],
      ),
    );
  }
}

/// The removable filter chips shown above the grid while any part of
/// [GalleryFilter] is active - one chip per active part (Availability, date
/// range, Place), each removing its own part when dismissed, and none of
/// them touching the others (the parts combine).
class _FilterChipsBar extends StatelessWidget {
  const _FilterChipsBar(
      {required this.controller,
      required this.search,
      required this.loader,
      required this.onEditText,
      required this.onDropFilter});

  final GalleryGridController controller;
  final GallerySearchController? search;
  final GalleryImageLoader loader;

  /// Tapping the text pill: reopens the search field.
  final VoidCallback onEditText;

  /// Removing the Place or the date-range pill: the search runs again without
  /// it, while an AI part exists (see
  /// _GalleryViewState._dropFilterAndReSearch).
  final void Function({required bool place}) onDropFilter;

  @override
  Widget build(BuildContext context) {
    return Obx(() {
      final filter = controller.filter.value;
      if (!filter.isActive) {
        return const SizedBox.shrink();
      }
      final chips = <Widget>[];
      if (filter.availability != GalleryAvailabilityFilter.all) {
        chips.add(_chip(
          switch (filter.availability) {
            GalleryAvailabilityFilter.notBackedUp => 'Not backed up',
            GalleryAvailabilityFilter.cloudOnly => 'Cloud only',
            GalleryAvailabilityFilter.all => '',
          },
          onDeleted: () =>
              controller.setAvailability(GalleryAvailabilityFilter.all),
        ));
      }
      if (filter.capturedFrom != null || filter.capturedTo != null) {
        chips.add(_chip(
          _dateRangeLabel(context, filter),
          onDeleted: () => onDropFilter(place: false),
        ));
      }
      final place = filter.place;
      if (place != null) {
        final label = place.label.isNotEmpty
            ? place.label
            : switch (place.level) {
                GalleryPlaceLevel.country => place.countryCode ?? 'Place',
                GalleryPlaceLevel.admin1 => place.admin1Code ?? 'Region',
                GalleryPlaceLevel.locality => 'Place #${place.localityId}',
              };
        chips.add(_chip(label, onDeleted: () => onDropFilter(place: true)));
      }
      final ai = filter.ai;
      final text = ai?.text;
      if (text != null) {
        chips.add(InputChip(
          avatar: const Icon(Icons.search, size: 18),
          label: Text(text),
          onPressed: onEditText,
          onDeleted: () => search?.applyAi(controller,
              tag: ai!.tag, persons: ai.persons, query: ai.query),
        ));
        // The sort-order pill: only with text, toggled by tapping; the hits
        // are already in score order, so no new search is needed.
        chips.add(ActionChip(
          avatar: Icon(ai!.byRelevance ? Icons.auto_awesome : Icons.schedule,
              size: 18),
          label: Text(ai.byRelevance ? 'Best match' : 'Newest first'),
          tooltip: 'Change sort order',
          onPressed: () => controller.setFilter(
              filter.copyWith(ai: ai.withRelevance(!ai.byRelevance))),
        ));
      }
      final tag = ai?.tag;
      if (tag != null) {
        chips.add(_chip(tag,
            onDeleted: () => search?.applyAi(controller,
                text: ai!.text, persons: ai.persons, query: ai.query)));
      }
      // One pill per person, all of them required; removing one leaves the
      // rest (US2 scenario 2).
      for (final person in ai?.persons ?? const <GalleryPerson>[]) {
        chips.add(Chip(
          avatar: ClipOval(child: FaceAvatar(person: person, loader: loader)),
          label: Text(person.name.isEmpty ? 'Unnamed' : person.name),
          onDeleted: () => search?.applyAi(
              controller,
              text: ai!.text,
              tag: ai.tag,
              query: ai.query,
              persons: [
                for (final other in ai.persons)
                  if (other.id != person.id) other
              ]),
        ));
      }
      // The "From chat" label pill (US3): a result set the chat agent found
      // carries the keys and a label but no text, tag or people of its own.
      // Removing the pill clears the whole filter.
      final label = ai?.label;
      if (label != null && label.isNotEmpty) {
        chips.add(_chip(
          label,
          onDeleted: () =>
              controller.setFilter(filter.copyWith(clearAi: true)),
        ));
      }
      final pending = search?.status.value.pending ?? 0;
      return Column(children: [
        SizedBox(
          height: 56,
          child: ListView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.symmetric(horizontal: 8),
            children: [
              for (final chip in chips)
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: chip,
                ),
            ],
          ),
        ),
        if (ai != null && pending > 0)
          Padding(
            padding: const EdgeInsets.only(left: 16, bottom: 4),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text('Analysing photos… $pending left',
                  style: Theme.of(context).textTheme.bodySmall),
            ),
          ),
      ]);
    });
  }

  Widget _chip(String label, {required VoidCallback onDeleted}) => Chip(
        label: Text(label),
        onDeleted: onDeleted,
      );

  String _dateRangeLabel(BuildContext context, GalleryFilter filter) {
    final localizations = MaterialLocalizations.of(context);
    final from = filter.capturedFrom;
    final to = filter.capturedTo;
    if (from != null && to != null) {
      return '${localizations.formatMediumDate(from)} – ${localizations.formatMediumDate(to)}';
    }
    final single = from ?? to!;
    return 'Since ${localizations.formatMediumDate(single)}';
  }
}

/// The people dialog: the people grid (face, name, photo count); picking one
/// pops it. Loads the shared people list on open.
class _PeopleDialog extends StatefulWidget {
  const _PeopleDialog({required this.search, required this.loader});

  final GallerySearchController search;
  final GalleryImageLoader loader;

  @override
  State<_PeopleDialog> createState() => _PeopleDialogState();
}

class _PeopleDialogState extends State<_PeopleDialog> {
  String _query = '';

  @override
  void initState() {
    super.initState();
    widget.search.loadChips();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Filter by person'),
      content: SizedBox(
        width: 360,
        child: Obx(() {
          final all = GalleryPerson.mergeByName(widget.search.people.toList());
          if (all.isEmpty) return const Text('No people yet');
          final q = _query.trim().toLowerCase();
          final people = [
            for (final p in all)
              if ((p.name.isEmpty ? 'unnamed' : p.name.toLowerCase())
                  .contains(q))
                p
          ];
          return Column(mainAxisSize: MainAxisSize.min, children: [
            TextField(
              autofocus: true,
              decoration: const InputDecoration(
                  hintText: 'Search people', prefixIcon: Icon(Icons.search)),
              onChanged: (v) => setState(() => _query = v),
            ),
            const SizedBox(height: 8),
            Flexible(
                child: GridView.builder(
              shrinkWrap: true,
              gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
                maxCrossAxisExtent: 100,
                mainAxisSpacing: 8,
                crossAxisSpacing: 8,
                childAspectRatio: 0.8,
              ),
              itemCount: people.length,
              itemBuilder: (context, i) {
                final p = people[i];
                return InkWell(
                  onTap: () => Navigator.pop(context, p),
                  child: Column(children: [
                    Expanded(
                      child: AspectRatio(
                        aspectRatio: 1,
                        child: ClipOval(
                            child:
                                FaceAvatar(person: p, loader: widget.loader)),
                      ),
                    ),
                    Text(p.name.isEmpty ? 'Unnamed' : p.name,
                        maxLines: 1, overflow: TextOverflow.ellipsis),
                    Text('${p.photoCount}',
                        style: Theme.of(context).textTheme.bodySmall),
                  ]),
                );
              },
            ))
          ]);
        }),
      ),
      actions: [
        TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel')),
      ],
    );
  }
}

/// The tag dialog: the tags the analysis has produced; picking one pops it.
/// Loads the analysis status on open.
class _TagDialog extends StatefulWidget {
  const _TagDialog({required this.search});

  final GallerySearchController search;

  @override
  State<_TagDialog> createState() => _TagDialogState();
}

class _TagDialogState extends State<_TagDialog> {
  @override
  void initState() {
    super.initState();
    widget.search.loadChips();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Filter by tag'),
      content: SizedBox(
        width: 360,
        child: Obx(() {
          final tags = widget.search.status.value.tags;
          if (tags.isEmpty) return const Text('No tags yet');
          return SingleChildScrollView(
            child: Wrap(spacing: 8, children: [
              for (final t in tags)
                ActionChip(
                    label: Text(t), onPressed: () => Navigator.pop(context, t)),
            ]),
          );
        }),
      ),
      actions: [
        TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel')),
      ],
    );
  }
}

/// The date-range dialog: a YEAR JUMP (a dropdown over the years the
/// gallery's range covers) plus a month grid - tapping a month filters to
/// that whole month immediately, no scrolling through the calendar. For an
/// arbitrary range, "Custom range…" hands off to Flutter's own
/// `showDateRangePicker`, opening on the year selected here (or on the
/// active range).
class _DateRangeDialog extends StatefulWidget {
  const _DateRangeDialog({required this.initialRange});

  final DateTimeRange? initialRange;

  @override
  State<_DateRangeDialog> createState() => _DateRangeDialogState();
}

class _DateRangeDialogState extends State<_DateRangeDialog> {
  static const _firstYear = 1970;
  static const _monthNames = [
    'January',
    'February',
    'March',
    'April',
    'May',
    'June',
    'July',
    'August',
    'September',
    'October',
    'November',
    'December',
  ];

  late int _year = widget.initialRange?.start.year ?? DateTime.now().year;

  Iterable<int> get _years sync* {
    final newest = DateTime.now().year;
    for (var y = newest; y >= _firstYear; y--) {
      yield y;
    }
  }

  void _pickMonth(int month) {
    final start = DateTime(_year, month);
    final end = DateTime(_year, month + 1).subtract(const Duration(days: 1));
    Navigator.of(context).pop(DateTimeRange(start: start, end: end));
  }

  Future<void> _pickCustom() async {
    final now = DateTime.now();
    final picked = await showDateRangePicker(
      context: context,
      firstDate: DateTime(_firstYear),
      lastDate: DateTime(now.year + 1),
      initialDateRange: widget.initialRange ??
          DateTimeRange(
            start: DateTime(_year),
            end: DateTime(_year, 12, 31),
          ),
      helpText: 'Filter by capture date',
    );
    if (picked != null && mounted) {
      Navigator.of(context).pop(picked);
    }
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Filter by capture date'),
      content: SizedBox(
        width: 320,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                const Text('Year'),
                const Spacer(),
                DropdownButton<int>(
                  value: _year,
                  items: [
                    for (final year in _years)
                      DropdownMenuItem(value: year, child: Text('$year')),
                  ],
                  onChanged: (year) => setState(() => _year = year ?? _year),
                ),
              ],
            ),
            const SizedBox(height: 8),
            GridView.count(
              shrinkWrap: true,
              physics: const NeverScrollableScrollPhysics(),
              crossAxisCount: 3,
              childAspectRatio: 2.8,
              mainAxisSpacing: 4,
              crossAxisSpacing: 4,
              children: [
                for (var m = 1; m <= 12; m++)
                  OutlinedButton(
                    onPressed: () => _pickMonth(m),
                    child: Text(_monthNames[m - 1]),
                  ),
              ],
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _pickCustom,
          child: const Text('Custom range…'),
        ),
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Cancel'),
        ),
      ],
    );
  }
}

/// The place-search dialog (ticket 06): a text field over the mirror's own
/// places, grouped Countries / Regions / Cities, each suggestion showing
/// its photo count and - for regions and cities - its parent ("Bavaria,
/// Germany"). Picking one pops with the [GalleryPlaceFilter] to apply. The
/// mirror is handed in by the gallery view rather than looked up here - the
/// dialog needs the mirror and nothing else, and passing it keeps this
/// widget free of any dependency on how the view finds its controller.
class _PlaceSearchDialog extends StatefulWidget {
  const _PlaceSearchDialog({required this.mirror});

  final GalleryMirror mirror;

  @override
  State<_PlaceSearchDialog> createState() => _PlaceSearchDialogState();
}

class _PlaceSearchDialogState extends State<_PlaceSearchDialog> {
  static const _groupTitles = ['Countries', 'Regions', 'Cities'];
  static const _levels = [
    GalleryPlaceLevel.country,
    GalleryPlaceLevel.admin1,
    GalleryPlaceLevel.locality,
  ];

  final TextEditingController _text = TextEditingController();
  late Future<List<List<GalleryPlaceSuggestion>>> _future = _fetch('');

  Future<List<List<GalleryPlaceSuggestion>>> _fetch(String query) =>
      Future.wait([
        for (final level in _levels)
          widget.mirror.placeSuggestions(level: level, query: query),
      ]);

  @override
  Widget build(BuildContext context) {
    return Dialog(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 480, maxHeight: 560),
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
              child: TextField(
                controller: _text,
                autofocus: true,
                decoration: const InputDecoration(
                  hintText: 'Search places in your photos',
                  prefixIcon: Icon(Icons.search),
                  border: OutlineInputBorder(),
                ),
                onChanged: (query) {
                  setState(() {
                    _future = _fetch(query);
                  });
                },
              ),
            ),
            Expanded(
              child: FutureBuilder<List<List<GalleryPlaceSuggestion>>>(
                future: _future,
                builder: (context, snap) {
                  if (!snap.hasData) {
                    return const Center(child: CircularProgressIndicator());
                  }
                  return ListView(
                    children: [
                      for (var g = 0; g < snap.data!.length; g++)
                        ..._group(_groupTitles[g], snap.data![g]),
                    ],
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }

  List<Widget> _group(String title, List<GalleryPlaceSuggestion> suggestions) {
    if (suggestions.isEmpty) {
      return const [];
    }
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
        child: Text(title, style: Theme.of(context).textTheme.titleSmall),
      ),
      for (final suggestion in suggestions)
        ListTile(
          title: Text(suggestion.name),
          subtitle: suggestion.parentLabel.isEmpty
              ? null
              : Text(suggestion.parentLabel),
          trailing: Text('${suggestion.photoCount}'),
          onTap: () => Navigator.of(context).pop(suggestion.filter),
        ),
    ];
  }

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }
}

/// Shown when the active filter (Availability, date range or Place) narrows
/// the gallery to nothing - distinct from [_EmptyGallery], which is about an
/// empty gallery altogether, so the user is not told to go choose folders
/// when the real fix is to clear a filter.
class _EmptyFilterResult extends StatelessWidget {
  const _EmptyFilterResult({required this.onClearFilter});

  final VoidCallback onClearFilter;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Text(
              'No photos match this filter.',
              textAlign: TextAlign.center,
            ),
            const SizedBox(height: 16),
            OutlinedButton(
              onPressed: onClearFilter,
              child: const Text('Show all photos'),
            ),
          ],
        ),
      ),
    );
  }
}
