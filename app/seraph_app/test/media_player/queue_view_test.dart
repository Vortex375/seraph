import 'package:audio_service/audio_service.dart';
import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/queue_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

MediaItem item(String path) =>
    MediaItem(id: 'u/$path', title: path, extras: {'path': path});

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakePlayer player;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    Get.put<FileService>(_FakeFileService());
    player = _FakePlayer();
    Get.put<AudioPlayerController>(player);
  });

  tearDown(Get.reset);

  Future<void> pumpQueue(WidgetTester tester) async {
    // QueueView lives inside a Scaffold-hosted bottom sheet in the app;
    // the Scaffold provides the Material ancestor the rows need.
    await tester
        .pumpWidget(const GetMaterialApp(home: Scaffold(body: QueueView())));
    await tester.pumpAndSettle();
  }

  /// Dismisses the open add-to-playlist sheet with a downward drag.
  Future<void> closeSheet(WidgetTester tester) async {
    await tester.drag(find.byType(BottomSheet), const Offset(0, 600));
    await tester.pumpAndSettle();
  }

  _FakeSubsonicClient client({Map<String, String> songsByPath = const {}}) {
    final fake = _FakeSubsonicClient(
      (method, params) => method == 'getPlaylists'
          ? _ok({
              'playlists': {
                'playlist': [
                  {'id': 'pl-1', 'name': 'Road Trip'},
                ],
              },
            })
          : _ok({}),
      songsByPath: songsByPath,
    );
    Get.put<SubsonicClient>(fake);
    return fake;
  }

  testWidgets('an empty queue offers no save action', (tester) async {
    await pumpQueue(tester);

    expect(find.text('The queue is empty'), findsOneWidget);
    expect(find.byTooltip('Save as playlist'), findsNothing);
  });

  testWidgets(
      'a non-empty queue shows the save button and opens the '
      'add-to-playlist sheet', (tester) async {
    final fake = client();
    player.fill(['q/b.mp3', 'q/a.mp3']);
    await pumpQueue(tester);

    expect(find.text('2 tracks'), findsOneWidget);
    expect(find.byTooltip('Save as playlist'), findsOneWidget);

    await tester.tap(find.byTooltip('Save as playlist'));
    await tester.pumpAndSettle();

    expect(find.text('Add to playlist'), findsOneWidget);
    expect(find.text('New playlist…'), findsOneWidget);
    expect(find.text('Road Trip'), findsOneWidget);

    // Cancelling changes nothing on the server or in the playback state.
    await closeSheet(tester);
    expect(fake.paramsOf('createPlaylist'), isEmpty);
    expect(fake.paramsOf('updatePlaylist'), isEmpty);
    expect(player.playCalls, 0);
    expect(player.queueItems.map((e) => e.extras!['path']),
        ['q/b.mp3', 'q/a.mp3']);
  });

  testWidgets('the saved ids follow the queue order, not the original one',
      (tester) async {
    final fake = client(songsByPath: {
      'q/a.mp3': 's-a',
      'q/b.mp3': 's-b',
    });
    // Not the order the queue was started in: b, a, then b again.
    player.fill(['q/b.mp3', 'q/a.mp3', 'q/b.mp3']);
    await pumpQueue(tester);

    await tester.tap(find.byTooltip('Save as playlist'));
    await tester.pumpAndSettle();

    await tester.tap(find.text('Road Trip'));
    await tester.pumpAndSettle();

    expect(fake.pathCalls, [
      ['q/b.mp3', 'q/a.mp3', 'q/b.mp3'],
    ]);
    expect(
      (fake.paramsOf('updatePlaylist').single?['songIdToAdd'] as List<String>?),
      ['s-b', 's-a', 's-b'],
      reason: 'queue order as shown, duplicates kept',
    );
    expect(find.text('Added to "Road Trip"'), findsOneWidget);
    // Saving never interrupted playback (FR-011).
    expect(player.playCalls, 0);
  });
}

// --- fakes ------------------------------------------------------------------

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

/// Stands in for [AudioPlayerController]: [fill] sets the queue rows, the
/// playback commands are counted and otherwise inert.
class _FakePlayer extends GetxController implements AudioPlayerController {
  @override
  final queueItems = RxList<MediaItem>([]);

  @override
  final currentIndex = RxInt(-1);

  int playCalls = 0;

  void fill(List<String> paths) =>
      queueItems([for (final path in paths) item(path)]);

  @override
  Future<void> play() async {
    playCalls++;
  }

  @override
  void ensureTags(MediaItem item) {}

  @override
  Future<void> skipTo(int index) async {}

  @override
  Future<void> move(int from, int to) async {}

  @override
  Future<void> removeAt(int index) async {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeFileService implements FileService {
  @override
  String getFileUrl(String path) => 'u/$path';

  @override
  String getAlbumArtUrl(String path) => 'art/$path';

  @override
  Map<String, String> getRequestHeadersSync() => const {};

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// A [SubsonicClient] whose `call` is answered by [responder] and recorded;
/// the typed playlist methods run for real on top of the override.
///
/// [songsByPath] answers `getSongsByPath` and records the requested paths.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient(
    this._responder, {
    this.songsByPath = const {},
  }) : super(
          _FakeSettingsController('http://server.example.com'),
          _FakeLoginController(),
          dio: Dio(),
        );

  final Map<String, dynamic> Function(
    String method,
    Map<String, dynamic>? params,
  ) _responder;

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
/// hand out a Bearer header, mirroring
/// `test/music/music_playlists_view_test.dart`.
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
  }) =>
      false;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
