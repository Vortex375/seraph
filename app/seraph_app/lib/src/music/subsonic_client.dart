import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// The Subsonic API version requested from the server.
const subsonicApiVersion = '1.16.1';

/// The client name recorded by the server for now playing / play queue.
const subsonicClientName = 'seraph-app';

/// The Subsonic error code for "the requested data was not found": the id
/// a deep link points at no longer exists (contract: "No longer available").
const subsonicDataNotFoundCode = 70;

/// A `status: failed` reply from the Subsonic API.
///
/// The server always answers with HTTP 200 (see contracts/subsonic-api.md),
/// so failures are detected from the response envelope, not the status code.
class SubsonicException implements Exception {
  /// Creates an exception carrying the Subsonic [code] and human-readable
  /// [message] from the failing response's `error` object.
  const SubsonicException(this.code, this.message);

  /// The Subsonic error code from `error: {code}`.
  final int code;

  /// The human-readable message from `error: {message}`.
  final String message;

  @override
  String toString() => 'SubsonicException($code): $message';
}

/// Talks to the Seraph server's Subsonic music API through
/// `/subsonic/rest/<method>`.
///
/// Follows the same pattern as `GalleryService`: every request carries fresh
/// auth headers from [LoginController.authHeaders] and merges the fixed
/// `f=json`, `v` and `c` parameters onto the caller's own query parameters.
/// Responses arrive as raw parsed JSON maps; models live elsewhere.
class SubsonicClient {
  SubsonicClient(this.settingsController, this.loginController, {Dio? dio})
      : dio = dio ??
            Dio(BaseOptions(baseUrl: settingsController.serverUrl.value)) {
    settingsController.serverUrl.listen((url) {
      this.dio.options.baseUrl = url;
    });
  }

  final SettingsController settingsController;
  final LoginController loginController;
  final Dio dio;

  Future<Map<String, String>> _getRequestHeaders() =>
      loginController.authHeaders();

  /// Calls one Subsonic REST method and returns the unwrapped
  /// `subsonic-response` contents.
  ///
  /// With [post], the parameters travel as a form-encoded request body
  /// instead of the query string (research.md R3: long parameter lists,
  /// such as 500 song ids, exceed the query-string limit common reverse
  /// proxies apply); list values repeat their key once per item, which is
  /// how the server reads them.
  ///
  /// Throws [SubsonicException] when the envelope reports
  /// `status: failed`, since the server signals errors in the body while
  /// still answering HTTP 200.
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    final queryParams = <String, dynamic>{
      'f': 'json',
      'v': subsonicApiVersion,
      'c': subsonicClientName,
    };
    final Response<dynamic> response;
    if (post) {
      response = await dio.post<dynamic>(
        '/subsonic/rest/$method',
        data: <String, dynamic>{...queryParams, ...?params},
        options: Options(
          headers: {
            'content-type': Headers.formUrlEncodedContentType,
            ...await _getRequestHeaders(),
          },
        ),
      );
    } else {
      response = await dio.get<dynamic>(
        '/subsonic/rest/$method',
        queryParameters: {...queryParams, ...?params},
        options: Options(headers: await _getRequestHeaders()),
      );
    }

    Object? data = response.data;
    if (data is String && data.isNotEmpty) {
      data = jsonDecode(data);
    }
    final envelope = data is Map ? data['subsonic-response'] : null;
    if (envelope is! Map) {
      throw StateError('Malformed subsonic-response for $method: $data');
    }

    if (envelope['status'] != 'ok') {
      final error = envelope['error'];
      if (error is Map) {
        final code = error['code'];
        final message = error['message'];
        throw SubsonicException(
          code is int ? code : int.tryParse('$code') ?? -1,
          message?.toString() ?? 'Unknown Subsonic error',
        );
      }
      throw const SubsonicException(-1, 'Unknown Subsonic error');
    }

    return Map<String, dynamic>.from(envelope);
  }

  /// The caller's playlists (`getPlaylists`), newest first, as [Playlist]
  /// models (without entries; use [getPlaylist] for those).
  Future<List<Playlist>> getPlaylists() async {
    final result = await call('getPlaylists');
    return SubsonicEnvelope.fromJson(result).playlists;
  }

  /// One playlist with its entries (`getPlaylist`); null when the server
  /// sent no `playlist` object.
  Future<Playlist?> getPlaylist(String id) async {
    final result = await call('getPlaylist', params: {'id': id});
    return SubsonicEnvelope.fromJson(result).playlist;
  }

  /// Creates a new playlist named [name] (`createPlaylist`) and returns the
  /// playlist the server echoed back.
  ///
  /// Throws a [StateError] when a successful response carries no `playlist`,
  /// since callers need the new playlist's id to add entries to it.
  Future<Playlist> createPlaylist(String name) async {
    final result = await call('createPlaylist', params: {'name': name});
    final playlist = SubsonicEnvelope.fromJson(result).playlist;
    if (playlist == null) {
      throw StateError('createPlaylist returned no playlist');
    }
    return playlist;
  }

  /// Updates a playlist (`updatePlaylist`): appends [songIdsToAdd] and/or
  /// removes the entry at [songIndexToRemove], counted in the list
  /// `getPlaylist` returned. Sent as a form-encoded POST so a long
  /// `songIdToAdd` list stays under the proxy's query-string limit.
  Future<void> updatePlaylist({
    required String id,
    List<String> songIdsToAdd = const [],
    int? songIndexToRemove,
  }) async {
    await call(
      'updatePlaylist',
      params: {
        'playlistId': id,
        if (songIdsToAdd.isNotEmpty) 'songIdToAdd': songIdsToAdd,
        if (songIndexToRemove != null) 'songIndexToRemove': songIndexToRemove,
      },
      post: true,
    );
  }

  /// Replaces the songs of playlist [id] with [songIds], in that order
  /// (`createPlaylist` with `playlistId`); this is how a reorder is stored.
  Future<void> setPlaylistSongs(String id, List<String> songIds) async {
    await call(
      'createPlaylist',
      params: {'playlistId': id, 'songId': songIds},
      post: true,
    );
  }

  /// Resolves Space paths to library song ids (`getSongsByPath`): returns
  /// a map from each matched path (`<spaceProviderId>/<path in space>`,
  /// the same string `TrackChild.path` returns) to its song id. Paths that
  /// are unknown, foreign, tombstoned or outside the caller's folders are
  /// absent from the map; duplicate requested paths yield one entry.
  Future<Map<String, String>> getSongsByPath(List<String> paths) async {
    final result = await call(
      'getSongsByPath',
      params: {'path': paths},
      post: true,
    );
    final songsByPath = result['songsByPath'];
    final songs = songsByPath is Map ? songsByPath['song'] : null;
    final ids = <String, String>{};
    if (songs is List) {
      for (final song in songs) {
        if (song is! Map) continue;
        final id = song['id'];
        final path = song['path'];
        if (id is String && path is String) {
          ids[path] = id;
        }
      }
    }
    return ids;
  }

  /// Deletes the playlist [id] (`deletePlaylist`).
  Future<void> deletePlaylist(String id) async {
    await call('deletePlaylist', params: {'id': id});
  }

  /// URL of a cover-art image for [id], to be fetched with a header-carrying
  /// image loader (`Authorization` must ride along, like `GalleryImageLoader`).
  ///
  /// When [size] is omitted the gateway defaults to 512 pixels.
  String coverArtUrl(String id, {int? size}) {
    final base = settingsController.serverUrl.value;
    final uri = Uri.parse('$base/subsonic/rest/getCoverArt').replace(
      queryParameters: <String, String>{
        'id': id,
        'v': subsonicApiVersion,
        'c': subsonicClientName,
        if (size != null) 'size': '$size',
      },
    );
    return uri.toString();
  }
}
