// The Music page: Starred, Playlists, Artists, Albums, Years, Genres and
// Folders tabs, an app-bar search button that swaps the title for a
// debounced `search3` field (like the gallery), and the empty-library
// prompt that points at the Music Folders screen. Every play
// action goes through [MusicPlayback], which hands Space paths to the
// app's audio player.

import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/music/api_keys_view.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/music_playback.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

/// Route name of the Music page.
const kMusicViewRouteName = '/music';

/// Route name the empty-library prompt links to.
const kMusicFoldersRouteName = '/music/folders';

/// The Music page over the injected [client].
class MusicView extends StatefulWidget {
  const MusicView({
    super.key,
    required this.client,
    this.musicFoldersRoute = kMusicFoldersRouteName,
  });

  /// The Subsonic client to browse with; injected so tests can swap it.
  final SubsonicClient client;

  /// Where the empty-library prompt links for adding a Music Folder.
  final String musicFoldersRoute;

  @override
  State<MusicView> createState() => _MusicViewState();
}

class _MusicViewState extends State<MusicView> {
  static const _searchDebounce = Duration(milliseconds: 300);

  final TextEditingController _searchController = TextEditingController();
  Timer? _searchDebounceTimer;

  bool _foldersChecked = false;
  bool _libraryEmpty = false;

  /// Whether the app bar shows the search field (gallery-style toggle).
  bool _searching = false;

  /// The committed (debounced) search query; empty shows the tabs.
  String _searchQuery = '';

  @override
  void initState() {
    super.initState();
    _checkLibrary();
  }

  @override
  void dispose() {
    _searchDebounceTimer?.cancel();
    _searchController.dispose();
    super.dispose();
  }

  /// Scenario 5 gate: an account without Music Folders gets the prompt
  /// instead of empty tabs.
  Future<void> _checkLibrary() async {
    List<_MusicFolder> folders;
    try {
      final result = await widget.client.call('getMusicFolders');
      folders = _parseFolders(result);
    } on Exception {
      // A failed check must not lock the user out; fall through to the tabs.
      folders = const [];
    }
    if (!mounted) return;
    setState(() {
      _foldersChecked = true;
      _libraryEmpty = folders.isEmpty;
    });
  }

  static List<_MusicFolder> _parseFolders(Map<String, dynamic> result) {
    final raw = result['musicFolders'];
    final list = raw is Map ? raw['musicFolder'] : null;
    if (list is! List) return const [];
    return [
      for (final element in list)
        if (element is Map<String, dynamic>)
          _MusicFolder(
            id: '${element['id']}',
            name: element['name'] is String ? element['name'] as String : '',
          ),
    ];
  }

  void _onSearchChanged(String query) {
    _searchDebounceTimer?.cancel();
    if (query.trim().isEmpty) {
      setState(() => _searchQuery = '');
      return;
    }
    _searchDebounceTimer = Timer(_searchDebounce, () {
      if (mounted) setState(() => _searchQuery = query);
    });
  }

  /// Gallery-style search toggle: the magnifier swaps the app-bar title for
  /// the search field; closing it clears the query and shows the tabs again.
  void _toggleSearch() {
    setState(() {
      _searching = !_searching;
      if (!_searching) {
        _searchDebounceTimer?.cancel();
        _searchController.clear();
        _searchQuery = '';
      }
    });
  }

  late final MusicPlayback _playback = Get.find<MusicPlayback>();

  void _playAll(List<TrackChild> tracks) => _playback.playAll(tracks);

  void _play(List<TrackChild> tracks, int index) =>
      _playback.playAll(tracks, startIndex: index);

  /// Resolves an album's songs with `getAlbum` and starts them from track 0.
  Future<void> _playAlbum(Album album) async {
    if (album.id == null) return;
    try {
      final result = await widget.client.call(
        'getAlbum',
        params: {'id': album.id},
      );
      if (!mounted) return;
      _playAll(SubsonicEnvelope.fromJson(result).album?.songs ?? const []);
    } on Exception {
      // A play failure is inert here; the detail view surfaces browse errors.
    }
  }

  MusicActions get _actions => MusicActions(
        client: widget.client,
        playAll: _playAll,
        play: _play,
        playNext: _playback.playNext,
        playAlbum: _playAlbum,
      );

  @override
  Widget build(BuildContext context) {
    if (!_foldersChecked) {
      return Scaffold(
        bottomNavigationBar: const MediaBottomBar(),
        appBar: seraphAppBar(context, routeName: kMusicViewRouteName),
        body: const Center(child: CircularProgressIndicator()),
      );
    }
    if (_libraryEmpty) {
      return Scaffold(
        bottomNavigationBar: const MediaBottomBar(),
        appBar: seraphAppBar(context, routeName: kMusicViewRouteName),
        body: _EmptyLibraryPrompt(
          onAddFolder: () {
            Navigator.of(context).pushNamed(widget.musicFoldersRoute);
          },
        ),
      );
    }
    return DefaultTabController(
      length: 7,
      child: Scaffold(
        bottomNavigationBar: const MediaBottomBar(),
        appBar: seraphAppBar(
          context,
          routeName: kMusicViewRouteName,
          title: _searching
              ? TextField(
                  controller: _searchController,
                  autofocus: true,
                  decoration: const InputDecoration(
                    hintText: 'Search music',
                    border: InputBorder.none,
                  ),
                  onChanged: _onSearchChanged,
                )
              : null,
          actions: [
            IconButton(
              icon: Icon(_searching ? Icons.close : Icons.search),
              tooltip: _searching ? 'Close search' : 'Search music',
              onPressed: _toggleSearch,
            ),
            IconButton(
              icon: const Icon(Icons.key),
              tooltip: 'API keys',
              onPressed: () =>
                  Navigator.of(context).pushNamed(ApiKeysView.routeName),
            ),
          ],
          bottom: _searching
              // The tab bar is non-functional over search results.
              ? null
              : const TabBar(
                  isScrollable: true,
                  tabAlignment: TabAlignment.start,
                  tabs: [
                    Tab(text: 'Starred'),
                    Tab(text: 'Playlists'),
                    Tab(text: 'Artists'),
                    Tab(text: 'Albums'),
                    Tab(text: 'Years'),
                    Tab(text: 'Genres'),
                    Tab(text: 'Folders'),
                  ],
                ),
        ),
        body: _searchQuery.isEmpty
            ? TabBarView(
                children: [
                  _StarredTab(actions: _actions),
                  MusicPlaylistsView(
                    client: widget.client,
                    onPlayAll: _playAll,
                    onPlay: _play,
                    onPlayNext: _playback.playNext,
                  ),
                  _ArtistsTab(actions: _actions),
                  _PagedAlbumList(
                    actions: _actions,
                    type: 'alphabeticalByName',
                  ),
                  _PagedAlbumList(
                    actions: _actions,
                    type: 'byYear',
                    // Newest first; the protocol wants both bounds.
                    extra: {'fromYear': DateTime.now().year, 'toYear': 0},
                  ),
                  _GenresTab(actions: _actions),
                  _FoldersTab(
                    actions: _actions,
                    musicFoldersRoute: widget.musicFoldersRoute,
                  ),
                ],
              )
            : _SearchResults(
                query: _searchQuery,
                actions: _actions,
                onPlaySong: (song) => _play([song], 0),
              ),
      ),
    );
  }
}

/// The empty-library prompt (US3 scenario 5): links to the Music Folders
/// screen so the user can add one.
class _EmptyLibraryPrompt extends StatelessWidget {
  const _EmptyLibraryPrompt({required this.onAddFolder});

  final VoidCallback onAddFolder;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          const Icon(Icons.music_note, size: 48),
          const SizedBox(height: 8),
          const Text('No Music Folders yet.'),
          const SizedBox(height: 16),
          FilledButton(
            onPressed: onAddFolder,
            child: const Text('Add a Music Folder'),
          ),
        ],
      ),
    );
  }
}

/// A lazily-loading, state-kept tab body: calls [load] on first build and
/// keeps the result while the page lives.
class _LazyTabView<T> extends StatefulWidget {
  const _LazyTabView({required this.load, required this.builder, this.isEmpty});

  final Future<T> Function() load;
  final Widget Function(BuildContext context, T data) builder;

  /// Reports the loaded data as empty (shows "Nothing here yet."); defaults
  /// to empty-list detection.
  final bool Function(T data)? isEmpty;

  @override
  State<_LazyTabView<T>> createState() => _LazyTabViewState<T>();
}

class _LazyTabViewState<T> extends State<_LazyTabView<T>>
    with AutomaticKeepAliveClientMixin {
  late final Future<T> _future = widget.load();

  @override
  bool get wantKeepAlive => true;

  @override
  Widget build(BuildContext context) {
    super.build(context);
    return FutureBuilder<T>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.hasError) {
          return Center(child: Text('${snapshot.error}'));
        }
        if (!snapshot.hasData) {
          return const Center(child: CircularProgressIndicator());
        }
        final data = snapshot.data;
        if (data == null) {
          return const Center(child: CircularProgressIndicator());
        }
        final empty =
            widget.isEmpty?.call(data) ?? (data is List && data.isEmpty);
        if (empty) {
          return const Center(child: Text('Nothing here yet.'));
        }
        return widget.builder(context, data);
      },
    );
  }
}

/// What the tabs need to browse and play, bundled so it threads through the
/// detail pages once.
class MusicActions {
  const MusicActions({
    required this.client,
    required this.playAll,
    required this.play,
    required this.playNext,
    required this.playAlbum,
  });

  /// Builds the actions from the registered [SubsonicClient] and
  /// [MusicPlayback], for pages built outside the Music view (the deep-link
  /// routes in `music_routes.dart`) where no injected client exists.
  factory MusicActions.fromGet() {
    final client = Get.find<SubsonicClient>();
    final playback = Get.find<MusicPlayback>();
    return MusicActions(
      client: client,
      playAll: playback.playAll,
      play: (tracks, index) => playback.playAll(tracks, startIndex: index),
      playNext: playback.playNext,
      playAlbum: (album) async {
        if (album.id == null) return;
        try {
          final result = await client.call(
            'getAlbum',
            params: {'id': album.id},
          );
          playback.playAll(
            SubsonicEnvelope.fromJson(result).album?.songs ?? const [],
          );
        } on Exception {
          // A failed play is inert here, as on the Music page itself.
        }
      },
    );
  }

  final SubsonicClient client;
  final PlayAllHandler playAll;
  final PlayFromHandler play;
  final PlayNextHandler playNext;
  final Future<void> Function(Album album) playAlbum;
}

/// Opens the artist's albums in [ArtistDetailView] via the shared helper.
void _openArtist(BuildContext context, MusicActions actions, String artistId) {
  openMusicArtist(
    context,
    artistId: artistId,
    client: actions.client,
    onPlayAll: actions.playAll,
    onPlay: actions.play,
    onPlayNext: actions.playNext,
  );
}

/// Opens the album's track list in [AlbumDetailView] via the shared helper.
void _openAlbum(BuildContext context, MusicActions actions, String albumId) {
  openMusicAlbum(
    context,
    albumId: albumId,
    client: actions.client,
    onPlayAll: actions.playAll,
    onPlay: actions.play,
    onPlayNext: actions.playNext,
  );
}

/// The album row shared by the album lists, search results and the Starred
/// tab: cover art, name, artist/year subtitle, a play button, and a tap that
/// opens the album.
Widget _albumTile(BuildContext context, MusicActions actions, Album album) {
  final artistName =
      album.artist.isNotEmpty ? album.artist : album.displayArtist;
  final subtitle = [
    if (artistName.isNotEmpty) artistName,
    if (album.year != null) '${album.year}',
  ].join(' · ');
  return ListTile(
    leading: SubsonicCoverArt(
      client: actions.client,
      coverArtId: album.coverArt,
      size: 48,
    ),
    title: Text(album.name),
    subtitle: subtitle.isNotEmpty ? Text(subtitle) : null,
    trailing: IconButton(
      tooltip: 'Play album',
      icon: const Icon(Icons.play_arrow),
      onPressed: () => actions.playAlbum(album),
    ),
    onTap:
        album.id == null ? null : () => _openAlbum(context, actions, album.id!),
  );
}

/// A track row: cover art, title, artist subtitle; a tap plays the track.
Widget _trackTile(
  BuildContext context,
  MusicActions actions,
  TrackChild track, {
  VoidCallback? onTap,
}) {
  return ListTile(
    leading: SubsonicCoverArt(
      client: actions.client,
      coverArtId: track.coverArt,
      size: 40,
    ),
    title: Text(track.title),
    subtitle: track.artist.isNotEmpty ? Text(track.artist) : null,
    trailing: TrackMenuButton(
      track: track,
      client: actions.client,
      showPlayNext: true,
      showGoToAlbum: true,
      showGoToFolder: true,
      onPlayAll: actions.playAll,
      onPlay: actions.play,
      onPlayNext: actions.playNext,
    ),
    onTap: onTap ?? () => actions.play([track], 0),
  );
}

/// The Starred tab (the default): the user's starred albums and tracks from
/// `getStarred2`, plus the recently played albums the server derives from
/// scrobbles (`getAlbumList2` type=recent).
class _StarredTab extends StatelessWidget {
  const _StarredTab({required this.actions});

  final MusicActions actions;

  Future<_StarredData> _load() async {
    final results = await Future.wait([
      actions.client.call('getStarred2'),
      actions.client.call(
        'getAlbumList2',
        params: {'type': 'recent', 'size': 20},
      ),
    ]);
    return _StarredData(
      starred: SubsonicEnvelope.fromJson(results[0]).starredTwo ??
          const SearchResultThree(),
      recent: SubsonicEnvelope.fromJson(results[1]).albumsTwo,
    );
  }

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<_StarredData>(
      load: _load,
      isEmpty: (data) =>
          data.starred.albums.isEmpty &&
          data.starred.songs.isEmpty &&
          data.recent.isEmpty,
      builder: (context, data) {
        return FastScroll(
          builder: (context, scroll) => ListView(
            controller: scroll,
            children: [
              if (data.starred.albums.isNotEmpty) ...[
                const _SearchSection('Starred albums'),
                for (final album in data.starred.albums)
                  _albumTile(context, actions, album),
              ],
              if (data.starred.songs.isNotEmpty) ...[
                const _SearchSection('Starred tracks'),
                for (final track in data.starred.songs)
                  _trackTile(context, actions, track),
              ],
              if (data.recent.isNotEmpty) ...[
                const _SearchSection('Recently played'),
                for (final album in data.recent)
                  _albumTile(context, actions, album),
              ],
            ],
          ),
        );
      },
    );
  }
}

/// The `getStarred2` listing plus the recent-albums page the Starred tab
/// shows.
class _StarredData {
  const _StarredData({required this.starred, required this.recent});

  final SearchResultThree starred;
  final List<Album> recent;
}

/// The Artists tab: `getArtists`, flattened across indexes; a row opens the
/// artist's albums in [ArtistDetailView].
class _ArtistsTab extends StatelessWidget {
  const _ArtistsTab({required this.actions});

  final MusicActions actions;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<List<(String, Artist)>>(
      load: () async {
        final result = await actions.client.call('getArtists');
        final artists = SubsonicEnvelope.fromJson(result).artists;
        return [
          for (final index in artists?.indexes ?? const <MusicIndex>[])
            for (final artist in index.artists) (index.name, artist),
        ];
      },
      builder: (context, artists) => FastScroll(
        label: FastScroll.letter([for (final a in artists) a.$1]),
        builder: (context, scroll) => ListView.builder(
          controller: scroll,
          itemCount: artists.length,
          itemBuilder: (context, index) {
            final artist = artists[index].$2;
            return ListTile(
              leading: const Icon(Icons.person),
              title: Text(artist.name),
              subtitle: artist.albumCount > 0
                  ? Text('${artist.albumCount} albums')
                  : null,
              onTap: artist.id == null
                  ? null
                  : () => _openArtist(context, actions, artist.id!),
            );
          },
        ),
      ),
    );
  }
}

/// An album list of one `getAlbumList2` [type], loaded a page at a time as
/// the user scrolls. [extra] carries type-specific parameters (`genre`).
class _PagedAlbumList extends StatefulWidget {
  const _PagedAlbumList({
    required this.actions,
    required this.type,
    this.extra = const {},
  });

  final MusicActions actions;
  final String type;
  final Map<String, dynamic> extra;

  @override
  State<_PagedAlbumList> createState() => _PagedAlbumListState();
}

class _PagedAlbumListState extends State<_PagedAlbumList>
    with AutomaticKeepAliveClientMixin {
  static const _pageSize = 50;

  /// Name and year lists are read to the end right away, so the scroll handle
  /// reaches every letter; 500 is the server's largest page.
  late final bool _readAll =
      widget.type == 'alphabeticalByName' || widget.type == 'byYear';
  late final int _size = _readAll ? 500 : _pageSize;

  final List<Album> _albums = [];
  bool _loading = false;
  bool _exhausted = false;
  String? _error;

  @override
  bool get wantKeepAlive => true;

  @override
  void initState() {
    super.initState();
    _loadMore();
  }

  Future<void> _loadMore() async {
    if (_loading || _exhausted) return;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final result = await widget.actions.client.call(
        'getAlbumList2',
        params: {
          'type': widget.type,
          'size': _size,
          'offset': _albums.length,
          ...widget.extra,
        },
      );
      final page = SubsonicEnvelope.fromJson(result).albumsTwo;
      if (!mounted) return;
      setState(() {
        _albums.addAll(page);
        _exhausted = page.length < _size;
        _loading = false;
      });
      if (_readAll) unawaited(_loadMore());
    } on Exception catch (e) {
      if (!mounted) return;
      setState(() {
        _error = describeSubsonicError(e);
        _loading = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    super.build(context);
    if (_albums.isEmpty) {
      if (_error != null) {
        return SubsonicErrorBody(message: _error!, onRetry: _loadMore);
      }
      return _loading
          ? const Center(child: CircularProgressIndicator())
          : const Center(child: Text('Nothing here yet.'));
    }
    final actions = widget.actions;
    return NotificationListener<ScrollNotification>(
      onNotification: (notification) {
        // After a failure only the Retry button retries.
        if (_error == null && notification.metrics.extentAfter < 400) {
          _loadMore();
        }
        return false;
      },
      child: FastScroll(
        label: switch (widget.type) {
          'alphabeticalByName' =>
            FastScroll.letter([for (final a in _albums) a.name]),
          'byYear' => (f) => FastScroll.at(_albums, f).year?.toString(),
          _ => null,
        },
        builder: (context, scroll) => ListView.builder(
          controller: scroll,
          itemCount: _albums.length + (_loading || _error != null ? 1 : 0),
          itemBuilder: (context, index) {
            if (index == _albums.length) {
              return _error != null
                  ? ListTile(
                      title: Text(_error!),
                      trailing: TextButton(
                        onPressed: _loadMore,
                        child: const Text('Retry'),
                      ),
                    )
                  : const Padding(
                      padding: EdgeInsets.all(16),
                      child: Center(child: CircularProgressIndicator()),
                    );
            }
            final album = _albums[index];
            final showYear = widget.type == 'byYear' &&
                album.year != null &&
                (index == 0 || _albums[index - 1].year != album.year);
            final tile = _albumTile(context, actions, album);
            if (!showYear) return tile;
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [_SearchSection('${album.year}'), tile],
            );
          },
        ),
      ),
    );
  }
}

/// The Genres tab: `getGenres`; a row opens the genre's albums.
class _GenresTab extends StatelessWidget {
  const _GenresTab({required this.actions});

  final MusicActions actions;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<List<Genre>>(
      load: () async {
        final result = await actions.client.call('getGenres');
        return SubsonicEnvelope.fromJson(result).genres;
      },
      builder: (context, genres) => FastScroll(
        label: FastScroll.letter([for (final g in genres) g.name]),
        builder: (context, scroll) => ListView.builder(
          controller: scroll,
          itemCount: genres.length,
          itemBuilder: (context, index) {
            final genre = genres[index];
            return ListTile(
              leading: const Icon(Icons.category),
              title: Text(genre.name),
              subtitle: Text('${genre.songCount} songs'),
              onTap: () {
                Navigator.of(context).push(
                  MaterialPageRoute<void>(
                    builder: (_) => Scaffold(
                      bottomNavigationBar: const MediaBottomBar(),
                      appBar: AppBar(title: Text(genre.name)),
                      body: _PagedAlbumList(
                        actions: actions,
                        type: 'byGenre',
                        extra: {'genre': genre.name},
                      ),
                    ),
                  ),
                );
              },
            );
          },
        ),
      ),
    );
  }
}

/// The Folders tab: the `getMusicFolders` list; a row opens the folder's
/// root in [FolderDetailView].
class _FoldersTab extends StatelessWidget {
  const _FoldersTab({required this.actions, required this.musicFoldersRoute});

  final MusicActions actions;
  final String musicFoldersRoute;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<List<_MusicFolder>>(
      load: () async {
        final result = await actions.client.call('getMusicFolders');
        return _MusicViewState._parseFolders(result);
      },
      builder: (context, folders) => FastScroll(
        builder: (context, scroll) => ListView.builder(
          controller: scroll,
          itemCount: folders.length,
          itemBuilder: (context, index) {
            final folder = folders[index];
            return ListTile(
              leading: const Icon(Icons.folder),
              title: Text(
                folder.name.isNotEmpty ? folder.name : 'Folder ${folder.id}',
              ),
              onTap: () {
                Navigator.of(context).push(
                  MaterialPageRoute<void>(
                    builder: (_) => FolderDetailView(
                      directoryId: folder.id,
                      client: actions.client,
                      onPlayAll: actions.playAll,
                      onPlay: actions.play,
                      onPlayNext: actions.playNext,
                    ),
                  ),
                );
              },
              trailing: IconButton(
                tooltip: 'Manage Music Folders',
                icon: const Icon(Icons.settings),
                onPressed: () {
                  Navigator.of(context).pushNamed(musicFoldersRoute);
                },
              ),
            );
          },
        ),
      ),
    );
  }
}

/// One `musicFolder` entry of the `getMusicFolders` response.
class _MusicFolder {
  const _MusicFolder({required this.id, required this.name});

  final String id;
  final String name;
}

/// The `search3` results for the committed query: artists, albums and songs
/// in three sections; a song row plays it, artist and album rows open their
/// detail pages.
class _SearchResults extends StatefulWidget {
  const _SearchResults({
    required this.query,
    required this.actions,
    required this.onPlaySong,
  });

  final String query;
  final MusicActions actions;
  final void Function(TrackChild song) onPlaySong;

  @override
  State<_SearchResults> createState() => _SearchResultsState();
}

class _SearchResultsState extends State<_SearchResults> {
  late Future<SearchResultThree> _future = _load();

  @override
  void didUpdateWidget(covariant _SearchResults oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.query != widget.query) {
      _future = _load();
      setState(() {});
    }
  }

  Future<SearchResultThree> _load() async {
    final result = await widget.actions.client.call(
      'search3',
      params: {
        'query': widget.query,
        'artistCount': 20,
        'albumCount': 20,
        'songCount': 20,
      },
    );
    return SubsonicEnvelope.fromJson(result).searchResultThree ??
        const SearchResultThree();
  }

  @override
  Widget build(BuildContext context) {
    return FutureBuilder<SearchResultThree>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.hasError) {
          return Center(child: Text('${snapshot.error}'));
        }
        if (!snapshot.hasData) {
          return const Center(child: CircularProgressIndicator());
        }
        final results = snapshot.data!;
        final actions = widget.actions;
        return FastScroll(
          builder: (context, scroll) => ListView(
            controller: scroll,
            children: [
              if (results.artists.isNotEmpty) ...[
                const _SearchSection('Artists'),
                for (final artist in results.artists)
                  ListTile(
                    leading: const Icon(Icons.person),
                    title: Text(artist.name),
                    onTap: artist.id == null
                        ? null
                        : () => _openArtist(context, actions, artist.id!),
                  ),
              ],
              if (results.albums.isNotEmpty) ...[
                const _SearchSection('Albums'),
                for (final album in results.albums)
                  _albumTile(context, actions, album),
              ],
              if (results.songs.isNotEmpty) ...[
                const _SearchSection('Songs'),
                for (final song in results.songs)
                  _trackTile(
                    context,
                    actions,
                    song,
                    onTap: () => widget.onPlaySong(song),
                  ),
              ],
              if (results.artists.isEmpty &&
                  results.albums.isEmpty &&
                  results.songs.isEmpty)
                const Center(child: Text('No results.')),
            ],
          ),
        );
      },
    );
  }
}

class _SearchSection extends StatelessWidget {
  const _SearchSection(this.label);

  final String label;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 4),
      child: Text(label, style: Theme.of(context).textTheme.titleSmall),
    );
  }
}
