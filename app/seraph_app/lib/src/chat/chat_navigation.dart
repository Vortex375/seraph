import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';

void openChatCitation(ChatCitation citation) {
  if (!citation.isNavigable) {
    return;
  }
  final path = Uri.encodeQueryComponent(citation.viewerPath);
  Get.toNamed('${FileViewerView.routeName}?path=$path');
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
Future<void> openChatPhoto(List<ChatCitation> citations, int index) async {
  if (index < 0 || index >= citations.length) {
    return;
  }
  final tapped = citations[index];
  if (!tapped.isPhoto || !tapped.isNavigable) {
    return;
  }
  final photos =
      citations.where((c) => c.isPhoto && c.isNavigable).toList();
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
    }
  }

  if (Get.isRegistered<GalleryGridController>()) {
    await Get.find<GalleryGridController>().setFilter(filter);
  }
  Get.toNamed(GalleryView.routeName);
  Get.toNamed('${GalleryPhotoViewerView.routeName}?index=$viewerIndex');
}