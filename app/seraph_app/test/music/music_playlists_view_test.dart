import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

import 'fake_audio_player.dart';

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

/// A playlist JSON object for the fixtures.
Map<String, dynamic> _playlistJson({
  required String id,
  required String name,
  int songCount = 0,
  int duration = 0,
}) =>
    {'id': id, 'name': name, 'songCount': songCount, 'duration': duration};

/// The `getPlaylists` reply the add-to-playlist sheets list: one playlist.
Map<String, dynamic> _okOnePlaylist() => _ok({
      'playlists': {
        'playlist': [_playlistJson(id: 'pl-1', name: 'Road Trip')],
      },
    });

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  // The pages carry the shared mini player, which reads the audio player.
  setUp(() => Get.put<AudioPlayerController>(FakeAudioPlayer()));
  tearDown(Get.reset);

  group('MusicPlaylistsView', () {
    testWidgets('renders the playlists of the getPlaylists response', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        expect(method, 'getPlaylists');
        return _ok({
          'playlists': {
            'playlist': [
              _playlistJson(id: 'pl-1', name: 'Road Trip', songCount: 3),
              _playlistJson(id: 'pl-2', name: 'Chill', songCount: 1),
            ],
          },
        });
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: MusicPlaylistsView(client: client)),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('New playlist'), findsOneWidget);
      expect(find.text('Road Trip'), findsOneWidget);
      expect(find.text('Chill'), findsOneWidget);
      expect(find.text('3 songs'), findsOneWidget);
    });

    testWidgets('shows an empty state when there are no playlists', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) => _ok({}));

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: MusicPlaylistsView(client: client)),
        ),
      );
      await tester.pumpAndSettle();

      // The "New playlist" row stays above the empty hint.
      expect(find.text('New playlist'), findsOneWidget);
      expect(find.text('No playlists'), findsOneWidget);
    });

    testWidgets(
        'creating through the dialog calls createPlaylist and '
        'refreshes the list', (tester) async {
      var listings = 0;
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getPlaylists':
            listings++;
            return _ok({
              'playlists': {
                'playlist': listings == 1
                    ? <Map<String, dynamic>>[]
                    : [
                        _playlistJson(
                          id: 'pl-new',
                          name: 'Road Trip',
                          songCount: 0,
                        ),
                      ],
              },
            });
          case 'createPlaylist':
            expect(params, {'name': 'Road Trip'});
            return _ok({
              'playlist': _playlistJson(id: 'pl-new', name: 'Road Trip'),
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: MusicPlaylistsView(client: client)),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('No playlists'), findsOneWidget);

      await tester.tap(find.text('New playlist'));
      await tester.pumpAndSettle();

      await tester.enterText(find.byType(TextField), 'Road Trip');
      await tester.tap(find.text('Create'));
      await tester.pumpAndSettle();

      expect(client.calls, ['getPlaylists', 'createPlaylist', 'getPlaylists']);
      expect(find.text('Road Trip'), findsOneWidget);
    });

    testWidgets('deleting only happens after confirmation', (tester) async {
      var listings = 0;
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getPlaylists':
            listings++;
            return _ok({
              'playlists': {
                'playlist': listings == 1
                    ? [_playlistJson(id: 'pl-1', name: 'Road Trip')]
                    : <Map<String, dynamic>>[],
              },
            });
          case 'deletePlaylist':
            expect(params, {'id': 'pl-1'});
            return _ok({});
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: MusicPlaylistsView(client: client)),
        ),
      );
      await tester.pumpAndSettle();

      // Cancel: nothing is deleted.
      await tester.tap(find.byTooltip('Delete playlist'));
      await tester.pumpAndSettle();
      expect(find.text('Delete "Road Trip"?'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(client.callsOf('deletePlaylist'), isEmpty);

      // Confirm: the playlist is deleted and the list refreshes.
      await tester.tap(find.byTooltip('Delete playlist'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Delete'));
      await tester.pumpAndSettle();

      expect(client.callsOf('deletePlaylist'), ['pl-1']);
      expect(find.text('No playlists'), findsOneWidget);
    });
  });

  group('MusicPlaylistDetailView', () {
    testWidgets('renders the entries of the getPlaylist response', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        expect(method, 'getPlaylist');
        expect(params, {'id': 'pl-1'});
        return _ok({
          'playlist': {
            ..._playlistJson(id: 'pl-1', name: 'Road Trip', songCount: 2),
            'entry': [
              {'id': 't1', 'title': 'First', 'artist': 'Ada', 'duration': 100},
              {'id': 't2', 'title': 'Second', 'duration': 200},
            ],
          },
        });
      });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicPlaylistDetailView(playlistId: 'pl-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Road Trip'), findsOneWidget);
      expect(find.text('First'), findsOneWidget);
      expect(find.text('Second'), findsOneWidget);
      expect(find.textContaining('1:40'), findsOneWidget);
    });

    Map<String, dynamic> threeTracks() => _ok({
          'playlist': {
            ..._playlistJson(id: 'pl-1', name: 'Road Trip', songCount: 3),
            'entry': [
              {'id': 't1', 'title': 'First'},
              {'id': 't2', 'title': 'Second'},
              {'id': 't3', 'title': 'Third'},
            ],
          },
        });

    Future<void> dragFirstRowToEnd(WidgetTester tester) async {
      await tester.drag(
        find.byIcon(Icons.drag_handle).first,
        const Offset(0, 400),
      );
      await tester.pumpAndSettle();
    }

    testWidgets('dragging a track stores the new order with createPlaylist', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) => switch (method) {
            'getPlaylist' => threeTracks(),
            _ => _ok({}),
          });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicPlaylistDetailView(playlistId: 'pl-1', client: client),
        ),
      );
      await tester.pumpAndSettle();
      await dragFirstRowToEnd(tester);

      final idx = client.calls.indexOf('createPlaylist');
      expect(idx, isNonNegative);
      expect(client.callParams[idx], {
        'playlistId': 'pl-1',
        'songId': ['t2', 't3', 't1'],
      });
      // Shown in the new order without reloading from the server.
      expect(client.calls.where((c) => c == 'getPlaylist').length, 1);
      expect(
        tester.getTopLeft(find.text('First')).dy,
        greaterThan(tester.getTopLeft(find.text('Third')).dy),
      );
    });

    testWidgets('a failed reorder says so and reloads the server order', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'createPlaylist') {
          throw const SubsonicException(0, 'boom');
        }
        return threeTracks();
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: MusicPlaylistDetailView(playlistId: 'pl-1', client: client),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await dragFirstRowToEnd(tester);

      expect(find.textContaining('Could not reorder'), findsOneWidget);
      expect(client.calls.where((c) => c == 'getPlaylist').length, 2);
      expect(
        tester.getTopLeft(find.text('First')).dy,
        lessThan(tester.getTopLeft(find.text('Second')).dy),
      );
    });

    testWidgets(
        'removing a track confirms and calls updatePlaylist with '
        'its songIndexToRemove', (tester) async {
      var loads = 0;
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getPlaylist':
            loads++;
            return _ok({
              'playlist': {
                ..._playlistJson(id: 'pl-1', name: 'Road Trip'),
                'entry': [
                  {'id': 't1', 'title': 'First'},
                  if (loads == 1) {'id': 't2', 'title': 'Second'},
                ],
              },
            });
          case 'updatePlaylist':
            expect(params, {'playlistId': 'pl-1', 'songIndexToRemove': 1});
            return _ok({});
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicPlaylistDetailView(playlistId: 'pl-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      // The second entry's remove button ('Second').
      final removeSecond = find.byTooltip('Remove from playlist').at(1);

      // Cancel: nothing is removed.
      await tester.tap(removeSecond);
      await tester.pumpAndSettle();
      expect(find.textContaining('Remove "Second"'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(client.callsOf('updatePlaylist'), isEmpty);

      // Confirm: the entry is removed and the playlist reloads.
      await tester.tap(removeSecond);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Remove'));
      await tester.pumpAndSettle();

      expect(client.calls.where((m) => m == 'updatePlaylist'), hasLength(1));
      final updateParams = [
        for (var i = 0; i < client.calls.length; i++)
          if (client.calls[i] == 'updatePlaylist') client.callParams[i],
      ];
      expect(updateParams, [
        {'playlistId': 'pl-1', 'songIndexToRemove': 1},
      ]);
      expect(find.text('Second'), findsNothing);
    });

    testWidgets(
        'an entry menu offers Go to album and Go to folder, and each '
        'opens its page', (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getPlaylist':
            return _ok({
              'playlist': {
                ..._playlistJson(id: 'pl-1', name: 'Road Trip'),
                'entry': [
                  {
                    'id': 't1',
                    'title': 'First',
                    'albumId': 'al-1',
                    'parent': 'dir-1',
                  },
                ],
              },
            });
          case 'getAlbum':
            expect(params, {'id': 'al-1'});
            return _ok({
              'album': {
                'id': 'al-1',
                'name': 'Album One',
                'song': [
                  {'id': 't1', 'title': 'First'},
                ],
              },
            });
          case 'getMusicDirectory':
            expect(params, {'id': 'dir-1'});
            return _ok({
              'directory': {
                'id': 'dir-1',
                'name': 'Music',
                'child': [
                  {'id': 't1', 'title': 'First', 'isDir': false},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicPlaylistDetailView(playlistId: 'pl-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      final row = find.ancestor(
        of: find.text('First'),
        matching: find.byType(ListTile),
      );
      Future<void> openMenu() async {
        await tester.tap(
          find.descendant(of: row, matching: find.byTooltip('More actions')),
        );
        await tester.pumpAndSettle();
      }

      // Both navigation items are offered (FR-001, US1-AS1).
      await openMenu();
      expect(find.text('Go to album'), findsOneWidget);
      expect(find.text('Go to folder'), findsOneWidget);

      await tester.tap(find.text('Go to album'));
      await tester.pumpAndSettle();
      expect(find.byType(AlbumDetailView), findsOneWidget);
      expect(client.callsOf('getAlbum'), ['al-1']);
      await tester.pageBack();
      await tester.pumpAndSettle();

      await openMenu();
      await tester.tap(find.text('Go to folder'));
      await tester.pumpAndSettle();
      expect(find.byType(FolderDetailView), findsOneWidget);
      expect(client.callsOf('getMusicDirectory'), ['dir-1']);

      // Back returns to the playlist page (FR-006).
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.byType(FolderDetailView), findsNothing);
      expect(find.text('First'), findsOneWidget);
    });

    testWidgets(
        'deleting the playlist only happens after confirmation and '
        'pops back', (tester) async {
      var listings = 0;
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getPlaylists':
            return _ok({
              'playlists': {
                'playlist': listings++ == 0
                    ? [_playlistJson(id: 'pl-1', name: 'Road Trip')]
                    : <Map<String, dynamic>>[],
              },
            });
          case 'getPlaylist':
            return _ok({
              'playlist': _playlistJson(
                id: 'pl-1',
                name: 'Road Trip',
                songCount: 0,
              ),
            });
          case 'deletePlaylist':
            expect(params, {'id': 'pl-1'});
            return _ok({});
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: MusicPlaylistsView(client: client)),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.text('Road Trip'));
      await tester.pumpAndSettle();
      expect(find.byTooltip('Delete playlist'), findsOneWidget);

      // Cancel keeps the playlist.
      await tester.tap(find.byTooltip('Delete playlist'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(client.callsOf('deletePlaylist'), isEmpty);

      // Confirm deletes and returns to the (reloaded) list.
      await tester.tap(find.byTooltip('Delete playlist'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Delete'));
      await tester.pumpAndSettle();

      expect(client.callsOf('deletePlaylist'), ['pl-1']);
      expect(find.text('No playlists'), findsOneWidget);
    });

    testWidgets('a SubsonicException renders an error state, not a crash', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        // Not code 70: that one is the deep link's "No longer available"
        // state (see test/music/music_routes_test.dart); any other failure
        // keeps the server message plus retry.
        throw const SubsonicException(2, "Couldn't find playlist");
      });

      await tester.pumpWidget(
        MaterialApp(
          home: MusicPlaylistDetailView(playlistId: 'missing', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text("Couldn't find playlist"), findsOneWidget);
      expect(find.text('Retry'), findsOneWidget);
    });
  });

  group('add-to-playlist sheet with paths', () {
    /// Opens the sheet over a blank page and settles the playlist listing.
    Future<void> pumpSheet(
      WidgetTester tester, {
      required _FakeSubsonicClient client,
      List<String>? paths,
      String initialName = '',
    }) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (context) => Scaffold(
              body: TextButton(
                child: const Text('open'),
                onPressed: () => showAddToPlaylistSheet(
                  context,
                  client: client,
                  paths: paths,
                  initialName: initialName,
                ),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
    }

    /// The `songIdToAdd` list of the single `updatePlaylist` call.
    List<String> idsOfUpdate(_FakeSubsonicClient client) {
      final updates = [
        for (var i = 0; i < client.calls.length; i++)
          if (client.calls[i] == 'updatePlaylist') client.callParams[i],
      ];
      expect(updates, hasLength(1));
      return (updates.single?['songIdToAdd'] as List<String>?)!;
    }

    testWidgets('appends the ids in source order, duplicates kept', (
      tester,
    ) async {
      final client = _FakeSubsonicClient(
        (method, params) =>
            method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
        songsByPath: {'sp1/Music/A.flac': 's1', 'sp1/Music/B.mp3': 's2'},
      );

      await pumpSheet(
        tester,
        client: client,
        paths: ['sp1/Music/B.mp3', 'sp1/Music/A.flac', 'sp1/Music/B.mp3'],
      );

      await tester.tap(find.text('Road Trip'));
      await tester.pumpAndSettle();

      expect(client.pathCalls, [
        ['sp1/Music/B.mp3', 'sp1/Music/A.flac', 'sp1/Music/B.mp3'],
      ]);

      expect(
          idsOfUpdate(client),
          [
            's2',
            's1',
            's2',
          ],
          reason: 'source order with duplicates kept (FR-008)');
      expect(find.text('Added to "Road Trip"'), findsOneWidget);
    });

    testWidgets('the success snack bar reports the skipped count', (
      tester,
    ) async {
      final client = _FakeSubsonicClient(
        (method, params) =>
            method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
        songsByPath: {'sp1/Music/A.flac': 's1'},
      );

      await pumpSheet(
        tester,
        client: client,
        paths: ['sp1/Music/A.flac', 'sp1/gone.flac'],
      );

      await tester.tap(find.text('Road Trip'));
      await tester.pumpAndSettle();

      expect(idsOfUpdate(client), ['s1']);
      expect(
        find.text(
          'Added to "Road Trip" '
          '(1 track not in your music library was skipped)',
        ),
        findsOneWidget,
      );
    });

    testWidgets('no match tells why and creates or changes nothing', (
      tester,
    ) async {
      final client = _FakeSubsonicClient(
        (method, params) =>
            method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
        songsByPath: const {},
      );

      await pumpSheet(tester, client: client, paths: ['sp1/gone.flac']);

      await tester.tap(find.text('Road Trip'));
      await tester.pumpAndSettle();

      expect(
        find.text('None of these tracks are in your music library'),
        findsOneWidget,
      );
      expect(client.callsOf('updatePlaylist'), isEmpty);
      expect(client.callsOf('createPlaylist'), isEmpty);
    });

    testWidgets('New playlist… asks a name prefilled with initialName', (
      tester,
    ) async {
      var created = false;
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getPlaylists') return _okOnePlaylist();
        if (method == 'createPlaylist') {
          created = true;
          expect(params, {'name': 'Road Trip'});
          return _ok({
            'playlist': _playlistJson(id: 'pl-new', name: 'Road Trip'),
          });
        }
        return _ok({});
      }, songsByPath: {'sp1/Music/A.flac': 's1'});

      await pumpSheet(
        tester,
        client: client,
        paths: ['sp1/Music/A.flac'],
        initialName: 'Road Trip',
      );

      await tester.tap(find.text('New playlist…'));
      await tester.pumpAndSettle();

      final field = tester.widget<TextField>(find.byType(TextField));
      expect(field.controller?.text, 'Road Trip');

      await tester.tap(find.text('Create'));
      await tester.pumpAndSettle();

      expect(created, isTrue);
      expect(idsOfUpdate(client), ['s1']);
      expect(find.text('Added to "Road Trip"'), findsOneWidget);
    });

    for (final deleteFails in [false, true]) {
      testWidgets(
          'a failed add after creating '
          '${deleteFails ? 'says the new playlist is empty' : 'removes it'}', (
        tester,
      ) async {
        final client = _FakeSubsonicClient((method, params) {
          if (method == 'getPlaylists') return _okOnePlaylist();
          if (method == 'createPlaylist') {
            return _ok({
              'playlist': _playlistJson(id: 'pl-new', name: 'Road Trip'),
            });
          }
          if (method == 'updatePlaylist' ||
              (deleteFails && method == 'deletePlaylist')) {
            throw const SubsonicException(0, 'boom');
          }
          return _ok({});
        }, songsByPath: {'sp1/Music/A.flac': 's1'});

        await pumpSheet(
          tester,
          client: client,
          paths: ['sp1/Music/A.flac'],
          initialName: 'Road Trip',
        );
        await tester.tap(find.text('New playlist…'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Create'));
        await tester.pumpAndSettle();

        expect(client.callsOf('deletePlaylist'), ['pl-new']);
        expect(
          find.text(
            deleteFails
                ? 'Created "Road Trip" but could not add the tracks: boom'
                : 'Could not add to playlist: boom',
          ),
          findsOneWidget,
        );
        expect(find.textContaining('Added to'), findsNothing);
      });
    }

    testWidgets('cancelling the name dialog creates nothing', (tester) async {
      final client = _FakeSubsonicClient(
        (method, params) =>
            method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
        songsByPath: {'sp1/Music/A.flac': 's1'},
      );

      await pumpSheet(tester, client: client, paths: ['sp1/Music/A.flac']);

      await tester.tap(find.text('New playlist…'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();

      expect(client.callsOf('createPlaylist'), isEmpty);
      expect(client.callsOf('updatePlaylist'), isEmpty);
    });

    testWidgets('a failing getSongsByPath reports the error, not success', (
      tester,
    ) async {
      final client = _FakeSubsonicClient(
        (method, params) =>
            method == 'getPlaylists' ? _okOnePlaylist() : _ok({}),
        pathError: const SubsonicException(70, 'not supported'),
      );

      await pumpSheet(tester, client: client, paths: ['sp1/Music/A.flac']);

      await tester.tap(find.text('Road Trip'));
      await tester.pumpAndSettle();

      expect(
        find.text('Could not add to playlist: not supported'),
        findsOneWidget,
      );
      expect(client.callsOf('updatePlaylist'), isEmpty);
    });
  });
}

// --- fakes ------------------------------------------------------------------

/// A [SubsonicClient] whose `call` is answered by [responder] and recorded;
/// the typed playlist methods run for real on top of the override.
///
/// [songsByPath] answers `getSongsByPath` with the given path → id map and
/// records the requested paths; [pathError] makes it throw instead.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient(
    this._responder, {
    this.songsByPath = const {},
    this.pathError,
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

  /// Thrown by `getSongsByPath` instead of answering, when set.
  final SubsonicException? pathError;

  /// Every `call` method name, in order.
  final List<String> calls = [];

  /// The params of every `call`, in order.
  final List<Map<String, dynamic>?> callParams = [];

  /// Every `getSongsByPath` request's paths, in order.
  final List<List<String>> pathCalls = [];

  /// The ids (or whatever param) seen for one method, in order.
  List<Object?> callsOf(String method) => [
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
    return _responder(method, params);
  }

  @override
  Future<Map<String, String>> getSongsByPath(List<String> paths) async {
    pathCalls.add(paths);
    final error = pathError;
    if (error != null) throw error;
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
/// hand out a Bearer header, mirroring `test/music/music_detail_views_test.dart`.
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
