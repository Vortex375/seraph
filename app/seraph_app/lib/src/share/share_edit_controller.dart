import 'dart:math';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';

class ShareEditController extends GetxController {
  final shareId = TextEditingController();
  final title = TextEditingController();
  final description = TextEditingController();
  final recursive = RxBool(false);
  final readOnly = RxBool(true);

  /// The share's items (data-model.md Share.items); an existing share keeps
  /// its stored items. Editing shares only - creating shares is the Share
  /// Sheet's job through ShareService.
  final items = RxList<ShareItemData>.empty();

  /// "Include Subfolders" edits `items[0].recursive`, and only a share of
  /// exactly one folder can switch it (data-model.md ShareItem.recursive).
  bool get canEditSubfolders => items.length == 1 && items.first.isDir;

  ShareService get _shareService => Get.find<ShareController>().shareService;

  /// Loads the share into the form; false (with a message) when it does not
  /// exist or cannot be loaded - the caller then opens no dialog.
  Future<bool> existingShare(String existingShareId) async {
    shareId.text = existingShareId;

    final ShareData? share;
    try {
      share = await _shareService.get(existingShareId);
    } catch (e) {
      Get.snackbar('Could not load the share', e.toString(),
          backgroundColor: Colors.amber[800], isDismissible: true);
      return false;
    }
    if (share == null) {
      Get.snackbar('Share not found',
          'The share $existingShareId no longer exists',
          backgroundColor: Colors.amber[800], isDismissible: true);
      return false;
    }
    items.value = List.of(share.items);
    title.text = share.title;
    description.text = share.description;
    readOnly.value = share.readOnly;
    recursive.value = canEditSubfolders ? items.first.recursive : false;
    return true;
  }

  Future<void> submit() async {
    final ShareController shareController = Get.find();

    if (items.isEmpty ||
        items.any((item) => item.providerId.isEmpty || item.path.isEmpty)) {
      return;
    }

    // Editing "Include Subfolders" on a one-folder share updates
    // items[0].recursive; every other item keeps its stored value.
    final editedItems = items.toList();
    if (canEditSubfolders) {
      final first = editedItems.first;
      editedItems[0] = ShareItemData(
        providerId: first.providerId,
        path: first.path,
        isDir: first.isDir,
        recursive: recursive.value,
      );
    }

    final body = <String, dynamic>{
      'shareId': shareId.text,
      'title': title.text,
      'description': description.text,
      'readOnly': readOnly.value,
      'items': editedItems.map((item) => item.toJson()).toList(),
    };

    try {
      await _shareService.update(shareId.text, body);

      Get.back();
      Get.snackbar('Success', 'Share updated');
      shareController.loadShares();
    } catch (e) {
      Get.snackbar('Edit share failed', e.toString(),
          backgroundColor: Colors.amber[800], isDismissible: true);
    }
  }

  Future<void> unshare() async {
    final ShareController shareController = Get.find();

    try {
      await _shareService.revoke(shareId.text);

      Get.back();
      Get.snackbar('Success', 'Share deleted');
      shareController.loadShares();
    } catch (e) {
      Get.snackbar('Delete share failed', e.toString(),
          backgroundColor: Colors.amber[800], isDismissible: true);
    }
  }

  String generateRandomShareId(int length) =>
      ShareEditController.randomShareId(length);

  /// [length] random alphanumerics (data-model.md Share.shareId). Static
  /// so the Share Sheet's create paths can reuse it without a controller
  /// instance.
  static String randomShareId(int length) {
    const characters =
        'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789';
    final random = Random.secure();
    return String.fromCharCodes(Iterable.generate(
      length,
      (_) => characters.codeUnitAt(random.nextInt(characters.length)),
    ));
  }
}
