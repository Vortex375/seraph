import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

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

  // Share link: signed in (not share mode, FR-024). Disabled, with the
  // count of excluded items as the reason, when some targets are Device
  // only; not offered at all when every target is (FR-021).
  if (!shareMode) {
    if (notInSeraph == 0) {
      actions.add(ShareSheetAction(
        kind: ShareSheetActionKind.shareLink,
        // FR-015: an existing share of exactly this one item shows its link.
        label: targets.length == 1 && existingShareId != null
            ? 'Show share link'
            : 'Create share link',
      ));
    } else if (notInSeraph < targets.length) {
      actions.add(ShareSheetAction(
        kind: ShareSheetActionKind.shareLink,
        label: 'Create share link',
        disabledReason: notInSeraph == 1
            ? '1 item is not in Seraph yet'
            : '$notInSeraph items are not in Seraph yet',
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
  const ShareSheet({super.key, required this.targets, required this.actions});

  final List<ShareTarget> targets;
  final List<ShareSheetAction> actions;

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
              onTap: action.enabled ? () => _handle(action.kind) : null,
            ),
        ],
      ),
    );
  }

  void _handle(ShareSheetActionKind kind) {
    // Stubbed tile handlers: the stories that own Send (FR-009, FR-011),
    // Share link (FR-014, FR-015) and Open with (FR-005, FR-006) fill these
    // in. Until then the sheet shows the rules and nothing more.
    switch (kind) {
      case ShareSheetActionKind.send:
      case ShareSheetActionKind.shareLink:
      case ShareSheetActionKind.openWith:
        break;
    }
  }
}

/// Opens the Share Sheet for [targets] (FR-001: one sheet, one layout, from
/// every Share button). [shareMode] marks a sheet opened while viewing
/// someone else's share, which offers no Share link (FR-024). [existingShareId]
/// is set when the single target already has a share of exactly that item
/// (FR-015).
Future<void> showShareSheet(
  BuildContext context,
  List<ShareTarget> targets, {
  bool shareMode = false,
  String? existingShareId,
}) {
  final actions = shareSheetActions(
    targets: targets,
    isWeb: kIsWeb,
    android: !kIsWeb && defaultTargetPlatform == TargetPlatform.android,
    shareMode: shareMode,
    existingShareId: existingShareId,
  );
  return showModalBottomSheet<void>(
    context: context,
    builder: (_) => ShareSheet(targets: targets, actions: actions),
  );
}
