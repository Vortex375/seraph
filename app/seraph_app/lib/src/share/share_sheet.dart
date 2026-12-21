import 'dart:developer' as developer;

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart' show PlatformException;
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/gallery_item_display.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/send_files.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_edit_controller.dart';
import 'package:seraph_app/src/share/share_link_dialog.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:url_launcher/url_launcher.dart';
import 'package:webdav_client/webdav_client.dart' show File;

/// What a Share button was pressed on (data-model.md ShareTarget), resolved
/// before the sheet opens. A Device only Gallery Item has no [serverPath]
/// but a [deviceRef]; folders get Share link only.
class ShareTarget {
  const ShareTarget({
    required this.name,
    this.serverPath,
    this.deviceRef,
    this.isDir = false,
    this.mimeType,
    this.size,
  });

  /// Display and file name.
  final String name;

  /// `<spaceProviderId>/<path>`, or null for a Device only Gallery Item.
  final String? serverPath;

  /// `(relativePath, displayName)` of the device copy, or null.
  final ({String relativePath, String displayName})? deviceRef;

  /// Folders: Share link only.
  final bool isDir;

  /// From listing / tags / MediaStore; needed by the relay (research.md R1).
  final String? mimeType;
  final int? size;
}

/// The ShareTarget the file browser and file viewer build for a WebDAV
/// [file] - FR-002's file placements all share this shape.
ShareTarget shareTargetForFile(File file) => ShareTarget(
      name: file.name ?? file.path ?? '',
      serverPath: file.path,
      isDir: file.isDir ?? false,
      mimeType: file.mimeType,
      size: file.size,
    );

/// The ShareTarget the Gallery placements build for a mirrored
/// [GalleryItem] - T023's shape (data-model.md ShareTarget), shared by the
/// photo viewer and the selection bar so the two cannot drift: the server
/// original's `serverPath` from `spaceDisplayPath` when the item has a
/// provider, the device copy's `deviceRef` when there is one. Open with
/// and Send use the device copy when it exists and the server original
/// otherwise, never a thumbnail (FR-008).
ShareTarget shareTargetForGalleryItem(GalleryItem item) {
  final providerId = item.providerId;
  final localRelativePath = item.localRelativePath;
  final localDisplayName = item.localDisplayName;
  return ShareTarget(
    name: item.fileName,
    serverPath:
        providerId != null && providerId.isNotEmpty ? item.spaceDisplayPath : null,
    deviceRef: localRelativePath != null && localDisplayName != null
        ? (relativePath: localRelativePath, displayName: localDisplayName)
        : null,
    mimeType: item.mime.isEmpty ? null : item.mime,
    size: item.size,
  );
}

/// The MIME the Android relay falls back to when a target carries none
/// (data-model.md ShareTarget.mimeType).
const String kUnknownMimeType = 'application/octet-stream';

/// What tapping "Open with" does, split by platform. The production
/// implementation goes through [FileService] for the URL and, on Android,
/// through [AndroidShareBridge]; tests inject their own.
class ShareOpenWith {
  const ShareOpenWith({required this.openOnWeb, required this.openOnAndroid});

  /// FR-006 / research.md R11: the file in a new browser tab. Returns
  /// whether the launch succeeded.
  final Future<bool> Function(ShareTarget target) openOnWeb;

  /// T030: the device copy when there is one, else the server file through
  /// the relay. Returns `false` when no installed app handles the type.
  final Future<bool> Function(ShareTarget target) openOnAndroid;

  /// The process-wide bridge the Android opener uses, created on first use:
  /// constructing it registers its native→Dart `authHeaders` handler once.
  static AndroidShareBridge? _bridge;

  /// The production opener. [bridge] is injectable for tests.
  factory ShareOpenWith.fromServices({AndroidShareBridge? bridge}) {
    AndroidShareBridge shareBridge() =>
        bridge ??= _bridge ??= AndroidShareBridge.fromServices();
    return ShareOpenWith(
      openOnWeb: (target) async {
        final serverPath = target.serverPath;
        if (serverPath == null) {
          // A Device only item has no URL to open on Web.
          return false;
        }
        final fileService = Get.find<FileService>();
        return await launchUrl(Uri.parse(fileService.getFileUrl(serverPath)),
            webOnlyWindowName: '_blank');
      },
      openOnAndroid: (target) async {
        if (target.deviceRef case final deviceRef?) {
          return await shareBridge().openDeviceCopy(
              deviceRef.relativePath,
              deviceRef.displayName,
              target.mimeType ?? kUnknownMimeType);
        }
        final serverPath = target.serverPath;
        if (serverPath == null) {
          return false;
        }
        final fileService = Get.find<FileService>();
        // The URL carries `/dav/s` in share mode through FileService's
        // path prefix (T030), so the relay reads the shared copy.
        return await shareBridge().openWith(
            fileService.getFileUrl(serverPath),
            target.name,
            target.mimeType ?? kUnknownMimeType,
            target.size ?? 0);
      },
    );
  }
}

/// The Share Sheet's actions, always in this order when offered
/// (contracts/share-ui.md): Send, Share link, Open with.
enum ShareSheetActionKind { send, shareLink, openWith }

class ShareSheetAction {
  const ShareSheetAction({
    required this.kind,
    required this.label,
    this.disabledReason,
  });

  final ShareSheetActionKind kind;
  final String label;

  /// Non-null when the action is unavailable for a reason the user can fix
  /// (FR-003): the sheet shows it as the tile's subtitle and disables it.
  final String? disabledReason;

  bool get enabled => disabledReason == null;
}

/// Derives the Share Sheet's actions from the targets, the platform and the
/// share mode (data-model.md Share Sheet table). Pure, so the rules are
/// testable per platform and share mode.
List<ShareSheetAction> shareSheetActions({
  required List<ShareTarget> targets,
  required bool isWeb,
  required bool android,
  required bool shareMode,
  String? existingShareId,
}) {
  final actions = <ShareSheetAction>[];
  final files = targets.where((t) => !t.isDir).toList();
  final notInSeraph = targets.where((t) => t.serverPath == null).length;

  // Send: Android only (FR-010), never in share mode, and only when at
  // least one target is a file - folders are dropped with a notice (FR-012).
  if (!isWeb && android && !shareMode && files.isNotEmpty) {
    actions.add(ShareSheetAction(
      kind: ShareSheetActionKind.send,
      label: files.length == 1 ? 'Send file' : 'Send ${files.length} files',
    ));
  }

  // Share link: signed in (not share mode, FR-024). When every target
  // is Device only, the tile shows DISABLED with its reason
  // (US2-AS3, FR-003's worked example, T016 and data-model.md's Share
  // Sheet table: "N items are not in Seraph yet"). A partial selection
  // keeps the tile ENABLED: its tap runs the partial-selection
  // confirmation ("N of M items are not in Seraph yet. Share the other
  // K?", contracts/share-ui.md) before creating, which is what FR-021
  // and US5-AS4 mean by "say how many are excluded and offer to share
  // the rest" - a disabled tile could be neither chosen nor confirmed.
  if (!shareMode && targets.isNotEmpty) {
    if (notInSeraph == targets.length) {
      actions.add(ShareSheetAction(
        kind: ShareSheetActionKind.shareLink,
        label: 'Create share link',
        disabledReason: '$notInSeraph items are not in Seraph yet',
      ));
    } else {
      actions.add(ShareSheetAction(
        kind: ShareSheetActionKind.shareLink,
        // FR-015: an existing share of exactly this one item shows its link.
        label: targets.length == 1 && existingShareId != null
            ? 'Show share link'
            : 'Create share link',
      ));
    }
  }

  // Open with: exactly one item, and it is a file (FR-007).
  if (targets.length == 1 && !targets.single.isDir) {
    actions.add(ShareSheetAction(
      kind: ShareSheetActionKind.openWith,
      label: isWeb ? 'Open in new tab' : 'Open with…',
    ));
  }

  return actions;
}

/// The Share Sheet: a modal bottom sheet with the tiles from
/// contracts/share-ui.md, in the order [shareSheetActions] produced them.
class ShareSheet extends StatelessWidget {
  const ShareSheet({
    super.key,
    required this.targets,
    required this.actions,
    this.openWith,
    this.sendFiles,
    this.defaultTitle,
  });

  final List<ShareTarget> targets;
  final List<ShareSheetAction> actions;

  /// Injectable "Open with" side effects; null uses the service-backed
  /// default ([ShareOpenWith.fromServices]).
  final ShareOpenWith? openWith;

  /// Injectable Send side effects; null uses the registered services
  /// ([SendFiles] through the registered bridge). Tests inject their own.
  final SendFiles? sendFiles;

  /// The default title for the multi-selection's share link (FR-014;
  /// R12/T049: the album page passes the album name); null keeps the
  /// "N items" default.
  final String? defaultTitle;

  static const Map<ShareSheetActionKind, IconData> _icons = {
    ShareSheetActionKind.send: Icons.send,
    ShareSheetActionKind.shareLink: Icons.link,
    ShareSheetActionKind.openWith: Icons.open_in_new,
  };

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          for (final action in actions)
            ListTile(
              leading: Icon(_icons[action.kind]),
              title: Text(action.label),
              // A disabled tile shows its reason as the subtitle (FR-003).
              subtitle: action.disabledReason == null
                  ? null
                  : Text(action.disabledReason!),
              enabled: action.enabled,
              onTap: action.enabled ? () => _handle(action.kind, context) : null,
            ),
        ],
      ),
    );
  }

  void _handle(ShareSheetActionKind kind, BuildContext context) {
    switch (kind) {
      case ShareSheetActionKind.send:
        _send(context);
      case ShareSheetActionKind.shareLink:
        _shareLink(context);
      case ShareSheetActionKind.openWith:
        _openWith(context);
    }
  }

  /// Send (T039, FR-009/FR-011/FR-012): folders are dropped with a notice
  /// ("N of M items are not in Seraph yet..." is the Share link case; here
  /// the contract's wording: a selection containing folders offers to send
  /// only its files). The progress dialog shows "Preparing N files
  /// (X MB)…" and Cancel; a device copy skips the download. A cancelled or
  /// failed fetch hands nothing over.
  Future<void> _send(BuildContext context) async {
    final folders = targets.where((t) => t.isDir).toList();
    final files = targets.where((t) => !t.isDir).toList();
    if (files.isEmpty) {
      // Nothing sendable (folders only - the tile is not even offered for
      // such a selection; defensive).
      return;
    }
    if (folders.isNotEmpty && context.mounted) {
      final sendOnlyFiles = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Send'),
          content: Text(
              '${folders.length == 1 ? '1 folder' : '${folders.length} folders'} '
              'cannot be sent. Send only the '
              '${files.length == 1 ? 'file' : '${files.length} files'}?'),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(context).pop(false),
              child: const Text('Cancel'),
            ),
            TextButton(
              onPressed: () => Navigator.of(context).pop(true),
              child: const Text('Send files'),
            ),
          ],
        ),
      );
      if (sendOnlyFiles != true || !context.mounted) {
        return;
      }
    }

    final messenger = ScaffoldMessenger.of(context);
    final sendFiles = this.sendFiles ?? SendFiles();
    // T040: cleanup before each Send (and at startup, initial_binding).
    await sendFiles.cleanupOldSendSessions();

    // FR-012: the selection is reduced to its files before the fetch.
    // The bar tracks the download: device copies (R4) are handed over by
    // their MediaStore identity and contribute no bytes.
    final totalBytes = files
        .where((t) => t.deviceRef == null)
        .map((t) => t.size)
        .whereType<int>()
        .fold<int>(0, (sum, size) => sum + size);
    final totalMb = (totalBytes / (1024 * 1024)).toStringAsFixed(1);
    final total = files.length == 1 ? '1 file' : '${files.length} files';

    // The progress dialog (contracts/share-ui.md): "Preparing N files
    // (X MB)…" + Cancel, then the byte progress bar while fetching. The
    // dialog reads its numbers from [progress], a mutable holder the
    // progress callback updates; every update rebuilds the dialog through
    // its captured StatefulBuilder state.
    final cancelToken = CancelToken();
    final progress = _SendProgress(totalBytes: totalBytes);
    if (context.mounted) {
      showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (dialogContext) => StatefulBuilder(
          builder: (dialogContext, setDialogState) {
            // Wire the holder's notifier to this dialog's rebuild trigger
            // before the first frame; the progress callback below fires
            // through it.
            progress.onChanged = () => setDialogState(() {});
            return AlertDialog(
              title: Text('Preparing $total'
                  '${totalBytes == 0 ? '' : ' ($totalMb MB)'}…'),
              content: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  LinearProgressIndicator(value: progress.value),
                  const SizedBox(height: 16),
                  Text(_formatBytes(progress.received)),
                ],
              ),
              actions: [
                TextButton(
                  onPressed: () => cancelToken.cancel('cancelled by user'),
                  child: const Text('Cancel'),
                ),
              ],
            );
          },
        ),
      );
    }

    try {
      final sent = await sendFiles.send(
        files,
        cancelToken: cancelToken,
        onProgress: (bytes, _) => progress.update(bytes),
      );
      if (context.mounted) {
        Navigator.of(context).pop();
      }
      if (sent == null && context.mounted) {
        // Nothing was sendable (all folders): nothing to report.
        return;
      }
    } on NotEnoughSpaceException catch (err) {
      if (context.mounted) {
        Navigator.of(context).pop();
        messenger
          ..hideCurrentSnackBar()
          ..showSnackBar(SnackBar(
              content: Text(
                  'Not enough free space: ${err.total} bytes needed, '
                  '${err.free} free')));
      }
      return;
    } catch (err) {
      if (context.mounted) {
        Navigator.of(context).pop();
        final cancelled =
            err is DioException && err.type == DioExceptionType.cancel;
        messenger
          ..hideCurrentSnackBar()
          ..showSnackBar(SnackBar(
              content: Text(cancelled
                  ? 'Send cancelled'
                  : 'Send failed: $err')));
      }
      return;
    }
  }

  /// The dialog's byte line: grouped thousands.
  static String _formatBytes(int bytes) =>
      '$bytes bytes'.replaceAllMapped(
          RegExp(r'\B(?=(\d{3})+(?!\d))'), (m) => ',');

  /// Share link (T033/T042, FR-014/FR-015/FR-016): one target uses the
  /// existing one-item share or creates a read-only share of the item's
  /// defaults; several targets ALWAYS create a new share of the whole
  /// selection (FR-015/FR-016), after the partial-selection confirmation
  /// when some targets are not in Seraph (FR-021, US5-AS4). Then opens
  /// the link result dialog.
  Future<void> _shareLink(BuildContext context) async {
    final service = Get.find<ShareService>();
    final ShareData? share;
    try {
      if (targets.length == 1) {
        share = await showShareLinkForTarget(service, targets.single);
      } else {
        // FR-021: before creating from a partial selection, the
        // confirmation says how many items are not in Seraph and offers
        // the rest; cancelling creates nothing.
        final partition = partitionMultiTargets(targets);
        if (partition.excluded > 0) {
          final confirmed = await showDialog<bool>(
            context: context,
            builder: (dialogContext) => AlertDialog(
              title: const Text('Share link'),
              content: Text(
                  '${partition.excluded} of ${targets.length} items are '
                  'not in Seraph yet. Share the other '
                  '${partition.shareable.length}?'),
              actions: [
                TextButton(
                  onPressed: () => Navigator.of(dialogContext).pop(false),
                  child: const Text('Cancel'),
                ),
                TextButton(
                  onPressed: () => Navigator.of(dialogContext).pop(true),
                  child: const Text('Share'),
                ),
              ],
            ),
          );
          if (confirmed != true || !context.mounted) {
            return;
          }
        }
        share = await createMultiShareLink(service, targets,
            shareIdGenerator: () => ShareEditController.randomShareId(24),
            defaultTitle: defaultTitle);
      }
    } catch (err) {
      developer.log('Share link failed: $err', name: 'seraph.share', error: err);
      if (context.mounted) {
        ScaffoldMessenger.of(context)
          ..hideCurrentSnackBar()
          ..showSnackBar(SnackBar(
              content: Text('Could not create the share link: $err')));
      }
      return;
    }
    if (share == null || !context.mounted) {
      return;
    }
    final created = share;
    // R2-F1 (FR-001's labels): record the created share with the
    // ShareController, so reopening the sheet on the same page reads
    // 'Show share link' for the item instead of 'Create share link'.
    if (Get.isRegistered<ShareController>()) {
      Get.find<ShareController>().noteCreatedShare(created);
    }
    // FR-022: the same dialog on Android as on Web; Send link is the
    // Android-only extra (FR-014).
    final android = !kIsWeb && defaultTargetPlatform == TargetPlatform.android;
    await showDialog<void>(
      context: context,
      builder: (_) => ShareLinkResultDialog(
        shareId: created.shareId,
        title: created.title,
        shareService: service,
        showSendLink: android,
      ),
    );
  }

  /// Open with, wired (T019 for Web, T030 for Android): the device copy
  /// goes to the bridge's `openDeviceCopy`, everything else through
  /// `openWith`; a `false` answer says no app can open the type.
  Future<void> _openWith(BuildContext context) async {
    final target = targets.single;
    final opener = openWith ?? ShareOpenWith.fromServices();
    final bool opened;
    try {
      opened = kIsWeb
          ? await opener.openOnWeb(target)
          : await opener.openOnAndroid(target);
    } on PlatformException catch (err, stack) {
      // The contract's NOT_FOUND (device copy gone) and NO_ACTIVITY.
      developer.log('Open with failed: ${err.code}: ${err.message}',
          name: 'seraph.share', error: err, stackTrace: stack);
      if (context.mounted) {
        _openFailedMessage(context);
      }
      return;
    }
    if (!opened && context.mounted) {
      // A false answer: Android says no app handles the type, Web says the
      // tab could not be opened (FR-003: a tap never fails silently).
      _openFailedMessage(context);
    }
  }

  void _openFailedMessage(BuildContext context) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(
          content: Text(shareOpenFailedMessage(isWeb: kIsWeb))));
  }
}

/// What the sheet says when Open with could not open the file: the
/// platform-specific wording, so a Web launch failure is not mistaken for
/// the Android "no app handles this type" answer.
String shareOpenFailedMessage({required bool isWeb}) => isWeb
    ? 'The file could not be opened in a new tab'
    : 'No app on this device can open this file type';

/// Test seam (T018): [showShareSheet] records the target list it opened the
/// sheet with - but only while [recordOpenedSheets] is set, so production
/// builds carry no instrumentation and the list never grows. Tests set the
/// flag in `setUp` and clear [openedSheets] there too.
@visibleForTesting
bool recordOpenedSheets = false;

/// The target lists recorded while [recordOpenedSheets] is set, in call
/// order.
@visibleForTesting
final List<List<ShareTarget>> openedSheets = [];

/// The default titles recorded while [recordOpenedSheets] is set, in the
/// same call order as [openedSheets]; an entry is null when the caller
/// passed no default title (T049: an album share defaults its link title
/// to the album name).
@visibleForTesting
final List<String?> openedSheetDefaultTitles = [];

/// Opens the Share Sheet for [targets] (FR-001: one sheet, one layout, from
/// every Share button). [shareMode] marks a sheet opened while viewing
/// someone else's share, which offers no Share link (FR-024). [existingShareId]
/// is set when the single target already has a share of exactly that item
/// (FR-015). [sendFiles] is an injectable Send seam; null uses the
/// registered services. [defaultTitle] overrides the multi-selection's
/// default link title (FR-014; R12/T049: the album page passes the album
/// name); the single-target path ignores it and keeps its item-name title
/// and existing-share lookup.
Future<void> showShareSheet(
  BuildContext context,
  List<ShareTarget> targets, {
  bool shareMode = false,
  String? existingShareId,
  ShareOpenWith? openWith,
  SendFiles? sendFiles,
  String? defaultTitle,
}) {
  if (recordOpenedSheets) {
    openedSheets.add(List.of(targets));
    openedSheetDefaultTitles.add(defaultTitle);
  }
  final actions = shareSheetActions(
    targets: targets,
    isWeb: kIsWeb,
    android: !kIsWeb && defaultTargetPlatform == TargetPlatform.android,
    shareMode: shareMode,
    existingShareId: existingShareId,
  );
  return showModalBottomSheet<void>(
    context: context,
    builder: (_) => ShareSheet(
        targets: targets,
        actions: actions,
        openWith: openWith,
        sendFiles: sendFiles,
        defaultTitle: defaultTitle),
  );
}

/// The Send progress dialog's mutable state: the bytes received so far and
/// the total, with a notifier the dialog's StatefulBuilder captures. The
/// progress callback updates the holder and calls the notifier; the dialog
/// rebuilds on every tick (FR-011, US4-AS2).
class _SendProgress {
  _SendProgress({required this.totalBytes});

  /// The bytes the selection needs; 0 when unknown (indeterminate bar).
  final int totalBytes;

  /// Bytes received so far.
  int received = 0;

  /// The dialog's rebuild trigger, wired once the dialog is open.
  void Function()? onChanged;

  /// The 0..1 bar value, or null when indeterminate.
  double? get value =>
      totalBytes == 0 ? null : (received / totalBytes).clamp(0.0, 1.0);

  void update(int bytes) {
    received = bytes;
    onChanged?.call();
  }
}
