import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';

/// Opens the page a chat link points at (FR-008): the link's
/// [ChatLink.destination] already carries the encoded path and the right
/// route (file viewer, file browser, or the Music deep-link routes), so
/// navigation is a plain `Get.toNamed`.
void openChatLink(ChatLink link) {
  if (!link.isNavigable) {
    return;
  }
  // The viewer would otherwise show the file last opened from the browser.
  if (link.kindName == 'file' && Get.isRegistered<FileBrowserController>()) {
    Get.find<FileBrowserController>().resetOpenItem();
  }
  Get.toNamed(link.destination);
}

/// The label the gallery's filter pill carries for a result set that came
/// from a chat reply (data-model.md `GalleryAiFilter.label`).
const String fromChatFilterLabel = 'From chat';

/// Opens the photo at [index] of [citations] in Gallery Mode (US3 scenario
/// 2): filters the gallery grid to the reply's photo keys with a "From chat"
/// label, navigates to the gallery, and opens the viewer at the tapped photo
/// so swiping walks the reply's photos.
///
/// [index] is the position of the tapped citation in [citations] (which may
/// mix photos and documents). The viewer opens on the tapped photo's index
/// in the FILTERED grid - Capture Date order, not the reply's order - so the
/// position is computed from the mirror before navigating.
///
/// An image that is not a Gallery Item (outside the Gallery Source Folders, or
/// of a type the gallery does not show) opens in the file viewer instead.
Future<void> openChatPhoto(List<ChatLink> citations, int index) async {
  if (index < 0 || index >= citations.length) {
    return;
  }
  final tapped = citations[index];
  if (!tapped.isPhoto || !tapped.isNavigable) {
    openChatLink(tapped);
    return;
  }
  final photos = citations.where((c) => c.isPhoto && c.isNavigable).toList();
  final keys = <(String, String)>[
    for (final c in photos) (c.providerId!, c.path),
  ];
  final filter = GalleryFilter(
    ai: GalleryAiFilter(keys: keys, label: fromChatFilterLabel),
  );

  // The viewer indexes into the grid, and the grid orders Capture Date
  // descending - the reply's own order proves nothing about where the tapped
  // photo lands. Read the filtered order from the mirror first.
  var viewerIndex = photos.indexOf(tapped);
  if (Get.isRegistered<GalleryMirror>()) {
    final mirror = Get.find<GalleryMirror>();
    final page = await mirror.queryPage(limit: keys.length, filter: filter);
    final found = page.items.indexWhere((item) =>
        item.providerId == tapped.providerId && item.path == tapped.path);
    if (found >= 0) {
      viewerIndex = found;
    } else if (await mirror.lastSyncedAt() > 0) {
      // Only a synced mirror can tell that this is not a Gallery Item.
      openChatLink(tapped);
      return;
    }
  }

  if (Get.isRegistered<GalleryGridController>()) {
    await Get.find<GalleryGridController>().setFilter(filter);
  }
  Get.toNamed(GalleryView.routeName);
  Get.toNamed('${GalleryPhotoViewerView.routeName}?index=$viewerIndex');
}
