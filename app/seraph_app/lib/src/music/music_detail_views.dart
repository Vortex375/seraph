// Detail pages for the Subsonic music library: one artist (their albums),
// one album (its tracks with cover art and a star/unstar toggle) and one
// music folder (browsable via `getMusicDirectory`, where `dir`-kind children
// open a nested level).
//
// Every page is playback-agnostic: it never touches the audio player itself.
// Instead it exposes three optional injectable callbacks - play-all,
// play-from-index and play-next - that the Music page fills in with
// `MusicPlayback`; a callback that is absent makes the action inert.
// Cover art cannot ride on plain `Image.network`: `/subsonic/rest/getCoverArt`
// requires the bearer auth header, so the bytes are fetched through Dio with
// `LoginController.authHeaders` (the `GalleryImageLoader` pattern) and a
// placeholder icon stands in on any error or missing id.
//
// Models and the HTTP client are reused as-is from `music_models.dart` and
// `subsonic_client.dart`; nothing here duplicates or re-implements them.

import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

/// Starts playback of [tracks] as a whole queue ("play all").
///
/// The pages stay playback-agnostic; `MusicPlayback` supplies this.
typedef PlayAllHandler = void Function(List<TrackChild> tracks);

/// Starts playback of [tracks] beginning at [index].
typedef PlayFromHandler = void Function(List<TrackChild> tracks, int index);

/// Queues [track] to play right after the current one ("play next").
typedef PlayNextHandler = void Function(TrackChild track);

/// Opens [albumId]'s album page on top of the current one (research R4).
///
/// A plain `Navigator.push`, so back returns to the originating screen with
/// its state intact (FR-006). When [highlightTrackId] is given, that track
/// row is highlighted and scrolled into view once the album loads (FR-004).
/// The client and the three play handlers pass through unchanged, so a page
/// opened from a track keeps the play behaviour of the page that opened it.
void openMusicAlbum(
  BuildContext context, {
  required String albumId,
  String? highlightTrackId,
  SubsonicClient? client,
  PlayAllHandler? onPlayAll,
  PlayFromHandler? onPlay,
  PlayNextHandler? onPlayNext,
}) {
  Navigator.of(context).push(
    MaterialPageRoute<void>(
      builder: (_) => AlbumDetailView(
        albumId: albumId,
        highlightTrackId: highlightTrackId,
        client: client,
        onPlayAll: onPlayAll,
        onPlay: onPlay,
        onPlayNext: onPlayNext,
      ),
    ),
  );
}

/// Opens [directoryId]'s folder page on top of the current one (research R4).
///
/// Same push-and-pass-through contract as [openMusicAlbum].
void openMusicFolder(
  BuildContext context, {
  required String directoryId,
  SubsonicClient? client,
  PlayAllHandler? onPlayAll,
  PlayFromHandler? onPlay,
  PlayNextHandler? onPlayNext,
}) {
  Navigator.of(context).push(
    MaterialPageRoute<void>(
      builder: (_) => FolderDetailView(
        directoryId: directoryId,
        client: client,
        onPlayAll: onPlayAll,
        onPlay: onPlay,
        onPlayNext: onPlayNext,
      ),
    ),
  );
}

/// Opens [artistId]'s artist page on top of the current one (research R4).
///
/// Same push-and-pass-through contract as [openMusicAlbum].
void openMusicArtist(
  BuildContext context, {
  required String artistId,
  SubsonicClient? client,
  PlayAllHandler? onPlayAll,
  PlayFromHandler? onPlay,
  PlayNextHandler? onPlayNext,
}) {
  Navigator.of(context).push(
    MaterialPageRoute<void>(
      builder: (_) => ArtistDetailView(
        artistId: artistId,
        client: client,
        onPlayAll: onPlayAll,
        onPlay: onPlay,
        onPlayNext: onPlayNext,
      ),
    ),
  );
}

/// The Share target for [track]: named by its file name (the title has no
/// extension and may hold a `/`), falling back to the title without a path.
ShareTarget shareTargetForTrack(TrackChild track) => ShareTarget(
      name: track.path.isEmpty ? track.title : track.path.split('/').last,
      serverPath: track.path.isEmpty ? null : track.path,
      mimeType: track.contentType.isEmpty ? null : track.contentType,
      size: track.size,
    );

/// The ⋮ overflow menu at the end of a track row
/// (contracts/music-ui.md § Track overflow menu).
///
/// Items, in this order, each shown only when its rule holds:
///
/// - **Share** — the Share Sheet for the Track's file (FR-023a); the target
///   is the Track's Space `path`, its content type and size.
/// - **Play next** — [showPlayNext] is set and [onPlayNext] is present; it
///   queues the track with the same handler as the inline button.
/// - **Add to playlist** — the track has an `id` (research R1);
///   opens the existing add-to-playlist sheet with `songIdToAdd`.
/// - **Go to album** — [showGoToAlbum] is set and the track has an
///   `albumId`; pushes the album page highlighting this track (FR-004).
/// - **Go to folder** — [showGoToFolder] is set and the track has a
///   `parent`; pushes the folder page for it (FR-005).
///
/// The three play handlers pass through to the pages the menu opens, so
/// those pages keep the play behaviour of the page that opened them.
class TrackMenuButton extends StatelessWidget {
  const TrackMenuButton({
    super.key,
    required this.track,
    required this.client,
    required this.showPlayNext,
    required this.showGoToAlbum,
    required this.showGoToFolder,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
  });

  /// The track the row shows; supplies `id`, `albumId` and `parent`.
  final TrackChild track;

  /// The client the menu's actions talk to.
  final SubsonicClient client;

  /// Whether the row has no inline Play next (the item's screen rule).
  final bool showPlayNext;

  /// Whether the row is not an album page (the item's screen rule).
  final bool showGoToAlbum;

  /// Whether the row is not a folder page (the item's screen rule).
  final bool showGoToFolder;

  /// Plays every track of an opened album; passed to the page.
  final PlayAllHandler? onPlayAll;

  /// Plays an opened album's tracks from an index; passed to the page.
  final PlayFromHandler? onPlay;

  /// Queues one track next; the inline "Play next" effect.
  final PlayNextHandler? onPlayNext;

  @override
  Widget build(BuildContext context) {
    return PopupMenuButton<String>(
      icon: const Icon(Icons.more_vert),
      tooltip: 'More actions',
      itemBuilder: (context) => [
        const PopupMenuItem<String>(
          value: 'share',
          child: Text('Share'),
        ),
        if (showPlayNext && onPlayNext != null)
          const PopupMenuItem<String>(
            value: 'playNext',
            child: Text('Play next'),
          ),
        if (track.id != null)
          const PopupMenuItem<String>(
            value: 'add',
            child: Text('Add to playlist'),
          ),
        if (showGoToAlbum && track.albumId != null)
          const PopupMenuItem<String>(
            value: 'goAlbum',
            child: Text('Go to album'),
          ),
        if (showGoToFolder && track.parent != null)
          const PopupMenuItem<String>(
            value: 'goFolder',
            child: Text('Go to folder'),
          ),
      ],
      onSelected: (value) {
        switch (value) {
          case 'share':
            showShareSheet(context, [shareTargetForTrack(track)]);
          case 'playNext':
            onPlayNext?.call(track);
          case 'add':
            showAddToPlaylistSheet(context, client: client, songId: track.id);
          case 'goAlbum':
            openMusicAlbum(
              context,
              albumId: track.albumId!,
              highlightTrackId: track.id,
              client: client,
              onPlayAll: onPlayAll,
              onPlay: onPlay,
              onPlayNext: onPlayNext,
            );
          case 'goFolder':
            openMusicFolder(
              context,
              directoryId: track.parent!,
              client: client,
              onPlayAll: onPlayAll,
              onPlay: onPlay,
              onPlayNext: onPlayNext,
            );
        }
      },
    );
  }
}

/// The albums of one artist, fetched with `getArtist`.
///
/// Shows every album the artist owns; the play-all action hands the flattened
/// songs of all albums to [onPlayAll], and each album row can play its own
/// songs or queue its first track next.
class ArtistDetailView extends StatefulWidget {
  const ArtistDetailView({
    super.key,
    required this.artistId,
    this.client,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
  });

  /// The artist id passed to `getArtist`.
  final String artistId;

  /// The client to talk to; defaults to the registered [SubsonicClient].
  final SubsonicClient? client;

  /// Plays every song of every album of this artist; inert when null.
  final PlayAllHandler? onPlayAll;

  /// Plays one album's songs from its first track; inert when null.
  final PlayFromHandler? onPlay;

  /// Queues the album's first track next; inert when null.
  final PlayNextHandler? onPlayNext;

  @override
  State<ArtistDetailView> createState() => _ArtistDetailViewState();
}

class _ArtistDetailViewState extends State<ArtistDetailView> {
  late final SubsonicClient _client;

  Artist? _artist;
  String? _error;

  @override
  void initState() {
    super.initState();
    _client = widget.client ?? Get.find<SubsonicClient>();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _artist = null;
      _error = null;
    });
    try {
      final result = await _client.call(
        'getArtist',
        params: {'id': widget.artistId},
      );
      final envelope = SubsonicEnvelope.fromJson(result);
      if (!mounted) return;
      setState(() => _artist = envelope.artist);
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _error = describeSubsonicError(e));
    }
  }

  /// [album]'s songs. `getArtist` lists albums without their songs, so they
  /// come from `getAlbum`.
  Future<List<TrackChild>> _songsOf(Album album) async {
    if (album.songs.isNotEmpty || album.id == null) return album.songs;
    final result = await _client.call('getAlbum', params: {'id': album.id});
    return SubsonicEnvelope.fromJson(result).album?.songs ?? const [];
  }

  /// Runs [action] with the songs of [albums] in album order; a failed
  /// lookup is reported instead of playing a partial queue.
  Future<void> _withSongs(
    List<Album> albums,
    void Function(List<TrackChild> songs) action,
  ) async {
    final messenger = ScaffoldMessenger.of(context);
    try {
      final songs = [for (final album in albums) ...await _songsOf(album)];
      if (mounted && songs.isNotEmpty) action(songs);
    } on Exception catch (e) {
      messenger.showSnackBar(
        SnackBar(content: Text('Could not play: ${describeSubsonicError(e)}')),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final artist = _artist;
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: Text(
          artist != null && artist.name.isNotEmpty ? artist.name : 'Artist',
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.play_arrow),
            tooltip: 'Play all',
            onPressed: widget.onPlayAll == null ||
                    artist == null ||
                    artist.albums.isEmpty
                ? null
                : () => _withSongs(artist.albums, widget.onPlayAll!),
          ),
        ],
      ),
      body: _buildBody(context, artist),
    );
  }

  Widget _buildBody(BuildContext context, Artist? artist) {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    if (artist == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (artist.albums.isEmpty) {
      return const Center(child: Text('No albums'));
    }
    return FastScroll(
      builder: (context, scroll) => ListView.builder(
        controller: scroll,
        itemCount: artist.albums.length,
        itemBuilder: (context, i) => _albumTile(context, artist.albums[i]),
      ),
    );
  }

  Widget _albumTile(BuildContext context, Album album) {
    final canPlay = album.id != null || album.songs.isNotEmpty;
    final details = <String>[
      if (album.year != null) '${album.year}',
      if (album.songCount > 0) '${album.songCount} songs',
    ].join(' · ');
    return ListTile(
      leading: SubsonicCoverArt(
        client: _client,
        coverArtId: album.coverArt,
        size: 56,
      ),
      title: Text(album.name.isEmpty ? '(untitled album)' : album.name),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          IconButton(
            icon: const Icon(Icons.play_arrow),
            tooltip: 'Play album',
            onPressed: !canPlay || widget.onPlay == null
                ? null
                : () =>
                    _withSongs([album], (songs) => widget.onPlay!(songs, 0)),
          ),
          IconButton(
            icon: const Icon(Icons.queue),
            tooltip: 'Play next',
            onPressed: !canPlay || widget.onPlayNext == null
                ? null
                : () => _withSongs([
                      album,
                    ], (songs) => widget.onPlayNext!(songs.first)),
          ),
        ],
      ),
      onTap: album.id == null
          ? null
          : () => Navigator.of(context).push(
                MaterialPageRoute<void>(
                  builder: (_) => AlbumDetailView(
                    albumId: album.id!,
                    client: _client,
                    onPlayAll: widget.onPlayAll,
                    onPlay: widget.onPlay,
                    onPlayNext: widget.onPlayNext,
                  ),
                ),
              ),
    );
  }
}

/// One album: its cover art, metadata and track list, plus the star/unstar
/// toggle (`star`/`unstar` with the album id) required by FR-023.
///
/// Tapping a track plays the album from that track; the queue icon on a row
/// queues that single track next. The app bar's Share button opens the
/// Share Sheet for the whole album as a multi-selection of its Tracks
/// (FR-023a, research.md R12).
class AlbumDetailView extends StatefulWidget {
  const AlbumDetailView({
    super.key,
    required this.albumId,
    this.client,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
    this.highlightTrackId,
  });

  /// The album id passed to `getAlbum`.
  final String albumId;

  /// The track the deep link (`/music/album?...&track=`) points at: that
  /// row is highlighted and scrolled into view once the album loads.
  final String? highlightTrackId;

  /// The client to talk to; defaults to the registered [SubsonicClient].
  final SubsonicClient? client;

  /// Plays the whole album from its first track; inert when null.
  final PlayAllHandler? onPlayAll;

  /// Plays the album's tracks starting at the tapped index; inert when null.
  final PlayFromHandler? onPlay;

  /// Queues one track next; inert when null.
  final PlayNextHandler? onPlayNext;

  @override
  State<AlbumDetailView> createState() => _AlbumDetailViewState();
}

class _AlbumDetailViewState extends State<AlbumDetailView> {
  late final SubsonicClient _client;

  Album? _album;
  String? _error;

  /// The album (or the track-only link target) no longer exists on the
  /// server; the page shows "No longer available" instead (FR-008 edge
  /// case: the link was removed since the answer).
  bool _notFound = false;

  /// The key of the highlighted track row, so the list can scroll to it.
  final GlobalKey _highlightKey = GlobalKey();

  /// The key of the list's first item (cover art + info line), so the
  /// deep-link scroll can estimate past it.
  final GlobalKey _headerKey = GlobalKey();

  /// The track list's scroll controller, for the deep-link scroll.
  final ScrollController _trackScroll = ScrollController();

  @override
  void dispose() {
    _trackScroll.dispose();
    super.dispose();
  }

  /// Mirrors `album.starred != null` so the toggle can flip locally without
  /// refetching; null on the model means unstarred.
  bool _starred = false;
  bool _starBusy = false;

  /// The album's artist id when it is known: `artistId`, or else the first
  /// non-null `artists[].id` (the multi-artist reference list). Null when
  /// the server reports no artist; "Go to artist" stays hidden then
  /// (contracts/music-ui.md § Album page, FR-009).
  String? get _knownArtistId {
    final album = _album;
    if (album == null) return null;
    final direct = album.artistId;
    if (direct != null) return direct;
    for (final ref in album.artists) {
      if (ref.id != null) return ref.id;
    }
    return null;
  }

  @override
  void initState() {
    super.initState();
    _client = widget.client ?? Get.find<SubsonicClient>();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _album = null;
      _error = null;
      _notFound = false;
    });
    try {
      final result = await _client.call(
        'getAlbum',
        params: {'id': widget.albumId},
      );
      final envelope = SubsonicEnvelope.fromJson(result);
      final album = envelope.album;
      if (!mounted) return;
      setState(() {
        _album = album;
        _notFound = album == null;
        _starred = album != null && album.starred != null;
      });
      if (album != null && widget.highlightTrackId != null) {
        _scrollToHighlight();
      }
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

  /// Scrolls the highlighted track row into view once the album is up.
  ///
  /// The list builds only its visible rows, so the target row does not
  /// exist yet: first jump near it (a row is roughly 80px), then place it
  /// exactly with [Scrollable.ensureVisible] once it is built.
  void _scrollToHighlight() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_trackScroll.hasClients) return;
      final songs = _album?.songs ?? const <TrackChild>[];
      final index = songs.indexWhere(
        (track) => track.id == widget.highlightTrackId,
      );
      if (index < 0) return;
      // The header is item 0 of the scrolling list, so it sits above every
      // track row: add its rendered height to the estimate (FR-011).
      final headerHeight =
          (_headerKey.currentContext?.findRenderObject() as RenderBox?)
                  ?.size
                  .height ??
              0;
      _trackScroll.jumpTo(
        (index * 80.0 - 100 + headerHeight).clamp(
          0.0,
          _trackScroll.position.maxScrollExtent,
        ),
      );
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final context = _highlightKey.currentContext;
        if (context != null) {
          Scrollable.ensureVisible(context, alignment: 0.1);
        }
      });
    });
  }

  Future<void> _toggleStar() async {
    final album = _album;
    final id = album?.id;
    if (id == null || _starBusy) return;
    setState(() => _starBusy = true);
    final messenger = ScaffoldMessenger.of(context);
    try {
      if (_starred) {
        await _client.call('unstar', params: {'id': id});
      } else {
        await _client.call('star', params: {'id': id});
      }
      if (!mounted) return;
      setState(() {
        _starred = !_starred;
        _starBusy = false;
      });
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _starBusy = false);
      messenger.showSnackBar(
        SnackBar(
          content: Text('Could not update star: ${describeSubsonicError(e)}'),
        ),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final album = _album;
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: Text(
          album != null && album.name.isNotEmpty ? album.name : 'Album',
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.play_arrow),
            tooltip: 'Play all',
            onPressed:
                widget.onPlayAll == null || album == null || album.songs.isEmpty
                    ? null
                    : () => widget.onPlayAll!(album.songs),
          ),
          // FR-023a / research.md R12 (T049): the whole album as a
          // multi-selection of its Tracks; the album name is the share
          // link's default title. Artist pages, Subsonic Playlists and
          // the queue offer no Share button (FR-023a).
          IconButton(
            icon: const Icon(Icons.share),
            tooltip: 'Share',
            onPressed: album == null || album.songs.isEmpty
                ? null
                : () => _showAlbumShare(context, album),
          ),
          IconButton(
            icon: Icon(_starred ? Icons.star : Icons.star_border),
            tooltip: _starred ? 'Unstar' : 'Star',
            onPressed: album?.id == null || _starBusy ? null : _toggleStar,
          ),
          // The album-level overflow menu (contracts/music-ui.md § Album
          // page): "Add to playlist" moved here from its own app-bar
          // button, and "Go to artist" (FR-009) joins it when an artist
          // id is known.
          PopupMenuButton<String>(
            icon: const Icon(Icons.more_vert),
            tooltip: 'More actions',
            itemBuilder: (context) => [
              if (album?.id != null)
                const PopupMenuItem<String>(
                  value: 'add',
                  child: Text('Add to playlist'),
                ),
              if (_knownArtistId != null)
                const PopupMenuItem<String>(
                  value: 'goArtist',
                  child: Text('Go to artist'),
                ),
            ],
            onSelected: (value) {
              switch (value) {
                case 'add':
                  showAddToPlaylistSheet(
                    context,
                    client: _client,
                    albumId: album!.id!,
                  );
                case 'goArtist':
                  openMusicArtist(
                    context,
                    artistId: _knownArtistId!,
                    client: _client,
                    onPlayAll: widget.onPlayAll,
                    onPlay: widget.onPlay,
                    onPlayNext: widget.onPlayNext,
                  );
              }
            },
          ),
        ],
      ),
      body: _buildBody(context, album),
    );
  }

  Widget _buildBody(BuildContext context, Album? album) {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(message: error, onRetry: _load);
    }
    if (_notFound) {
      return const Center(child: Text('No longer available'));
    }
    if (album == null) {
      return const Center(child: CircularProgressIndicator());
    }
    final info = <String>[
      if (album.artist.isNotEmpty) album.artist,
      if (album.year != null) '${album.year}',
      if (album.songCount > 0) '${album.songCount} songs',
      if (album.duration > 0) formatSubsonicDuration(album.duration),
    ].join(' · ');
    final songs = album.songs;
    // One scrolling list (contracts/music-ui.md § Album page): the header
    // is item 0 and scrolls away with the tracks while the app bar stays;
    // an empty album shows the header, then "No tracks" as item 1.
    return FastScroll(
      controller: _trackScroll,
      builder: (context, scroll) => ListView.builder(
        controller: scroll,
        itemCount: songs.isEmpty ? 2 : songs.length + 1,
        itemBuilder: (context, i) {
          if (i == 0) return _buildHeader(album, info);
          if (songs.isEmpty) {
            return const Padding(
              padding: EdgeInsets.symmetric(vertical: 24),
              child: Center(child: Text('No tracks')),
            );
          }
          // Item i + 1 is song i: _trackTile keeps the song index.
          return _trackTile(context, songs, i - 1);
        },
      ),
    );
  }

  /// FR-023a / research.md R12 (T049): the album page's Share - the whole
  /// album opens the Share Sheet as a multi-selection of its Tracks (one
  /// target per Track's Space `path`, the same shape the file browser
  /// builds), and the share link defaults its title to the album name.
  void _showAlbumShare(BuildContext context, Album album) {
    showShareSheet(
      context,
      [for (final track in album.songs) shareTargetForTrack(track)],
      defaultTitle: album.name.isEmpty ? null : album.name,
    );
  }

  /// The list's first item: cover art and info line, keyed so the
  /// deep-link scroll can measure it.
  Widget _buildHeader(Album album, String info) {
    return Column(
      key: _headerKey,
      mainAxisSize: MainAxisSize.min,
      children: [
        Padding(
          padding: const EdgeInsets.only(top: 16),
          child: SubsonicCoverArt(
            client: _client,
            coverArtId: album.coverArt,
            size: 200,
          ),
        ),
        if (info.isNotEmpty)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 8),
            child: Text(info, textAlign: TextAlign.center),
          ),
      ],
    );
  }

  Widget _trackTile(BuildContext context, List<TrackChild> tracks, int index) {
    final track = tracks[index];
    final onPlay = widget.onPlay;
    final onPlayNext = widget.onPlayNext;
    final details = <String>[
      if (track.artist.isNotEmpty) track.artist,
      if (track.duration > 0) formatSubsonicDuration(track.duration),
    ].join(' · ');
    final highlighted =
        widget.highlightTrackId != null && track.id == widget.highlightTrackId;
    return ListTile(
      key: highlighted ? _highlightKey : null,
      selected: highlighted,
      selectedTileColor: Theme.of(context).colorScheme.secondaryContainer,
      leading: Text(
        track.trackNumber != null ? '${track.trackNumber}' : '${index + 1}',
        textAlign: TextAlign.center,
      ),
      title: Text(track.title.isEmpty ? '(untitled track)' : track.title),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          _TrackStarButton(client: _client, track: track),
          IconButton(
            icon: const Icon(Icons.queue_music),
            tooltip: 'Play next',
            onPressed: onPlayNext == null ? null : () => onPlayNext(track),
          ),
          // Three buttons at phone width (FR-008): Star, Play next and the
          // menu. Add to playlist lives in the menu; an album row never
          // offers "Go to album" (FR-002) but "Go to folder" (FR-003).
          TrackMenuButton(
            track: track,
            client: _client,
            showPlayNext: false,
            showGoToAlbum: false,
            showGoToFolder: true,
            onPlayAll: widget.onPlayAll,
            onPlay: widget.onPlay,
            onPlayNext: widget.onPlayNext,
          ),
        ],
      ),
      onTap: onPlay == null ? null : () => onPlay(tracks, index),
    );
  }
}

/// Browsing of one music folder via `getMusicDirectory`.
///
/// `dir`-kind children open a nested directory level (with a back button in
/// the app bar to step back up), audio children are playable: tapping one
/// plays the folder's audio tracks from that track, the queue icon queues a
/// single track next, and play-all hands the current folder's audio tracks
/// (not recursively) to [onPlayAll].
class FolderDetailView extends StatefulWidget {
  const FolderDetailView({
    super.key,
    required this.directoryId,
    this.client,
    this.onPlayAll,
    this.onPlay,
    this.onPlayNext,
  });

  /// The directory id passed to `getMusicDirectory` for the first level.
  final String directoryId;

  /// The client to talk to; defaults to the registered [SubsonicClient].
  final SubsonicClient? client;

  /// Plays the current folder's audio tracks; inert when null.
  final PlayAllHandler? onPlayAll;

  /// Plays the current folder's audio tracks from the tapped one; inert when
  /// null. The index counts audio tracks only, directories excluded.
  final PlayFromHandler? onPlay;

  /// Queues one audio track next; inert when null.
  final PlayNextHandler? onPlayNext;

  @override
  State<FolderDetailView> createState() => _FolderDetailViewState();
}

class _FolderDetailViewState extends State<FolderDetailView> {
  late final SubsonicClient _client;

  MusicDirectory? _current;
  String? _error;
  bool _loading = false;

  @override
  void initState() {
    super.initState();
    _client = widget.client ?? Get.find<SubsonicClient>();
    _load(widget.directoryId);
  }

  /// The current folder's playable (non-`dir`) children, in server order.
  List<TrackChild> get _audioTracks {
    final dir = _current;
    if (dir == null) return const [];
    return dir.children.where((c) => !c.isDir).toList(growable: false);
  }

  Future<void> _load(String id) async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final result = await _client.call(
        'getMusicDirectory',
        params: {'id': id},
      );
      final envelope = SubsonicEnvelope.fromJson(result);
      if (!mounted) return;
      setState(() {
        _current = envelope.directory ?? MusicDirectory(id: id, name: id);
        _loading = false;
      });
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = describeSubsonicError(e);
      });
    }
  }

  /// Each level is its own route, so going back finds the parent listing
  /// where it was left.
  void _openFolder(String id) {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => FolderDetailView(
          directoryId: id,
          client: widget.client,
          onPlayAll: widget.onPlayAll,
          onPlay: widget.onPlay,
          onPlayNext: widget.onPlayNext,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final current = _current;
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: Text(
          current != null && current.name.isNotEmpty ? current.name : 'Folder',
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.play_arrow),
            tooltip: 'Play all',
            onPressed: widget.onPlayAll == null || _audioTracks.isEmpty
                ? null
                : () => widget.onPlayAll!(_audioTracks),
          ),
        ],
      ),
      body: _buildBody(context),
    );
  }

  Widget _buildBody(BuildContext context) {
    final error = _error;
    if (error != null) {
      return SubsonicErrorBody(
        message: error,
        onRetry: () => _load(widget.directoryId),
      );
    }
    final current = _current;
    if (_loading || current == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (current.children.isEmpty) {
      return const Center(child: Text('Empty folder'));
    }
    final tracks = _audioTracks;
    return FastScroll(
      label: FastScroll.letter([
// folders and files are listed by file name, not by tag title
        for (final c in current.children)
          c.isDir || c.path.isEmpty ? c.title : c.path.split('/').last,
      ]),
      builder: (context, scroll) => ListView.builder(
        controller: scroll,
        itemCount: current.children.length,
        itemBuilder: (context, i) {
          final child = current.children[i];
          if (child.isDir) {
            return _dirTile(context, child);
          }
          // looked up, not counted: rows are built again on every rebuild
          return _audioTile(context, child, tracks.indexOf(child));
        },
      ),
    );
  }

  Widget _dirTile(BuildContext context, TrackChild child) {
    final id = child.id;
    return ListTile(
      leading: const Icon(Icons.folder),
      title: Text(child.title.isEmpty ? '(untitled folder)' : child.title),
      onTap: id == null ? null : () => _openFolder(id),
    );
  }

  Widget _audioTile(BuildContext context, TrackChild track, int audioIndex) {
    final onPlay = widget.onPlay;
    final onPlayNext = widget.onPlayNext;
    final details = <String>[
      if (track.artist.isNotEmpty) track.artist,
      if (track.duration > 0) formatSubsonicDuration(track.duration),
    ].join(' · ');
    return ListTile(
      leading: SubsonicCoverArt(
        client: _client,
        coverArtId: track.coverArt,
        size: 40,
      ),
      title: Text(track.title.isEmpty ? '(untitled track)' : track.title),
      subtitle: details.isEmpty ? null : Text(details),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          _TrackStarButton(client: _client, track: track),
          IconButton(
            icon: const Icon(Icons.queue_music),
            tooltip: 'Play next',
            onPressed: onPlayNext == null ? null : () => onPlayNext(track),
          ),
          // Three buttons at phone width (FR-008): Star, Play next and the
          // menu. Add to playlist lives in the menu; a folder row never
          // offers "Go to folder" (FR-003) but "Go to album" (FR-002).
          TrackMenuButton(
            track: track,
            client: _client,
            showPlayNext: false,
            showGoToAlbum: true,
            showGoToFolder: false,
            onPlayAll: widget.onPlayAll,
            onPlay: widget.onPlay,
            onPlayNext: widget.onPlayNext,
          ),
        ],
      ),
      onTap: onPlay == null ? null : () => onPlay(_audioTracks, audioIndex),
    );
  }
}

/// Star/unstar toggle for one track (`star`/`unstar` with its `id`),
/// initialised from the server's `starred`.
class _TrackStarButton extends StatefulWidget {
  const _TrackStarButton({required this.client, required this.track});

  final SubsonicClient client;
  final TrackChild track;

  @override
  State<_TrackStarButton> createState() => _TrackStarButtonState();
}

class _TrackStarButtonState extends State<_TrackStarButton> {
  late bool _starred = widget.track.starred != null;
  bool _busy = false;

  Future<void> _toggle() async {
    final id = widget.track.id;
    if (id == null || _busy) return;
    setState(() => _busy = true);
    final messenger = ScaffoldMessenger.of(context);
    try {
      await widget.client.call(
        _starred ? 'unstar' : 'star',
        params: {'id': id},
      );
      if (!mounted) return;
      setState(() {
        _starred = !_starred;
        _busy = false;
      });
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() => _busy = false);
      messenger.showSnackBar(
        SnackBar(
          content: Text('Could not update star: ${describeSubsonicError(e)}'),
        ),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    return IconButton(
      icon: Icon(_starred ? Icons.star : Icons.star_border),
      tooltip: _starred ? 'Unstar track' : 'Star track',
      onPressed: widget.track.id == null || _busy ? null : _toggle,
    );
  }
}

/// A Subsonic cover-art image at [size] pixels square.
///
/// Fetched through the client's Dio with the bearer auth header
/// (`LoginController.authHeaders`), because `/subsonic/rest/getCoverArt`
/// rejects plain unauthenticated requests. Shows a placeholder icon while
/// loading, when [coverArtId] is null, and on any fetch or decode error.
class SubsonicCoverArt extends StatefulWidget {
  const SubsonicCoverArt({
    super.key,
    required this.client,
    this.coverArtId,
    required this.size,
  });

  /// Provides the cover-art URL, the auth headers and the HTTP client.
  final SubsonicClient client;

  /// The `getCoverArt` id; null renders the placeholder directly.
  final String? coverArtId;

  /// Width and height of the rendered square, in logical pixels.
  final double size;

  @override
  State<SubsonicCoverArt> createState() => _SubsonicCoverArtState();
}

class _SubsonicCoverArtState extends State<SubsonicCoverArt> {
  late Future<Uint8List?> _bytes;

  @override
  void initState() {
    super.initState();
    _bytes = _fetch();
  }

  @override
  void didUpdateWidget(covariant SubsonicCoverArt oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.coverArtId != widget.coverArtId) {
      _bytes = _fetch();
    }
  }

  /// Bytes of the cover art, or null when there is no id or the fetch fails.
  Future<Uint8List?> _fetch() async {
    final id = widget.coverArtId;
    if (id == null) return null;
    try {
      final response = await widget.client.dio.get<List<int>>(
        widget.client.coverArtUrl(id, size: widget.size.round()),
        options: Options(
          responseType: ResponseType.bytes,
          headers: await widget.client.loginController.authHeaders(),
        ),
      );
      final data = response.data;
      return data == null ? null : Uint8List.fromList(data);
    } on Exception catch (_) {
      return null;
    }
  }

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: widget.size,
      height: widget.size,
      child: FutureBuilder<Uint8List?>(
        future: _bytes,
        builder: (context, snapshot) {
          final bytes = snapshot.data;
          if (bytes == null || bytes.isEmpty) {
            return _placeholder(context);
          }
          return ClipRRect(
            borderRadius: BorderRadius.circular(widget.size > 64 ? 12 : 4),
            child: Image.memory(
              bytes,
              width: widget.size,
              height: widget.size,
              fit: BoxFit.cover,
              errorBuilder: (context, error, stackTrace) =>
                  _placeholder(context),
            ),
          );
        },
      ),
    );
  }

  Widget _placeholder(BuildContext context) {
    return Container(
      color: Theme.of(context).colorScheme.surfaceContainerHighest,
      child: Icon(
        Icons.album,
        size: widget.size / 2,
        color: Theme.of(context).colorScheme.onSurfaceVariant,
      ),
    );
  }
}

/// The inline error state the detail pages show when a Subsonic call fails:
/// the server's message plus a retry button. Keeps a failed load from
/// crashing or blanking the page.
class SubsonicErrorBody extends StatelessWidget {
  const SubsonicErrorBody({
    super.key,
    required this.message,
    required this.onRetry,
  });

  /// The message shown to the user (the Subsonic error's `message`).
  final String message;

  /// Called when the user taps retry; the page reloads its data.
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              Icons.error_outline,
              size: 48,
              color: Theme.of(context).colorScheme.error,
            ),
            const SizedBox(height: 12),
            Text(message, textAlign: TextAlign.center),
            const SizedBox(height: 12),
            FilledButton(onPressed: onRetry, child: const Text('Retry')),
          ],
        ),
      ),
    );
  }
}

/// Human-readable description of a failed Subsonic call: the server's error
/// message for [SubsonicException], the plain `toString` for anything else.
String describeSubsonicError(Object error) => switch (error) {
      final SubsonicException e when e.message.isNotEmpty => e.message,
      final SubsonicException e => 'Subsonic error ${e.code}',
      _ => '$error',
    };

/// Formats [seconds] as `m:ss` (or `h:mm:ss` beyond an hour) for track and
/// album durations.
String formatSubsonicDuration(int seconds) {
  final hours = seconds ~/ 3600;
  final minutes = (seconds % 3600) ~/ 60;
  final secs = seconds % 60;
  final mm = minutes.toString().padLeft(hours > 0 ? 2 : 1, '0');
  final ss = secs.toString().padLeft(2, '0');
  return hours > 0 ? '$hours:$mm:$ss' : '$mm:$ss';
}
