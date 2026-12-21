import 'dart:developer' as developer;

import 'package:get/get.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_dialog.dart';
import 'package:seraph_app/src/share/share_edit_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';

class ShareController extends GetxController {
  static const String routeName = '/share';

  final RxBool shareMode = false.obs;
  final RxBool fail = false.obs;
  final RxBool ready = false.obs;

  final Rx<String?> title = Rx(null);
  final RxBool isDir = false.obs;

  final RxMap<String, String> sharedPaths = RxMap();

  /// Registered here, not only in InitialBinding: main() resolves the public
  /// share in [init], which runs before the binding (InitialBinding keeps
  /// this instance for every other start path).
  late final ShareService shareService =
      Get.put(ShareService(Get.find<SettingsController>()));

  Future<void> init() async {
    shareMode.value = Uri.base.fragment.startsWith(routeName);

    if (!shareMode.value) {
      ready.value = true;
      return;
    }

    final String? shareId = _shareIdFromFragment();
    if (shareId == null) {
      // A malformed /share?path=... is a dead link: the same "nothing here"
      // state as a 404 (T015).
      fail.value = true;
      ready.value = true;
      return;
    }

    try {
      final share = await shareService.publicShare(shareId);
      if (share == null) {
        // Unknown share: the public view answers 404 / an empty list.
        fail.value = true;
      } else {
        title.value = share.title;
        isDir.value = share.isDir;
      }
    } catch (err) {
      developer.log("Error while loading share: $err",
          name: 'seraph.share', error: err);
      fail.value = true;
    } finally {
      ready.value = true;
    }
  }

  /// The share id from `#/share?path=<id>[/...]`, or null when the fragment
  /// carries no usable id.
  String? _shareIdFromFragment() {
    final String fragment = Uri.base.fragment;
    final int index = fragment.indexOf('?path=');
    if (index < 0) {
      return null;
    }
    final String path = fragment.substring(index + 6);
    final split = path.split('/');
    final String shareId = path.startsWith('/') && split.length > 1
        ? split[1]
        : split.isNotEmpty
            ? split[0]
            : '';
    return shareId.isEmpty ? null : shareId;
  }

  bool isShared(String path) {
    if (path.endsWith('/')) {
      path = path.substring(0, path.length - 1);
    }
    if (!path.startsWith('/')) {
      path = "/$path";
    }
    return sharedPaths.containsKey(path);
  }

  String? getShareFor(String path) {
    if (path.endsWith('/')) {
      path = path.substring(0, path.length - 1);
    }
    if (!path.startsWith('/')) {
      path = "/$path";
    }
    return sharedPaths[path];
  }

  Future<void> loadShares() async {
    final shares = await shareService.list();
    sharedPaths.clear();
    for (final share in shares) {
      // R8: only shares of exactly one item make their item "shared" - a
      // file inside a multi-item share is not reported as shared.
      if (share.items.length != 1) {
        continue;
      }
      final item = share.items.single;
      String path = item.path;
      if (!path.startsWith('/')) {
        path = "/$path";
      }
      sharedPaths["/${item.providerId}$path"] = share.shareId;
    }
    developer.log("sharedPaths: $sharedPaths", name: 'seraph.share');
  }

  /// FR-001's labels (R2-F1): records a share the Share Sheet just created,
  /// so the tile for its item reads 'Show share link' when the sheet is
  /// reopened on the same page, without a full reload. Applies the same R8
  /// rule as [loadShares]: only a share of exactly one item makes its item
  /// "shared".
  void noteCreatedShare(ShareData share) {
    if (share.items.length != 1) {
      return;
    }
    final item = share.items.single;
    String path = item.path;
    if (!path.startsWith('/')) {
      path = "/$path";
    }
    sharedPaths["/${item.providerId}$path"] = share.shareId;
  }

  /// Forgets a revoked share, so badges and labels do not go stale.
  void forgetShare(String shareId) =>
      sharedPaths.removeWhere((_, id) => id == shareId);

  /// Opens the edit dialog; completes when it closes. Opens none (the
  /// message is shown) when the share cannot be loaded.
  Future<void> editShare(String shareId) async {
    final controller = ShareEditController();
    if (!await controller.existingShare(shareId)) {
      return;
    }
    Get.put(controller);
    await Get.dialog(const ShareDialog());
    Get.delete<ShareEditController>();
  }
}
