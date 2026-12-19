// US3 scenario 3 (FR-008): the music deep-link routes. `/music/album?id=`
// opens the album page, `&track=` highlights and scrolls to that track,
// `/music/playlist?id=` opens the playlist page, an id the server no longer
// knows shows "No longer available", and back from a directly opened page
// lands on `/music` (contracts/app.md Routes).
//
// The routes are exercised through the real `musicPages()` registration in
// `app.dart`, with a fake SubsonicClient answering the REST calls.

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/app.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_playback.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/music/music_routes.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import 'fake_audio_player.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _RecordedClient client;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    Get.put<ShareController>(_FakeShareController());
    Get.put<AudioPlayerController>(FakeAudioPlayer());
    Get.put(MusicPlayback());
    client = _RecordedClient();
    Get.put<SubsonicClient>(client);
  });

  tearDown(Get.reset);

  Widget app() =>
      GetMaterialApp(home: const SizedBox.shrink(), getPages: musicPages());

  testWidgets('/music/album?id= opens the album', (tester) async {
    client.responder = (method, params) {
      if (method == 'getAlbum') {
        return _ok({
          'album': {
            'id': 'al-1',
            'name': 'Greatest',
            'song': [
              {'id': 't1', 'title': 'First'},
            ],
          },
        });
      }
      return _ok({});
    };

    await tester.pumpWidget(app());
    Get.toNamed<void>('$kMusicAlbumRouteName?id=al-1');
    await tester.pumpAndSettle();

    expect(find.byType(AlbumDetailView), findsOneWidget);
    expect(find.text('Greatest'), findsOneWidget);
    expect(find.text('First'), findsOneWidget);
    expect(client.idsOf('getAlbum'), ['al-1']);
  });

  testWidgets('/music/album?id=&track= highlights and scrolls to the track', (
    tester,
  ) async {
    // 30 tracks overflow the test viewport, so scrolling to track 25 is
    // only visible if the page really scrolled there.
    client.responder = (method, params) {
      if (method == 'getAlbum') {
        return _ok({
          'album': {
            'id': 'al-1',
            'name': 'Greatest',
            'song': [
              for (var i = 1; i <= 30; i++)
                {'id': 't$i', 'title': 'Track $i'},
            ],
          },
        });
      }
      return _ok({});
    };

    await tester.pumpWidget(app());
    Get.toNamed<void>('$kMusicAlbumRouteName?id=al-1&track=t25');
    await tester.pumpAndSettle();

    // The deep-linked track is the highlighted (selected) tile...
    final highlighted = find.byWidgetPredicate(
      (widget) => widget is ListTile && widget.selected,
    );
    expect(highlighted, findsOneWidget);
    expect(
      find.descendant(of: highlighted, matching: find.text('Track 25')),
      findsOneWidget,
    );

    // ...and it is scrolled into the visible viewport.
    final screenHeight = tester.view.physicalSize.height /
        tester.view.devicePixelRatio;
    final rect = tester.getRect(find.text('Track 25'));
    expect(rect.top, greaterThanOrEqualTo(0));
    expect(rect.bottom, lessThanOrEqualTo(screenHeight));

    // The list really scrolled down to the highlighted track.
    final position = tester
        .state<ScrollableState>(find.byType(Scrollable).last)
        .position;
    expect(position.pixels, greaterThan(0));
  });

  testWidgets('/music/playlist?id= opens the playlist', (tester) async {
    client.responder = (method, params) {
      if (method == 'getPlaylist') {
        return _ok({
          'playlist': {
            'id': 'pl-1',
            'name': 'Road Trip',
            'entry': [
              {'id': 't1', 'title': 'First'},
            ],
          },
        });
      }
      return _ok({});
    };

    await tester.pumpWidget(app());
    Get.toNamed<void>('$kMusicPlaylistRouteName?id=pl-1');
    await tester.pumpAndSettle();

    expect(find.byType(MusicPlaylistDetailView), findsOneWidget);
    expect(find.text('Road Trip'), findsOneWidget);
    expect(find.text('First'), findsOneWidget);
    expect(client.idsOf('getPlaylist'), ['pl-1']);
  });

  testWidgets('an album id the server no longer knows shows '
      '"No longer available"', (tester) async {
    client.responder = (method, params) => method == 'getAlbum'
        ? _notFound()
        : _ok({});

    await tester.pumpWidget(app());
    Get.toNamed<void>('$kMusicAlbumRouteName?id=al-gone');
    await tester.pumpAndSettle();

    expect(find.byType(AlbumDetailView), findsOneWidget);
    expect(find.text('No longer available'), findsOneWidget);
  });

  testWidgets('a playlist id the server no longer knows shows '
      '"No longer available"', (tester) async {
    client.responder = (method, params) => method == 'getPlaylist'
        ? _notFound()
        : _ok({});

    await tester.pumpWidget(app());
    Get.toNamed<void>('$kMusicPlaylistRouteName?id=pl-gone');
    await tester.pumpAndSettle();

    expect(find.byType(MusicPlaylistDetailView), findsOneWidget);
    expect(find.text('No longer available'), findsOneWidget);
  });

  testWidgets('back from a directly opened album goes to /music', (
    tester,
  ) async {
    client.responder = (method, params) => method == 'getAlbum'
        ? _ok({
            'album': {'id': 'al-1', 'name': 'Greatest', 'song': []},
          })
        : _ok({});

    await tester.pumpWidget(app());
    // Opened directly: the page replaces the home route and is the only
    // route in the stack, like a deep link landing on the page.
    Get.offNamed<void>('$kMusicAlbumRouteName?id=al-1');
    await tester.pumpAndSettle();
    expect(find.byType(AlbumDetailView), findsOneWidget);

    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();

    expect(find.byType(MusicView), findsOneWidget);
    expect(find.byType(AlbumDetailView), findsNothing);
  });

  testWidgets('back from a directly opened playlist goes to /music', (
    tester,
  ) async {
    client.responder = (method, params) => method == 'getPlaylist'
        ? _ok({
            'playlist': {'id': 'pl-1', 'name': 'Road Trip', 'entry': []},
          })
        : _ok({});

    await tester.pumpWidget(app());
    // Opened directly: the only route in the stack.
    Get.offNamed<void>('$kMusicPlaylistRouteName?id=pl-1');
    await tester.pumpAndSettle();
    expect(find.byType(MusicPlaylistDetailView), findsOneWidget);

    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();

    expect(find.byType(MusicView), findsOneWidget);
    expect(find.byType(MusicPlaylistDetailView), findsNothing);
  });

  testWidgets('back from an album opened under /music pops to /music', (
    tester,
  ) async {
    client.responder = (method, params) => method == 'getAlbum'
        ? _ok({
            'album': {'id': 'al-1', 'name': 'Greatest', 'song': []},
          })
        : _ok({});

    await tester.pumpWidget(app());
    Get.toNamed<void>(kMusicViewRouteName);
    await tester.pumpAndSettle();
    Get.toNamed<void>('$kMusicAlbumRouteName?id=al-1');
    await tester.pumpAndSettle();
    expect(find.byType(AlbumDetailView), findsOneWidget);

    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();

    expect(find.byType(MusicView), findsOneWidget);
    expect(find.byType(AlbumDetailView), findsNothing);
  });
}

Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

/// The server's answer for an id that no longer exists (error 70, the
/// Subsonic "the requested data was not found").
Map<String, dynamic> _notFound() => {
      'status': 'failed',
      'error': {'code': 70, 'message': 'the requested data was not found'},
    };

/// A [SubsonicClient] that answers from a settable [responder], turns
/// `status: failed` replies into [SubsonicException]s like the real client,
/// and records the `id` parameter of every call.
class _RecordedClient extends SubsonicClient {
  _RecordedClient()
      : super(
          _FakeSettingsController('http://server.example.com'),
          _FakeLoginController(),
          dio: Dio(),
        );

  Map<String, dynamic> Function(
    String method,
    Map<String, dynamic>? params,
  )? responder;

  final List<String> calls = [];
  final List<Map<String, dynamic>?> callParams = [];

  List<Object?> idsOf(String method) => [
        for (var i = 0; i < calls.length; i++)
          if (calls[i] == method) callParams[i]?['id'],
      ];

  @override
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    calls.add(method);
    callParams.add(params);
    final result = responder?.call(method, params) ?? _ok({});
    if (result['status'] != 'ok') {
      final error = result['error'];
      throw SubsonicException(
        error is Map ? error['code'] as int? ?? -1 : -1,
        error is Map ? '${error['message']}' : 'Unknown Subsonic error',
      );
    }
    return result;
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

/// Fakes just enough of the login state for the client's auth headers, as
/// the other music tests do.
class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController() : _currentUser = Rx<OidcUser?>(_FakeUser('token-abc'));

  final Rx<OidcUser?> _currentUser;
  final Rx<bool> _isInitialized = true.obs;

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  final RxBool isSpaceAdmin = false.obs;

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

class _FakeShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  final RxBool fail = false.obs;

  @override
  final RxBool ready = true.obs;

  @override
  final Rx<String?> title = Rx<String?>(null);

  @override
  final RxBool isDir = false.obs;

  @override
  final RxMap<String, String> sharedPaths = <String, String>{}.obs;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}