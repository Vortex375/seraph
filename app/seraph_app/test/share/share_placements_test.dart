// T018 (US2): every single-item placement shows a Share button that opens
// the Share Sheet with the expected targets - the file viewer app bar, a
// Track menu (TrackMenuButton) and the now-playing view. T043 adds the
// file browser's selection bar as a multi-selection placement. The targets
// are read back through the `openedSheets` test seam of `showShareSheet`;
// the sheet itself renders its tiles for real, so a placement whose targets
// resolve to nothing would show an empty sheet instead.
//
// Uses the fakes of `test/music/` (FakeAudioPlayer) and
// `test/gallery/gallery_test_support.dart` (settings/login/share).

import 'package:audio_service/audio_service.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/file_browser/selection_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_view.dart';
import 'package:seraph_app/src/media_player/video_player_controller.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:webdav_client/webdav_client.dart';

import '../gallery/gallery_test_support.dart';
import '../music/fake_audio_player.dart';

/// A [FileService] whose WebDAV answers are dictated per test; only what
/// the pumped views ask for is implemented.
class _StubFileService extends FileService {
  _StubFileService(super.settings, super.login, super.share);

  File? statFile;
  final statPaths = <String>[];

  @override
  Future<File?> stat(String path) async {
    statPaths.add(path);
    return statFile;
  }
}

/// [FakeShareController] with the two answers the file placements ask for:
/// `isShared`/`getShareFor` over its (empty by default) `sharedPaths`.
class _TestShareController extends FakeShareController {
  @override
  bool isShared(String path) => sharedPaths.containsKey(_key(path));

  @override
  String? getShareFor(String path) => sharedPaths[_key(path)];

  static String _key(String path) =>
      path.startsWith('/') ? path : '/$path';
}

/// The Share tile labels of the sheet, for "the sheet opened with real
/// tiles" checks (Android default platform, not share mode).
void expectSheetTiles(WidgetTester tester) {
  expect(find.text('Send file'), findsOneWidget);
  expect(find.text('Create share link'), findsOneWidget);
  expect(find.text('Open with…'), findsOneWidget);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _StubFileService fileService;
  late _TestShareController shareController;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    recordOpenedSheets = true;
    openedSheets.clear();
    Get.put<SettingsController>(FakeSettingsController());
    Get.put<LoginController>(FakeLoginController());
    shareController = _TestShareController();
    Get.put<ShareController>(shareController);
    Get.put<AudioPlayerController>(_NowPlayingFakePlayer());
    Get.put(FileBrowserController());
    Get.put(VideoPlayerController());
    fileService = _StubFileService(Get.find(), Get.find(), Get.find());
    Get.put<FileService>(fileService);
  });

  tearDown(Get.reset);

  group('file viewer app bar', () {
    Future<void> pumpViewer(WidgetTester tester) async {
      await tester.pumpWidget(GetMaterialApp(
        initialRoute:
            '${FileViewerView.routeName}?path=${Uri.encodeQueryComponent('space-a/docs/report.pdf')}',
        getPages: [
          GetPage(
            name: FileViewerView.routeName,
            binding: BindingsBuilder(() {
              Get.put(FileViewerController());
            }),
            page: () => const FileViewerView(),
          ),
        ],
      ));
      await tester.pumpAndSettle();
    }

    testWidgets('the app bar has the Share button, not Open with (FR-004)',
        (tester) async {
      fileService.statFile = File(
        path: 'space-a/docs/report.pdf',
        name: 'report.pdf',
        mimeType: 'application/pdf',
        size: 1234,
      );

      await pumpViewer(tester);

      // FR-004: the standalone open_in_new button is gone; the Share
      // button took its place.
      expect(find.byIcon(Icons.open_in_new), findsNothing);
      expect(find.byTooltip('Share'), findsOneWidget);
    });

    testWidgets('Share opens the sheet for the open file', (tester) async {
      fileService.statFile = File(
        path: 'space-a/docs/report.pdf',
        name: 'report.pdf',
        mimeType: 'application/pdf',
        size: 1234,
      );

      await pumpViewer(tester);
      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      expectSheetTiles(tester);
      final target = openedSheets.single.single;
      expect(target.name, 'report.pdf');
      expect(target.serverPath, 'space-a/docs/report.pdf');
      expect(target.isDir, isFalse);
      expect(target.mimeType, 'application/pdf');
      expect(target.size, 1234);
    });

    testWidgets('Share passes the share mode on to the sheet (FR-024)',
        (tester) async {
      fileService.statFile = File(
        path: 'space-a/docs/report.pdf',
        name: 'report.pdf',
        mimeType: 'application/pdf',
      );
      shareController.shareMode.value = true;

      await pumpViewer(tester);
      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      // In share mode the sheet offers Open with only - no Send, no
      // Share link.
      expect(find.text('Open with…'), findsOneWidget);
      expect(find.text('Create share link'), findsNothing);
      expect(find.text('Send file'), findsNothing);
    });
  });

  group('file browser selection bar (T043)', () {
    final report = File(
      path: 'space-a/docs/report.pdf',
      name: 'report.pdf',
      mimeType: 'application/pdf',
      size: 1234,
    );
    final notes = File(
      path: 'space-a/docs/notes.txt',
      name: 'notes.txt',
      mimeType: 'text/plain',
      size: 200,
    );
    final docs = File(
      path: 'space-a/docs/Docs',
      name: 'Docs',
      isDir: true,
    );

    /// Pumps the file browser with [files] loaded and every one of them
    /// (or just [selected]) picked, so the selection AppBar is up.
    Future<void> pumpBrowser(WidgetTester tester, List<File> files,
        {List<String>? selected}) async {
      Get.put(SelectionController());
      Get.find<FileBrowserController>().files.value = files;
      final selection = Get.find<SelectionController>();
      for (final path in selected ?? files.map((f) => f.path!).toList()) {
        selection.add(path);
      }
      await tester.pumpWidget(const GetMaterialApp(home: FileBrowserView()));
      await tester.pumpAndSettle();
    }

    testWidgets('the selection AppBar offers Share beside the queue '
        'actions', (tester) async {
      await pumpBrowser(tester, [report, notes]);

      expect(find.text('2 Selected'), findsOneWidget);
      expect(find.byTooltip('Play next'), findsOneWidget);
      expect(find.byTooltip('Add to queue'), findsOneWidget);
      expect(find.byTooltip('Share'), findsOneWidget);
    });

    testWidgets('Share opens the sheet for every selected item, folders '
        'included (FR-016, US5-AS1)', (tester) async {
      await pumpBrowser(tester, [report, docs]);
      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      final targets = openedSheets.single;
      expect(targets.map((t) => t.name), ['report.pdf', 'Docs']);
      expect(targets.map((t) => t.serverPath),
          ['space-a/docs/report.pdf', 'space-a/docs/Docs']);
      expect(targets.first.isDir, isFalse);
      expect(targets.last.isDir, isTrue);

      // Two items: Send (counting the one file) + Share link, no Open with.
      expect(find.text('Send file'), findsOneWidget);
      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('Open with…'), findsNothing);
    });

    testWidgets('a single selection keeps FR-015: an existing share shows '
        'instead of creating another', (tester) async {
      shareController.sharedPaths['/space-a/docs/report.pdf'] = 'share9';
      await pumpBrowser(tester, [report]);

      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      expect(openedSheets.single, hasLength(1));
      expect(find.text('Show share link'), findsOneWidget);
    });
  });

  group('share mode', () {
    testWidgets('the selection bar offers no Share for a folder',
        (tester) async {
      shareController.shareMode.value = true;
      Get.put(SelectionController());
      final docs = File(path: 'space-a/docs/Docs', name: 'Docs', isDir: true);
      Get.find<FileBrowserController>().files.value = [docs];
      Get.find<SelectionController>().add(docs.path!);
      await tester.pumpWidget(const GetMaterialApp(home: FileBrowserView()));
      await tester.pumpAndSettle();

      expect(find.text('1 Selected'), findsOneWidget);
      expect(find.byTooltip('Share'), findsNothing);
    });
  });

  group('TrackMenuButton', () {
    Future<void> pumpMenu(WidgetTester tester, TrackChild track) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: TrackMenuButton(
            track: track,
            client: _RecordingClient(),
            showPlayNext: false,
            showGoToAlbum: false,
            showGoToFolder: false,
          ),
        ),
      ));
      await tester.tap(find.byTooltip('More actions'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Share'));
      await tester.pumpAndSettle();
    }

    testWidgets('the menu offers Share', (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: TrackMenuButton(
            track: const TrackChild(id: 't1', title: 'Song'),
            client: _RecordingClient(),
            showPlayNext: false,
            showGoToAlbum: false,
            showGoToFolder: false,
          ),
        ),
      ));
      await tester.tap(find.byTooltip('More actions'));
      await tester.pumpAndSettle();

      expect(find.text('Share'), findsOneWidget);
    });

    testWidgets('Share opens the sheet for the Track\'s file',
        (tester) async {
      await pumpMenu(
        tester,
        const TrackChild(
          id: 't1',
          title: 'Song',
          path: 'space-a/music/song.mp3',
          contentType: 'audio/mpeg',
          size: 4567,
        ),
      );

      expectSheetTiles(tester);
      final target = openedSheets.single.single;
      // Named by the file (extension included), not the title.
      expect(target.name, 'song.mp3');
      expect(target.serverPath, 'space-a/music/song.mp3');
      expect(target.isDir, isFalse);
      expect(target.mimeType, 'audio/mpeg');
      expect(target.size, 4567);
    });
  });

  group('TrackMenuButton names and labels', () {
    test('a title with a slash does not name the file', () {
      final target = shareTargetForTrack(const TrackChild(
          id: 't1', title: 'AC/DC', path: 'space-a/music/acdc.mp3'));
      expect(target.name, 'acdc.mp3');
    });

    test('without a path the title is the fallback', () {
      final target =
          shareTargetForTrack(const TrackChild(id: 't1', title: 'Song'));
      expect(target.name, 'Song');
      expect(target.serverPath, isNull);
    });

    testWidgets('an already shared Track reads "Show share link"',
        (tester) async {
      shareController.sharedPaths['/space-a/music/song.mp3'] = 'share7';
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: TrackMenuButton(
            track: const TrackChild(
                id: 't1', title: 'Song', path: 'space-a/music/song.mp3'),
            client: _RecordingClient(),
            showPlayNext: false,
            showGoToAlbum: false,
            showGoToFolder: false,
          ),
        ),
      ));
      await tester.tap(find.byTooltip('More actions'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Share'));
      await tester.pumpAndSettle();

      expect(find.text('Show share link'), findsOneWidget);
    });
  });

  group('now playing', () {
    Future<void> pumpPlayer(WidgetTester tester) async {
      // the player's column needs more height than the default surface
      tester.view.physicalSize = const Size(800, 1200);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final player = Get.find<AudioPlayerController>();
      player.currentMediaItem.value = const MediaItem(
        id: 'https://seraph.test/dav/p/space-a/music/song.mp3',
        title: 'song.mp3',
        extras: {'path': 'space-a/music/song.mp3'},
      );
      await tester.pumpWidget(const GetMaterialApp(home: AudioPlayerView()));
      await tester.pumpAndSettle();
    }

    testWidgets('the app bar has a Share action', (tester) async {
      await pumpPlayer(tester);

      expect(find.byTooltip('Share'), findsOneWidget);
    });

    testWidgets('Share opens the sheet for the current Track',
        (tester) async {
      await pumpPlayer(tester);
      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      expectSheetTiles(tester);
      final target = openedSheets.single.single;
      expect(target.name, 'song.mp3');
      expect(target.serverPath, 'space-a/music/song.mp3');
      expect(target.isDir, isFalse);
      // The MIME is guessed from the suffix - a MediaItem carries none.
      expect(target.mimeType, 'audio/mpeg');
    });

    testWidgets('Share offers no Share link in share mode (FR-024, '
        'US2-AS4)', (tester) async {
      // A recipient who reached the now-playing screen through a shared
      // file (FileViewerView's MediaBottomBar -> AudioPlayerView) must
      // not be offered Share link: only Open with.
      shareController.shareMode.value = true;
      await pumpPlayer(tester);
      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      expect(find.text('Open with…'), findsOneWidget);
      expect(find.text('Create share link'), findsNothing);
      expect(find.text('Send file'), findsNothing);
    });

    testWidgets('Share is disabled without a current Track',
        (tester) async {
      tester.view.physicalSize = const Size(800, 1200);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(const GetMaterialApp(home: AudioPlayerView()));
      await tester.pumpAndSettle();

      final button = tester.widget<IconButton>(
          find.ancestor(of: find.byTooltip('Share'), matching: find.byType(IconButton)).first);
      expect(button.onPressed, isNull);
    });
  });
}

/// [FakeAudioPlayer] plus the state the now-playing view reads while
/// building (the music fake only stubs what the music pages need). The
/// extras are getters, not fields, so they do not override the
/// interface's fields.
class _NowPlayingFakePlayer extends FakeAudioPlayer {
  final _playlist = RxList<String>([]);
  final _bufferedPosition = Rx<Duration>(Duration.zero);
  final _repeatMode = Rx<AudioServiceRepeatMode>(AudioServiceRepeatMode.none);
  final _shuffle = false.obs;

  @override
  RxList<String> get playlist => _playlist;

  @override
  Rx<Duration> get bufferedPosition => _bufferedPosition;

  @override
  Rx<AudioServiceRepeatMode> get repeatMode => _repeatMode;

  @override
  RxBool get shuffle => _shuffle;
}

/// A [SubsonicClient] that answers nothing; the Share placement never
/// calls it.
class _RecordingClient extends SubsonicClient {
  _RecordingClient()
      : super(
          FakeSettingsController('http://server.example.com'),
          FakeLoginController(),
        );

  @override
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    throw UnimplementedError('the Share placement must not call the client');
  }
}