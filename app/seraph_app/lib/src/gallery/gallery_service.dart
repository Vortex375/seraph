import 'dart:async';

import 'package:dio/dio.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// Talks to the gallery service through the api-gateway.
///
/// The set of Gallery Source Folders is held on the server against the user's
/// account, so a second device and the web UI see the same set.
class GalleryService {
  GalleryService(
    this.settingsController,
    this.loginController, {
    Dio? dio,
    this.parseQueryTimeout = defaultParseQueryTimeout,
  }) : dio = dio ??
            Dio(BaseOptions(baseUrl: settingsController.serverUrl.value)) {
    settingsController.serverUrl.listen((url) {
      this.dio.options.baseUrl = url;
    });
  }

  /// FR-015: a query the server has not understood within this long is
  /// searched as plain text instead. Injectable so a test does not have to
  /// wait it out.
  static const Duration defaultParseQueryTimeout = Duration(seconds: 5);

  final SettingsController settingsController;
  final LoginController loginController;
  final Dio dio;
  final Duration parseQueryTimeout;

  Future<Map<String, String>> _getRequestHeaders() =>
      loginController.authHeaders();

  Future<List<GallerySourceFolder>> listSourceFolders() async {
    final response = await dio.get<Map<String, dynamic>>(
      '/api/gallery/source-folders',
      options: Options(headers: await _getRequestHeaders()),
    );

    final rawList = response.data?['sourceFolder'];
    if (rawList is! List) return [];
    return rawList
        .map((item) =>
            GallerySourceFolder.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  /// Adds a Gallery Source Folder. Adding the same folder twice is idempotent
  /// on the server, so the caller does not have to check first.
  Future<GallerySourceFolder> addSourceFolder(
      String spaceProviderId, String path) async {
    final response = await dio.post<Map<String, dynamic>>(
      '/api/gallery/source-folders',
      data: {
        'spaceProviderId': spaceProviderId,
        'path': path,
      },
      options: Options(headers: await _getRequestHeaders()),
    );

    final rawList = response.data?['sourceFolder'];
    if (rawList is List && rawList.isNotEmpty) {
      return GallerySourceFolder.fromJson(rawList[0] as Map<String, dynamic>);
    }
    throw Exception('Failed to add gallery source folder');
  }

  /// Removes a Gallery Source Folder from the user's configuration.
  /// This deletes no files.
  Future<void> removeSourceFolder(String id) async {
    await dio.delete<Map<String, dynamic>>(
      '/api/gallery/source-folders/$id',
      options: Options(headers: await _getRequestHeaders()),
    );
  }

  /// Triggers a genuine File Provider re-scan of a Gallery Source Folder, so
  /// photos present on disk but missing from the (potentially stale) File
  /// Index appear in the gallery. Runs in the background on the server;
  /// callers should re-fetch [listSourceFolders] to observe
  /// [GallerySourceFolder.rescanRunning] flip back to false when it finishes.
  /// Safe to call again while a rescan is already running - the server does
  /// not start a second one.
  Future<GallerySourceFolder> rescanSourceFolder(String id) async {
    final response = await dio.post<Map<String, dynamic>>(
      '/api/gallery/source-folders/$id/rescan',
      options: Options(headers: await _getRequestHeaders()),
    );

    final rawList = response.data?['sourceFolder'];
    if (rawList is List && rawList.isNotEmpty) {
      return GallerySourceFolder.fromJson(rawList[0] as Map<String, dynamic>);
    }
    throw Exception('Failed to rescan gallery source folder');
  }

  Future<T> _getAi<T>(String path, Map<String, dynamic>? query,
          T Function(Map<String, dynamic>?) parse) =>
      _ai(() async {
        final response = await dio.get<Map<String, dynamic>>(
          path,
          queryParameters: query,
          options: Options(headers: await _getRequestHeaders()),
        );
        return parse(response.data);
      });

  Future<T> _postAi<T>(String path, Map<String, dynamic> body,
          T Function(Map<String, dynamic>?) parse) =>
      _ai(() async {
        final response = await dio.post<Map<String, dynamic>>(
          path,
          data: body,
          options: Options(headers: await _getRequestHeaders()),
        );
        return parse(response.data);
      });

  Future<T> _ai<T>(Future<T> Function() call) async {
    try {
      return await call();
    } on DioException catch (e) {
      final data = e.response?.data;
      if (e.response?.statusCode == 503 &&
          data is Map &&
          data['error'] == 'ai-unavailable') {
        throw const GalleryAiUnavailableException();
      }
      rethrow;
    }
  }

  /// What the server made of one typed query. The device's own [today] and
  /// UTC offset go with it, because relative dates ("last summer", "yesterday"
  /// ) are resolved where the user is, not on the server (FR-003).
  ///
  /// Throws [TimeoutException] after [parseQueryTimeout] and
  /// [GalleryAiUnavailableException] on `503 ai-unavailable`; every other
  /// failure reaches the caller as-is. All of them mean the same thing to the
  /// gallery: search the whole query as plain text (FR-015).
  Future<GalleryParsedQuery> parseQuery(String q) {
    final now = DateTime.now();
    return _postAi(
            '/api/v1/photos/query',
            {
              'q': q,
              'today': _day(now),
              'utcOffset': now.timeZoneOffset.inSeconds,
            },
            GalleryParsedQuery.fromJson)
        .timeout(parseQueryTimeout);
  }

  /// Search hits in Space coordinates, best match first. Throws
  /// [GalleryAiUnavailableException] when the AI service is not available.
  ///
  /// Every part is optional and they combine: all listed people must appear,
  /// [from]/[to] are inclusive capture wall days, and the Place is the most
  /// specific of [country]/[admin1]/[locality] given (contracts/http.md).
  /// [utcOffset] stands in for photos whose capture offset is unknown, and is
  /// the device's - the same value the local mirror's date filter uses, so
  /// server-side and on-device ranges agree.
  Future<List<GallerySearchHit>> search({
    String q = '',
    String? tag,
    List<String>? personIds,
    DateTime? from,
    DateTime? to,
    int? utcOffset,
    String? country,
    String? admin1,
    int? locality,
    int? limit,
  }) {
    return _getAi(
        '/api/gallery/search',
        {
          if (q.isNotEmpty) 'q': q,
          if (tag != null) 'tag': tag,
          // Repeatable: every listed person must appear in a photo.
          if (personIds != null && personIds.isNotEmpty) 'person': personIds,
          if (from != null) 'from': _day(from),
          if (to != null) 'to': _day(to),
          if (utcOffset != null) 'utcOffset': utcOffset,
          if (country != null) 'country': country,
          if (admin1 != null) 'admin1': admin1,
          if (locality != null) 'locality': '$locality',
          if (limit != null) 'limit': limit,
        },
        GallerySearchHit.listFromJson);
  }

  /// A day as `YYYY-MM-DD` in the device's own zone - the year, month and day
  /// only, since that is what a capture wall day (ADR 0003) and the device's
  /// "today" (FR-003) both are.
  static String _day(DateTime day) =>
      '${day.year.toString().padLeft(4, '0')}-'
      '${day.month.toString().padLeft(2, '0')}-'
      '${day.day.toString().padLeft(2, '0')}';

  Future<GalleryAnalysisStatus> analysisStatus() => _getAi(
      '/api/gallery/analysis/status', null, GalleryAnalysisStatus.fromJson);

  Future<List<GalleryPerson>> people() =>
      _getAi('/api/gallery/people', null, GalleryPerson.listFromJson);

  /// Renames a person (empty name makes them unnamed); returns the updated
  /// person.
  Future<GalleryPerson> renamePerson(String id, String name) => _ai(() async {
        final response = await dio.patch<Map<String, dynamic>>(
          '/api/gallery/people/$id',
          data: {'name': name},
          options: Options(headers: await _getRequestHeaders()),
        );
        final person = response.data?['person'];
        if (person is! Map<String, dynamic>) {
          throw Exception('Failed to rename person');
        }
        return GalleryPerson.fromJson(person);
      });

  /// Tags and faces of one photo, by Space coordinates.
  Future<GalleryPhotoAnalysis> photoAnalysis(String providerId, String path) =>
      _getAi(
          '/api/gallery/photos/analysis',
          {'providerId': providerId, 'path': path},
          GalleryPhotoAnalysis.fromJson);

  /// Assigns a face: to [personId], to a new person called [newPersonName],
  /// or - with neither - removes it from its person (`"personId": null`).
  Future<void> assignFace(String faceId,
          {String? personId, String? newPersonName}) =>
      _ai(() async {
        await dio.put<Map<String, dynamic>>(
          '/api/gallery/faces/$faceId/person',
          data: newPersonName != null
              ? {'newPersonName': newPersonName}
              : {'personId': personId},
          options: Options(headers: await _getRequestHeaders()),
        );
      });
}
