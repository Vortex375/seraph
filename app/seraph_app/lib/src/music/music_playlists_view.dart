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

/// The user's playlists, fetched with `getPlaylists`.
///
/// Each row opens [MusicPlaylistDetailView]; the app-bar action creates a
/// playlist through a name-entry dialog (`createPlaylist`), and the row's
/// delete action removes the whole playlist after confirmation
/// (`deletePlaylist`).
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
  Widget build(BuildContext context) {
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: const Text('Playlists'),
        actions: [
          IconButton(
            icon: const Icon(Icons.add),
            tooltip: 'New playlist',
            onPressed: _createPlaylist,
          ),
        ],
      ),
      body: _buildBody(),
    );
  }

  Widget _buildBody() {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    final playlists = _playlists;
    if (playlists == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (playlists.isEmpty) {
      return const Center(child: Text('No playlists'));
    }
    return ListView.builder(
      itemCount: playlists.length,
      itemBuilder: (context, i) => _playlistTile(playlists[i]),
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
    return ListView.builder(
      itemCount: entries.length,
      itemBuilder: (context, i) => _entryTile(entries, i),
    );
  }

  Widget _entryTile(List<TrackChild> entries, int index) {
    final track = entries[index];
    final onPlay = widget.onPlay;
    final details = <String>[
      if (track.artist.isNotEmpty) track.artist,
      if (track.duration > 0) formatSubsonicDuration(track.duration),
    ].join(' · ');
    return ListTile(
      leading: SubsonicCoverArt(
        client: _client,
        coverArtId: track.coverArt,
        size: 56,
      ),
      title: Text(track.title.isEmpty ? '(untitled track)' : track.title),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: IconButton(
        icon: const Icon(Icons.remove_circle_outline),
        tooltip: 'Remove from playlist',
        onPressed: () => _removeTrack(track, index),
      ),
      onTap: onPlay == null ? null : () => onPlay(entries, index),
    );
  }
}

/// Asks the user for a playlist name in a dialog.
///
/// Returns the trimmed name, or null when the dialog was cancelled. The
/// caller decides whether an empty result is an error.
Future<String?> showPlaylistNameDialog(
  BuildContext context, {
  String title = 'New playlist',
}) {
  final controller = TextEditingController();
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

/// Offers the user's playlists for adding [songId] (one track) or [albumId]
/// (a whole album) to, via a bottom sheet.
///
/// The sheet lists the playlists from `getPlaylists` with a "New playlist…"
/// option first; picking a playlist calls `updatePlaylist` with the chosen
/// playlist id and `songId`/`albumId`. "New playlist…" first asks for a name
/// (`createPlaylist`) and then adds to the freshly created playlist.
Future<void> showAddToPlaylistSheet(
  BuildContext context, {
  required SubsonicClient client,
  String? songId,
  String? albumId,
}) {
  return showModalBottomSheet<void>(
    context: context,
    builder: (context) =>
        _AddToPlaylistSheet(client: client, songId: songId, albumId: albumId),
  );
}

class _AddToPlaylistSheet extends StatefulWidget {
  const _AddToPlaylistSheet({required this.client, this.songId, this.albumId});

  final SubsonicClient client;
  final String? songId;
  final String? albumId;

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
    final result = await widget.client.call('getAlbum', params: {'id': widget.albumId});
    return [
      for (final song in SubsonicEnvelope.fromJson(result).album?.songs ??
          const <TrackChild>[])
        if (song.id != null) song.id!,
    ];
  }

  Future<void> _addTo(Playlist playlist) async {
    final name = playlist.name;
    final messenger = ScaffoldMessenger.of(context);
    final navigator = Navigator.of(context);
    try {
      await widget.client.updatePlaylist(
        id: playlist.id,
        songIdsToAdd: await _songIds(),
      );
      if (!mounted) return;
      navigator.pop();
      messenger.showSnackBar(SnackBar(content: Text('Added to "$name"')));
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
    final name = await showPlaylistNameDialog(context);
    if (name == null || name.isEmpty || !mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    final navigator = Navigator.of(context);
    try {
      final playlist = await widget.client.createPlaylist(name);
      await widget.client.updatePlaylist(
        id: playlist.id,
        songIdsToAdd: await _songIds(),
      );
      if (!mounted) return;
      navigator.pop();
      messenger.showSnackBar(SnackBar(content: Text('Added to "$name"')));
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
