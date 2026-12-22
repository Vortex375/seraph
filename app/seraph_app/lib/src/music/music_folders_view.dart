import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/jobs/jobs_view.dart';
import 'package:seraph_app/src/music/music_service.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

/// The Music Folders management screen (US4): lists the user's Music Folders
/// with each folder's track count and scan state, and offers the three
/// management actions - add (via the gallery's [FolderPickerDialog]), remove
/// (behind a confirmation that states no files are deleted, FR-006) and
/// rescan. An AppBar action links to the [JobsView], where indexing progress
/// is watched (FR-009).
class MusicFoldersView extends StatefulWidget {
  const MusicFoldersView({super.key});

  @override
  State<MusicFoldersView> createState() => _MusicFoldersViewState();
}

class _MusicFoldersViewState extends State<MusicFoldersView> {
  final MusicService musicService = Get.find();

  List<MusicFolder> _folders = [];
  bool _isLoading = true;
  String? _error;

  /// Re-reads the list while any folder reports a scan, so scan state and
  /// track counts advance without the user pulling to refresh. Stopped as
  /// soon as nothing is scanning, and cancelled in [dispose].
  Timer? _scanPollTimer;

  static const Duration _pollInterval = Duration(seconds: 3);

  @override
  void initState() {
    super.initState();
    _loadFolders();
  }

  @override
  void dispose() {
    _scanPollTimer?.cancel();
    super.dispose();
  }

  Future<void> _loadFolders() async {
    setState(() {
      _isLoading = true;
      _error = null;
    });
    try {
      _folders = await musicService.listFolders();
    } catch (e) {
      _error = 'Failed to load music folders: $e';
    } finally {
      if (mounted) {
        setState(() {
          _isLoading = false;
        });
        _scheduleScanPoll();
      }
    }
  }

  /// Keeps re-reading the list every [_pollInterval] while any folder is
  /// scanning; the poll chain stops by itself once nothing is.
  void _scheduleScanPoll() {
    _scanPollTimer?.cancel();
    if (!_folders.any((f) => f.isScanning)) {
      return;
    }
    _scanPollTimer = Timer(_pollInterval, () async {
      if (!mounted) return;
      List<MusicFolder> folders;
      try {
        folders = await musicService.listFolders();
      } catch (_) {
        // Transient failure: try again on the next tick rather than giving
        // up on showing the scan's progress.
        _scheduleScanPoll();
        return;
      }
      if (!mounted) return;
      setState(() {
        _folders = folders;
      });
      _scheduleScanPoll();
    });
  }

  Future<void> _addFolder() async {
    final picked = await showDialog<PickedFolder>(
      context: context,
      builder: (context) => const FolderPickerDialog(),
    );
    if (picked == null) {
      return;
    }
    try {
      await musicService.addFolder(picked.spaceProviderId, picked.path);
    } catch (e) {
      _showMessage('Failed to add folder: $e');
      return;
    }
    await _loadFolders();
  }

  Future<void> _removeFolder(MusicFolder folder) async {
    // FR-006: the confirmation says plainly that removing a Music Folder
    // deletes nothing - the music stays in the Space.
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Remove folder?'),
        content: Text(
            '${folder.displayPath} will stop being indexed as a Music '
            'Folder. No files are deleted - your music stays in the Space.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    if (confirmed != true) {
      return;
    }
    try {
      await musicService.removeFolder(folder.id);
    } catch (e) {
      _showMessage('Failed to remove folder: $e');
      return;
    }
    await _loadFolders();
  }

  /// Triggers a genuine server-side re-scan of [folder]; the list re-read
  /// shows the folder flip to `rescanning`, and the scan poll then tracks it
  /// back to idle.
  Future<void> _rescanFolder(MusicFolder folder) async {
    try {
      await musicService.rescanFolder(folder.id);
    } catch (e) {
      _showMessage('Failed to start rescan: $e');
      return;
    }
    _showMessage('Rescanning ${folder.displayPath}…');
    await _loadFolders();
  }

  void _showMessage(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: const Text('Music folders'),
        actions: [
          IconButton(
            icon: const Icon(Icons.reorder),
            tooltip: 'Jobs',
            onPressed: () =>
                Navigator.of(context).pushNamed(JobsView.routeName),
          ),
          IconButton(
            icon: const Icon(Icons.refresh),
            tooltip: 'Refresh',
            onPressed: _loadFolders,
          ),
        ],
      ),
      body: _buildBody(),
      floatingActionButton: FloatingActionButton(
        onPressed: _addFolder,
        tooltip: 'Add folder',
        child: const Icon(Icons.create_new_folder),
      ),
    );
  }

  Widget _buildBody() {
    if (_isLoading) {
      return const Center(child: CircularProgressIndicator());
    }

    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(_error!, textAlign: TextAlign.center),
            const SizedBox(height: 16),
            FilledButton(
              onPressed: _loadFolders,
              child: const Text('Retry'),
            ),
          ],
        ),
      );
    }

    if (_folders.isEmpty) {
      return const Center(
        child: Text(
          'No music folders yet.\n\n'
          'Add a folder to start indexing your music.',
          textAlign: TextAlign.center,
        ),
      );
    }

    return ListView(
      children: [for (final folder in _folders) _buildFolderTile(folder)],
    );
  }

  /// One Music Folder row: its path, how many tracks it holds, and its scan
  /// state - with rescan and remove actions, the rescan hidden while a scan
  /// is already running.
  Widget _buildFolderTile(MusicFolder folder) {
    return ListTile(
      leading: Icon(folder.isScanning ? Icons.sync : Icons.folder),
      title: Text(folder.displayPath),
      subtitle: Text('${folder.trackCount} '
          '${folder.trackCount == 1 ? 'track' : 'tracks'}'),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(_scanStateLabel(folder)),
          const SizedBox(width: 8),
          if (folder.isScanning)
            const Padding(
              padding: EdgeInsets.symmetric(horizontal: 8),
              child: SizedBox(
                width: 16,
                height: 16,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
            )
          else
            IconButton(
              icon: const Icon(Icons.sync),
              tooltip: 'Rescan folder',
              onPressed: () => _rescanFolder(folder),
            ),
          IconButton(
            icon: const Icon(Icons.delete_outline),
            tooltip: 'Remove',
            onPressed: () => _removeFolder(folder),
          ),
        ],
      ),
    );
  }

  /// The folder's [MusicFolder.scanState] as a user-readable label; anything
  /// unknown (or missing) reads as idle.
  String _scanStateLabel(MusicFolder folder) {
    switch (folder.scanState) {
      case MusicScanState.backfilling:
        return 'Backfilling…';
      case MusicScanState.rescanning:
        return 'Rescanning…';
      default:
        return 'Up to date';
    }
  }
}
