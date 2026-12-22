import 'package:dio/dio.dart' show DioException;
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart' show Clipboard, ClipboardData;
import 'package:get/get.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_link_dialog.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:url_launcher/url_launcher.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

/// The row's target label (data-model.md "Target label"): the item's name for
/// one item, "N items" otherwise. The one-item name goes through
/// [ShareService.normalizeServerPath] - the one parser for the serverPath
/// shape - so the label cannot drift from the create/edit paths.
String mySharesTargetLabel(ShareData share) {
  if (share.items.length != 1) {
    return '${share.items.length} items';
  }
  final item = share.items.single;
  // The '/' separator matches the other call site of the one parser
  // (ShareService.existingShareFor); item.path already carries its leading
  // slash, so the join is provider + "/" + path without doubling.
  final normalized = ShareService.normalizeServerPath(
      '${item.providerId}/${item.path.replaceFirst(RegExp(r'^/+'), '')}');
  final path = normalized?.$2 ?? item.path;
  final trimmed =
      path.endsWith('/') ? path.substring(0, path.length - 1) : path;
  final index = trimmed.lastIndexOf('/');
  return index >= 0 ? trimmed.substring(index + 1) : trimmed;
}

/// The row's creation date, formatted like intl's `DateFormat.yMMMd()`
/// ("Dec 20, 2026") without pulling intl into the app as a direct dependency.
String mySharesDateLabel(DateTime date) {
  const months = [
    'Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun',
    'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'
  ];
  return '${months[date.month - 1]} ${date.day}, ${date.year}';
}

/// The row's icon (contracts/share-ui.md "My Shares"): file or folder for one
/// item, a stack for several.
IconData mySharesRowIcon(ShareData share) {
  if (share.items.length > 1) {
    return Icons.layers;
  }
  return share.items.single.isDir ? Icons.folder : Icons.insert_drive_file;
}

/// US7 (FR-025 to FR-032): My Shares - the signed-in user's share links in
/// one place: newest first, searchable by title or target label, with Copy
/// link, Open, Edit and Revoke per row and a lazy reachability chip. The
/// screen never creates a share (FR-028).
///
/// Every seam is injectable for tests: the [shareService], the lazy
/// reachability check ([checkReachable], default [ShareService.isReachable]),
/// [openShare] (default: the share link in a new tab/browser) and [editShare]
/// (default: [ShareController.editShare], the existing ShareDialog).
class MySharesView extends StatefulWidget {
  const MySharesView({
    super.key,
    this.shareService,
    this.checkReachable,
    this.openShare,
    this.editShare,
  });

  static const String routeName = '/my-shares';

  /// Defaults to the registered [ShareService].
  final ShareService? shareService;

  /// The lazy per-row reachability check (research.md R9); defaults to
  /// [ShareService.isReachable].
  final Future<bool> Function(ShareData share)? checkReachable;

  /// What the row's Open action does; defaults to opening the share link
  /// (`<serverUrl>/app/#/share?path=<id>`) in a new tab/browser.
  final Future<void> Function(String shareId)? openShare;

  /// What the row's Edit action does; defaults to [ShareController.editShare].
  final Future<void> Function(String shareId)? editShare;

  @override
  State<MySharesView> createState() => _MySharesViewState();
}

class _MySharesViewState extends State<MySharesView> {
  List<ShareData> _shares = const [];
  String _query = '';
  bool _loading = true;
  String? _loadError;

  /// shareId -> reachable; absent means "not checked yet" (lazy, R9), null
  /// means the check failed transiently (no verdict, retried on refresh).
  final Map<String, bool?> _reachable = {};
  final Set<String> _checking = {};

  /// Bumped by every [_load]: a check from before it must not write back.
  int _generation = 0;

  ShareService get _service => widget.shareService ?? Get.find<ShareService>();

  Future<bool> _checkReachable(ShareData share) =>
      widget.checkReachable != null
          ? widget.checkReachable!(share)
          : _service.isReachable(share);

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _loadError = null;
      // Refresh rechecks the visible rows; in-flight checks are stale.
      _generation++;
      _reachable.clear();
      _checking.clear();
    });
    try {
      // A copy: the list may be immutable (const []) or shared with the
      // caller, and the view owns the order.
      final shares = List<ShareData>.of(await _service.list());
      // Newest first (FR-026); the gateway sorts, the view enforces it so the
      // order never depends on the backend.
      shares.sort((a, b) =>
          (b.createdAt ?? _epoch).compareTo(a.createdAt ?? _epoch));
      if (!mounted) {
        return;
      }
      setState(() {
        _shares = shares;
        _loading = false;
      });
    } catch (err) {
      if (!mounted) {
        return;
      }
      setState(() {
        _loadError = 'Could not load your shares: $err';
        _loading = false;
      });
      return;
    }
  }

  static final DateTime _epoch = DateTime.fromMillisecondsSinceEpoch(0);

  /// The rows the search field shows: title or target label match,
  /// case-insensitive (FR-031).
  List<ShareData> get _filtered {
    final query = _query.trim().toLowerCase();
    if (query.isEmpty) {
      return _shares;
    }
    return _shares
        .where((share) =>
            share.title.toLowerCase().contains(query) ||
            mySharesTargetLabel(share).toLowerCase().contains(query))
        .toList();
  }

  /// Kicks off the lazy reachability check for one row when it has no result
  /// yet (research.md R9: per *visible* row - called from the list item
  /// builder, so only built rows are checked). A failing check means
  /// unreachable only when the check answers that the target is gone
  /// (FR-030).
  void _checkRowIfPending(ShareData share) {
    if (_reachable.containsKey(share.shareId) ||
        _checking.contains(share.shareId)) {
      return;
    }
    _checkRow(share);
  }

  Future<void> _checkRow(ShareData share) async {
    final generation = _generation;
    _checking.add(share.shareId);
    bool? reachable;
    try {
      reachable = await _checkReachable(share);
    } catch (err) {
      // The target is gone or no longer accessible to the owner (FR-030);
      // any other error (offline, timeout, 5xx) gives no verdict.
      final status = err is DioException ? err.response?.statusCode : null;
      reachable = status == 404 || status == 403 ? false : null;
    }
    if (!mounted || generation != _generation) {
      return;
    }
    _checking.remove(share.shareId);
    setState(() => _reachable[share.shareId] = reachable);
  }

  Future<void> _copyLink(ShareData share) async {
    await Clipboard.setData(
        ClipboardData(text: _service.linkFor(share.shareId)));
    if (!mounted) {
      return;
    }
    ScaffoldMessenger.of(context)
        .showSnackBar(const SnackBar(content: Text('Link copied')));
  }

  Future<void> _open(ShareData share) async {
    try {
      final openShare = widget.openShare;
      if (openShare != null) {
        await openShare(share.shareId);
        return;
      }
      // Open goes to the share view (/share?path=<id>), which shows what a
      // recipient sees (contracts/share-ui.md "My Shares").
      await launchUrl(Uri.parse(_service.linkFor(share.shareId)));
    } catch (err) {
      _showError('Could not open the share: $err');
    }
  }

  void _showError(String message) {
    if (!mounted) {
      return;
    }
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _edit(ShareData share) async {
    final editShare = widget.editShare;
    // The existing edit options (title, description, allow editing,
    // subfolders) live in ShareDialog (FR-015, US3-AS3).
    await (editShare != null
        ? editShare(share.shareId)
        : Get.find<ShareController>().editShare(share.shareId));
    // The dialog closes only after a successful save or unshare.
    if (mounted) {
      _load();
    }
  }

  Future<void> _revoke(ShareData share) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Revoke'),
        content: Text(
            'Revoke \'${share.title}\'? The link stops working; your files stay.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Cancel'),
          ),
          TextButton(
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Revoke'),
          ),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    try {
      await _service.revoke(share.shareId);
    } catch (err) {
      // The row stays; the user gets told why.
      _showError('Could not revoke the share: $err');
      return;
    }
    if (Get.isRegistered<ShareController>()) {
      Get.find<ShareController>().forgetShare(share.shareId);
    }
    if (!mounted) {
      return;
    }
    setState(() {
      _shares = _shares.where((s) => s.shareId != share.shareId).toList();
      _reachable.remove(share.shareId);
    });
  }

  /// Tap on a row: the share link result dialog (contracts/share-ui.md "Share
  /// link result"). Reloading afterwards keeps the list honest when the
  /// dialog's Unshare revoked the share.
  void _showResultDialog(ShareData share) {
    showDialog<void>(
      context: context,
      builder: (context) => ShareLinkResultDialog(
        shareId: share.shareId,
        title: share.title,
        shareService: _service,
        showSendLink: AndroidShareBridge.isSupported,
        onEdit: (_) => _edit(share),
      ),
    ).then((_) => _load());
  }

  @override
  Widget build(BuildContext context) {
    final shares = _filtered;
    Widget body;
    if (_loading) {
      body = const Center(child: CircularProgressIndicator());
    } else if (_loadError != null) {
      body = _scrollable(Center(child: Text(_loadError!)));
    } else if (shares.isEmpty) {
      body = _scrollable(Center(
        child: Text(
          _query.trim().isEmpty
              // The contract's empty-state text (contracts/share-ui.md).
              ? 'No shares yet. Use the Share button on a file, photo or '
                  'track to create one.'
              : 'No shares match "${_query.trim()}".',
          textAlign: TextAlign.center,
        ),
      ));
    } else {
      body = FastScroll(
        builder: (context, scroll) => ListView.builder(
          controller: scroll,
          physics: const AlwaysScrollableScrollPhysics(),
          itemCount: shares.length,
          itemBuilder: (context, index) {
            final share = shares[index];
            // Lazy per visible row (R9): only built rows are checked.
            _checkRowIfPending(share);
            return _MySharesRow(
              share: share,
              reachable: _reachable[share.shareId],
              onTap: () => _showResultDialog(share),
              onCopyLink: () => _copyLink(share),
              onOpen: () => _open(share),
              onEdit: () => _edit(share),
              onRevoke: () => _revoke(share),
            );
          },
        ),
      );
    }

    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: seraphAppBar(
        context,
        name: 'My Shares',
        routeName: MySharesView.routeName,
        actions: [
          // A refresh button on Web (contracts/share-ui.md); Android gets
          // pull-to-refresh below.
          if (kIsWeb)
            IconButton(
              icon: const Icon(Icons.refresh),
              tooltip: 'Refresh',
              onPressed: _loading ? null : _load,
            ),
        ],
      ),
      // The search field stays at the top, above the list or the empty state
      // (contracts/share-ui.md "My Shares": a search field at the top).
      body: Column(
        children: [
          TextField(
            decoration: const InputDecoration(
              hintText: 'Search shares',
              prefixIcon: Icon(Icons.search),
            ),
            onChanged: (value) => setState(() => _query = value),
          ),
          Expanded(
            // Pull-to-refresh on Android (contracts/share-ui.md).
            child: kIsWeb ? body : RefreshIndicator(onRefresh: _load, child: body),
          ),
        ],
      ),
    );
  }

  // RefreshIndicator needs a scrollable child, also for messages
  Widget _scrollable(Widget child) => LayoutBuilder(
        builder: (context, constraints) => SingleChildScrollView(
          physics: const AlwaysScrollableScrollPhysics(),
          child: SizedBox(height: constraints.maxHeight, child: child),
        ),
      );
}

/// One My Shares row (contracts/share-ui.md "My Shares"): icon, title, target
/// label, creation date, "Editable" when the share allows editing, an
/// "Unreachable" chip once the lazy check failed, and the overflow menu with
/// Copy link, Open, Edit and Revoke.
class _MySharesRow extends StatelessWidget {
  const _MySharesRow({
    required this.share,
    this.reachable,
    required this.onTap,
    required this.onCopyLink,
    required this.onOpen,
    required this.onEdit,
    required this.onRevoke,
  });

  final ShareData share;
  final bool? reachable;
  final VoidCallback onTap;
  final VoidCallback onCopyLink;
  final VoidCallback onOpen;
  final VoidCallback onEdit;
  final VoidCallback onRevoke;

  @override
  Widget build(BuildContext context) {
    final createdAt = share.createdAt;
    return ListTile(
      leading: Icon(mySharesRowIcon(share)),
      title: Text(share.title, overflow: TextOverflow.ellipsis),
      subtitle: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(mySharesTargetLabel(share), overflow: TextOverflow.ellipsis),
          Wrap(
            children: [
              if (createdAt != null) Text(mySharesDateLabel(createdAt)),
              if (!share.readOnly) const Text('Editable'),
            ],
          ),
          if (reachable == false)
            const Padding(
              padding: EdgeInsets.only(top: 4),
              child: Chip(
                label: Text('Unreachable'),
                visualDensity: VisualDensity.compact,
              ),
            ),
        ],
      ),
      trailing: PopupMenuButton<String>(
        icon: const Icon(Icons.more_vert),
        onSelected: (value) {
          switch (value) {
            case 'copy':
              onCopyLink();
            case 'open':
              onOpen();
            case 'edit':
              onEdit();
            case 'revoke':
              onRevoke();
          }
        },
        itemBuilder: (context) => const [
          PopupMenuItem(value: 'copy', child: Text('Copy link')),
          PopupMenuItem(value: 'open', child: Text('Open')),
          PopupMenuItem(value: 'edit', child: Text('Edit')),
          PopupMenuItem(value: 'revoke', child: Text('Revoke')),
        ],
      ),
      onTap: onTap,
    );
  }
}