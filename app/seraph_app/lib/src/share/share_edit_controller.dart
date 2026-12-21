import 'dart:math';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:webdav_client/webdav_client.dart';

class ShareEditController extends GetxController {
  final shareId = TextEditingController();
  final title = TextEditingController();
  final description = TextEditingController();
  final recursive = RxBool(false);
  final readOnly = RxBool(true);

  final isNew = RxBool(true);

  /// The share's items (data-model.md Share.items). A new share holds the
  /// one item it was opened on; an existing share keeps its stored items.
  final items = RxList<ShareItemData>.empty();

  /// "Include Subfolders" edits `items[0].recursive`, and only a share of
  /// exactly one folder can switch it (data-model.md ShareItem.recursive).
  bool get canEditSubfolders => items.length == 1 && items.first.isDir;

  ShareService get _shareService => Get.find<ShareController>().shareService;

  Future<void> newShare(File file) async {
    isNew.value = true;
    final isDir = file.isDir ?? false;
    final (providerId, itemPath) = _splitServerPath(file.path ?? '');
    items.value = [
      ShareItemData(
        providerId: providerId,
        path: itemPath,
        isDir: isDir,
        recursive: false,
      ),
    ];
    recursive.value = false;
    shareId.text = generateRandomShareId(24);
    title.text = file.name ?? '';
  }

  Future<void> existingShare(String existingShareId) async {
    shareId.text = existingShareId;
    isNew.value = false;

    final share = await _shareService.get(existingShareId);
    if (share == null) {
      Get.back();
      Get.snackbar('Share not found',
          'The share $existingShareId no longer exists',
          backgroundColor: Colors.amber[800], isDismissible: true);
      return;
    }
    items.value = List.of(share.items);
    title.text = share.title;
    description.text = share.description;
    readOnly.value = share.readOnly;
    recursive.value = canEditSubfolders ? items.first.recursive : false;
  }

  /// `"<providerId>/<path>"` -> `(providerId, "/path")`; the path keeps its
  /// leading slash, as the API stores it.
  static (String, String) _splitServerPath(String path) {
    var p = path;
    if (p.startsWith('/')) {
      p = p.substring(1);
    }
    if (p.endsWith('/')) {
      p = p.substring(0, p.length - 1);
    }
    final index = p.indexOf('/');
    if (index < 0) {
      return (p, '');
    }
    return (p.substring(0, index), p.substring(index));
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
      if (isNew.value) {
        await _shareService.create(body);
      } else {
        await _shareService.update(shareId.text, body);
      }

      Get.back();
      Get.snackbar('Success', 'Share ${isNew.value ? 'created' : 'updated'}');
      shareController.loadShares();
    } catch (e) {
      Get.snackbar('${isNew.value ? 'Create' : 'Edit'} share failed', e.toString(),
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
