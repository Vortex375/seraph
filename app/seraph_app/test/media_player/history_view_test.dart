import 'dart:io';

import 'package:audio_service/audio_service.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/media_player/audio_handler.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/history_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import '../music/fake_share_controller.dart';

MediaItem item(String path) =>
    MediaItem(id: 'u/$path', title: path, extras: {'path': path});

class _FakeFileService implements FileService {
  @override
  String getFileUrl(String path) => 'u/$path';
  @override
  String getAlbumArtUrl(String path) => 'art/$path';
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Stands in for [AudioPlayerController]: records `play()` calls, shows no
/// bottom bar (`open` stays false).
class _RecordingAudioPlayerController extends GetxController
    implements AudioPlayerController {
  int playCalls = 0;

  @override
  final open = RxBool(false);

  @override
  Future<void> play() async {
    playCalls++;
  }

  @override
  Future<void> enqueue(List<String> files, {required bool playNext}) async {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late Directory dir;
  late _RecordingAudioPlayerController player;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    dir = Directory.systemTemp.createTempSync('seraph_history_view_test');
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
      const MethodChannel('plugins.flutter.io/path_provider'),
      (call) async => dir.path,
    );
    Get.put<FileService>(_FakeFileService());
    Get.put<ShareController>(FakeShareController());
    player = _RecordingAudioPlayerController();
    Get.put<AudioPlayerController>(player);
  });

  tearDown(() {
    Get.reset();
    dir.deleteSync(recursive: true);
  });

  /// Seeds two archived entries over a current one, each stored with its own
  /// resume point:
  ///
  /// - `x` — 3 tracks, stopped at index 2 / 9 s
  /// - `w` — 1 track
  /// - current `y` — 2 tracks, stopped at index 1 / 3 s
  Future<MyAudioHandler> seededHistory() async {
    final h = MyAudioHandler();
    await h.clearHistory(); // get_storage is cached per process
    await h.updateQueue([item('x/x1.mp3'), item('x/x2.mp3'), item('x/x3.mp3')]);
    await h.skipToQueueItem(2);
    await h.seek(const Duration(seconds: 9));
    await h.updateQueue([item('w/w1.mp3')]);
    await h.updateQueue([item('y/y1.mp3'), item('y/y2.mp3')]);
    await h.skipToQueueItem(1);
    await h.seek(const Duration(seconds: 3));
    await h.loadHistory();
    return h;
  }

  /// Seeds outside the fake-async zone: get_storage's file IO only completes
  /// on the real event loop.
  Future<MyAudioHandler> seed(WidgetTester tester) async {
    final handler = await tester.runAsync(seededHistory);
    expect(handler, isNotNull);
    return handler!;
  }

  Future<void> pumpView(WidgetTester tester, MyAudioHandler handler) async {
    Get.put<MyAudioHandler>(handler);
    await tester.pumpWidget(GetMaterialApp(home: const HistoryView()));
    await tester.pumpAndSettle();
  }

  /// Lets a tap's save-to-disk chain (real file IO) run to completion.
  Future<void> settleSaved(WidgetTester tester) async {
    await tester.pumpAndSettle();
    await tester
        .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
    await tester.pumpAndSettle();
  }

  /// Expands the row whose label contains [labelFragment].
  Future<void> expand(WidgetTester tester, String labelFragment) async {
    await tester.tap(find.textContaining(labelFragment));
    await tester.pumpAndSettle();
  }

  testWidgets(
      'tapping a track of an archived entry plays it from 0:00 and promotes it',
      (tester) async {
    final handler = await seed(tester);

    await pumpView(tester, handler);
    await expand(tester, '3 tracks'); // the archived x entry

    await tester.tap(find.text('x2.mp3')); // track index 1
    await settleSaved(tester);

    // The promoted entry is current, reset to the tapped track at position 0.
    final current = handler.history.value.current!;
    expect(current.paths, ['x/x1.mp3', 'x/x2.mp3', 'x/x3.mp3']);
    expect(current.index, 1);
    expect(current.positionMs, 0);
    // Promoted like Play does: the archive holds the displaced entries once,
    // with no duplicate of x.
    expect(handler.history.value.archive.map((e) => e.paths), [
      ['y/y1.mp3', 'y/y2.mp3'],
      ['w/w1.mp3'],
    ]);
    // The whole playlist became the queue, in its stored order.
    expect(handler.queue.value.map((e) => e.extras!['path']),
        ['x/x1.mp3', 'x/x2.mp3', 'x/x3.mp3']);
  });

  testWidgets(
      'tapping a track of the current entry re-arms it without a new entry',
      (tester) async {
    final handler = await seed(tester);

    await pumpView(tester, handler);
    await expand(tester, '2 tracks'); // the current y entry

    await tester.tap(find.text('y1.mp3')); // track index 0
    await settleSaved(tester);

    final state = handler.history.value;
    expect(state.current!.paths, ['y/y1.mp3', 'y/y2.mp3']);
    expect(state.current!.index, 0);
    expect(state.current!.positionMs, 0);
    // No new entry was created and nothing moved: same archive, still 2+1
    // entries in total.
    expect(state.archive.map((e) => e.paths), [
      ['w/w1.mp3'],
      ['x/x1.mp3', 'x/x2.mp3', 'x/x3.mp3'],
    ]);
    expect(handler.queue.value.map((e) => e.extras!['path']),
        ['y/y1.mp3', 'y/y2.mp3']);
  });

  testWidgets('Play still restores the stored track and position',
      (tester) async {
    final handler = await seed(tester);

    await pumpView(tester, handler);
    await expand(tester, '3 tracks'); // the archived x entry

    await tester.tap(find.widgetWithText(TextButton, 'Play'));
    await settleSaved(tester);

    final current = handler.history.value.current!;
    expect(current.paths, ['x/x1.mp3', 'x/x2.mp3', 'x/x3.mp3']);
    // The stored resume point survives Play untouched.
    expect(current.index, 2);
    expect(current.positionMs, 9000);
    expect(handler.queue.value.map((e) => e.extras!['path']),
        ['x/x1.mp3', 'x/x2.mp3', 'x/x3.mp3']);
    expect(handler.mediaItem.value?.extras!['path'], 'x/x3.mp3');
  });

  testWidgets('a track tap calls play()', (tester) async {
    final handler = await seed(tester);

    await pumpView(tester, handler);
    await expand(tester, '2 tracks'); // the current y entry

    expect(player.playCalls, 0);
    await tester.tap(find.text('y2.mp3'));
    await settleSaved(tester);

    expect(player.playCalls, 1);
  });
}
