import 'package:dio/dio.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// One Subsonic API key as listed by `GET /api/subsonic/api-keys`.
///
/// The plaintext key itself never appears in a listing; [key] is only ever
/// set on the response of creating a key (and only there - it is not stored,
/// logged or re-fetchable). Timestamps are epoch milliseconds and nullable:
/// [lastUsedAt] is null until some client authenticates with the key.
class ApiKey {
  /// Builds a key from the gateway's JSON shape
  /// `{id, name, prefix, createdAt, lastUsedAt?, key?}`.
  factory ApiKey.fromJson(Map<String, dynamic> json) {
    return ApiKey(
      id: json['id'] as String? ?? '',
      name: json['name'] as String? ?? '',
      prefix: json['prefix'] as String? ?? '',
      createdAt: _asEpochMs(json['createdAt']),
      lastUsedAt: _asEpochMs(json['lastUsedAt']),
      key: json['key'] as String?,
    );
  }

  /// Parses tolerant listings into [ApiKey]s; entries that are not maps are
  /// skipped rather than crashing the whole list.
  static List<ApiKey> listFromJson(List<dynamic> rawList) =>
      rawList.whereType<Map<String, dynamic>>().map(ApiKey.fromJson).toList();

  const ApiKey({
    required this.id,
    required this.name,
    required this.prefix,
    required this.createdAt,
    this.lastUsedAt,
    this.key,
  });

  final String id;
  final String name;

  /// Leading fragment of the key (e.g. `seraph_ab12`), enough for a user to
  /// recognise it among several keys without exposing the secret.
  final String prefix;

  /// Creation time, epoch milliseconds. Null when the server omitted it.
  final int? createdAt;

  /// Last use of the key, epoch milliseconds; null when never used.
  final int? lastUsedAt;

  /// The plaintext key, present **only** on the create response. Never sent
  /// by the list endpoint, never stored by the app.
  final String? key;
}

/// Parses a timestamp field that may arrive as epoch milliseconds (number),
/// epoch-ms-as-string, or an RFC 3339 string; anything else is null.
int? _asEpochMs(Object? value) {
  if (value is int) return value;
  if (value is String && value.isNotEmpty) {
    final asInt = int.tryParse(value);
    if (asInt != null) return asInt;
    final parsed = DateTime.tryParse(value);
    if (parsed != null) return parsed.toUtc().millisecondsSinceEpoch;
  }
  return null;
}

/// The scan states a Music Folder can be in, per
/// `specs/001-subsonic-music-library/contracts/rest-api.md`: `idle` when no
/// scan is running, `backfilling` during the initial index, `rescanning`
/// during a user-triggered re-scan.
class MusicScanState {
  const MusicScanState._();

  /// No scan running; [MusicFolder.trackCount] is current.
  static const String idle = 'idle';

  /// The initial index of the folder is running.
  static const String backfilling = 'backfilling';

  /// A user-triggered re-scan is running.
  static const String rescanning = 'rescanning';
}

/// One Music Folder as listed by `GET /api/music/folders`:
/// `{id, spaceProviderId, path, trackCount, scanState}`.
class MusicFolder {
  /// Builds a folder from the gateway's JSON shape; missing or unknown fields
  /// degrade to sensible defaults rather than throwing, matching the tolerant
  /// parsing [ApiKey] uses.
  factory MusicFolder.fromJson(Map<String, dynamic> json) {
    final scanState = json['scanState'];
    return MusicFolder(
      id: json['id'] as String? ?? '',
      spaceProviderId: json['spaceProviderId'] as String? ?? '',
      path: json['path'] as String? ?? '/',
      trackCount: json['trackCount'] is int ? json['trackCount'] as int : 0,
      scanState: scanState == MusicScanState.backfilling ||
              scanState == MusicScanState.rescanning
          ? scanState as String
          : MusicScanState.idle,
    );
  }

  /// Parses tolerant listings into [MusicFolder]s; entries that are not maps
  /// are skipped rather than crashing the whole list.
  static List<MusicFolder> listFromJson(List<dynamic> rawList) => rawList
      .whereType<Map<String, dynamic>>()
      .map(MusicFolder.fromJson)
      .toList();

  const MusicFolder({
    required this.id,
    required this.spaceProviderId,
    required this.path,
    required this.trackCount,
    required this.scanState,
  });

  final String id;

  /// The Space provider holding the folder - Space terms, exactly as picked.
  final String spaceProviderId;

  /// The folder's path within its space (`/` for the space root).
  final String path;

  /// Count of visible live tracks under the folder.
  final int trackCount;

  /// One of [MusicScanState.idle], [MusicScanState.backfilling] or
  /// [MusicScanState.rescanning].
  final String scanState;

  /// The path the UI shows for the folder: `/spaceProvider/path`, or
  /// `/spaceProvider` for the space root.
  String get displayPath => path == '/' || path.isEmpty
      ? '/$spaceProviderId'
      : '/$spaceProviderId$path';

  /// Whether a scan is running for this folder (anything but idle).
  bool get isScanning => scanState != MusicScanState.idle;
}

/// Error raised when the server rejects an API-key request (e.g. a 400 for an
/// empty or over-length key name, or a 404 revoking someone else's key).
///
/// Carries the status code plus the best human-readable message the gateway
/// put in the response body, so the UI can surface the server's reason
/// instead of a bare DioException.
class MusicApiException implements Exception {
  /// Creates an exception with HTTP [statusCode] and optional [message].
  const MusicApiException(this.statusCode, this.message);

  /// The HTTP status code the server answered with.
  final int statusCode;

  /// Human-readable message extracted from the response body, when present.
  final String? message;

  @override
  String toString() {
    final detail = message ?? '';
    return detail.isEmpty
        ? '$runtimeType($statusCode)'
        : '$runtimeType($statusCode): $detail';
  }
}

/// The music folder already exists: ADD answered 409 (gateway errorClass
/// `Invalid`). Unlike gallery's add, adding a configured folder twice is not
/// idempotent - the UI can tell the user the folder is already there.
class MusicFolderAlreadyExistsException extends MusicApiException {
  const MusicFolderAlreadyExistsException(super.statusCode, super.message);
}

/// A re-scan of the folder is already running: RESCAN answered 409 with
/// errorClass `Busy`. The UI may offer to retry later.
class MusicFolderRescanBusyException extends MusicApiException {
  const MusicFolderRescanBusyException(super.statusCode, super.message);
}

/// The music folder does not exist (REMOVE/RESCAN answered 404, errorClass
/// `NotFound`) - e.g. it was removed on another device. The UI can refresh
/// its list.
class MusicFolderNotFoundException extends MusicApiException {
  const MusicFolderNotFoundException(super.statusCode, super.message);
}

/// Talks to the Seraph REST endpoints under `/api/subsonic/*` through the
/// api-gateway, following the same pattern as `GalleryService`: fresh auth
/// headers from [LoginController.authHeaders] per request, base URL kept in
/// sync with [SettingsController.serverUrl].
///
/// These are *not* the Subsonic protocol routes (`/subsonic/rest`) - they use
/// Seraph session/bearer auth, never Subsonic `apiKey` parameters, which is
/// why they live here rather than in `SubsonicClient`.
class MusicService {
  MusicService(this.settingsController, this.loginController, {Dio? dio})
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

  /// Builds the failure for a rejected response: pulls the status code, any
  /// message (plain-string body or JSON `error`/`message`) and the music
  /// error class (`Invalid`/`NotFound`/`Forbidden`/`Busy`) out of the body.
  /// [classify] lets each call site raise the endpoint's *specific* typed
  /// exception (already-exists, rescan-busy, not-found) where it applies;
  /// anything it declines stays a plain [MusicApiException].
  Never _fail(
    DioException e, {
    MusicApiException? Function(int statusCode, String? message)? classify,
  }) {
    final data = e.response?.data;
    String? message;
    if (data is String && data.trim().isNotEmpty) {
      message = data.trim();
    } else if (data is Map) {
      final candidate = data['error'] ?? data['message'];
      if (candidate is String && candidate.isNotEmpty) message = candidate;
    }
    final code = e.response?.statusCode ?? 0;
    throw classify?.call(code, message) ?? MusicApiException(code, message);
  }

  static bool _busy(DioException e) =>
      e.response?.data is Map &&
      (e.response?.data as Map)['errorClass'] == 'Busy';

  /// Lists the user's Subsonic API keys (never their plaintext keys).
  Future<List<ApiKey>> listApiKeys() async {
    try {
      final response = await dio.get<dynamic>(
        '/api/subsonic/api-keys',
        options: Options(headers: await _getRequestHeaders()),
      );
      final data = response.data;
      if (data is List) return ApiKey.listFromJson(data);
      if (data is Map && data['apiKeys'] is List) {
        return ApiKey.listFromJson(data['apiKeys'] as List);
      }
      return [];
    } on DioException catch (e) {
      return _fail(e);
    }
  }

  /// Creates an API key with the given [name] (server enforces 1-100
  /// characters; a violation comes back as a 400 -> [MusicApiException]).
  ///
  /// The returned [ApiKey.key] holds the plaintext exactly once - the server
  /// never returns it again, so callers must show it immediately and discard
  /// it.
  Future<ApiKey> createApiKey(String name) async {
    try {
      final response = await dio.post<dynamic>(
        '/api/subsonic/api-keys',
        data: {'name': name},
        options: Options(headers: await _getRequestHeaders()),
      );
      final data = response.data;
      if (data is Map<String, dynamic>) return ApiKey.fromJson(data);
      throw const MusicApiException(500, 'Malformed create-key response');
    } on DioException catch (e) {
      return _fail(e);
    }
  }

  /// Revokes the key with [id]; it stops working on its next use. A 404
  /// (including another user's key) surfaces as a [MusicApiException].
  Future<void> deleteApiKey(String id) async {
    try {
      await dio.delete<dynamic>(
        '/api/subsonic/api-keys/$id',
        options: Options(headers: await _getRequestHeaders()),
      );
    } on DioException catch (e) {
      _fail(e);
    }
  }

  /// Lists the user's Music Folders with per-folder track counts and scan
  /// state (`GET /api/music/folders`, contract: `contracts/rest-api.md`).
  Future<List<MusicFolder>> listFolders() async {
    try {
      final response = await dio.get<dynamic>(
        '/api/music/folders',
        options: Options(headers: await _getRequestHeaders()),
      );
      final data = response.data;
      if (data is List) return MusicFolder.listFromJson(data);
      if (data is Map && data['folders'] is List) {
        return MusicFolder.listFromJson(data['folders'] as List);
      }
      return [];
    } on DioException catch (e) {
      return _fail(e);
    }
  }

  /// Adds a Music Folder in Space terms (`POST /api/music/folders`,
  /// body `{spaceProviderId, path}`, 201 on success) and returns the added
  /// folder. Indexing (backfill) starts server-side; watch its
  /// [MusicFolder.scanState] via [listFolders] to see it progress.
  ///
  /// Unlike gallery's add, adding a folder that already exists is *not*
  /// idempotent: the server answers 409, surfaced as
  /// [MusicFolderAlreadyExistsException].
  Future<MusicFolder> addFolder(String spaceProviderId, String path) async {
    try {
      final response = await dio.post<dynamic>(
        '/api/music/folders',
        data: {'spaceProviderId': spaceProviderId, 'path': path},
        options: Options(headers: await _getRequestHeaders()),
      );
      final data = response.data;
      // The gateway's MusicFolderCrudResponse carries the created folder in
      // `folders`; tolerate a bare folder map too.
      if (data is Map<String, dynamic>) {
        final rawList = data['folders'];
        if (rawList is List && rawList.isNotEmpty) {
          return MusicFolder.listFromJson(rawList).first;
        }
        return MusicFolder.fromJson(data);
      }
      throw const MusicApiException(500, 'Malformed add-folder response');
    } on DioException catch (e) {
      return _fail(
        e,
        classify: (code, message) => code == 409
            ? MusicFolderAlreadyExistsException(code, message)
            : null,
      );
    }
  }

  /// Removes a Music Folder from the user's configuration (204 on success).
  /// This deletes no files - the music stays in the Space.
  /// Throws [MusicFolderNotFoundException] when the folder is not configured
  /// (e.g. removed on another device); refresh with [listFolders].
  Future<void> removeFolder(String id) async {
    try {
      await dio.delete<dynamic>(
        '/api/music/folders/$id',
        options: Options(headers: await _getRequestHeaders()),
      );
    } on DioException catch (e) {
      _fail(
        e,
        classify: (code, message) =>
            code == 404 ? MusicFolderNotFoundException(code, message) : null,
      );
    }
  }

  /// Triggers a re-scan of the folder (`POST /api/music/folders/:id/rescan`,
  /// 202 on success), returning the folder as the server reports it right
  /// after starting - its [MusicFolder.scanState] should read
  /// [MusicScanState.rescanning], or null when the response carried no body.
  ///
  /// The re-scan itself runs in the background on the server; callers should
  /// keep re-fetching [listFolders] to watch [MusicFolder.scanState] flip
  /// back to [MusicScanState.idle]. Refuses with
  /// [MusicFolderRescanBusyException] (409, errorClass `Busy`) while a re-scan
  /// of that folder is already running, and throws
  /// [MusicFolderNotFoundException] (404) when the folder is not configured.
  Future<MusicFolder?> rescanFolder(String id) async {
    try {
      final response = await dio.post<dynamic>(
        '/api/music/folders/$id/rescan',
        options: Options(headers: await _getRequestHeaders()),
      );
      final data = response.data;
      if (data is Map<String, dynamic>) {
        final rawList = data['folders'];
        if (rawList is List && rawList.isNotEmpty) {
          return MusicFolder.listFromJson(rawList).first;
        }
      }
      return null;
    } on DioException catch (e) {
      _fail(
        e,
        classify: (code, message) => switch ((code, _busy(e))) {
          (404, _) => MusicFolderNotFoundException(code, message),
          (409, true) => MusicFolderRescanBusyException(code, message),
          _ => null,
        },
      );
    }
  }
}
