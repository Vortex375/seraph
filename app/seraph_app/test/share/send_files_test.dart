import 'dart:async';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/services.dart' show MethodChannel;
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/send_files.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

import '../gallery/gallery_test_support.dart';

/// A server-backed target: `serverPath` is `<spaceProviderId>/<path>`.
ShareTarget serverTarget(String name, {int? size = 1024}) => ShareTarget(
      name: name,
      serverPath: 'space/$name',
      isDir: false,
      mimeType: 'image/jpeg',
      size: size,
    );

/// A Device only Gallery Item: no `serverPath`, but a device copy.
ShareTarget deviceTarget(String name) => ShareTarget(
      name: name,
      deviceRef: (relativePath: 'photos/$name', displayName: name),
      mimeType: 'image/jpeg',
      size: 2048,
    );

/// A [FileService] whose download seams are the test's: every
/// [fetchFileStream] call records its URL and [cancelToken], then answers
/// from [answer] (a `Response<ResponseBody>`, a future, or an exception to
/// throw). [freeSpaceBytes] and the cache dir are the test's too.
class _StubFileService extends FileService {
  _StubFileService()
      : super(
          FakeSettingsController('https://seraph.test'),
          FakeLoginController(),
          FakeShareController(),
        );

  /// What every [fetchFileStream] answers: a future, a factory answering a
  /// fresh `Response<ResponseBody>` per call (a `ResponseBody` stream is
  /// single-subscription, so a reused Response cannot serve two fetches) -
  /// with or without the requested URL, for per-file answers - or an
  /// exception to throw. The tests here fetch one file, so one answer
  /// suffices.
  Object? answer;

  final requestedUrls = <String>[];

  /// The cancel token every [fetchFileStream] carried, in call order -
  /// the cancel test asserts the download really ran with one.
  final cancelTokens = <CancelToken>[];

  int freeSpace = 1 << 40;
  String cacheDirPath = '';

  @override
  Future<Response<ResponseBody>> fetchFileStream(String url, String? range,
      {CancelToken? cancelToken}) async {
    requestedUrls.add(url);
    if (cancelToken != null) {
      cancelTokens.add(cancelToken);
    }
    final answer = this.answer;
    if (answer is Exception) {
      throw answer;
    }
    if (answer is Future<Response<ResponseBody>>) {
      return await answer;
    }
    if (answer is Response<ResponseBody> Function(String)) {
      return answer(url);
    }
    if (answer is Response<ResponseBody> Function()) {
      return answer();
    }
    return answer as Response<ResponseBody>;
  }

  @override
  Future<int?> freeSpaceBytes(String path) async => freeSpace;

  @override
  Future<Directory> getCacheDir() async => Directory(cacheDirPath);
}

/// Records what [send] was asked to hand over, without a platform.
class _RecordingBridge extends AndroidShareBridge {
  _RecordingBridge()
      : super(
            refreshTokenIfNeeded: ({bool force = false}) async {},
            getRequestHeaders: () async => const {},
            channel: const MethodChannel('seraph/share-test'));

  final sent = <List<ShareSendFile>>[];
  final texts = <String>[];

  @override
  Future<void> send(List<ShareSendFile> files) async => sent.add(files);

  @override
  Future<void> sendText(String text) async => texts.add(text);
}

Response<ResponseBody> okResponse(Uint8List bytes) => Response<ResponseBody>(
      requestOptions: RequestOptions(path: ''),
      data: ResponseBody.fromBytes(bytes, 200),
      statusCode: 200,
    );

/// A 500 as a [DioException] with a response - what a server error looks
/// like to the downloader.
DioException serverError() => DioException(
      requestOptions: RequestOptions(path: ''),
      response:
          Response(requestOptions: RequestOptions(path: ''), statusCode: 500),
    );

late Directory cacheDir;
late _StubFileService _stub;
late _RecordingBridge _bridge;
late SendFiles sendFiles;

const String fileUrl = 'https://seraph.test/dav/p/space/a.jpg';

SendFiles buildSendFiles() =>
    sendFiles = SendFiles(fetcher: _stub, bridge: _bridge);

/// Every `.part` file under [dir], recursively - what a cancel or failure
/// must leave behind not even one.
List<String> partFiles(String dir) => Directory(dir).existsSync()
    ? Directory(dir)
        .listSync(recursive: true)
        .whereType<File>()
        .map((f) => f.path)
        .where((p) => p.endsWith('.part'))
        .toList()
    : const [];

/// The single entry [send] handed to the bridge, or null when nothing was.
ShareSendFile? singleSent() =>
    _bridge.sent.isEmpty ? null : _bridge.sent.single.single;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() async {
    cacheDir = await Directory.systemTemp.createTemp('seraph_send_test');
    _stub = _StubFileService()..cacheDirPath = cacheDir.path;
    _bridge = _RecordingBridge();
    buildSendFiles();
  });

  tearDown(() async {
    if (cacheDir.existsSync()) {
      await cacheDir.delete(recursive: true);
    }
  });

  test('sendBytes hands over a named file without downloading', () async {
    await sendFiles.sendBytes(
        Uint8List.fromList([7, 8]), 'generated-a.png', 'image/png');

    final entry = singleSent()!;
    expect(File(entry.path!).readAsBytesSync(), [7, 8]);
    expect(entry.path, startsWith('${cacheDir.path}/send/'));
    expect(entry.path, endsWith('/generated-a.png'));
    expect((entry.displayName, entry.mimeType),
        ('generated-a.png', 'image/png'));
    expect(_stub.requestedUrls, isEmpty);
  });

  group('download to cache (FR-011, SC-007)', () {
    test('writes <name>.part and renames it only on completion', () async {
      _stub.answer = okResponse(Uint8List.fromList([1, 2, 3, 4]));

      final sent = await sendFiles.send([serverTarget('a.jpg', size: 4)]);

      expect(sent, hasLength(1));
      final entry = sent!.single;
      expect(entry.path, isNotNull);
      expect(entry.path!.endsWith('.part'), isFalse);
      expect(File(entry.path!).existsSync(), isTrue);
      expect(File(entry.path!).readAsBytesSync(), [1, 2, 3, 4]);
      // FR-009's original name and type on the hand-over entry.
      expect(entry.displayName, 'a.jpg');
      expect(entry.mimeType, 'image/jpeg');
      // No .part survivor.
      expect(partFiles(cacheDir.path), isEmpty);
    });

    test('a failure leaves no file and hands nothing over', () async {
      _stub.answer = serverError();

      expect(
        () => sendFiles.send([serverTarget('a.jpg', size: 4)]),
        throwsA(isA<DioException>()),
      );
      expect(_bridge.sent, isEmpty);
      expect(partFiles(cacheDir.path), isEmpty);
    });

    test('a cancel leaves no file and hands nothing over', () async {
      // The fetch is in flight when the test cancels; it then fails the
      // way a real Dio stream does on a CancelToken cancel.
      final cancelToken = CancelToken();
      final completer = Completer<Response<ResponseBody>>();
      _stub.answer = completer.future;
      final future = sendFiles.send(
        [serverTarget('a.jpg', size: 4)],
        cancelToken: cancelToken,
      );
      // Give the download a chance to reach its fetch, then cancel the
      // token the downloader handed it.
      while (_stub.cancelTokens.isEmpty) {
        await Future<void>.delayed(Duration.zero);
      }
      _stub.cancelTokens.single.cancel('cancelled');
      completer.completeError(
        DioException(
          requestOptions: RequestOptions(path: ''),
          type: DioExceptionType.cancel,
        ),
      );

      await expectLater(future, throwsA(isA<DioException>()));
      expect(_bridge.sent, isEmpty);
      expect(partFiles(cacheDir.path), isEmpty);
    });
  });

  group('free space (research.md R3)', () {
    test('a shortfall refuses before downloading', () async {
      _stub.freeSpace = 10; // the target claims 1024 bytes

      expect(
        () => sendFiles.send([serverTarget('a.jpg', size: 1024)]),
        throwsA(isA<NotEnoughSpaceException>()),
      );
      expect(_stub.requestedUrls, isEmpty);
      expect(_bridge.sent, isEmpty);
    });

    test('an unknown size does not refuse', () async {
      _stub.freeSpace = 10;
      _stub.answer = okResponse(Uint8List.fromList([1]));

      final sent = await sendFiles.send([
        ShareTarget(
          name: 'a.jpg',
          serverPath: 'space/a.jpg',
          mimeType: 'image/jpeg',
        ),
      ]);

      expect(sent, hasLength(1));
      expect(_stub.requestedUrls, [fileUrl]);
    });
  });

  group('device copies (T039)', () {
    test('skip the download and are handed over by relativePath', () async {
      final sent = await sendFiles.send([deviceTarget('b.jpg')]);

      expect(sent, hasLength(1));
      final entry = sent!.single;
      expect(entry.path, isNull);
      expect(entry.relativePath, 'photos/b.jpg');
      expect(entry.displayName, 'b.jpg');
      expect(_stub.requestedUrls, isEmpty);
    });

    test('a target with a device copy is never downloaded (R4)', () async {
      // Both locators: the device copy wins, the serverPath is not fetched.
      final target = ShareTarget(
        name: 'c.jpg',
        serverPath: 'space/c.jpg',
        deviceRef: (relativePath: 'photos/c.jpg', displayName: 'c.jpg'),
        mimeType: 'image/jpeg',
        size: 1024,
      );
      _stub.answer = okResponse(Uint8List.fromList([1]));

      final sent = await sendFiles.send([target]);

      expect(sent, hasLength(1));
      expect(sent!.single.relativePath, 'photos/c.jpg');
      expect(sent.single.path, isNull);
      expect(_stub.requestedUrls, isEmpty);
    });
  });

  group('filename collisions', () {
    test('two files with the same base name do not overwrite each other',
        () async {
      // A fresh Response per fetch, answered per URL: spaceA gets [1],
      // spaceB gets [2].
      _stub.answer = (String url) => okResponse(
          url.contains('spaceA')
              ? Uint8List.fromList([1])
              : Uint8List.fromList([2]));

      final sent = await sendFiles.send([
        ShareTarget(
          name: 'photo.jpg',
          serverPath: 'spaceA/photo.jpg',
          mimeType: 'image/jpeg',
          size: 1,
        ),
        ShareTarget(
          name: 'photo.jpg',
          serverPath: 'spaceB/photo.jpg',
          mimeType: 'image/jpeg',
          size: 1,
        ),
      ]);

      expect(sent, hasLength(2));
      expect(sent![0].path, isNotNull);
      expect(sent[1].path, isNotNull);
      // Distinct files on disk, each with its own content - the second
      // download did not overwrite the first.
      expect(sent[0].path, isNot(sent[1].path));
      expect(File(sent[0].path!).readAsBytesSync(), [1]);
      expect(File(sent[1].path!).readAsBytesSync(), [2]);
      // The duplicate's file name carries the " (2)" suffix; the chooser
      // still sees the original name on both entries.
      expect(sent[1].path!.endsWith(' (2).jpg'), isTrue);
      expect(sent[0].displayName, 'photo.jpg');
      expect(sent[1].displayName, 'photo.jpg');
      expect(partFiles(cacheDir.path), isEmpty);
    });
  });

  group('file names that could escape the session', () {
    test('a name with separators stays one file inside the session', () async {
      _stub.answer = (String url) => okResponse(Uint8List.fromList([1]));

      final sent = await sendFiles.send([
        ShareTarget(
            name: 'AC/DC..\\x.mp3',
            serverPath: 'space/acdc.mp3',
            mimeType: 'audio/mpeg',
            size: 1),
        ShareTarget(
            name: '..', serverPath: 'space/dots', mimeType: 'audio/mpeg', size: 1),
      ]);

      final sendDir = '${cacheDir.path}${Platform.pathSeparator}send';
      for (final entry in sent!) {
        expect(File(entry.path!).existsSync(), isTrue);
        expect(File(entry.path!).parent.parent.path, sendDir);
      }
      expect(sent[0].path!.endsWith('AC_DC.._x.mp3'), isTrue);
    });
  });

  group('getFileUrl', () {
    test('encodes # ? % and spaces in each path segment', () {
      expect(_stub.getFileUrl('space/a #1/what? 100%.txt'),
          'https://seraph.test/dav/p/space/a%20%231/what%3F%20100%25.txt');
    });
  });

  group('cleanupOldSendSessions (FR-013, SC-007)', () {
    test('deletes sessions older than 1 h and keeps younger ones', () async {
      final sendDir = Directory('${cacheDir.path}${Platform.pathSeparator}send')
        ..createSync(recursive: true);
      final old = Directory('${sendDir.path}${Platform.pathSeparator}old')
        ..createSync();
      final oldPart = File('${old.path}${Platform.pathSeparator}a.jpg.part')
        ..writeAsBytesSync([1]);
      final fresh = Directory('${sendDir.path}${Platform.pathSeparator}fresh')
        ..createSync();
      File('${fresh.path}${Platform.pathSeparator}b.jpg.part')
          .writeAsBytesSync([2]);
      // Backdate the old session: its newest member (the .part) is 2 h
      // old, so the session's last file activity reads older than the 1 h
      // window; the fresh session's member is now.
      oldPart.setLastModifiedSync(
          DateTime.now().subtract(const Duration(hours: 2)));

      await sendFiles.cleanupOldSendSessions();

      // The old session is gone; the fresh one stays.
      expect(old.existsSync(), isFalse);
      expect(fresh.existsSync(), isTrue);
    });

    test('a missing or empty send dir is left alone', () async {
      // No send/ dir at all: must not throw.
      await sendFiles.cleanupOldSendSessions();

      Directory('${cacheDir.path}${Platform.pathSeparator}send')
          .createSync(recursive: true);
      await sendFiles.cleanupOldSendSessions();
      expect(
          Directory('${cacheDir.path}${Platform.pathSeparator}send')
              .existsSync(),
          isTrue);
    });
  });

  group('progress reporting (FR-011, US4-AS2)', () {
    test('the progress callback receives byte counts', () async {
      const total = 2048;
      _stub.answer =
          okResponse(Uint8List.fromList(List.filled(total, 7)));

      final events = <({int received, int total})>[];
      final sent = await sendFiles.send(
        [serverTarget('a.jpg', size: total)],
        onProgress: (received, total) =>
            events.add((received: received, total: total)),
      );

      expect(sent, hasLength(1));
      expect(events, isNotEmpty);
      expect(events.last.received, events.last.total);
      expect(events.last.total, total);
      for (var i = 1; i < events.length; i++) {
        expect(events[i].received, greaterThanOrEqualTo(events[i - 1].received));
      }
    });

    test('progress is accumulated across the selection', () async {
      // A fresh Response per fetch (its stream is single-subscription),
      // answering the same 1024 bytes each time, so both files' sizes
      // match what lands on disk.
      _stub.answer = () => okResponse(Uint8List.fromList(List.filled(1024, 3)));

      final events = <({int received, int total})>[];
      await sendFiles.send(
        [serverTarget('a.jpg', size: 1024), serverTarget('b.jpg', size: 1024)],
        onProgress: (received, total) =>
            events.add((received: received, total: total)),
      );

      // One bar for the whole selection: the counters grow monotonically
      // and end at the selection's total, not reset per file.
      expect(events, isNotEmpty);
      for (var i = 1; i < events.length; i++) {
        expect(events[i].received, greaterThanOrEqualTo(events[i - 1].received));
      }
      expect(events.last.received, events.last.total);
      expect(events.last.total, 2048);
    });
  });
}