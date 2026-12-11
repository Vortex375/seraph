// Immutable Dart models for the Subsonic JSON shapes the Seraph app
// consumes from the api-gateway (`/subsonic/rest/*`).
//
// The canonical shape source is the Go structs in `subsonic/spec/spec.go`
// (gonic-derived), whose JSON tags the gateway encodes verbatim. Note the
// quirks those tags produce: a genre's name serialises as `value`, a
// directory's children under `child`, and search results under
// `searchResult2`/`searchResult3`. Field names here match those tags 1:1.
//
// Unknown fields in the incoming JSON are ignored; missing or null fields
// fall back to safe defaults (empty string / 0 / null). Timestamp fields
// (`starred`, `created`, `changed`, `played`) are emitted by gonic as RFC 3339
// strings or as empty string when unset; they are exposed as nullable
// [DateTime], parsed tolerantly - an unparsable or missing value becomes null
// rather than throwing.
//
// This file depends only on `dart:core`; no Dio, no HTTP client, no Flutter
// widgets.

/// The `error` object of a failed `subsonic-response` envelope:
/// `{code, message}`, both attributes of the XML form.
///
/// Codes are Subsonic-standard (0 generic, 10 missing parameter, 40 auth,
/// 50 not authorized, 70 not found, ...).
class SubsonicError {
  const SubsonicError({required this.code, required this.message});

  final int code;
  final String message;

  factory SubsonicError.fromJson(Map<String, dynamic> json) {
    return SubsonicError(
      code: _asInt(json['code']) ?? 0,
      message: _asString(json['message']),
    );
  }
}

/// The decoded `subsonic-response` envelope.
///
/// Constructed from the *inner* map: the value under the top-level
/// `subsonic-response` key of a decoded JSON document (see
/// [SubsonicEnvelope.fromDecodedJson]). Payload fields are populated only
/// for the families this app consumes; the envelope tolerates - and ignores -
/// everything else the server may send.
class SubsonicEnvelope {
  const SubsonicEnvelope({
    this.status = '',
    this.version = '',
    this.type = '',
    this.serverVersion = '',
    this.openSubsonic = false,
    this.error,
    this.albums = const [],
    this.albumsTwo = const [],
    this.album,
    this.song,
    this.indexes,
    this.artists,
    this.artist,
    this.directory,
    this.searchResultTwo,
    this.searchResultThree,
    this.starredTwo,
    this.playlists = const [],
    this.playlist,
    this.genres = const [],
  });

  /// `ok` on success, `failed` when [error] is set.
  final String status;
  final String version;

  /// Envelope `type` attribute; Seraph sends `seraph`.
  final String type;
  final String serverVersion;
  final bool openSubsonic;

  /// Set when [status] is `failed`.
  final SubsonicError? error;

  /// `albumList` (getAlbumList).
  final List<Album> albums;

  /// `albumList2` (getAlbumList2).
  final List<Album> albumsTwo;

  /// `album` (getAlbum).
  final Album? album;

  /// `song` (getSong) - a track, i.e. a [TrackChild].
  final TrackChild? song;

  /// `indexes` (getIndexes).
  final MusicIndexes? indexes;

  /// `artists` (getArtists).
  final Artists? artists;

  /// `artist` (getArtist).
  final Artist? artist;

  /// `directory` (getMusicDirectory).
  final MusicDirectory? directory;

  /// `searchResult2` (search2).
  final SearchResultTwo? searchResultTwo;

  /// `searchResult3` (search3).
  final SearchResultThree? searchResultThree;

  /// `starred2` (getStarred2); the same artist/album/song shape as search3.
  final SearchResultThree? starredTwo;

  /// `playlists` (getPlaylists).
  final List<Playlist> playlists;

  /// `playlist` (getPlaylist).
  final Playlist? playlist;

  /// `genres` (getGenres).
  final List<Genre> genres;

  bool get isOk => status == 'ok';
  bool get isFailed => status == 'failed';

  /// Builds the envelope from a full decoded JSON document, unwrapping the
  /// top-level `subsonic-response` key.
  factory SubsonicEnvelope.fromDecodedJson(Map<String, dynamic> json) {
    final inner = json['subsonic-response'];
    return SubsonicEnvelope.fromJson(
      inner is Map<String, dynamic> ? inner : json,
    );
  }

  factory SubsonicEnvelope.fromJson(Map<String, dynamic> json) {
    final error = json['error'];
    return SubsonicEnvelope(
      status: _asString(json['status']),
      version: _asString(json['version']),
      type: _asString(json['type']),
      serverVersion: _asString(json['serverVersion']),
      openSubsonic: json['openSubsonic'] as bool? ?? false,
      error:
          error is Map<String, dynamic> ? SubsonicError.fromJson(error) : null,
      albums: _albumList(_wrapperList(json['albumList'], 'album')),
      albumsTwo: _albumList(_wrapperList(json['albumList2'], 'album')),
      album: _asModel<Album>(json['album'], Album.fromJson),
      song: _asModel<TrackChild>(json['song'], TrackChild.fromJson),
      indexes: _asModel<MusicIndexes>(json['indexes'], MusicIndexes.fromJson),
      artists: _asModel<Artists>(json['artists'], Artists.fromJson),
      artist: _asModel<Artist>(json['artist'], Artist.fromJson),
      directory: _asModel<MusicDirectory>(
        json['directory'],
        MusicDirectory.fromJson,
      ),
      searchResultTwo: _asModel<SearchResultTwo>(
        json['searchResult2'],
        SearchResultTwo.fromJson,
      ),
      searchResultThree: _asModel<SearchResultThree>(
        json['searchResult3'],
        SearchResultThree.fromJson,
      ),
      starredTwo: _asModel<SearchResultThree>(
        json['starred2'],
        SearchResultThree.fromJson,
      ),
      playlists: _playlistList(_wrapperList(json['playlists'], 'playlist')),
      playlist: _asModel<Playlist>(json['playlist'], Playlist.fromJson),
      genres: _genreList(_wrapperList(json['genres'], 'genre')),
    );
  }
}

/// A bare `{id, name}` artist reference, used inside albums, tracks and
/// search results.
class ArtistRef {
  const ArtistRef({this.id, required this.name});

  final String? id;
  final String name;

  factory ArtistRef.fromJson(Map<String, dynamic> json) {
    return ArtistRef(
      id: _asStringOrNull(json['id']),
      name: _asString(json['name']),
    );
  }

  static List<ArtistRef> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => ArtistRef.fromJson(e)).toList(growable: false);
}

/// An artist from `getIndexes`, `getArtists`, `getArtist`, search or starred
/// responses. [albums] is populated by `getArtist`/`getArtist(id=...)`; the
/// listing endpoints send it empty.
class Artist {
  const Artist({
    this.id,
    this.name = '',
    this.coverArt,
    this.albumCount = 0,
    this.albums = const [],
    this.starred,
    this.userRating,
    this.averageRating,
  });

  final String? id;
  final String name;

  /// Cover art id for the `getCoverArt` call; null when the server sent none.
  final String? coverArt;
  final int albumCount;

  /// Albums owned by this artist (getArtist only).
  final List<Album> albums;

  /// When the artist was starred by the user; null means unstarred or
  /// unknown.
  final DateTime? starred;

  /// User rating 0..5; null when unset.
  final int? userRating;
  final double? averageRating;

  factory Artist.fromJson(Map<String, dynamic> json) {
    return Artist(
      id: _asStringOrNull(json['id']),
      name: _asString(json['name']),
      coverArt: _asStringOrNull(json['coverArt']),
      albumCount: _asInt(json['albumCount']) ?? 0,
      albums: _albumList(json['album']),
      starred: _asDate(json['starred']),
      userRating: _asInt(json['userRating']),
      averageRating: _asDouble(json['averageRating']),
    );
  }

  static List<Artist> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => Artist.fromJson(e)).toList(growable: false);
}

/// One alphabetical letter (or `#`) of `getIndexes`, with the artists under
/// it.
class MusicIndex {
  const MusicIndex({required this.name, this.artists = const []});

  final String name;
  final List<Artist> artists;

  factory MusicIndex.fromJson(Map<String, dynamic> json) {
    return MusicIndex(
      name: _asString(json['name']),
      artists: Artist._listFrom(json['artist']),
    );
  }

  static List<MusicIndex> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => MusicIndex.fromJson(e)).toList(growable: false);
}

/// The `indexes` object of a `getIndexes` response.
class MusicIndexes {
  const MusicIndexes({
    this.lastModified,
    this.ignoredArticles = '',
    this.indexes = const [],
  });

  /// Epoch millis of the last library change; null when not sent.
  final int? lastModified;

  /// Articles the server ignores when sorting (e.g. "The,El").
  final String ignoredArticles;
  final List<MusicIndex> indexes;

  factory MusicIndexes.fromJson(Map<String, dynamic> json) {
    return MusicIndexes(
      lastModified: _asInt(json['lastModified']),
      ignoredArticles: _asString(json['ignoredArticles']),
      indexes: MusicIndex._listFrom(json['index']),
    );
  }
}

/// The `artists` object of a `getArtists` response.
class Artists {
  const Artists({this.ignoredArticles = '', this.indexes = const []});

  final String ignoredArticles;
  final List<MusicIndex> indexes;

  factory Artists.fromJson(Map<String, dynamic> json) {
    return Artists(
      ignoredArticles: _asString(json['ignoredArticles']),
      indexes: MusicIndex._listFrom(json['index']),
    );
  }
}

/// An album from `albumList`/`albumList2`, `getArtist`, `getAlbum` or search.
/// [songs] is populated by `getAlbum` and `getArtist`; list endpoints send it
/// empty.
class Album {
  const Album({
    this.id,
    this.name = '',
    this.artist = '',
    this.artistId,
    this.artists = const [],
    this.displayArtist = '',
    this.songCount = 0,
    this.duration = 0,
    this.year,
    this.genre = '',
    this.coverArt,
    this.songs = const [],
    this.isCompilation = false,
    this.created,
    this.played,
    this.starred,
    this.userRating,
    this.averageRating,
  });

  final String? id;
  final String name;

  /// Legacy/single-tag artist name (the `artist` attribute).
  final String artist;

  /// Legacy/single-tag artist id; null when not sent.
  final String? artistId;

  /// Multi-artist references from the `artists` key.
  final List<ArtistRef> artists;

  /// Pre-formatted display name (e.g. `Artist (Album)`); may be empty.
  final String displayArtist;

  final int songCount;

  /// Total duration in seconds.
  final int duration;
  final int? year;
  final String genre;

  /// Cover art id for the `getCoverArt` call; null when the server sent none.
  final String? coverArt;

  /// Songs on this album (getAlbum/getArtist only).
  final List<TrackChild> songs;
  final bool isCompilation;

  /// Album creation timestamp; null when unset or unparsable.
  final DateTime? created;

  /// Last play time; null when never played.
  final DateTime? played;

  /// When the album was starred by the user; null means unstarred.
  final DateTime? starred;

  /// User rating 0..5; null when unset.
  final int? userRating;
  final double? averageRating;

  factory Album.fromJson(Map<String, dynamic> json) {
    return Album(
      id: _asStringOrNull(json['id']),
      name: _asString(json['name']),
      artist: _asString(json['artist']),
      artistId: _asStringOrNull(json['artistId']),
      artists: ArtistRef._listFrom(json['artists']),
      displayArtist: _asString(json['displayArtist']),
      songCount: _asInt(json['songCount']) ?? 0,
      duration: _asInt(json['duration']) ?? 0,
      year: _asInt(json['year']),
      genre: _asString(json['genre']),
      coverArt: _asStringOrNull(json['coverArt']),
      songs: TrackChild._listFrom(json['song']),
      isCompilation: json['isCompilation'] as bool? ?? false,
      created: _asDate(json['created']),
      played: _asDate(json['played']),
      starred: _asDate(json['starred']),
      userRating: _asInt(json['userRating']),
      averageRating: _asDouble(json['averageRating']),
    );
  }

  static List<Album> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => Album.fromJson(e)).toList(growable: false);
}

/// A track, used for both the `song` responses (getSong, song lists, search,
/// playlists) and directory `child` entries that are files. When [isDir] is
/// true the same object describes a sub-directory of a music folder; its
/// children then arrive via [MusicDirectory], not through this shape.
class TrackChild {
  const TrackChild({
    this.id,
    this.title = '',
    this.album = '',
    this.albumId,
    this.artist = '',
    this.artistId,
    this.artists = const [],
    this.displayArtist = '',
    this.path = '',
    this.duration = 0,
    this.trackNumber,
    this.discNumber,
    this.year,
    this.genre = '',
    this.coverArt,
    this.parent,
    this.isDir = false,
    this.contentType = '',
    this.suffix = '',
    this.bitRate,
    this.size,
    this.created,
    this.played,
    this.starred,
    this.userRating,
    this.averageRating,
  });

  final String? id;
  final String title;

  /// Album title (the `album` attribute).
  final String album;

  /// Album id, for `getAlbum`/`getCoverArt` lookups; null when not sent.
  final String? albumId;

  /// Legacy/single-tag artist name.
  final String artist;

  /// Legacy/single-tag artist id; null when not sent.
  final String? artistId;

  /// Multi-artist references from the `artists` key.
  final List<ArtistRef> artists;
  final String displayArtist;

  /// Space path (`<spaceProviderId>/<path in space>`), kept verbatim from the
  /// server; used to build WebDAV/download URLs later. Never rewritten.
  final String path;

  /// Duration in seconds.
  final int duration;

  /// Track number within its disc; null when the server omitted it.
  final int? trackNumber;
  final int? discNumber;
  final int? year;
  final String genre;

  /// Cover art id for the `getCoverArt` call; null when the server sent none.
  final String? coverArt;

  /// Id of the containing album (song) or directory (child); null when unset.
  final String? parent;
  final bool isDir;

  /// MIME type (`contentType`) and file suffix; empty when not sent.
  final String contentType;
  final String suffix;
  final int? bitRate;
  final int? size;

  /// Creation timestamp; null when unset or unparsable.
  final DateTime? created;

  /// Last play time; null when never played.
  final DateTime? played;

  /// When the track was starred by the user; null means unstarred.
  final DateTime? starred;

  /// User rating 0..5; null when unset.
  final int? userRating;
  final double? averageRating;

  factory TrackChild.fromJson(Map<String, dynamic> json) {
    return TrackChild(
      id: _asStringOrNull(json['id']),
      title: _asString(json['title']),
      album: _asString(json['album']),
      albumId: _asStringOrNull(json['albumId']),
      artist: _asString(json['artist']),
      artistId: _asStringOrNull(json['artistId']),
      artists: ArtistRef._listFrom(json['artists']),
      displayArtist: _asString(json['displayArtist']),
      path: _asString(json['path']),
      duration: _asInt(json['duration']) ?? 0,
      trackNumber: _asInt(json['track']),
      discNumber: _asInt(json['discNumber']),
      year: _asInt(json['year']),
      genre: _asString(json['genre']),
      coverArt: _asStringOrNull(json['coverArt']),
      parent: _asStringOrNull(json['parent']),
      isDir: json['isDir'] as bool? ?? false,
      contentType: _asString(json['contentType']),
      suffix: _asString(json['suffix']),
      bitRate: _asInt(json['bitRate']),
      size: _asInt(json['size']),
      created: _asDate(json['created']),
      played: _asDate(json['played']),
      starred: _asDate(json['starred']),
      userRating: _asInt(json['userRating']),
      averageRating: _asDouble(json['averageRating']),
    );
  }

  static List<TrackChild> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => TrackChild.fromJson(e)).toList(growable: false);
}

/// A directory from `getMusicDirectory`. Its entries arrive under the `child`
/// key (a list of [TrackChild], which covers both files and sub-directories
/// via `isDir`).
class MusicDirectory {
  const MusicDirectory({
    this.id,
    this.parent,
    this.name = '',
    this.children = const [],
    this.starred,
    this.userRating,
    this.averageRating,
  });

  final String? id;

  /// Id of the containing directory (or album); null when unset.
  final String? parent;
  final String name;

  /// Files and sub-directories under the `child` key.
  final List<TrackChild> children;

  final DateTime? starred;
  final int? userRating;
  final double? averageRating;

  factory MusicDirectory.fromJson(Map<String, dynamic> json) {
    return MusicDirectory(
      id: _asStringOrNull(json['id']),
      parent: _asStringOrNull(json['parent']),
      name: _asString(json['name']),
      children: TrackChild._listFrom(json['child']),
      starred: _asDate(json['starred']),
      userRating: _asInt(json['userRating']),
      averageRating: _asDouble(json['averageRating']),
    );
  }
}

/// One genre from `getGenres`. The server emits the genre's name as the JSON
/// *value* of the object (`value`), not as a `name` attribute.
class Genre {
  const Genre({required this.name, this.songCount = 0, this.albumCount = 0});

  final String name;
  final int songCount;
  final int albumCount;

  factory Genre.fromJson(Map<String, dynamic> json) {
    return Genre(
      name: _asString(json['value']),
      songCount: _asInt(json['songCount']) ?? 0,
      albumCount: _asInt(json['albumCount']) ?? 0,
    );
  }

  static List<Genre> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => Genre.fromJson(e)).toList(growable: false);
}

/// A playlist from `getPlaylists`/`getPlaylist`.
class Playlist {
  const Playlist({
    this.id = '',
    this.name = '',
    this.comment = '',
    this.owner = '',
    this.songCount = 0,
    this.duration = 0,
    this.coverArt,
    this.public = false,
    this.created,
    this.changed,
    this.entries = const [],
  });

  final String id;
  final String name;
  final String comment;
  final String owner;
  final int songCount;

  /// Total duration in seconds.
  final int duration;

  /// Cover art id for the `getCoverArt` call; null when the server sent none.
  final String? coverArt;
  final bool public;

  /// Creation and last-change timestamps; null when unset or unparsable.
  final DateTime? created;
  final DateTime? changed;

  /// Playlist entries (tracks).
  final List<TrackChild> entries;

  factory Playlist.fromJson(Map<String, dynamic> json) {
    return Playlist(
      id: _asString(json['id']),
      name: _asString(json['name']),
      comment: _asString(json['comment']),
      owner: _asString(json['owner']),
      songCount: _asInt(json['songCount']) ?? 0,
      duration: _asInt(json['duration']) ?? 0,
      coverArt: _asStringOrNull(json['coverArt']),
      public: json['public'] as bool? ?? false,
      created: _asDate(json['created']),
      changed: _asDate(json['changed']),
      entries: TrackChild._listFrom(json['entry']),
    );
  }

  static List<Playlist> _listFrom(Object? raw) =>
      _listOf(raw).map((e) => Playlist.fromJson(e)).toList(growable: false);
}

/// `searchResult2` from `search2`. Artists are reported as [MusicDirectory]
/// shapes here (the v2 response reuses the directory shape), unlike search3
/// which returns full [Artist] objects.
class SearchResultTwo {
  const SearchResultTwo({
    this.artists = const [],
    this.albums = const [],
    this.songs = const [],
  });

  final List<MusicDirectory> artists;
  final List<TrackChild> albums;
  final List<TrackChild> songs;

  factory SearchResultTwo.fromJson(Map<String, dynamic> json) {
    return SearchResultTwo(
      artists: _listOf(json['artist'])
          .map((e) => MusicDirectory.fromJson(e))
          .toList(growable: false),
      albums: TrackChild._listFrom(json['album']),
      songs: TrackChild._listFrom(json['song']),
    );
  }
}

/// `searchResult3` from `search3`.
class SearchResultThree {
  const SearchResultThree({
    this.artists = const [],
    this.albums = const [],
    this.songs = const [],
  });

  final List<Artist> artists;
  final List<Album> albums;
  final List<TrackChild> songs;

  factory SearchResultThree.fromJson(Map<String, dynamic> json) {
    return SearchResultThree(
      artists: Artist._listFrom(json['artist']),
      albums: Album._listFrom(json['album']),
      songs: TrackChild._listFrom(json['song']),
    );
  }
}

// --- parsing helpers -------------------------------------------------------

String _asString(Object? value) => value is String ? value : '';

String? _asStringOrNull(Object? value) => value is String ? value : null;

int? _asInt(Object? value) => switch (value) {
      final int v => v,
      final num v => v.toInt(),
      final String v => int.tryParse(v),
      _ => null,
    };

double? _asDouble(Object? value) => switch (value) {
      final num v => v.toDouble(),
      _ => null,
    };

/// Parses an RFC 3339 timestamp the way gonic emits them (or an empty string
/// when zero). Missing, empty or unparsable values become null instead of
/// throwing.
DateTime? _asDate(Object? value) {
  if (value is! String || value.isEmpty) return null;
  return DateTime.tryParse(value);
}

List<Map<String, dynamic>> _listOf(Object? raw) {
  if (raw is! List) return const [];
  return raw.whereType<Map<String, dynamic>>().toList(growable: false);
}

/// Unwraps a wrapper object like `{"genre": [...]}` into its inner list.
/// Non-object input is treated as an empty list.
List<Map<String, dynamic>> _wrapperList(Object? raw, String key) {
  if (raw is! Map<String, dynamic>) return const [];
  return _listOf(raw[key]);
}

List<Album> _albumList(Object? raw) => Album._listFrom(raw);

List<Playlist> _playlistList(Object? raw) => Playlist._listFrom(raw);

List<Genre> _genreList(Object? raw) => Genre._listFrom(raw);

T? _asModel<T>(Object? raw, T Function(Map<String, dynamic>) parse) =>
    raw is Map<String, dynamic> ? parse(raw) : null;
