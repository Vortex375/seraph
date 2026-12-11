import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('MusicView tabs', () {
    testWidgets('render the tab lists from the fake responses', (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getMusicFolders':
            return _ok({
              'musicFolders': {
                'musicFolder': [
                  {'id': 1, 'name': 'My Music', 'changed': 1700000000000},
                ],
              },
            });
          case 'getArtists':
            return _ok({
              'artists': {
                'ignoredArticles': 'The',
                'index': [
                  {
                    'name': 'A',
                    'artist': [
                      {'id': 'ar-1', 'name': 'Ada Lovelace', 'albumCount': 2},
                    ],
                  },
                ],
              },
            });
          case 'getAlbumList2':
            return _ok({
              'albumList2': {
                'album': [
                  {
                    'id': 'al-1',
                    'name': 'Album One',
                    'artist': 'Ada Lovelace',
                    'songCount': 2,
                  },
                  {'id': 'al-2', 'name': 'Album Two'},
                ],
              },
            });
          case 'getGenres':
            return _ok({
              'genres': {
                'genre': [
                  {'value': 'Rock', 'songCount': 5},
                  {'value': 'Jazz', 'songCount': 3},
                ],
              },
            });
          default:
            throw StateError('unexpected call: $method');
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();

      // Artists tab is the initial one.
      expect(find.text('Ada Lovelace'), findsOneWidget);
      expect(client.callsOf('getArtists'), hasLength(1));

      // Switching tabs issues the matching call and renders its list.
      await tester.tap(find.text('Albums'));
      await tester.pumpAndSettle();
      expect(find.text('Album One'), findsOneWidget);
      expect(find.text('Album Two'), findsOneWidget);
      expect(client.callsOf('getAlbumList2'), hasLength(1));

      await tester.tap(find.text('Genres'));
      await tester.pumpAndSettle();
      expect(find.text('Rock'), findsOneWidget);
      expect(find.text('Jazz'), findsOneWidget);
      expect(client.callsOf('getGenres'), hasLength(1));

      await tester.tap(find.text('Folders'));
      await tester.pumpAndSettle();
      expect(find.text('My Music'), findsOneWidget);
      // Once for the empty-library check, once for the Folders tab.
      expect(client.callsOf('getMusicFolders'), hasLength(2));
    });
  });

  group('MusicView search', () {
    testWidgets('typing shows debounced search3 results while typing',
        (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getMusicFolders':
            return _ok({
              'musicFolders': {
                'musicFolder': [
                  {'id': 1, 'name': 'Music'},
                ],
              },
            });
          case 'search3':
            expect(params?['query'], isA<String>());
            final query = params?['query'];
            if (query == 'ada') {
              return _ok({
                'searchResult3': {
                  'artist': [
                    {'id': 'ar-1', 'name': 'Ada Lovelace'},
                  ],
                  'album': [
                    {'id': 'al-1', 'name': 'Greatest Hits', 'artist': 'Ada'},
                  ],
                  'song': [
                    {'id': 't1', 'title': 'Analytical Engine'},
                  ],
                },
              });
            }
            return _ok({
              'searchResult3': {
                'song': [
                  {'id': 't2', 'title': 'Double Pendulum'},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      expect(client.callsOf('search3'), isEmpty);

      await tester.enterText(find.byType(TextField), 'ada');
      // Debounced: nothing has gone out yet.
      await tester.pump();
      expect(client.callsOf('search3'), isEmpty);
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();

      expect(client.callsOf('search3'), hasLength(1));
      expect(client.callParamsOf('search3').single?['query'], 'ada');
      expect(find.text('Ada Lovelace'), findsOneWidget);
      expect(find.text('Greatest Hits'), findsOneWidget);
      expect(find.text('Analytical Engine'), findsOneWidget);

      // Typing more re-queries and swaps in the new results.
      await tester.enterText(find.byType(TextField), 'adax');
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();
      expect(client.callsOf('search3'), hasLength(2));
      expect(find.text('Double Pendulum'), findsOneWidget);
      expect(find.text('Analytical Engine'), findsNothing);

      // Clearing the field returns to the tabs without another query.
      await tester.enterText(find.byType(TextField), '');
      await tester.pumpAndSettle();
      expect(client.callsOf('search3'), hasLength(2));
      expect(find.text('Double Pendulum'), findsNothing);
      expect(find.byType(TabBarView), findsOneWidget);
    });
  });

  group('MusicView playback', () {
    testWidgets('playing an album hands ordered WebDAV URLs and the index',
        (tester) async {
      final setPlaylistCalls = <(List<String>, int)>[];
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getMusicFolders':
            return _ok({
              'musicFolders': {
                'musicFolder': [
                  {'id': 1, 'name': 'Music'},
                ],
              },
            });
          case 'getAlbumList2':
            return _ok({
              'albumList2': {
                'album': [
                  {'id': 'al-1', 'name': 'Greatest', 'artist': 'Ada'},
                ],
              },
            });
          case 'getAlbum':
            expect(params, {'id': 'al-1'});
            return _ok({
              'album': {
                'id': 'al-1',
                'name': 'Greatest',
                'song': [
                  {
                    'id': 't1',
                    'title': 'First',
                    'track': 1,
                    'path': 'spc-1/music/first.flac',
                  },
                  {
                    'id': 't2',
                    'title': 'Second',
                    'track': 2,
                    'path': 'spc-1/music/second.flac',
                  },
                  {
                    'id': 't3',
                    'title': 'Third',
                    'track': 3,
                    'path': 'spc-1/other/third.flac',
                  },
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicView(
            client: client,
            onSetPlaylist: (urls, index) async {
              setPlaylistCalls.add((urls, index));
            },
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Open the album, then tap the second track: the queue holds every
      // track's WebDAV URL in server order and starts at the tapped index.
      await tester.tap(find.text('Albums'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Greatest'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Second'));
      await tester.pump();

      expect(setPlaylistCalls, hasLength(1));
      final (urls, index) = setPlaylistCalls.single;
      expect(index, 1);
      expect(urls, [
        'http://server.example.com/download/p/spc-1/music/first.flac',
        'http://server.example.com/download/p/spc-1/music/second.flac',
        'http://server.example.com/download/p/spc-1/other/third.flac',
      ]);

      // Back on the Albums tab, the album's play button starts it at 0.
      await tester.pageBack();
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Play album'));
      await tester.pump();

      expect(setPlaylistCalls, hasLength(2));
      final (albumUrls, albumIndex) = setPlaylistCalls.last;
      expect(albumIndex, 0);
      expect(albumUrls, urls);
    });
  });

  group('MusicView empty library', () {
    testWidgets('prompts to add a Music Folder when there are none',
        (tester) async {
      final client = _FakeSubsonicClient(
        (method, params) {
          expect(method, 'getMusicFolders');
          return _ok({}); // no musicFolder entries at all
        },
      );

      await tester.pumpWidget(
        MaterialApp(
          home: MusicView(client: client),
          routes: {
            '/music/folders': (context) =>
                const Scaffold(body: Text('Folders Screen')),
          },
        ),
      );
      await tester.pumpAndSettle();

      // The prompt stands in for the (would-be empty) tabs.
      expect(find.text('No Music Folders yet.'), findsOneWidget);
      expect(find.byType(TabBar), findsNothing);

      // The prompt links to the Music Folders screen.
      await tester.tap(find.text('Add a Music Folder'));
      await tester.pumpAndSettle();
      expect(find.text('Folders Screen'), findsOneWidget);
    });
  });
}

// --- fakes ------------------------------------------------------------------

/// A [SubsonicClient] whose `call` is answered by [responder] and recorded;
/// mirrors the fake in `test/music/music_detail_views_test.dart`.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient(this._responder, {Dio? dio})
      : super(
          _FakeSettingsController('http://server.example.com'),
          _FakeLoginController(),
          dio: dio ?? Dio(),
        );

  final Map<String, dynamic> Function(
      String method, Map<String, dynamic>? params) _responder;

  /// Every `call` method name, in order.
  final List<String> calls = [];

  /// The params of every `call`, in order.
  final List<Map<String, dynamic>?> callParams = [];

  /// The ids (or whatever param) seen for one method, in order.
  List<Object?> callsOf(String method) => [
        for (var i = 0; i < calls.length; i++)
          if (calls[i] == method) callParams[i]?['id'],
      ];

  /// The full params seen for one method, in order.
  List<Map<String, dynamic>?> callParamsOf(String method) => [
        for (var i = 0; i < calls.length; i++)
          if (calls[i] == method) callParams[i],
      ];

  @override
  Future<Map<String, dynamic>> call(
    String method, [
    Map<String, dynamic>? params,
  ]) async {
    calls.add(method);
    callParams.add(params);
    return _responder(method, params);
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
/// hand out a Bearer header, mirroring `test/music/subsonic_client_test.dart`.
class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController()
      : _currentUser = Rx<OidcUser?>(
          _FakeUser('token-abc'),
        );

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
