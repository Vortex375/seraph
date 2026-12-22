import 'dart:io' show Directory, Platform;
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/services.dart' show MethodChannel;
import 'package:path_provider/path_provider.dart';
import 'package:seraph_app/src/gallery/gallery_tile.dart' show galleryThumbnailSize;
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_tags.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:webdav_client/webdav_client.dart';
import 'package:flutter/material.dart';

/// FR-009: the message a link's destination shows when the thing it points
/// at no longer exists (WebDAV 404), instead of an error page.
const String kNoLongerAvailable = 'No longer available';

/// What a share recipient sees when the share (or all its items) is gone.
const String kNothingHere = "Sorry, there's nothing here";

/// The `seraph/share` channel's Dart handle for the free-space query - the
/// same channel [AndroidShareBridge] owns; a MethodChannel is a lightweight
/// handle, so a second one needs no registration. The native side is
/// MainActivity's `freeSpace` (StatFs).
const MethodChannel _freeSpaceChannel = MethodChannel('seraph/share');

class FileService {
  FileService(this.settingsController, this.loginController, this.shareController) {
    pathPrefix = shareController.shareMode.value ? '/dav/s' : '/dav/p';

    if (settingsController.serverUrlConfirmed.value) {
      client = newClient('${settingsController.serverUrl}$pathPrefix', debug: false);
    }
    settingsController.serverUrlConfirmed.listen((value) {
      if (value) {
        client = newClient('${settingsController.serverUrl}$pathPrefix', debug: false);
      }
    });
  }
  final SettingsController settingsController;
  final LoginController loginController;
  final ShareController shareController;
  
  late String pathPrefix;

  Client? client;

  /// Bare HTTP client for byte fetches ([fetchFileBytes]) - the
  /// `webdav_client` [client] wraps its own and exposes no raw-GET seam.
  /// ponytail: unauthenticated-at-construction like every other field
  /// here; headers are attached per request.
  final dio = Dio();

  Future<Map<String, String>> getRequestHeaders() =>
      loginController.authHeaders();

  Map<String, String> getRequestHeadersSync() {
    if (loginController.currentUser.value != null) {
      return {"Authorization": "Bearer ${loginController.currentUser.value?.token.accessToken}"};
    } else {
      return {};
    }
  }

  /// Reactive refresh-and-retry for the file browser's own WebDAV calls. The
  /// gateway answers an expired access token with HTTP 403 (the SAME status
  /// a read-only Space produces), and [LoginController]'s proactive refresh
  /// triggers (cold start, resume) do not cover every case - a user
  /// browsing files in the foreground for longer than the access-token's
  /// lifetime (5 minutes, for the test realm) with no resume hits an
  /// expired token. This catches that: on a
  /// 401/403 [DioException], force-refreshes the token and retries [op]
  /// once. The retry reads the fresh bearer via [getRequestHeaders] (which
  /// reads [loginController.currentUser], set synchronously by the forced
  /// [refreshTokenIfNeeded]); a second failure of any kind propagates as-is.
  Future<T> _withTokenRecovery<T>(Future<T> Function() op) =>
      retryOnTokenFailure(op,
          () => loginController.refreshTokenIfNeeded(force: true));

  /// Public form of [_withTokenRecovery] for services that own their own
  /// HTTP client (ShareService): runs [op] with the same refresh-and-retry
  /// semantics, reading the fresh bearer via [getRequestHeaders].
  Future<T> withTokenRecovery<T>(Future<T> Function() op) =>
      _withTokenRecovery(op);

  /// Streamed GET of [url] for the audio player's [AuthenticatedAudioSource]
  /// (../media_player/authenticated_audio_source.dart), with the CURRENT
  /// bearer read at call time - never one captured when the queue was built.
  /// [range] is a full `Range` header value, or null for the whole file.
  /// [cancelToken] cancels the in-flight request (Send's Cancel button,
  /// research.md R3). The caller owns refresh-and-retry (it wraps this in
  /// [retryOnTokenFailure]).
  Future<Response<ResponseBody>> fetchFileStream(String url, String? range,
      {CancelToken? cancelToken}) async {
    return dio.get<ResponseBody>(
      url,
      cancelToken: cancelToken,
      options: Options(
        responseType: ResponseType.stream,
        headers: {
          ...await getRequestHeaders(),
          if (range != null) 'Range': range,
        },
      ),
    );
  }

  /// `webdav_client` splices the path into a URL verbatim, so a `#`, `?` or
  /// `%` in a name truncates or corrupts the request. Every path handed to
  /// [client] goes through this; paths in and out of [FileService] stay decoded.
  static String _encodePath(String path) =>
      path.split('/').map(Uri.encodeComponent).join('/');

  Future<List<File>> readDir(String path) async {
    Client? c = client;
    if (c == null) {
      return [];
    }
    final files = await _withTokenRecovery(() async {
      final headers = await getRequestHeaders();
      c.setHeaders(headers);
      return c.readDir(_encodePath(path));
    });
    // the package builds each File.path from the (now encoded) request path
    var dir = path.startsWith('/') ? path : '/$path';
    if (!dir.endsWith('/')) dir = '$dir/';
    for (final f in files) {
      f.path = '$dir${f.name}${(f.isDir ?? false) ? '/' : ''}';
    }
    return files;
  }

  Future<File?> stat(String path) async {
    Client? c = client;
    if (c == null) {
      return null;
    }
    return _withTokenRecovery(() async {
      final headers = await getRequestHeaders();
      c.setHeaders(headers);
      return c.readProps(_encodePath(path));
    });
  }

  /// PUTs [data] to [path], creating any missing intermediate WebDAV
  /// collections on the way - the `webdav_client` package's own
  /// `Client.write` already retries a 409 with `mkdirAll` before the PUT
  /// (`wdWriteWithBytes`/`_createParent` in `webdav_dio.dart`), so callers
  /// get "missing folders are created on demand" for free rather than this
  /// method walking the path itself.
  ///
  /// Throws (a [Client] is required - see [stat]'s null-client case) when no
  /// server is configured, and propagates whatever the server responded with
  /// otherwise - including a 403 on a read-only Space - so a caller such as
  /// [GalleryUploadService](../gallery/mirror/gallery_upload_service.dart)
  /// can translate the failure into a comprehensible reason instead of it
  /// being swallowed here.
  Future<void> writeBytes(String path, Uint8List data) async {
    Client? c = client;
    if (c == null) {
      throw StateError('Not connected to a server');
    }
    await _withTokenRecovery(() async {
      final headers = await getRequestHeaders();
      c.setHeaders(headers);
      await c.write(_encodePath(path), data);
    });
  }

  /// Atomically creates [path] with [data], without replacing an existing
  /// file. Returns false when the server reports a name collision (412) or
  /// WebDAV lock (423); other failures propagate for the backend to translate.
  /// The gateway creates missing parent collections for this atomic PUT.
  Future<bool> writeBytesIfAbsent(String path, Uint8List data) async {
    Client? c = client;
    if (c == null) {
      throw StateError('Not connected to a server');
    }
    return _withTokenRecovery(() async {
      try {
        final response = await dio.put<void>(
          getFileUrl(path),
          data: data,
          options: Options(headers: {
            ...await getRequestHeaders(),
            'If-None-Match': '*',
            'Content-Type': 'application/octet-stream',
          }),
        );
        final status = response.statusCode;
        if (status != 201 && status != 204) {
          throw StateError('Unexpected create-only PUT response: $status');
        }
        return true;
      } on DioException catch (e) {
        final status = e.response?.statusCode;
        if (status == 412 || status == 423) return false;
        rethrow;
      }
    });
  }

  /// Deletes the file (or collection) at [path].
  ///
  /// Throws (a [Client] is required - see [stat]'s null-client case) when no
  /// server is configured, and propagates whatever the server responded with
  /// otherwise - including a 404, which
  /// [WebDavGalleryUploadBackend](../gallery/mirror/webdav_gallery_upload_backend.dart)
  /// translates into "already gone, not an error" rather than surfacing it.
  Future<void> removeFile(String path) async {
    Client? c = client;
    if (c == null) {
      throw StateError('Not connected to a server');
    }
    await _withTokenRecovery(() async {
      final headers = await getRequestHeaders();
      c.setHeaders(headers);
      await c.remove(_encodePath(path));
    });
  }

  String getFileUrl(String path) {
    if (!path.startsWith('/')) {
      path = '/$path';
    }
    return '${settingsController.serverUrl}$pathPrefix${_encodePath(path)}';
  }

  /// The app's cache directory - where Send stages its downloads
  /// (research.md R3, `<cacheDir>/send/<session>/`). Overridable seam for
  /// tests; the cache dir is never scanned by MediaStore, so staged files
  /// never appear in the Gallery (FR-013, SC-007).
  Future<Directory> getCacheDir() => getApplicationCacheDirectory();

  /// Free bytes on the volume holding [path], or null when the platform
  /// cannot report it. The Send free-space check (research.md R3) compares
  /// against this; null means "do not refuse". Backed by Android's `StatFs`
  /// through the `seraph/share` channel's `freeSpace` method (contract:
  /// contracts/android-platform-channel.md) - Send is Android-only
  /// (FR-010), so every other platform answers null and the check simply
  /// does not refuse. Call it with a path that exists (the app's cache
  /// dir).
  Future<int?> freeSpaceBytes(String path) async {
    if (kIsWeb || !Platform.isAndroid) {
      return null;
    }
    try {
      return await _freeSpaceChannel.invokeMethod<int>('freeSpace', {
        'path': path,
      });
    } catch (_) {
      // MissingPluginException (a non-Android host running the tests),
      // PlatformException (a path that cannot be stat'ed): "cannot
      // report", never a refusal.
      return null;
    }
  }

  /// Best-effort MIME type from a path's suffix, for callers that hold only
  /// the path - the now-playing screen's Share builds its ShareTarget from
  /// a MediaItem, which carries no MIME. Null for an unknown suffix; the
  /// Android relay then falls back to `application/octet-stream`.
  static const Map<String, String> mimeBySuffix = {
    'mp3': 'audio/mpeg',
    'm4a': 'audio/mp4',
    'm4b': 'audio/mp4',
    'aac': 'audio/aac',
    'flac': 'audio/flac',
    'ogg': 'audio/ogg',
    'oga': 'audio/ogg',
    'opus': 'audio/opus',
    'wav': 'audio/wav',
    'jpg': 'image/jpeg',
    'jpeg': 'image/jpeg',
    'png': 'image/png',
    'gif': 'image/gif',
    'webp': 'image/webp',
    'heic': 'image/heic',
    'heif': 'image/heif',
    'bmp': 'image/bmp',
    'mp4': 'video/mp4',
    'm4v': 'video/mp4',
    'mkv': 'video/x-matroska',
    'mov': 'video/quicktime',
    'webm': 'video/webm',
    'pdf': 'application/pdf',
    'txt': 'text/plain',
    'md': 'text/markdown',
    'csv': 'text/csv',
    'json': 'application/json',
  };

  String? mimeTypeForPath(String path) {
    final dot = path.lastIndexOf('.');
    if (dot < 0) {
      return null;
    }
    return mimeBySuffix[path.substring(dot + 1).toLowerCase()];
  }

  /// The file's raw bytes at full resolution - what the file viewer's HDR
  /// page feeds the native photo view. Same authenticated GET the
  /// `Image.network` in [getImage] issues, minus the image decode; 401/403
  /// force-refresh-and-retry included, mirroring [_withTokenRecovery]'s
  /// other users. Null on any failure - the page shows its error state.
  Future<Uint8List?> fetchFileBytes(String path) async {
    try {
      final response = await dio.get<List<int>>(
        getFileUrl(path),
        options: Options(
          responseType: ResponseType.bytes,
          headers: await getRequestHeaders(),
        ),
      );
      return Uint8List.fromList(response.data ?? const []);
    } on DioException catch (e) {
      final status = e.response?.statusCode;
      if (status == 401 || status == 403) {
        await loginController.refreshTokenIfNeeded(force: true);
        final response = await dio.get<List<int>>(
          getFileUrl(path),
          options: Options(
            responseType: ResponseType.bytes,
            headers: await getRequestHeaders(),
          ),
        );
        return Uint8List.fromList(response.data ?? const []);
      }
      return null;
    } catch (_) {
      return null;
    }
  }

  String getDownloadUrl(String path) {
    if (!path.startsWith('/')) {
      path = '/$path';
    }
    final prefix = shareController.shareMode.value ? '/download/s' : '/download/p';
    return '${settingsController.serverUrl}$prefix${_encodePath(path)}';
  }

  Image getImage(String path, [ImageLoadingBuilder? loadingBuilder]) {
    final headers = getRequestHeadersSync();
    return Image.network(getFileUrl(path), headers: headers, loadingBuilder: loadingBuilder);
  }

  /// The audio file's tags from the gateway's `/audio/tags`, or null when it
  /// has none to give (not found, not audio, any failure) - callers fall
  /// back to the file name. 401/403 force-refresh-and-retry as elsewhere.
  Future<AudioTags?> getAudioTags(String path) async {
    final url = Uri.parse('${settingsController.serverUrl}/audio/tags').replace(
      queryParameters: {shareController.shareMode.value ? 's' : 'p': path},
    );
    try {
      final response = await _withTokenRecovery(() async => dio.getUri<Map<String, dynamic>>(
            url,
            options: Options(headers: await getRequestHeaders()),
          ));
      final data = response.data;
      return data == null ? null : AudioTags.fromJson(data);
    } catch (_) {
      return null;
    }
  }

  String getPreviewUrl(String path, int w, int h) {
    // encoded: file names may contain '&', '#' or '+'
    final param = shareController.shareMode.value ? 's' : 'p';
    return "${settingsController.serverUrl}/preview?$param=${Uri.encodeQueryComponent(path)}&w=$w&h=$h";
  }

  /// An audio file's album art (a Thumbnail of the audio file). One size
  /// everywhere - notification, now playing, mini player, queue - so the
  /// thumbnailer's cache is hit.
  String getAlbumArtUrl(String path) =>
      getPreviewUrl(path, galleryThumbnailSize, galleryThumbnailSize);

  Image getPreviewImage(String path, int w, int h) {
    // [w]/[h] size the rendered widget only. The server is always asked for
    // galleryThumbnailSize, the one size the thumbnailer pre-warms (see
    // gallery_tile.dart) - anything else would miss the warmed thumbnail and
    // make the thumbnailer decode the full source image again. BoxFit.cover
    // scales the (aspect-preserving) warmed thumb to the widget box.
    final headers = getRequestHeadersSync();
    return Image.network(getPreviewUrl(path, galleryThumbnailSize, galleryThumbnailSize),
      headers: headers,
      fit: BoxFit.cover,
      width: w.toDouble(),
      height: h.toDouble(),
    );
  }

  bool isImageFile(File file) {
    return file.mimeType?.startsWith("image/") ?? false;
  }

  bool isAudioFile(File file) {
    return file.mimeType?.startsWith("audio/") ?? false;
  }

  bool isVideoFile(File file) {
    return file.mimeType?.startsWith("video/") ?? false;
  }
}

/// Runs [op]; on a 401/403 [DioException] (the gateway's answer to an
/// expired access token - see [FileService._withTokenRecovery]) calls
/// [refreshToken] once and retries [op] once. A second failure of any kind,
/// or any other first failure, propagates as-is.
Future<T> retryOnTokenFailure<T>(
    Future<T> Function() op, Future<void> Function() refreshToken) async {
  try {
    return await op();
  } on DioException catch (e) {
    final status = e.response?.statusCode;
    if (status == 401 || status == 403) {
      await refreshToken();
      return await op();
    }
    rethrow;
  }
}
