import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/app.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_playback.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import 'fake_audio_player.dart';

// FR-017: the Music page is reachable from the app - a 'Music' entry
// sits next to 'Gallery' in the navigation dropdown, and `/music` is a
// top-level route that resolves to a MusicView built from the registered
// SubsonicClient.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakeSubsonicClient client;
  late FakeAudioPlayer player;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    Get.put<ShareController>(_FakeShareController());
    player = FakeAudioPlayer();
    Get.put<AudioPlayerController>(player);
    Get.put(MusicPlayback());
    client = _FakeSubsonicClient();
  });

  tearDown(() {
    Get.reset();
  });

  testWidgets('navigation dropdown lists Music next to Gallery', (
    tester,
  ) async {
    Get.put<LoginController>(_FakeLoginController());
    await tester.pumpWidget(_wrapApp(const _AppBarHost()));
    await tester.tap(find.byType(DropdownButton<String>));
    await tester.pumpAndSettle();

    expect(find.text('Music'), findsWidgets);
    expect(find.text('Gallery'), findsWidgets);

    // Music sits immediately after Gallery in the dropdown.
    final items = tester
        .widgetList<DropdownMenuItem<String>>(
          find.byType(DropdownMenuItem<String>),
        )
        .map((item) => item.value)
        .toList();
    final musicIndex = items.indexOf(kMusicViewRouteName);
    expect(musicIndex, greaterThanOrEqualTo(0));
    expect(items[musicIndex - 1], GalleryView.routeName);
  });

  testWidgets('selecting the Music entry navigates to the Music route', (
    tester,
  ) async {
    Get.put<LoginController>(_FakeLoginController());
    Get.put<SubsonicClient>(client);
    await tester.pumpWidget(_wrapApp(const _AppBarHost()));
    await tester.tap(find.byType(DropdownButton<String>));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Music'));
    await tester.pumpAndSettle();

    expect(find.byType(MusicView), findsOneWidget);
    expect(find.text('Music'), findsWidgets);
  });

  testWidgets('the /music route resolves to a MusicView', (tester) async {
    Get.put<SubsonicClient>(client);
    await tester.pumpWidget(
      GetMaterialApp(home: const SizedBox.shrink(), getPages: musicPages()),
    );
    Get.toNamed<void>(kMusicViewRouteName);
    await tester.pumpAndSettle();

    expect(find.byType(MusicView), findsOneWidget);
    expect(client.callsOf('getMusicFolders'), hasLength(1));
  });

  for (final library in ['empty', 'populated']) {
    testWidgets('the $library Music page offers the main menu to leave it', (
      tester,
    ) async {
      Get.put<SubsonicClient>(
        _FakeSubsonicClient(
          responder: library == 'empty'
              ? null
              : (method, params) => method == 'getMusicFolders'
                  ? {
                      'status': 'ok',
                      'musicFolders': {
                        'musicFolder': [
                          {'id': 1, 'name': 'Music'},
                        ],
                      },
                    }
                  : {'status': 'ok'},
        ),
      );
      await tester.pumpWidget(
        GetMaterialApp(
          home: const SizedBox.shrink(),
          getPages: [
            ...musicPages(),
            GetPage(
              name: GalleryView.routeName,
              page: () => const Text('gallery page'),
            ),
          ],
        ),
      );
      Get.toNamed<void>(kMusicViewRouteName);
      await tester.pumpAndSettle();

      final menu = find.byType(DropdownButton<String>);
      expect(menu, findsOneWidget);
      expect(
        tester.widget<DropdownButton<String>>(menu).value,
        kMusicViewRouteName,
      );

      await tester.tap(menu);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Gallery').last);
      await tester.pumpAndSettle();

      expect(find.text('gallery page'), findsOneWidget);
      expect(find.byType(MusicView), findsNothing);
    });
  }

  testWidgets('the mini player stays on the Music page and its sub-pages', (
    tester,
  ) async {
    Get.put<SubsonicClient>(
      _FakeSubsonicClient(
        responder: (method, params) {
          switch (method) {
            case 'getMusicFolders':
              return {
                'status': 'ok',
                'musicFolders': {
                  'musicFolder': [
                    {'id': 1, 'name': 'Music'},
                  ],
                },
              };
            case 'getAlbumList2':
              return {
                'status': 'ok',
                'albumList2': {
                  'album': [
                    {'id': 'al-1', 'name': 'Greatest'},
                  ],
                },
              };
            case 'getAlbum':
              return {
                'status': 'ok',
                'album': {'id': 'al-1', 'name': 'Greatest', 'song': []},
              };
            default:
              return {'status': 'ok'};
          }
        },
      ),
    );
    player.open(true);
    await tester.pumpWidget(
      GetMaterialApp(home: const SizedBox.shrink(), getPages: musicPages()),
    );
    Get.toNamed<void>(kMusicViewRouteName);
    await tester.pumpAndSettle();

    expect(find.byType(MediaBottomBar), findsOneWidget);
    expect(find.byIcon(Icons.close), findsOneWidget);

    await tester.tap(find.text('Albums'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Greatest'));
    await tester.pumpAndSettle();

    expect(find.byType(AlbumDetailView), findsOneWidget);
    expect(
      find.descendant(
        of: find.byType(AlbumDetailView),
        matching: find.byType(MediaBottomBar),
      ),
      findsOneWidget,
    );
  });

  testWidgets('playing from the real /music route queues Space paths', (
    tester,
  ) async {
    final playing = _FakeSubsonicClient(
      responder: (method, params) {
        switch (method) {
          case 'getMusicFolders':
            return {
              'status': 'ok',
              'musicFolders': {
                'musicFolder': [
                  {'id': 1, 'name': 'Music'},
                ],
              },
            };
          case 'getAlbumList2':
            return {
              'status': 'ok',
              'albumList2': {
                'album': [
                  {'id': 'al-1', 'name': 'Greatest'},
                ],
              },
            };
          case 'getAlbum':
            return {
              'status': 'ok',
              'album': {
                'id': 'al-1',
                'name': 'Greatest',
                'song': [
                  {'id': 't1', 'title': 'First', 'path': 'spc-1/a/first.flac'},
                ],
              },
            };
          default:
            return {'status': 'ok'};
        }
      },
    );
    Get.put<SubsonicClient>(playing);
    await tester.pumpWidget(
      GetMaterialApp(home: const SizedBox.shrink(), getPages: musicPages()),
    );
    Get.toNamed<void>(kMusicViewRouteName);
    await tester.pumpAndSettle();

    await tester.tap(find.text('Albums'));
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('Play album'));
    await tester.pumpAndSettle();

    expect(player.playlists, hasLength(1));
    expect(player.playlists.single.$1, ['spc-1/a/first.flac']);
    expect(player.playlists.single.$2, 0);
  });
}

// --- helpers ------------------------------------------------------------------

Widget _wrapApp(Widget child) {
  return GetMaterialApp(home: child, getPages: [...musicPages()]);
}

class _AppBarHost extends StatelessWidget {
  const _AppBarHost();

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: seraphAppBar(context, routeName: GalleryView.routeName),
    );
  }
}

// --- fakes ----------------------------------------------------------------------

/// A [SubsonicClient] that answers every call with an empty (but well-formed)
/// envelope so the page settles into its empty-library state.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient({this.responder})
      : super(
          _FakeSettingsController('http://server.example.com'),
          _FakeLoginController(),
          dio: Dio(),
        );

  final Map<String, dynamic> Function(
    String method,
    Map<String, dynamic>? params,
  )? responder;

  final List<String> calls = [];

  List<String> callsOf(String method) => [
        for (final call in calls)
          if (call == method) call,
      ];

  @override
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    calls.add(method);
    return responder?.call(method, params) ?? <String, dynamic>{'status': 'ok'};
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
