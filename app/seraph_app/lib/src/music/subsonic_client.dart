import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// The Subsonic API version requested from the server.
const subsonicApiVersion = '1.16.1';

/// The client name recorded by the server for now playing / play queue.
const subsonicClientName = 'seraph-app';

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
  /// Throws [SubsonicException] when the envelope reports
  /// `status: failed`, since the server signals errors in the body while
  /// still answering HTTP 200.
  Future<Map<String, dynamic>> call(String method,
      [Map<String, dynamic>? params]) async {
    final response = await dio.get<dynamic>(
      '/subsonic/rest/$method',
      queryParameters: <String, dynamic>{
        'f': 'json',
        'v': subsonicApiVersion,
        'c': subsonicClientName,
        ...?params,
      },
      options: Options(headers: await _getRequestHeaders()),
    );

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
