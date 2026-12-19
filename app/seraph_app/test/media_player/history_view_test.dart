import 'dart:io';

import 'package:audio_service/audio_service.dart';
import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_handler.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/history_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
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

  /// The `songIdToAdd` list of the single `updatePlaylist` call.
  List<String> songIdsOfUpdate(_FakeSubsonicClient client) =>
      (client.paramsOf('updatePlaylist').single?['songIdToAdd']
          as List<String>?)!;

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
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 50)),
    );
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
      expect(handler.queue.value.map((e) => e.extras!['path']), [
        'x/x1.mp3',
        'x/x2.mp3',
        'x/x3.mp3',
      ]);
    },
  );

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
      expect(handler.queue.value.map((e) => e.extras!['path']), [
        'y/y1.mp3',
        'y/y2.mp3',
      ]);
    },
  );

  testWidgets('Play still restores the stored track and position', (
    tester,
  ) async {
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
    expect(handler.queue.value.map((e) => e.extras!['path']), [
      'x/x1.mp3',
      'x/x2.mp3',
      'x/x3.mp3',
    ]);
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

  testWidgets('Save as playlist opens the sheet and saves the entry without '
      'touching the history or the queue (FR-011)', (tester) async {
    final handler = await seed(tester);
    final client = _FakeSubsonicClient(
      (method, params) => method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
      songsByPath: {'y/y1.mp3': 's-y1', 'y/y2.mp3': 's-y2'},
    );
    Get.put<SubsonicClient>(client);

    await pumpView(tester, handler);
    await expand(tester, '2 tracks'); // the current y entry

    // The state FR-011 promises stays untouched.
    final stateBefore = handler.history.value;
    final queueBefore = handler.queue.value
        .map((e) => e.extras!['path'])
        .toList();

    expect(find.text('Save as playlist'), findsOneWidget);
    await tester.tap(find.text('Save as playlist'));
    await tester.pumpAndSettle();

    // The add-to-playlist sheet opened, listing the library playlists.
    expect(find.text('Add to playlist'), findsOneWidget);
    expect(find.text('Road Trip'), findsOneWidget);

    await tester.tap(find.text('Road Trip'));
    await settleSaved(tester);

    // The entry's paths were resolved and appended in stored order.
    expect(client.pathCalls, [
      ['y/y1.mp3', 'y/y2.mp3'],
    ]);
    expect(songIdsOfUpdate(client), ['s-y1', 's-y2']);
    expect(find.text('Added to "Road Trip"'), findsOneWidget);

    // Saving changed neither the recent playlists nor the queue, and did
    // not touch playback.
    final stateAfter = handler.history.value;
    expect(stateAfter.current!.paths, stateBefore.current!.paths);
    expect(stateAfter.current!.index, stateBefore.current!.index);
    expect(stateAfter.current!.positionMs, stateBefore.current!.positionMs);
    expect(
      stateAfter.archive.map((e) => e.paths),
      stateBefore.archive.map((e) => e.paths),
    );
    expect(handler.queue.value.map((e) => e.extras!['path']), queueBefore);
    expect(player.playCalls, 0);
  });

  testWidgets('Save as playlist prefills the new-playlist name with the '
      'entry label; cancelling creates nothing', (tester) async {
    final handler = await seed(tester);
    final client = _FakeSubsonicClient(
      (method, params) => method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
      songsByPath: {'y/y1.mp3': 's-y1', 'y/y2.mp3': 's-y2'},
    );
    Get.put<SubsonicClient>(client);

    await pumpView(tester, handler);
    await expand(tester, '2 tracks'); // the current y entry

    await tester.tap(find.text('Save as playlist'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('New playlist…'));
    await tester.pumpAndSettle();

    // Prefilled with the entry's label: folder name, track count, age.
    final field = tester.widget<TextField>(find.byType(TextField));
    expect(field.controller?.text, matches(r'^y · 2 tracks · '));

    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();

    expect(client.paramsOf('createPlaylist'), isEmpty);
    expect(client.paramsOf('updatePlaylist'), isEmpty);
    expect(player.playCalls, 0);
  });
}

// --- fakes ------------------------------------------------------------------

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
  'status': 'ok',
  ...payload,
};

/// The one library playlist the fake server lists.
Map<String, dynamic> _okOnePlaylist() => _ok({
  'playlists': {
    'playlist': [
      {'id': 'pl-1', 'name': 'Road Trip', 'songCount': 0, 'duration': 0},
    ],
  },
});

/// A [SubsonicClient] whose `call` is answered by [responder] and recorded;
/// the typed playlist methods run for real on top of the override.
///
/// [songsByPath] answers `getSongsByPath` and records the requested paths.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient(this._responder, {this.songsByPath = const {}})
    : super(
        _FakeSettingsController('http://server.example.com'),
        _FakeLoginController(),
        dio: Dio(),
      );

  final Map<String, dynamic> Function(
    String method,
    Map<String, dynamic>? params,
  )
  _responder;

  /// The path → id map `getSongsByPath` answers with.
  final Map<String, String> songsByPath;

  /// Every `call` as (method, params), in order.
  final List<(String, Map<String, dynamic>?)> calls = [];

  /// Every `getSongsByPath` request's paths, in order.
  final List<List<String>> pathCalls = [];

  /// The params of the calls to [method], in order.
  List<Map<String, dynamic>?> paramsOf(String method) => [
    for (final (m, p) in calls)
      if (m == method) p,
  ];

  @override
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    calls.add((method, params));
    return _responder(method, params);
  }

  @override
  Future<Map<String, String>> getSongsByPath(List<String> paths) async {
    pathCalls.add(paths);
    return songsByPath;
  }
}

class _FakeSettingsController implements SettingsController {
  _FakeSettingsController(String url) : _url = Rx<String>(url);

  @override
  Rx<String> get serverUrl => _url;
  final Rx<String> _url;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Fakes just enough of [LoginController] for the `AuthHeaders` extension to
/// hand out a Bearer header, mirroring `test/music/music_playlists_view_test.dart`.
class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController() : _currentUser = Rx<OidcUser?>(_FakeUser('token-abc'));

  final Rx<OidcUser?> _currentUser;
  final Rx<bool> _isInitialized = true.obs;

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeUser implements OidcUser {
  _FakeUser(String accessToken) : token = _FakeToken(accessToken);

  @override
  final OidcToken token;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeToken implements OidcToken {
  _FakeToken(this.accessToken);

  @override
  final String accessToken;

  @override
  Duration? get expiresIn => const Duration(minutes: 5);

  @override
  bool isAccessTokenAboutToExpire({
    DateTime? now,
    DateTime? overrideCreationTime,
    Duration tolerance = const Duration(minutes: 1),
  }) => false;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
