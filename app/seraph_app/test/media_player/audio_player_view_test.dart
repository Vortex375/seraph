import 'package:audio_service/audio_service.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:webdav_client/webdav_client.dart' show File;

import '../gallery/gallery_test_support.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakePlayer player;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    player = _FakePlayer();
    Get.put<AudioPlayerController>(player);
  });

  tearDown(Get.reset);

  Future<void> pumpPlayer(WidgetTester tester) async {
    // the player's column needs more height than the default 800x600 surface
    tester.view.physicalSize = const Size(800, 1200);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(const GetMaterialApp(home: AudioPlayerView()));
    await tester.pump();
  }

  IconButton button(WidgetTester tester, String tooltip) =>
      tester.widget<IconButton>(
        find.ancestor(
          of: find.byTooltip(tooltip),
          matching: find.byType(IconButton),
        ).first,
      );

  testWidgets('the repeat button follows the mode and asks to cycle it', (
    tester,
  ) async {
    await pumpPlayer(tester);

    expect(find.byTooltip('No repeat'), findsOneWidget);
    expect(button(tester, 'No repeat').isSelected, isFalse);
    await tester.tap(find.byTooltip('No repeat'));
    expect(player.cycles, 1);

    player.repeatMode(AudioServiceRepeatMode.all);
    await tester.pump();
    expect(button(tester, 'Repeat queue').isSelected, isTrue);

    player.repeatMode(AudioServiceRepeatMode.one);
    await tester.pump();
    expect(button(tester, 'Repeat track').isSelected, isTrue);
    expect(find.byIcon(Icons.repeat_one), findsOneWidget);
  });

  testWidgets('the shuffle button shows its state and toggles', (tester) async {
    await pumpPlayer(tester);

    expect(button(tester, 'Shuffle off').isSelected, isFalse);
    await tester.tap(find.byTooltip('Shuffle off'));
    expect(player.toggles, 1);

    player.shuffle(true);
    await tester.pump();
    expect(button(tester, 'Shuffle on').isSelected, isTrue);
  });

  testWidgets('previous and next are disabled at the queue ends unless '
      'repeat or shuffle is on', (tester) async {
    player.playlist(['a', 'b']);
    player.currentIndex(0);
    await pumpPlayer(tester);

    IconButton prev() => tester.widget<IconButton>(
        find.widgetWithIcon(IconButton, Icons.skip_previous));
    IconButton next() =>
        tester.widget<IconButton>(find.widgetWithIcon(IconButton, Icons.skip_next));

    expect(prev().onPressed, isNull, reason: 'first track, nothing to wrap to');
    expect(next().onPressed, isNotNull);

    player.currentIndex(1);
    await tester.pump();
    expect(next().onPressed, isNull, reason: 'last track, nothing to wrap to');

    player.repeatMode(AudioServiceRepeatMode.all);
    await tester.pump();
    expect(next().onPressed, isNotNull);

    player.repeatMode(AudioServiceRepeatMode.none);
    player.shuffle(true);
    player.currentIndex(0);
    await tester.pump();
    expect(prev().onPressed, isNotNull);
  });

  group('the Share button resolves the track size (R2-F2)', () {
    late _FakeFileService fileService;

    setUp(() {
      recordOpenedSheets = true;
      openedSheets.clear();
      fileService = _FakeFileService()
        ..statResult = File(name: 'track.mp3', size: 4242);
      Get.put<FileService>(fileService);
      Get.put<ShareController>(FakeShareController());
    });

    tearDown(() {
      recordOpenedSheets = false;
      openedSheets.clear();
    });

    MediaItem track() => MediaItem(
          id: 'space/track.mp3',
          title: 'Track',
          extras: {'path': 'space/track.mp3'},
        );

    testWidgets('the sheet opens with the size from the WebDAV stat',
        (tester) async {
      player.currentMediaItem.value = track();
      await pumpPlayer(tester);

      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      expect(fileService.statCalls, ['space/track.mp3']);
      final target = openedSheets.single.single;
      expect(target.serverPath, 'space/track.mp3');
      expect(target.size, 4242);
    });

    testWidgets('a failed stat leaves the size null - the documented '
        '0-byte relay fallback', (tester) async {
      player.currentMediaItem.value = track();
      fileService.statError = Exception('offline');
      await pumpPlayer(tester);

      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      // The sheet still opens; ShareTarget.size stays null and
      // share_sheet.dart falls back to `target.size ?? 0` for the relay.
      expect(openedSheets.single.single.size, isNull);
    });
  });
}

/// A [FileService] whose [stat] is the test's: records the paths it was
/// asked about and answers [statResult], or throws [statError].
class _FakeFileService extends FileService {
  _FakeFileService()
      : super(
            FakeSettingsController('https://seraph.test'),
            FakeLoginController(),
            FakeShareController());

  File? statResult;
  Object? statError;
  final statCalls = <String>[];

  @override
  Future<File?> stat(String path) async {
    statCalls.add(path);
    if (statError != null) {
      throw statError!;
    }
    return statResult;
  }
}

/// Stands in for [AudioPlayerController]: state is set directly, the commands
/// are counted.
class _FakePlayer extends GetxController implements AudioPlayerController {
  @override
  final playlist = RxList<String>([]);
  @override
  final currentIndex = RxInt(-1);
  @override
  final currentMediaItem = Rx<MediaItem?>(null);
  @override
  final position = Rx<Duration>(Duration.zero);
  @override
  final bufferedPosition = Rx<Duration>(Duration.zero);
  @override
  final playing = RxBool(false);
  @override
  final buffering = RxBool(false);
  @override
  final repeatMode = Rx<AudioServiceRepeatMode>(AudioServiceRepeatMode.none);
  @override
  final shuffle = RxBool(false);

  int cycles = 0;
  int toggles = 0;

  @override
  Future<void> cycleRepeat() async => cycles++;

  @override
  Future<void> toggleShuffle() async => toggles++;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
