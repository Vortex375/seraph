import 'package:flutter/material.dart';
import 'package:flutter/services.dart' show Clipboard, ClipboardData;
import 'package:get/get.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_dialog.dart';
import 'package:seraph_app/src/share/share_edit_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

/// The share link result dialog (contracts/share-ui.md "Share link result"):
/// the title, the link as selectable text, Copy (clipboard + "Link copied"),
/// Send link (Android, through [AndroidShareBridge.sendText]), Edit… (the
/// existing [ShareDialog], with the share ID read-only for existing shares)
/// and Unshare, after a confirmation.
class ShareLinkResultDialog extends StatefulWidget {
  const ShareLinkResultDialog({
    super.key,
    required this.shareId,
    required this.title,
    required this.shareService,
    this.bridge,
    this.showSendLink = false,
    this.onEdit,
  });

  final String shareId;

  /// The share's title - the dialog's headline.
  final String title;

  /// The service the actions run through; injectable for tests.
  final ShareService shareService;

  /// The Android hand-over; null resolves the registered bridge. Only used
  /// when [showSendLink].
  final AndroidShareBridge? bridge;

  /// Android only (FR-014): shows the Send link tile.
  final bool showSendLink;

  /// Test seam for Edit…: records the share ID the dialog would edit.
  final void Function(String shareId)? onEdit;

  @override
  State<ShareLinkResultDialog> createState() => _ShareLinkResultDialogState();
}

class _ShareLinkResultDialogState extends State<ShareLinkResultDialog> {
  bool _copied = false;

  /// The last failed action, shown inline: a SnackBar would sit behind the
  /// dialog's barrier.
  String? _error;

  String get _link => widget.shareService.linkFor(widget.shareId);

  AndroidShareBridge get _bridgeInstance =>
      widget.bridge ?? AndroidShareBridge.fromServices();

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: _link));
    if (!mounted) {
      return;
    }
    setState(() => _copied = true);
  }

  void _fail(String message) {
    if (mounted) {
      setState(() => _error = message);
    }
  }

  Future<void> _sendLink() async {
    try {
      await _bridgeInstance.sendText(_link);
    } catch (err) {
      _fail('Could not send the link: $err');
    }
  }

  Future<void> _edit() async {
    final onEdit = widget.onEdit;
    if (onEdit != null) {
      onEdit(widget.shareId);
      return;
    }
    // The existing edit options (title, description, allow editing,
    // subfolders) live in ShareDialog (FR-015, US3-AS3): open it for this
    // share, the share ID field read-only.
    try {
      await Get.find<ShareController>().editShare(widget.shareId);
    } catch (err) {
      _fail('Could not edit the share: $err');
    }
  }

  Future<void> _unshare() async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Unshare'),
        content: Text(
            'Revoke "${widget.title}"? The link stops working; your files stay.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Cancel'),
          ),
          TextButton(
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Unshare'),
          ),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    try {
      await widget.shareService.revoke(widget.shareId);
    } catch (err) {
      _fail('Could not revoke the share: $err');
      return;
    }
    if (Get.isRegistered<ShareController>()) {
      Get.find<ShareController>().forgetShare(widget.shareId);
    }
    if (!mounted) {
      return;
    }
    Navigator.of(context).pop();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(widget.title),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SelectableText(_link),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(_error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error)),
            ),
        ],
      ),
      actions: [
        if (widget.showSendLink)
          TextButton(
            onPressed: _sendLink,
            child: const Text('Send link'),
          ),
        TextButton(
          onPressed: _copy,
          child: Text(_copied ? 'Link copied' : 'Copy'),
        ),
        TextButton(
          onPressed: _edit,
          child: const Text('Edit…'),
        ),
        TextButton(
          onPressed: _unshare,
          child: const Text('Unshare'),
        ),
      ],
    );
  }
}

/// FR-014 / FR-015 / US3-AS1 / US3-AS2: the share link for [target],
/// creating a read-only share of the item's defaults when none exists.
/// One target only - a multi-selection goes through [createMultiShareLink],
/// which always creates a new share (FR-015). The share is of exactly
/// [target], titled with its name, read-only, and recursive for folders.
///
/// Throws when the create fails - the caller surfaces the error; it never
/// shows a phantom share.
Future<ShareData?> createShareLinkForTarget(
  ShareService service,
  ShareTarget target, {
  required String Function() shareIdGenerator,
}) async {
  final serverPath = target.serverPath;
  if (serverPath == null) {
    return null;
  }
  // The one parser for the ShareTarget.serverPath shape (ShareService);
  // a malformed path creates no share rather than a broken item.
  final normalized = ShareService.normalizeServerPath(serverPath);
  if (normalized == null) {
    return null;
  }
  final (providerId, itemPath) = normalized;
  final body = <String, dynamic>{
    'shareId': shareIdGenerator(),
    'title': target.name,
    'readOnly': true,
    'items': [
      ShareItemData(
        providerId: providerId,
        path: itemPath,
        isDir: target.isDir,
        recursive: target.isDir,
      ).toJson(),
    ],
  };
  await service.create(body);
  return ShareData(
    shareId: body['shareId'] as String,
    title: target.name,
    readOnly: true,
    items: [
      ShareItemData(
        providerId: providerId,
        path: itemPath,
        isDir: target.isDir,
        recursive: target.isDir,
      ),
    ],
  );
}

/// FR-015: the share link for [target] - the existing one-item share when
/// there is one, otherwise a freshly created share (FR-014). Multi-
/// selection always creates a new link; this helper is the single-target
/// path only.
Future<ShareData?> showShareLinkForTarget(
  ShareService service,
  ShareTarget target,
) async {
  final serverPath = target.serverPath;
  if (serverPath == null) {
    return null;
  }
  final existing = await service.existingShareFor(serverPath);
  if (existing != null) {
    return existing;
  }
  return createShareLinkForTarget(
    service,
    target,
    shareIdGenerator: () => ShareEditController.randomShareId(24),
  );
}

/// Splits a multi-selection for the Share Sheet's Share link (T042):
/// [shareable] holds every target that can enter a share - server-backed
/// and de-duplicated by normalized path, first wins - and [excluded] counts
/// the selection's items that cannot: Device only Gallery Items with no
/// `serverPath` (FR-021) plus paths the one parser rejects. Duplicate
/// paths collapse into one entry without counting as excluded - they ARE
/// in Seraph, just not twice.
///
/// The Share Sheet uses this for the partial-selection confirmation
/// (contracts/share-ui.md): "N of M items are not in Seraph yet. Share the
/// other K?" with N = [excluded], M = the selection size, K =
/// [shareable].length.
({List<ShareTarget> shareable, int excluded}) partitionMultiTargets(
    List<ShareTarget> targets) {
  final seen = <String>{};
  final shareable = <ShareTarget>[];
  var excluded = 0;
  for (final target in targets) {
    final serverPath = target.serverPath;
    final normalized = serverPath == null
        ? null
        : ShareService.normalizeServerPath(serverPath);
    if (normalized == null) {
      excluded++;
      continue;
    }
    if (!seen.add('${normalized.$1}${normalized.$2}')) {
      // A duplicate path: one share entry, not an exclusion.
      continue;
    }
    shareable.add(target);
  }
  return (shareable: shareable, excluded: excluded);
}

/// FR-016 / US5-AS2 / T042: the multi-selection's share - ONE read-only
/// share whose items are every shareable target of [targets] (see
/// [partitionMultiTargets]: Device only items dropped, duplicate paths
/// collapsed). Folders are shared recursive, like single folder shares.
/// Default title per FR-014: [defaultTitle] when the caller supplies one
/// (R12/T049: an album share is titled with the album name) - otherwise
/// "N items" over the unique entries, or the single remaining item's name
/// when de-duplication leaves exactly one.
/// A multi-selection always creates a NEW share (FR-015): the existing
/// one-item share lookup is never consulted here.
///
/// Returns null when nothing shareable remains (defensive - the sheet only
/// offers the tile when at least one target has a server path).
/// Throws when the create fails - the caller surfaces the error; it never
/// shows a phantom share.
Future<ShareData?> createMultiShareLink(
  ShareService service,
  List<ShareTarget> targets, {
  required String Function() shareIdGenerator,
  String? defaultTitle,
}) async {
  final shareable = partitionMultiTargets(targets).shareable;
  if (shareable.isEmpty) {
    return null;
  }
  final items = <Map<String, dynamic>>[];
  for (final target in shareable) {
    // partitionMultiTargets proved the path parses; parse it once more
    // through the SAME one parser rather than threading tuples through.
    final (providerId, itemPath) =
        ShareService.normalizeServerPath(target.serverPath!)!;
    items.add(ShareItemData(
      providerId: providerId,
      path: itemPath,
      isDir: target.isDir,
      recursive: target.isDir,
    ).toJson());
  }
  final title = defaultTitle ??
      (shareable.length == 1
          ? shareable.single.name
          : '${shareable.length} items');
  final body = <String, dynamic>{
    'shareId': shareIdGenerator(),
    'title': title,
    'readOnly': true,
    'items': items,
  };
  await service.create(body);
  return ShareData(
    shareId: body['shareId'] as String,
    title: title,
    readOnly: true,
    items: items.map(ShareItemData.fromJson).toList(),
  );
}
