// Playlist management screens for the Subsonic music library (FR-023):
// the playlists list (`getPlaylists`) with create (`createPlaylist`) and
// delete (`deletePlaylist`, with confirmation), and one open playlist
// (`getPlaylist`) whose tracks can be played or removed
// (`updatePlaylist` with `songIndexToRemove`, with confirmation).
//
// Also provides the shared "Add to playlist" flow used by the album page
// and the track rows of `music_detail_views.dart`: a bottom sheet listing
// the user's playlists plus a "New playlist…" option, which persists the
// choice via `updatePlaylist` with `songId` (a track) or `albumId` (an
// album).
//
// The screens are self-contained: they are exported from this file so the
// route wiring can register them, and like the detail views
// they are playback-agnostic - the play actions ride on the same optional
// injectable callbacks, absent of which the actions are inert. Cover art,
// error bodies and duration formatting are reused from
// `music_detail_views.dart`; models and the HTTP client from
// `music_models.dart` and `subsonic_client.dart`.

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

/// The user's playlists, fetched with `getPlaylists`.
///
/// A tab body of the Music page (FR-012): it brings no Scaffold of its
/// own, so its host provides one. The first row, "New playlist", creates
/// a playlist through a name-entry dialog (`createPlaylist`); each
/// playlist row opens [MusicPlaylistDetailView], and the row's delete
/// action removes the whole playlist after confirmation (`deletePlaylist`).
/// With no playlists the "New playlist" row sits above "No playlists".
class MusicPlaylistsView extends StatefulWidget {
  const MusicPlaylistsView({
    super.key,
    this.client,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
  });

  /// The client to talk to; defaults to the registered [SubsonicClient].
  final SubsonicClient? client;

  /// Plays every entry of a playlist; inert when null.
  final PlayAllHandler? onPlayAll;

  /// Plays one playlist's entries from the tapped one; inert when null.
  final PlayFromHandler? onPlay;

  /// Queues one entry next; inert when null.
  final PlayNextHandler? onPlayNext;

  @override
  State<MusicPlaylistsView> createState() => _MusicPlaylistsViewState();
}

class _MusicPlaylistsViewState extends State<MusicPlaylistsView> {
  late final SubsonicClient _client;

  List<Playlist>? _playlists;
  String? _error;

  @override
  void initState() {
    super.initState();
    _client = widget.client ?? Get.find<SubsonicClient>();
    _load();
  }

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final playlists = await _client.getPlaylists();
      if (!mounted) return;
      setState(() => _playlists = playlists);
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _error = describeSubsonicError(e));
    }
  }

  Future<void> _createPlaylist() async {
    final name = await showPlaylistNameDialog(context);
    if (name == null || name.isEmpty || !mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    try {
      await _client.createPlaylist(name);
      if (!mounted) return;
      await _load();
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            'Could not create playlist: ${describeSubsonicError(e)}',
          ),
        ),
      );
    }
  }

  Future<void> _deletePlaylist(Playlist playlist) async {
    final confirmed = await showPlaylistConfirmDialog(
      context,
      title: 'Delete playlist',
      message: 'Delete "${playlist.name}"?',
    );
    if (!confirmed || !mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    try {
      await _client.deletePlaylist(playlist.id);
      if (!mounted) return;
      await _load();
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            'Could not delete playlist: ${describeSubsonicError(e)}',
          ),
        ),
      );
    }
  }

  Future<void> _openPlaylist(Playlist playlist) async {
    await Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (context) => MusicPlaylistDetailView(
          playlistId: playlist.id,
          client: _client,
          onPlayAll: widget.onPlayAll,
          onPlay: widget.onPlay,
          onPlayNext: widget.onPlayNext,
        ),
      ),
    );
    // The playlist may have been deleted or edited while open.
    if (mounted) await _load();
  }

  @override
  Widget build(BuildContext context) => _buildBody();

  Widget _buildBody() {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    final playlists = _playlists;
    if (playlists == null) {
      return const Center(child: CircularProgressIndicator());
    }
    final newPlaylistRow = ListTile(
      leading: const Icon(Icons.add),
      title: const Text('New playlist'),
      onTap: _createPlaylist,
    );
    if (playlists.isEmpty) {
      return Column(
        children: [
          newPlaylistRow,
          const Expanded(child: Center(child: Text('No playlists'))),
        ],
      );
    }
    return FastScroll(
      builder: (context, scroll) => ListView.builder(
        controller: scroll,
        itemCount: playlists.length + 1,
        itemBuilder: (context, i) =>
            i == 0 ? newPlaylistRow : _playlistTile(playlists[i - 1]),
      ),
    );
  }

  Widget _playlistTile(Playlist playlist) {
    final details = <String>[
      if (playlist.songCount > 0) '${playlist.songCount} songs',
      if (playlist.duration > 0) formatSubsonicDuration(playlist.duration),
    ].join(' · ');
    return ListTile(
      leading: SubsonicCoverArt(
        client: _client,
        coverArtId: playlist.coverArt,
        size: 56,
      ),
      title: Text(
        playlist.name.isEmpty ? '(untitled playlist)' : playlist.name,
      ),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: IconButton(
        icon: const Icon(Icons.delete_outline),
        tooltip: 'Delete playlist',
        onPressed: () => _deletePlaylist(playlist),
      ),
      onTap: () => _openPlaylist(playlist),
    );
  }
}

/// One open playlist: its entries via `getPlaylist`, each playable (or
/// removable with confirmation, `updatePlaylist` with `songIndexToRemove`).
///
/// The app bar also offers play-all and playlist deletion (`deletePlaylist`,
/// with confirmation); after a delete the screen pops back to the list.
class MusicPlaylistDetailView extends StatefulWidget {
  const MusicPlaylistDetailView({
    super.key,
    required this.playlistId,
    this.client,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
  });

  /// The playlist id passed to `getPlaylist`.
  final String playlistId;

  /// The client to talk to; defaults to the registered [SubsonicClient].
  final SubsonicClient? client;

  /// Plays all entries; inert when null.
  final PlayAllHandler? onPlayAll;

  /// Plays the entries starting at the tapped index; inert when null.
  final PlayFromHandler? onPlay;

  /// Queues one entry next; inert when null.
  final PlayNextHandler? onPlayNext;

  @override
  State<MusicPlaylistDetailView> createState() =>
      _MusicPlaylistDetailViewState();
}

class _MusicPlaylistDetailViewState extends State<MusicPlaylistDetailView> {
  late final SubsonicClient _client;

  Playlist? _playlist;
  String? _error;

  /// The playlist no longer exists on the server (error 70, or an empty
  /// reply); the page shows "No longer available" instead (FR-008 edge
  /// case: the link was removed since the answer).
  bool _notFound = false;

  @override
  void initState() {
    super.initState();
    _client = widget.client ?? Get.find<SubsonicClient>();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _playlist = null;
      _error = null;
      _notFound = false;
    });
    try {
      final playlist = await _client.getPlaylist(widget.playlistId);
      if (!mounted) return;
      setState(() {
        _playlist = playlist;
        _notFound = playlist == null;
      });
    } on SubsonicException catch (e) {
      if (!mounted) return;
      setState(() {
        _notFound = e.code == subsonicDataNotFoundCode;
        _error = _notFound ? null : describeSubsonicError(e);
      });
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _error = describeSubsonicError(e));
    }
  }

  Future<void> _removeTrack(TrackChild track, int index) async {
    final confirmed = await showPlaylistConfirmDialog(
      context,
      title: 'Remove track',
      message:
          'Remove "${track.title.isEmpty ? '(untitled track)' : track.title}" '
          'from this playlist?',
      confirmLabel: 'Remove',
    );
    if (!confirmed || !mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    try {
      await _client.updatePlaylist(
        id: widget.playlistId,
        songIndexToRemove: index,
      );
      if (!mounted) return;
      await _load();
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text('Could not remove track: ${describeSubsonicError(e)}'),
        ),
      );
    }
  }

  /// Moves the entry at [oldIndex] to [newIndex] (already adjusted by
  /// `onReorderItem`), shows it at once and stores the new order; the
  /// server's order is reloaded when saving fails.
  Future<void> _reorder(int oldIndex, int newIndex) async {
    final playlist = _playlist;
    if (playlist == null || oldIndex == newIndex) return;
    final entries = [...playlist.entries];
    entries.insert(newIndex, entries.removeAt(oldIndex));
    final ids = entries.map((e) => e.id).whereType<String>().toList();
    if (ids.length != entries.length) return;
    final messenger = ScaffoldMessenger.of(context);
    setState(() {
      _playlist = Playlist(
        id: playlist.id,
        name: playlist.name,
        comment: playlist.comment,
        owner: playlist.owner,
        songCount: playlist.songCount,
        duration: playlist.duration,
        coverArt: playlist.coverArt,
        public: playlist.public,
        created: playlist.created,
        changed: playlist.changed,
        entries: entries,
      );
    });
    try {
      await _client.setPlaylistSongs(widget.playlistId, ids);
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text('Could not reorder: ${describeSubsonicError(e)}'),
        ),
      );
      await _load();
    }
  }

  Future<void> _deletePlaylist() async {
    final playlist = _playlist;
    if (playlist == null) return;
    final confirmed = await showPlaylistConfirmDialog(
      context,
      title: 'Delete playlist',
      message: 'Delete "${playlist.name}"?',
    );
    if (!confirmed || !mounted) return;
    final navigator = Navigator.of(context);
    final messenger = ScaffoldMessenger.of(context);
    try {
      await _client.deletePlaylist(playlist.id);
      if (!mounted) return;
      navigator.pop();
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            'Could not delete playlist: ${describeSubsonicError(e)}',
          ),
        ),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final playlist = _playlist;
    final entries = playlist?.entries ?? const <TrackChild>[];
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: Text(
          playlist != null && playlist.name.isNotEmpty
              ? playlist.name
              : 'Playlist',
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.play_arrow),
            tooltip: 'Play all',
            onPressed: widget.onPlayAll == null || entries.isEmpty
                ? null
                : () {
                    widget.onPlayAll!(entries);
                  },
          ),
          IconButton(
            icon: const Icon(Icons.delete_outline),
            tooltip: 'Delete playlist',
            onPressed: playlist == null ? null : _deletePlaylist,
          ),
        ],
      ),
      body: _buildBody(entries),
    );
  }

  Widget _buildBody(List<TrackChild> entries) {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    if (_notFound) {
      return const Center(child: Text('No longer available'));
    }
    if (_playlist == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (entries.isEmpty) {
      return const Center(child: Text('No tracks'));
    }
    return FastScroll(
      builder: (context, scroll) => ReorderableListView.builder(
        scrollController: scroll,
        buildDefaultDragHandles: false,
        itemCount: entries.length,
        onReorderItem: _reorder,
        itemBuilder: (context, i) => _entryTile(entries, i),
      ),
    );
  }

  Widget _entryTile(List<TrackChild> entries, int index) {
    final track = entries[index];
    final onPlay = widget.onPlay;
    final details = <String>[
      if (track.artist.isNotEmpty) track.artist,
      if (track.duration > 0) formatSubsonicDuration(track.duration),
    ].join(' · ');
    var occurrence = 0;
    for (var i = 0; i < index; i++) {
      if (entries[i].id == track.id) occurrence++;
    }
    return ListTile(
      key: ValueKey('playlist-${track.id}-$occurrence'),
      leading: SubsonicCoverArt(
        client: _client,
        coverArtId: track.coverArt,
        size: 56,
      ),
      title: Text(track.title.isEmpty ? '(untitled track)' : track.title),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          IconButton(
            icon: const Icon(Icons.remove_circle_outline),
            tooltip: 'Remove from playlist',
            onPressed: () => _removeTrack(track, index),
          ),
          TrackMenuButton(
            track: track,
            client: _client,
            showPlayNext: true,
            showGoToAlbum: true,
            showGoToFolder: true,
            onPlayAll: widget.onPlayAll,
            onPlay: widget.onPlay,
            onPlayNext: widget.onPlayNext,
          ),
          ReorderableDragStartListener(
            index: index,
            child: const Padding(
              padding: EdgeInsets.all(8),
              child: Icon(Icons.drag_handle),
            ),
          ),
        ],
      ),
      onTap: onPlay == null ? null : () => onPlay(entries, index),
    );
  }
}

/// Asks the user for a playlist name in a dialog.
///
/// Returns the trimmed name, or null when the dialog was cancelled. The
/// caller decides whether an empty result is an error. [initialName]
/// prefills the field (the recent playlist's label, contracts/app-ui.md).
Future<String?> showPlaylistNameDialog(
  BuildContext context, {
  String title = 'New playlist',
  String initialName = '',
}) {
  final controller = TextEditingController(text: initialName);
  return showDialog<String>(
    context: context,
    builder: (context) => AlertDialog(
      title: Text(title),
      content: TextField(
        controller: controller,
        autofocus: true,
        decoration: const InputDecoration(labelText: 'Playlist name'),
        onSubmitted: (value) => Navigator.of(context).pop(value),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(controller.text),
          child: const Text('Create'),
        ),
      ],
    ),
  );
}

/// Asks the user to confirm a destructive playlist action.
///
/// Returns true only when the confirm button was tapped; cancelling or
/// dismissing the dialog returns false.
Future<bool> showPlaylistConfirmDialog(
  BuildContext context, {
  required String title,
  required String message,
  String confirmLabel = 'Delete',
}) async {
  final confirmed = await showDialog<bool>(
    context: context,
    builder: (context) => AlertDialog(
      title: Text(title),
      content: Text(message),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(false),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(true),
          child: Text(confirmLabel),
        ),
      ],
    ),
  );
  return confirmed ?? false;
}

/// Offers the user's playlists for adding [songId] (one track), [albumId]
/// (a whole album) or [paths] (a recent playlist's or queue's Space paths,
/// resolved via `getSongsByPath`) to, via a bottom sheet.
///
/// The sheet lists the playlists from `getPlaylists` with a "New playlist…"
/// option first; picking a playlist calls `updatePlaylist` with the chosen
/// playlist id and `songId`/`albumId`/the resolved song ids. "New playlist…"
/// first asks for a name ([initialName] prefills it, `createPlaylist`) and
/// then adds to the freshly created playlist. With [paths], tracks that do
/// not match the music library are skipped and counted in the success snack
/// bar; when none match, nothing is created or changed (FR-009).
Future<void> showAddToPlaylistSheet(
  BuildContext context, {
  required SubsonicClient client,
  String? songId,
  String? albumId,
  List<String>? paths,
  String initialName = '',
}) {
  return showModalBottomSheet<void>(
    context: context,
    builder: (context) => _AddToPlaylistSheet(
      client: client,
      songId: songId,
      albumId: albumId,
      paths: paths,
      initialName: initialName,
    ),
  );
}

class _AddToPlaylistSheet extends StatefulWidget {
  const _AddToPlaylistSheet({
    required this.client,
    this.songId,
    this.albumId,
    this.paths,
    this.initialName = '',
  });

  final SubsonicClient client;
  final String? songId;
  final String? albumId;
  final List<String>? paths;
  final String initialName;

  @override
  State<_AddToPlaylistSheet> createState() => _AddToPlaylistSheetState();
}

class _AddToPlaylistSheetState extends State<_AddToPlaylistSheet> {
  List<Playlist>? _playlists;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final playlists = await widget.client.getPlaylists();
      if (!mounted) return;
      setState(() => _playlists = playlists);
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _error = describeSubsonicError(e));
    }
  }

  /// The track to add, or every song of the album to add.
  Future<List<String>> _songIds() async {
    final songId = widget.songId;
    if (songId != null) return [songId];
    final result = await widget.client.call(
      'getAlbum',
      params: {'id': widget.albumId},
    );
    return [
      for (final song in SubsonicEnvelope.fromJson(result).album?.songs ??
          const <TrackChild>[])
        if (song.id != null) song.id!,
    ];
  }

  /// The ids of [widget.paths] in source order (duplicates kept, FR-008),
  /// plus how many source positions matched nothing (`skipped`, FR-009).
  Future<({List<String> songIds, int skipped})> _resolvedPaths() async {
    final paths = widget.paths ?? const <String>[];
    final matches = await widget.client.getSongsByPath(paths);
    final songIds = <String>[];
    var skipped = 0;
    for (final path in paths) {
      final id = matches[path];
      if (id == null) {
        skipped++;
      } else {
        songIds.add(id);
      }
    }
    return (songIds: songIds, skipped: skipped);
  }

  /// The success snack bar text, with the skipped-track note when the
  /// paths source skipped any (contracts/app-ui.md).
  String _addedText(String name, int skipped) => skipped == 0
      ? 'Added to "$name"'
      : 'Added to "$name"'
          ' ($skipped track${skipped == 1 ? '' : 's'}'
          ' not in your music library ${skipped == 1 ? 'was' : 'were'}'
          ' skipped)';

  Future<void> _addTo(Playlist playlist) async {
    final name = playlist.name;
    final messenger = ScaffoldMessenger.of(context);
    final navigator = Navigator.of(context);
    try {
      final resolved = widget.paths != null ? await _resolvedPaths() : null;
      final songIds = resolved?.songIds ?? await _songIds();
      if (songIds.isEmpty) {
        messenger.showSnackBar(
          const SnackBar(
            content: Text('None of these tracks are in your music library'),
          ),
        );
        return;
      }
      await widget.client.updatePlaylist(
        id: playlist.id,
        songIdsToAdd: songIds,
      );
      if (!mounted) return;
      navigator.pop();
      messenger.showSnackBar(
        SnackBar(content: Text(_addedText(name, resolved?.skipped ?? 0))),
      );
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            'Could not add to playlist: ${describeSubsonicError(e)}',
          ),
        ),
      );
    }
  }

  Future<void> _createAndAdd() async {
    final messenger = ScaffoldMessenger.of(context);
    final navigator = Navigator.of(context);
    try {
      // Resolve before asking for a name and creating, so a source whose
      // tracks match nothing creates no playlist (FR-009).
      final resolved = widget.paths != null ? await _resolvedPaths() : null;
      if (resolved != null && resolved.songIds.isEmpty) {
        messenger.showSnackBar(
          const SnackBar(
            content: Text('None of these tracks are in your music library'),
          ),
        );
        return;
      }
      if (!mounted) return;
      final name = await showPlaylistNameDialog(
        context,
        initialName: widget.initialName,
      );
      if (name == null || name.isEmpty || !mounted) return;
      final songIds = resolved?.songIds ?? await _songIds();
      final playlist = await widget.client.createPlaylist(name);
      try {
        await widget.client.updatePlaylist(
          id: playlist.id,
          songIdsToAdd: songIds,
        );
      } on Exception catch (e) {
        // Never leave a new playlist empty without saying so: remove it, and
        // if even that fails, tell the listener it is there and empty.
        var removed = true;
        try {
          await widget.client.deletePlaylist(playlist.id);
        } on Exception {
          removed = false;
        }
        if (!mounted) return;
        messenger.showSnackBar(
          SnackBar(
            content: Text(
              removed
                  ? 'Could not add to playlist: ${describeSubsonicError(e)}'
                  : 'Created "$name" but could not add the tracks: '
                      '${describeSubsonicError(e)}',
            ),
          ),
        );
        return;
      }
      if (!mounted) return;
      navigator.pop();
      messenger.showSnackBar(
        SnackBar(content: Text(_addedText(name, resolved?.skipped ?? 0))),
      );
    } on Exception catch (e) {
      if (!mounted) return;
      messenger.showSnackBar(
        SnackBar(
          content: Text(
            'Could not add to playlist: ${describeSubsonicError(e)}',
          ),
        ),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.all(16),
            child: Text(
              'Add to playlist',
              style: Theme.of(context).textTheme.titleMedium,
              textAlign: TextAlign.center,
            ),
          ),
          Flexible(child: _buildList()),
        ],
      ),
    );
  }

  Widget _buildList() {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    final playlists = _playlists;
    if (playlists == null) {
      return const Padding(
        padding: EdgeInsets.all(24),
        child: Center(child: CircularProgressIndicator()),
      );
    }
    return ListView(
      shrinkWrap: true,
      children: [
        ListTile(
          leading: const Icon(Icons.add),
          title: const Text('New playlist…'),
          onTap: _createAndAdd,
        ),
        for (final playlist in playlists)
          ListTile(
            leading: const Icon(Icons.queue_music),
            title: Text(
              playlist.name.isEmpty ? '(untitled playlist)' : playlist.name,
            ),
            subtitle: playlist.songCount > 0
                ? Text('${playlist.songCount} songs')
                : null,
            onTap: () => _addTo(playlist),
          ),
      ],
    );
  }
}
