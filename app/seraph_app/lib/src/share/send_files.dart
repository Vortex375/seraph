import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

/// Send (research.md R3, FR-009/FR-011): server files are downloaded into
/// `<cacheDir>/send/<session>/` through [FileService.fetchFileStream] -
/// authenticated, with the existing refresh-and-retry on 401/403
/// ([retryOnTokenFailure]) - written to `<name>.part` and renamed to the
/// final name only once complete, so a cancelled or failed fetch never
/// hands partial content to another app. Device copies skip the download
/// and are handed over by their MediaStore identity.
///
/// The hand-over itself goes through [AndroidShareBridge.send]
/// (ACTION_SEND / ACTION_SEND_MULTIPLE); this class produces the
/// [ShareSendFile] entries and reports byte progress.
class SendFiles {
  SendFiles({FileService? fetcher, AndroidShareBridge? bridge})
      : _fetcher = fetcher,
        _bridge = bridge;

  /// The download seam; null resolves the registered [FileService] at call
  /// time (production), tests inject their own.
  final FileService? _fetcher;

  /// The hand-over seam; null resolves the registered bridge at call time.
  final AndroidShareBridge? _bridge;

  /// The registered [FileService] the download runs through.
  FileService get _fileService => _fetcher ?? Get.find<FileService>();

  /// The registered bridge Send hands over through.
  AndroidShareBridge get _bridgeInstance =>
      _bridge ?? AndroidShareBridge.fromServices();

  /// Send the [targets] through the system share chooser. Folders are
  /// dropped (FR-012 - the caller offers to send only the files). Server
  /// files download first (progress through [onProgress], cancellable
  /// through [cancelToken]); a cancelled or failed fetch throws and hands
  /// nothing over. Returns the entries handed to the chooser, or null when
  /// nothing was sendable.
  ///
  /// Call [cleanupOldSendSessions] before a Send (T040).
  Future<List<ShareSendFile>?> send(
    List<ShareTarget> targets, {
    void Function(int received, int total)? onProgress,
    CancelToken? cancelToken,
  }) async {
    final files = targets.where((t) => !t.isDir).toList();
    if (files.isEmpty) {
      return null;
    }

    // R4: a target with a device copy is handed over by its MediaStore
    // identity - never downloaded, even when it also has a serverPath.
    final downloadFiles =
        files.where((t) => t.serverPath != null && t.deviceRef == null).toList();

    // Free space (research.md R3): the download total, known from the
    // listing, against the cache volume's free space. A shortfall throws
    // [NotEnoughSpaceException] before any download starts. Unknown sizes
    // (null) do not refuse. The check reads the cache dir itself, not
    // `<cache>/send`: the send dir may not exist yet (the first Send), and
    // statvfs on a missing path answers nothing - the cache dir sits on the
    // same volume and always exists.
    final cacheDir = await _fileService.getCacheDir();
    final knownSizes =
        downloadFiles.map((t) => t.size).whereType<int>().toList();
    if (knownSizes.isNotEmpty) {
      final total = knownSizes.fold<int>(0, (sum, size) => sum + size);
      final free = await _fileService.freeSpaceBytes(cacheDir.path);
      if (free != null && free < total) {
        throw NotEnoughSpaceException(total: total, free: free);
      }
    }

    final entries = <ShareSendFile>[];

    // Device copies first: no download, straight to the chooser.
    for (final target in files) {
      if (target.deviceRef case final deviceRef?) {
        entries.add(ShareSendFile(
          relativePath: deviceRef.relativePath,
          displayName: deviceRef.displayName,
          mimeType: target.mimeType ?? kUnknownMimeType,
        ));
      }
    }

    // Server files: download into a fresh session, then hand over.
    if (downloadFiles.isNotEmpty) {
      // The sheet shows ONE bar for the whole selection, so the per-file
      // counters _download reports are accumulated here: the bytes the
      // earlier files completed plus the current file's, against the
      // selection's total when every download file's size is known (the
      // sheet clamps a partial total).
      var completedBytes = 0;
      final serverSizes =
          downloadFiles.map((t) => t.size).whereType<int>().toList();
      final grandTotal = serverSizes.fold<int>(0, (sum, size) => sum + size);
      final allKnown = serverSizes.length == downloadFiles.length;
      void Function(int received, int total)? aggregated;
      if (onProgress != null) {
        aggregated = (received, total) => onProgress(
              completedBytes + received,
              allKnown ? grandTotal : completedBytes + total,
            );
      }
      final sessionDir = await Directory(
              '${cacheDir.path}${Platform.pathSeparator}send${Platform.pathSeparator}${_sessionTag()}')
          .create(recursive: true);
      // Two selected files can share a base name (photo.jpg in two
      // folders); every download gets a unique file name in the session,
      // so they never overwrite each other and both entries point at
      // distinct files. The chooser still sees the original name:
      // ShareSendFile.displayName is target.name.
      final usedNames = <String>{};
      try {
        for (final target in downloadFiles) {
          var fileBytes = 0;
          final path = await _download(
            target.serverPath!,
            target,
            sessionDir,
            fileName: _sessionFileName(target.name, usedNames),
            onProgress: (received, total) {
              fileBytes = received;
              aggregated?.call(received, total);
            },
            cancelToken: cancelToken,
          );
          completedBytes += fileBytes;
          entries.add(ShareSendFile(
            path: path,
            displayName: target.name,
            mimeType: target.mimeType ?? kUnknownMimeType,
          ));
        }
      } catch (_) {
        // FR-011: a cancel or failure leaves no file and hands nothing
        // over. The .part files - and whatever completed this session -
        // go with the session.
        await _deleteQuietly(sessionDir);
        rethrow;
      }
    }

    await _bridgeInstance.send(entries);
    return entries;
  }

  /// Sends [bytes] the app already holds - a chat image that exists in no
  /// Space - as a file named [name], through the same `send/` cache and
  /// cleanup as a download.
  Future<void> sendBytes(Uint8List bytes, String name, String mimeType) async {
    final cacheDir = await _fileService.getCacheDir();
    final sessionDir = await Directory(
            '${cacheDir.path}${Platform.pathSeparator}send${Platform.pathSeparator}${_sessionTag()}')
        .create(recursive: true);
    final file =
        File('${sessionDir.path}${Platform.pathSeparator}$name');
    try {
      await file.writeAsBytes(bytes, flush: true);
    } catch (_) {
      await _deleteQuietly(sessionDir);
      rethrow;
    }
    await _bridgeInstance.send([
      ShareSendFile(path: file.path, displayName: name, mimeType: mimeType),
    ]);
  }

  /// FR-013 / SC-007: deletes `send/` sessions older than 1 h, at app
  /// start (T040, initial_binding) and before each Send. A younger session
  /// is kept - its receiver may still be reading it. The cache dir is
  /// never scanned by MediaStore, so nothing shows up in the Gallery.
  ///
  /// A session's age is its newest member's mtime: a directory's own mtime
  /// only updates when entries are added or removed, so a session that is
  /// still downloading (files being written, no entry changes) would look
  /// old by its directory mtime alone. The newest member is exactly when
  /// the session last did anything.
  Future<void> cleanupOldSendSessions() async {
    try {
      final cacheDir = await _fileService.getCacheDir();
      final sendDir = Directory(
          '${cacheDir.path}${Platform.pathSeparator}send');
      if (!sendDir.existsSync()) {
        return;
      }
      final cutoff = DateTime.now().subtract(const Duration(hours: 1));
      for (final entity in sendDir.listSync()) {
        if (entity is! Directory) {
          continue;
        }
        if (_newestModified(entity).isBefore(cutoff)) {
          await _deleteQuietly(entity);
        }
      }
    } catch (_) {
      // Cleanup is best-effort; a failure must never block a Send.
    }
  }

  /// The session's newest member mtime, or its own mtime when it holds no
  /// members. A directory's own mtime only updates when entries are added
  /// or removed, so a session that is still downloading (files being
  /// written, no entry changes) would look old by its directory mtime
  /// alone; a member's mtime is exactly when the session last touched a
  /// file. An empty session reads as its own mtime (when it was created).
  static DateTime _newestModified(Directory session) {
    DateTime? newest;
    for (final member in session.listSync()) {
      final modified = member.statSync().modified;
      if (newest == null || modified.isAfter(newest)) {
        newest = modified;
      }
    }
    return newest ?? session.statSync().modified;
  }

  /// Downloads [serverPath] into [sessionDir] as `<fileName>.part` and
  /// renames it to `<fileName>` once complete. [fileName] is the session's
  /// unique name for the target (see [_sessionFileName]). Throws on any
  /// failure - the caller deletes the session.
  Future<String> _download(
    String serverPath,
    ShareTarget target,
    Directory sessionDir, {
    required String fileName,
    void Function(int received, int total)? onProgress,
    CancelToken? cancelToken,
  }) async {
    final url = _fileService.getFileUrl(serverPath);
    final response = await retryOnTokenFailure(
      () => _fileService.fetchFileStream(url, null, cancelToken: cancelToken),
      () => Get.find<LoginController>().refreshTokenIfNeeded(force: true),
    );
    final body = response.data;
    if (body == null) {
      throw StateError('Send fetch returned no body for $serverPath');
    }

    final headerLength =
        int.tryParse(response.headers.value(Headers.contentLengthHeader) ?? '');
    final total = headerLength ?? target.size;

    final partPath =
        '${sessionDir.path}${Platform.pathSeparator}$fileName.part';
    final partFile = File(partPath);
    final sink = partFile.openWrite();
    var received = 0;
    var cancelled = cancelToken?.isCancelled ?? false;
    try {
      await for (final chunk in body.stream) {
        if (cancelToken?.isCancelled ?? false) {
          cancelled = true;
          break;
        }
        sink.add(chunk);
        received += chunk.length;
        onProgress?.call(received, total ?? received);
      }
    } finally {
      await sink.close();
    }
    if (cancelled) {
      // A cancel mid-stream: the .part goes, nothing is handed over.
      await _deleteQuietly(partFile);
      throw DioException(
        requestOptions: response.requestOptions,
        type: DioExceptionType.cancel,
      );
    }
    // Rename only on completion (FR-011): the final name appears exactly
    // when the whole file is on disk.
    final finalPath =
        '${sessionDir.path}${Platform.pathSeparator}$fileName';
    await partFile.rename(finalPath);
    return finalPath;
  }

  /// A unique file name for [name] within one session: the first use keeps
  /// [name]; every later one gets " (2)", " (3)"… before the extension -
  /// the suffix share entries use (research.md R5). Separators in [rawName]
  /// become `_`. [used] accumulates the
  /// names already taken.
  static String _sessionFileName(String rawName, Set<String> used) {
    // A separator would escape or break the session dir; '.'/'..' are not files.
    var name = rawName.replaceAll(RegExp(r'[/\\]'), '_');
    if (name.isEmpty || name == '.' || name == '..') {
      name = 'file';
    }
    var candidate = name;
    var suffix = 1;
    while (!used.add(candidate)) {
      suffix++;
      final dot = name.lastIndexOf('.');
      candidate = dot > 0
          ? '${name.substring(0, dot)} ($suffix)${name.substring(dot)}'
          : '$name ($suffix)';
    }
    return candidate;
  }

  /// A session tag: UTC timestamp + secure randomness, so two concurrent
  /// sends never share a directory.
  static String _sessionTag() {
    final now = DateTime.now().toUtc();
    String two(int n) => n.toString().padLeft(2, '0');
    final stamp = '${now.year}${two(now.month)}${two(now.day)}'
        '-${two(now.hour)}${two(now.minute)}${two(now.second)}';
    return '$stamp-${Random.secure().nextInt(1 << 32)}';
  }

  Future<void> _deleteQuietly(FileSystemEntity entity) async {
    try {
      if (entity.existsSync()) {
        await entity.delete(recursive: true);
      }
    } catch (_) {
      // Best-effort cleanup.
    }
  }
}

/// The free-space shortfall (research.md R3): the download never started;
/// the sheet reports this instead of a progress dialog.
class NotEnoughSpaceException implements Exception {
  NotEnoughSpaceException({required this.total, required this.free});

  /// The bytes the selection needs.
  final int total;

  /// The bytes the cache volume has free.
  final int free;

  @override
  String toString() =>
      'Not enough free space: $total bytes needed, $free free';
}