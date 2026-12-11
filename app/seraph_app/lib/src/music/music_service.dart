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
        ? 'MusicApiException($statusCode)'
        : 'MusicApiException($statusCode): $detail';
  }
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

  /// Maps a failed response onto a [MusicApiException], pulling any message
  /// out of the body (plain string, or JSON with `error`/`message`).
  Never _fail(DioException e) {
    final data = e.response?.data;
    String? message;
    if (data is String && data.trim().isNotEmpty) {
      message = data.trim();
    } else if (data is Map) {
      final candidate = data['error'] ?? data['message'];
      if (candidate is String && candidate.isNotEmpty) message = candidate;
    }
    throw MusicApiException(e.response?.statusCode ?? 0, message);
  }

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
}
