import 'package:dio/dio.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// One entry of a share's `items` (data-model.md ShareItem). Items may span
/// spaces; `recursive` only means anything for a folder item.
class ShareItemData {
  const ShareItemData({
    required this.providerId,
    required this.path,
    required this.isDir,
    required this.recursive,
  });

  final String providerId;
  final String path;
  final bool isDir;
  final bool recursive;

  factory ShareItemData.fromJson(Map<String, dynamic> json) => ShareItemData(
        providerId: json['providerId']?.toString() ?? '',
        path: json['path']?.toString() ?? '',
        isDir: json['isDir'] == true,
        recursive: json['recursive'] == true,
      );

  Map<String, dynamic> toJson() => {
        'providerId': providerId,
        'path': path,
        'isDir': isDir,
        'recursive': recursive,
      };
}

/// An owned share, the shape of `GET /api/shares` (contracts/shares-api.md):
/// `items` replaces the former top-level target fields; `createdAt` is
/// derived by the gateway from the ObjectID (research.md R9).
class ShareData {
  const ShareData({
    required this.shareId,
    required this.title,
    this.description = '',
    required this.readOnly,
    required this.items,
    this.createdAt,
  });

  final String shareId;
  final String title;
  final String description;
  final bool readOnly;
  final List<ShareItemData> items;
  final DateTime? createdAt;

  factory ShareData.fromJson(Map<String, dynamic> json) => ShareData(
        shareId: json['shareId']?.toString() ?? '',
        title: json['title']?.toString() ?? '',
        description: json['description']?.toString() ?? '',
        readOnly: json['readOnly'] == true,
        items: (json['items'] as List? ?? const [])
            .map((e) => ShareItemData.fromJson(
                Map<String, dynamic>.from(e as Map)))
            .toList(),
        createdAt: DateTime.tryParse(json['createdAt']?.toString() ?? ''),
      );
}

/// The public view of a share (`GET /public-api/shares/:shareId`, R6): it
/// never carries the owner or the items - no provider IDs, no paths.
class PublicShareMeta {
  const PublicShareMeta({
    required this.shareId,
    required this.title,
    this.description = '',
    required this.readOnly,
    required this.isDir,
  });

  final String shareId;
  final String title;
  final String description;
  final bool readOnly;
  final bool isDir;

  factory PublicShareMeta.fromJson(Map<String, dynamic> json) =>
      PublicShareMeta(
        shareId: json['shareId']?.toString() ?? '',
        title: json['title']?.toString() ?? '',
        description: json['description']?.toString() ?? '',
        readOnly: json['readOnly'] == true,
        isDir: json['isDir'] == true,
      );
}

/// Authenticated share CRUD and the public lookup, in one place (research.md
/// R8): every request carries [FileService.getRequestHeaders]' bearer and
/// rides [FileService.withTokenRecovery]' refresh-and-retry, so Share link
/// creation and editing work on Android as on Web (FR-022).
class ShareService {
  ShareService(this.settingsController, {Dio? dio})
      : dio = dio ?? Dio(BaseOptions(baseUrl: settingsController.serverUrl.value)) {
    settingsController.serverUrl.listen((url) => this.dio.options.baseUrl = url);
  }

  final SettingsController settingsController;
  final Dio dio;

  /// Resolved at call time, not at construction: cold-start share resolution
  /// runs in main() before FileService exists, and only the authenticated
  /// calls need it.
  FileService get _fileService => Get.find<FileService>();

  Future<T> _withAuth<T>(Future<T> Function() op) =>
      _fileService.withTokenRecovery(op);

  /// The owner's shares, newest first (the gateway sorts).
  Future<List<ShareData>> list() => _withAuth(() async {
        final response = await dio.get<List<dynamic>>(
          '/api/shares',
          options: Options(headers: await _fileService.getRequestHeaders()),
        );
        return (response.data ?? const [])
            .map((e) => ShareData.fromJson(Map<String, dynamic>.from(e as Map)))
            .toList();
      });

  /// One owned share, or null when it does not exist or is not the caller's.
  Future<ShareData?> get(String shareId) => _withAuth(() async {
        final response = await dio.get<List<dynamic>>(
          '/api/shares/$shareId',
          options: Options(headers: await _fileService.getRequestHeaders()),
        );
        final list = response.data ?? const [];
        if (list.isEmpty) {
          return null;
        }
        return ShareData.fromJson(Map<String, dynamic>.from(list[0] as Map));
      });

  Future<void> create(Map<String, dynamic> body) => _withAuth(() async {
        await dio.post<void>(
          '/api/shares',
          data: body,
          options: Options(
            headers: {
              'Content-Type': 'application/json',
              ...await _fileService.getRequestHeaders(),
            },
          ),
        );
      });

  /// Edits `title`, `description`, `readOnly` and `items`; the gateway never
  /// changes `owner` or `shareId` (R7).
  Future<void> update(String shareId, Map<String, dynamic> body) =>
      _withAuth(() async {
        await dio.put<void>(
          '/api/shares/$shareId',
          data: body,
          options: Options(
            headers: {
              'Content-Type': 'application/json',
              ...await _fileService.getRequestHeaders(),
            },
          ),
        );
      });

  Future<void> revoke(String shareId) => _withAuth(() async {
        await dio.delete<void>(
          '/api/shares/$shareId',
          options: Options(headers: await _fileService.getRequestHeaders()),
        );
      });

  /// FR-030 / research.md R9: the lazy reachability check behind a My Shares
  /// row. `PROPFIND Depth: 1` on `/dav/s/<shareId>/` - exactly what a
  /// recipient's request does - reachable when the root lists at least one
  /// entry, or for a one-file share when the file answers. A failing request
  /// (the target is gone or no longer accessible to the owner) throws, which
  /// the caller reads as unreachable.
  Future<bool> isReachable(ShareData share) => _withAuth(() async {
        final response = await dio.request<String>(
          '/dav/s/${share.shareId}/',
          options: Options(
            method: 'PROPFIND',
            responseType: ResponseType.plain,
            headers: {
              'Depth': '1',
              ...await _fileService.getRequestHeaders(),
            },
          ),
        );
        final entries = propfindResponseCount(response.data ?? '');
        final oneFile =
            share.items.length == 1 && !share.items.single.isDir;
        // The root itself is always one response; a folder share is reachable
        // when at least one entry sits below it, a one-file share whenever the
        // file answers at all.
        return oneFile ? entries >= 1 : entries >= 2;
      });

  /// The `<d:response>` count of a PROPFIND multistatus body, whatever
  /// namespace prefix the server uses.
  static int propfindResponseCount(String xml) =>
      RegExp(r'<(?:[A-Za-z0-9_.-]+:)?response(?:\s|>)').allMatches(xml).length;

  /// The public lookup a share recipient's view needs. No credentials: a
  /// share-mode visitor is not signed in. Null when the share is unknown
  /// (the gateway answers 404 or an empty list).
  Future<PublicShareMeta?> publicShare(String shareId) async {
    final response = await dio.get<List<dynamic>>('/public-api/shares/$shareId');
    final list = response.data ?? const [];
    if (list.isEmpty) {
      return null;
    }
    return PublicShareMeta.fromJson(Map<String, dynamic>.from(list[0] as Map));
  }

  /// The link a share's owner shares (FR-014).
  String linkFor(String shareId) =>
      '${settingsController.serverUrl.value}/app/#/share?path=$shareId';

  /// FR-015: the share of exactly this one item, if any. [serverPath] is
  /// `<spaceProviderId>/<path>`; only shares with exactly one item match
  /// (R8), so a file inside a multi-item share is not reported as shared.
  Future<ShareData?> existingShareFor(String serverPath) async {
    final target = normalizeServerPath(serverPath);
    if (target == null) {
      return null;
    }
    final shares = await list();
    for (final share in shares) {
      if (share.items.length != 1) {
        continue;
      }
      final item = share.items.single;
      final itemTarget = normalizeServerPath('${item.providerId}/${item.path}');
      if (itemTarget != null && itemTarget == target) {
        return share;
      }
    }
    return null;
  }

  /// `"<providerId>/<path>"` -> `(providerId, "/path")`, collapsing repeated
  /// slashes and dropping trailing ones; null when there is no provider id
  /// or no path. The one parser for the ShareTarget.serverPath shape - the
  /// Share Sheet's create paths and the Share link dialog use it too, so
  /// the copies cannot drift.
  static (String, String)? normalizeServerPath(String serverPath) {
    var p = serverPath.trim();
    while (p.endsWith('/')) {
      p = p.substring(0, p.length - 1);
    }
    if (p.startsWith('/')) {
      p = p.substring(1);
    }
    final index = p.indexOf('/');
    if (index <= 0 || index == p.length - 1) {
      return null;
    }
    final providerId = p.substring(0, index);
    final path = p.substring(index + 1).replaceFirst(RegExp(r'^/+'), '');
    return (providerId, '/$path');
  }
}
