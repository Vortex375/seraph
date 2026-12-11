// Minimal scaffolding for the Music page (spec task T052; the tests for it
// land with T044). It offers the four browsing tabs - Artists (`getArtists`),
// Albums (`getAlbumList2`), Genres (`getGenres`) and Folders
// (`getMusicFolders`) - a `search3` search field debounced as the user types,
// and the empty-library prompt that points at the Music Folders screen
// (US3 scenario 5).
//
// The page stays playback-agnostic like the detail views: instead of touching
// the audio player it hands ordered WebDAV file URLs plus a start index to an
// injectable [SetPlaylistHandler], which the playback wiring (T054) will
// forward to `AudioPlayerController.setPlaylist`. The URL shape follows the
// file browser's download pattern: `serverUrl + '/download/p' + space path`.
//
// Full T052 production wiring (year browsing, route registration in T056,
// real playback in T054) is deliberately out of scope here.

import 'dart:async';

import 'package:flutter/material.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';

/// Route name of the Music page; T056 registers it in the app router.
const kMusicViewRouteName = '/music';

/// Route name the empty-library prompt links to; T063 builds that screen.
const kMusicFoldersRouteName = '/music/folders';

/// The playback seam: starts [urls] as the play queue at [index].
///
/// [MusicView] maps each track's Space `path` to its WebDAV download URL and
/// calls this; the T054 playback layer forwards on to
/// `AudioPlayerController.setPlaylist`.
typedef SetPlaylistHandler = Future<void> Function(
  List<String> urls,
  int index,
);

/// The Music page: Artists, Albums, Genres and Folders tabs plus a
/// `search3` search field, over the injected [client].
class MusicView extends StatefulWidget {
  const MusicView({
    super.key,
    required this.client,
    this.onSetPlaylist,
    this.musicFoldersRoute = kMusicFoldersRouteName,
  });

  /// The Subsonic client to browse with; injected so tests can swap it.
  final SubsonicClient client;

  /// Playback seam; when null the play actions are inert.
  final SetPlaylistHandler? onSetPlaylist;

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

  /// Hands [tracks] to the playback seam as WebDAV URLs, starting at
  /// [index]. Inert without a handler.
  Future<void> _play(List<TrackChild> tracks, int index) async {
    final handler = widget.onSetPlaylist;
    if (handler == null || tracks.isEmpty) return;
    await handler(
      [for (final track in tracks) _webDavUrl(track.path)],
      index,
    );
  }

  /// `serverUrl + '/download/p' + space path`, the file browser's download
  /// URL shape (`FileService.getDownloadUrl`).
  String _webDavUrl(String path) {
    final base = widget.client.settingsController.serverUrl.value;
    final normalized = path.startsWith('/') ? path : '/$path';
    return '$base/download/p$normalized';
  }

  /// Resolves an album's songs with `getAlbum` and starts them from track 0.
  Future<void> _playAlbum(Album album) async {
    if (widget.onSetPlaylist == null || album.id == null) return;
    try {
      final result =
          await widget.client.call('getAlbum', {'id': album.id});
      if (!mounted) return;
      final songs = SubsonicEnvelope.fromJson(result).album?.songs ?? const [];
      await _play(songs, 0);
    } on Exception {
      // A play failure is inert here; the detail view surfaces browse errors.
    }
  }

  @override
  Widget build(BuildContext context) {
    if (!_foldersChecked) {
      return const Scaffold(
        body: Center(child: CircularProgressIndicator()),
      );
    }
    if (_libraryEmpty) {
      return Scaffold(
        appBar: AppBar(title: const Text('Music')),
        body: _EmptyLibraryPrompt(
          onAddFolder: () {
            Navigator.of(context).pushNamed(widget.musicFoldersRoute);
          },
        ),
      );
    }
    return DefaultTabController(
      length: 4,
      child: Scaffold(
        appBar: AppBar(
          title: const Text('Music'),
          bottom: const TabBar(
            tabs: [
              Tab(text: 'Artists'),
              Tab(text: 'Albums'),
              Tab(text: 'Genres'),
              Tab(text: 'Folders'),
            ],
          ),
        ),
        body: Column(
          children: [
            TextField(
              controller: _searchController,
              decoration: const InputDecoration(
                hintText: 'Search music',
                prefixIcon: Icon(Icons.search),
              ),
              onChanged: _onSearchChanged,
            ),
            Expanded(
              child: _searchQuery.isEmpty
                  ? TabBarView(
                      children: [
                        _ArtistsTab(client: widget.client, onPlay: _play),
                        _AlbumsTab(
                          client: widget.client,
                          onPlay: _play,
                          onPlayAlbum: _playAlbum,
                        ),
                        _GenresTab(client: widget.client),
                        _FoldersTab(
                          client: widget.client,
                          musicFoldersRoute: widget.musicFoldersRoute,
                        ),
                      ],
                    )
                  : _SearchResults(
                      query: _searchQuery,
                      client: widget.client,
                      onPlaySong: (song) => _play([song], 0),
                    ),
            ),
          ],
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
  const _LazyTabView({required this.load, required this.builder});

  final Future<List<T>> Function() load;
  final Widget Function(BuildContext context, List<T> items) builder;

  @override
  State<_LazyTabView<T>> createState() => _LazyTabViewState<T>();
}

class _LazyTabViewState<T> extends State<_LazyTabView<T>>
    with AutomaticKeepAliveClientMixin {
  late final Future<List<T>> _future = widget.load();

  @override
  bool get wantKeepAlive => true;

  @override
  Widget build(BuildContext context) {
    super.build(context);
    return FutureBuilder<List<T>>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.hasError) {
          return Center(child: Text('${snapshot.error}'));
        }
        if (!snapshot.hasData) {
          return const Center(child: CircularProgressIndicator());
        }
        final items = snapshot.data!;
        if (items.isEmpty) {
          return const Center(child: Text('Nothing here yet.'));
        }
        return widget.builder(context, items);
      },
    );
  }
}

/// The Artists tab: `getArtists`, flattened across indexes; a row opens the
/// artist's albums in [ArtistDetailView].
class _ArtistsTab extends StatelessWidget {
  const _ArtistsTab({required this.client, required this.onPlay});

  final SubsonicClient client;
  final Future<void> Function(List<TrackChild> tracks, int index) onPlay;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<Artist>(
      load: () async {
        final result = await client.call('getArtists');
        final artists = SubsonicEnvelope.fromJson(result).artists;
        return artists?.indexes.expand((index) => index.artists).toList() ??
            const <Artist>[];
      },
      builder: (context, artists) => ListView.builder(
        itemCount: artists.length,
        itemBuilder: (context, index) {
          final artist = artists[index];
          return ListTile(
            leading: const Icon(Icons.person),
            title: Text(artist.name),
            subtitle: artist.albumCount > 0
                ? Text('${artist.albumCount} albums')
                : null,
            onTap: artist.id == null
                ? null
                : () {
                    Navigator.of(context).push(
                      MaterialPageRoute(
                        builder: (_) => ArtistDetailView(
                          artistId: artist.id!,
                          client: client,
                          onPlayAll: (tracks) => onPlay(tracks, 0),
                          onPlay: onPlay,
                        ),
                      ),
                    );
                  },
          );
        },
      ),
    );
  }
}

/// The Albums tab: `getAlbumList2` (alphabetical); a row opens
/// [AlbumDetailView], the trailing button plays the whole album.
class _AlbumsTab extends StatelessWidget {
  const _AlbumsTab({
    required this.client,
    required this.onPlay,
    required this.onPlayAlbum,
  });

  final SubsonicClient client;
  final Future<void> Function(List<TrackChild> tracks, int index) onPlay;
  final Future<void> Function(Album album) onPlayAlbum;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<Album>(
      load: () async {
        final result = await client.call('getAlbumList2', {
          'type': 'alphabeticalByName',
          'size': 500,
        });
        return SubsonicEnvelope.fromJson(result).albumsTwo;
      },
      builder: (context, albums) => ListView.builder(
        itemCount: albums.length,
        itemBuilder: (context, index) {
          final album = albums[index];
          final artistName = album.artist.isNotEmpty
              ? album.artist
              : album.displayArtist;
          return ListTile(
            leading: const Icon(Icons.album),
            title: Text(album.name),
            subtitle: artistName.isNotEmpty ? Text(artistName) : null,
            trailing: IconButton(
              tooltip: 'Play album',
              icon: const Icon(Icons.play_arrow),
              onPressed: () => onPlayAlbum(album),
            ),
            onTap: album.id == null
                ? null
                : () {
                    Navigator.of(context).push(
                      MaterialPageRoute(
                        builder: (_) => AlbumDetailView(
                          albumId: album.id!,
                          client: client,
                          onPlayAll: (tracks) => onPlay(tracks, 0),
                          onPlay: onPlay,
                        ),
                      ),
                    );
                  },
          );
        },
      ),
    );
  }
}

/// The Genres tab: `getGenres`.
class _GenresTab extends StatelessWidget {
  const _GenresTab({required this.client});

  final SubsonicClient client;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<Genre>(
      load: () async {
        final result = await client.call('getGenres');
        return SubsonicEnvelope.fromJson(result).genres;
      },
      builder: (context, genres) => ListView.builder(
        itemCount: genres.length,
        itemBuilder: (context, index) {
          final genre = genres[index];
          return ListTile(
            leading: const Icon(Icons.category),
            title: Text(genre.name),
            subtitle: Text('${genre.songCount} songs'),
          );
        },
      ),
    );
  }
}

/// The Folders tab: the `getMusicFolders` list; a row opens the folder's
/// root in [FolderDetailView].
class _FoldersTab extends StatelessWidget {
  const _FoldersTab({
    required this.client,
    required this.musicFoldersRoute,
  });

  final SubsonicClient client;
  final String musicFoldersRoute;

  @override
  Widget build(BuildContext context) {
    return _LazyTabView<_MusicFolder>(
      load: () async {
        final result = await client.call('getMusicFolders');
        return _MusicViewState._parseFolders(result);
      },
      builder: (context, folders) => ListView.builder(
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
                MaterialPageRoute(
                  builder: (_) => FolderDetailView(
                    directoryId: folder.id,
                    client: client,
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
/// in three sections; a song row plays it through the seam.
class _SearchResults extends StatefulWidget {
  const _SearchResults({
    required this.query,
    required this.client,
    required this.onPlaySong,
  });

  final String query;
  final SubsonicClient client;
  final Future<void> Function(TrackChild song) onPlaySong;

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
    final result = await widget.client.call('search3', {
      'query': widget.query,
      'artistCount': 20,
      'albumCount': 20,
      'songCount': 20,
    });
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
        return ListView(
          children: [
            if (results.artists.isNotEmpty) ...[
              const _SearchSection('Artists'),
              for (final artist in results.artists)
                ListTile(
                  leading: const Icon(Icons.person),
                  title: Text(artist.name),
                ),
            ],
            if (results.albums.isNotEmpty) ...[
              const _SearchSection('Albums'),
              for (final album in results.albums)
                ListTile(
                  leading: const Icon(Icons.album),
                  title: Text(album.name),
                  subtitle: album.artist.isNotEmpty ? Text(album.artist) : null,
                ),
            ],
            if (results.songs.isNotEmpty) ...[
              const _SearchSection('Songs'),
              for (final song in results.songs)
                ListTile(
                  leading: const Icon(Icons.music_note),
                  title: Text(song.title),
                  onTap: () => widget.onPlaySong(song),
                ),
            ],
            if (results.artists.isEmpty &&
                results.albums.isEmpty &&
                results.songs.isEmpty)
              const Center(child: Text('No results.')),
          ],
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