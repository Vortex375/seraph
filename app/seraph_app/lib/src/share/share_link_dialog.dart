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

  Future<void> _sendLink() async {
    await _bridgeInstance.sendText(_link);
  }

  void _edit() {
    final onEdit = widget.onEdit;
    if (onEdit != null) {
      onEdit(widget.shareId);
      return;
    }
    // The existing edit options (title, description, allow editing,
    // subfolders) live in ShareDialog (FR-015, US3-AS3): open it for this
    // share, the share ID field read-only.
    Get.find<ShareController>().editShare(widget.shareId);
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
    await widget.shareService.revoke(widget.shareId);
    if (!mounted) {
      return;
    }
    Navigator.of(context).pop();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(widget.title),
      content: SelectableText(_link),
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
/// One target only (multi-target handling is WP07): the share is of exactly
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
  final (providerId, itemPath) = _splitServerPath(serverPath);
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

/// `"<providerId>/<path>"` -> `(providerId, "/path")`; the path keeps its
/// leading slash, as the API stores it.
(String, String) _splitServerPath(String path) {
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