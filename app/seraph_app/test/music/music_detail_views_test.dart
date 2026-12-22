import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

import 'fake_audio_player.dart';

/// A 1x1 transparent PNG, used as the "cover art" bytes the fake cover-art
/// endpoint answers with.
const _pngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8'
    'z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  // The pages carry the shared mini player, which reads the audio player.
  setUp(() => Get.put<AudioPlayerController>(FakeAudioPlayer()));
  tearDown(Get.reset);

  group('ArtistDetailView', () {
    testWidgets('lists the albums of the getArtist response', (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        expect(method, 'getArtist');
        expect(params, {'id': 'ar-1'});
        return _ok({
          'artist': {
            'id': 'ar-1',
            'name': 'Ada Lovelace',
            'album': [
              {
                'id': 'al-1',
                'name': 'Album One',
                'year': 2020,
                'songCount': 2,
                'song': [
                  {'id': 't1', 'title': 'Song A', 'duration': 125},
                  {'id': 't2', 'title': 'Song B'},
                ],
              },
              {'id': 'al-2', 'name': 'Album Two'},
            ],
          },
        });
      });

      await tester.pumpWidget(
        MaterialApp(
          home: ArtistDetailView(artistId: 'ar-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Ada Lovelace'), findsOneWidget);
      expect(find.text('Album One'), findsOneWidget);
      expect(find.text('Album Two'), findsOneWidget);
    });

    testWidgets('play-all hands over every album song, flattened in order', (
      tester,
    ) async {
      final playedAll = <List<TrackChild>>[];
      final client = _artistClient();

      await tester.pumpWidget(
        MaterialApp(
          home: ArtistDetailView(
            artistId: 'ar-1',
            client: client,
            onPlayAll: playedAll.add,
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Play all'));
      await tester.pump();

      expect(playedAll.single.map((t) => t.id), ['t1', 't2']);
    });
  });

  group('ArtistDetailView albums as getArtist sends them (no songs)', () {
    _FakeSubsonicClient songlessArtistClient() =>
        _FakeSubsonicClient((method, params) {
          switch (method) {
            case 'getArtist':
              return _ok({
                'artist': {
                  'id': 'ar-1',
                  'name': 'Ada Lovelace',
                  'album': [
                    {'id': 'al-1', 'name': 'Album One', 'songCount': 2},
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
                    {'id': 't1', 'title': 'Song A'},
                    {'id': 't2', 'title': 'Song B'},
                  ],
                },
              });
            default:
              return _ok({});
          }
        });

    testWidgets('tapping an album opens it', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: ArtistDetailView(
            artistId: 'ar-1',
            client: songlessArtistClient(),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.text('Album One'));
      await tester.pumpAndSettle();

      expect(find.byType(AlbumDetailView), findsOneWidget);
      expect(find.text('Song A'), findsOneWidget);
    });

    testWidgets('play album and play all fetch the songs first', (
      tester,
    ) async {
      final played = <(List<TrackChild>, int)>[];
      final playedAll = <List<TrackChild>>[];
      await tester.pumpWidget(
        MaterialApp(
          home: ArtistDetailView(
            artistId: 'ar-1',
            client: songlessArtistClient(),
            onPlay: (tracks, index) => played.add((tracks, index)),
            onPlayAll: playedAll.add,
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Play album'));
      await tester.pumpAndSettle();
      expect(played.single.$1.map((t) => t.id), ['t1', 't2']);
      expect(played.single.$2, 0);

      await tester.tap(find.byTooltip('Play all'));
      await tester.pumpAndSettle();
      expect(playedAll.single.map((t) => t.id), ['t1', 't2']);
    });
  });

  group('AlbumDetailView', () {
    testWidgets('renders tracks in server order and shows the cover', (
      tester,
    ) async {
      final adapter = _CoverArtAdapter();
      final client = _albumClient(dio: Dio()..httpClientAdapter = adapter);

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      final titles = tester
          .widgetList<ListTile>(find.byType(ListTile))
          .map((tile) => (tile.title! as Text).data)
          .toList();
      expect(titles, ['First', 'Second', 'Third']);

      // The cover went out through the authenticated Dio request ...
      expect(adapter.requested, hasLength(1));
      expect(adapter.requested.single.path, '/subsonic/rest/getCoverArt');
      expect(adapter.requested.single.queryParameters['id'], 'cover-1');
      // ... and decoded into an image instead of the placeholder.
      expect(find.byType(Image), findsOneWidget);
    });

    testWidgets('play actions invoke the callbacks with right tracks/index', (
      tester,
    ) async {
      final playedAll = <List<TrackChild>>[];
      final played = <(List<TrackChild>, int)>[];
      final nextUp = <TrackChild>[];
      final client = _albumClient();

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(
            albumId: 'al-1',
            client: client,
            onPlayAll: playedAll.add,
            onPlay: (tracks, index) => played.add((tracks, index)),
            onPlayNext: nextUp.add,
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Play all'));
      await tester.pump();
      expect(playedAll.single.map((t) => t.id), ['t1', 't2', 't3']);

      await tester.tap(find.text('Second'));
      await tester.pump();
      expect(played, hasLength(1));
      expect(played.single.$2, 1);
      expect(played.single.$1.map((t) => t.id), ['t1', 't2', 't3']);

      // The second track row's queue button.
      await tester.tap(find.byTooltip('Play next').at(1));
      await tester.pump();
      expect(nextUp.single.id, 't2');
    });

    testWidgets('star toggle calls star then unstar and flips the icon', (
      tester,
    ) async {
      final client = _albumClient();

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(_albumStar(Icons.star_border), findsOneWidget);

      await tester.tap(find.byTooltip('Star'));
      await tester.pumpAndSettle();
      expect(client.calls, ['getAlbum', 'star']);
      expect(client.callParams.last, {'id': 'al-1'});
      expect(_albumStar(Icons.star), findsOneWidget);

      await tester.tap(find.byTooltip('Unstar'));
      await tester.pumpAndSettle();
      expect(client.calls, ['getAlbum', 'star', 'unstar']);
      expect(client.callParams.last, {'id': 'al-1'});
      expect(_albumStar(Icons.star_border), findsOneWidget);
    });
  });

  group('starred state from the server', () {
    _FakeSubsonicClient starredClient() => _FakeSubsonicClient((method, p) {
          if (method != 'getAlbum') return _ok({});
          return _ok({
            'album': {
              'id': 'al-1',
              'name': 'Greatest',
              'starred': '2024-01-02T03:04:05Z',
              'song': [
                {
                  'id': 't1',
                  'title': 'First',
                  'starred': '2024-01-02T03:04:05Z'
                },
                {'id': 't2', 'title': 'Second'},
              ],
            },
          });
        });

    testWidgets('an already starred album opens starred and can be unstarred', (
      tester,
    ) async {
      final client = starredClient();
      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Unstar'));
      await tester.pumpAndSettle();
      expect(client.calls.last, 'unstar');
      expect(client.callParams.last, {'id': 'al-1'});
    });

    testWidgets('tracks can be starred and unstarred by id', (tester) async {
      final client = starredClient();
      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      // t1 comes starred, t2 does not.
      await tester.tap(find.byTooltip('Unstar track'));
      await tester.pumpAndSettle();
      expect(client.calls.last, 'unstar');
      expect(client.callParams.last, {'id': 't1'});

      await tester.tap(find.byTooltip('Star track').last);
      await tester.pumpAndSettle();
      expect(client.calls.last, 'star');
      expect(client.callParams.last, {'id': 't2'});
    });
  });

  group('Add to playlist', () {
    testWidgets('the album page adds every song of the album', (tester) async {
      final client = _addToListClient();

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      // The app bar's ⋮ menu carries the action now (contracts § Album
      // page); track rows have their own further down.
      await tester.tap(
        find.descendant(
          of: find.byType(AppBar),
          matching: find.byTooltip('More actions'),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('Add to playlist'));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Morning Mix'));
      await tester.pumpAndSettle();

      final updates = [
        for (var i = 0; i < client.calls.length; i++)
          if (client.calls[i] == 'updatePlaylist') client.callParams[i],
      ];
      expect(updates, [
        {
          'playlistId': 'pl-1',
          'songIdToAdd': ['t1', 't2', 't3'],
        },
      ]);
      expect(find.text('Added to "Morning Mix"'), findsOneWidget);
    });

    testWidgets('a track row adds the track with songIdToAdd', (tester) async {
      final client = _addToListClient();

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      // The 'Second' track row's overflow menu (FR-007: the action moved
      // from the inline button into the menu).
      final secondRow = find.ancestor(
        of: find.text('Second'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(
          of: secondRow,
          matching: find.byTooltip('More actions'),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('Add to playlist'));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Morning Mix'));
      await tester.pumpAndSettle();

      final updates = [
        for (var i = 0; i < client.calls.length; i++)
          if (client.calls[i] == 'updatePlaylist') client.callParams[i],
      ];
      expect(updates, [
        {
          'playlistId': 'pl-1',
          'songIdToAdd': ['t2'],
        },
      ]);
    });

    testWidgets('the New playlist option creates before adding', (
      tester,
    ) async {
      final client = _addToListClient();

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'al-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      // Through the 'Second' track row's overflow menu, not an inline
      // button (FR-007).
      final secondRow = find.ancestor(
        of: find.text('Second'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(
          of: secondRow,
          matching: find.byTooltip('More actions'),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('Add to playlist'));
      await tester.pumpAndSettle();

      await tester.tap(find.text('New playlist\u2026'));
      await tester.pumpAndSettle();

      await tester.enterText(find.byType(TextField), 'Mix');
      await tester.tap(find.text('Create'));
      await tester.pumpAndSettle();

      expect(client.callParams[client.calls.indexOf('createPlaylist')], {
        'name': 'Mix',
      });
      final updates = [
        for (var i = 0; i < client.calls.length; i++)
          if (client.calls[i] == 'updatePlaylist') client.callParams[i],
      ];
      expect(updates, [
        {
          'playlistId': 'pl-new',
          'songIdToAdd': ['t2'],
        },
      ]);
    });
  });

  group('Album app-bar menu (US3)', () {
    Future<void> openAppBarMenu(WidgetTester tester) async {
      await tester.tap(
        find.descendant(
          of: find.byType(AppBar),
          matching: find.byTooltip('More actions'),
        ),
      );
      await tester.pumpAndSettle();
    }

    testWidgets('the menu holds "Add to playlist" and "Go to artist"', (
      tester,
    ) async {
      final client = _albumMenuClient(artistId: 'ar-9');
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      await openAppBarMenu(tester);

      expect(find.text('Add to playlist'), findsOneWidget);
      expect(find.text('Go to artist'), findsOneWidget);
    });

    testWidgets('"Go to artist" opens the artist page for the album artistId', (
      tester,
    ) async {
      final client = _albumMenuClient(artistId: 'ar-9');
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      await openAppBarMenu(tester);
      await tester.tap(find.text('Go to artist'));
      await tester.pumpAndSettle();

      expect(client.callsOf('getArtist'), ['ar-9']);
      expect(find.byType(ArtistDetailView), findsOneWidget);
      expect(find.text('Ada Lovelace'), findsOneWidget);
    });

    testWidgets('"Go to artist" falls back to the first artists[] id', (
      tester,
    ) async {
      final client = _albumMenuClient(artists: const [
        {'name': 'Anonymous'},
        {'id': 'ar-8', 'name': 'Ada Lovelace'},
      ]);
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      await openAppBarMenu(tester);
      await tester.tap(find.text('Go to artist'));
      await tester.pumpAndSettle();

      expect(client.callsOf('getArtist'), ['ar-8']);
      expect(find.byType(ArtistDetailView), findsOneWidget);
    });

    testWidgets('no "Go to artist" item without any artist id', (tester) async {
      final client = _albumMenuClient();
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      await openAppBarMenu(tester);

      expect(find.text('Go to artist'), findsNothing);
      expect(find.text('Add to playlist'), findsOneWidget);
    });
  });

  group('Album page Share (US6, T048)', () {
    /// An album whose tracks carry the Space paths, MIME types and sizes
    /// the Share targets are built from (research.md R12).
    _FakeSubsonicClient shareAlbumClient() => _FakeSubsonicClient(
          (method, params) {
            if (method != 'getAlbum') return _ok({});
            return _ok({
              'album': {
                'id': 'al-1',
                'name': 'Greatest',
                'artist': 'Ada Lovelace',
                'song': [
                  {
                    'id': 't1',
                    'title': 'First',
                    'path': 'space-a/first.flac',
                    'contentType': 'audio/flac',
                    'size': 100,
                  },
                  {
                    'id': 't2',
                    'title': 'Second',
                    'path': 'space-a/second.flac',
                    'contentType': 'audio/flac',
                    'size': 200,
                  },
                  {
                    'id': 't3',
                    'title': 'Third',
                    'path': 'space-a/third.flac',
                    'contentType': 'audio/flac',
                    'size': 300,
                  },
                ],
              },
            });
          },
        );

    Future<void> pumpAlbum(
      WidgetTester tester,
      _FakeSubsonicClient client,
    ) async {
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();
    }

    setUp(() {
      recordOpenedSheets = true;
      openedSheets.clear();
      openedSheetDefaultTitles.clear();
    });

    tearDown(() {
      recordOpenedSheets = false;
      openedSheets.clear();
      openedSheetDefaultTitles.clear();
    });

    testWidgets('the app bar has a Share button', (tester) async {
      await pumpAlbum(tester, shareAlbumClient());

      expect(find.byIcon(Icons.share), findsOneWidget);
      expect(find.byTooltip('Share'), findsOneWidget);
    });

    testWidgets('Share opens the sheet with one target per album Track and '
        'the album name as the default link title (T049)', (tester) async {
      await pumpAlbum(tester, shareAlbumClient());

      await tester.tap(find.byTooltip('Share'));
      await tester.pumpAndSettle();

      final targets = openedSheets.single;
      expect(targets.map((t) => t.name), ['first.flac', 'second.flac', 'third.flac']);
      expect(targets.map((t) => t.serverPath), [
        'space-a/first.flac',
        'space-a/second.flac',
        'space-a/third.flac',
      ]);
      expect(targets.map((t) => t.mimeType), everyElement('audio/flac'));
      expect(targets.map((t) => t.size), [100, 200, 300]);
      // R12: the share link defaults its title to the album name.
      expect(openedSheetDefaultTitles.single, 'Greatest');

      // US6-AS2: the sheet behaves as a multi-selection - Send (Android)
      // and Share link, no Open with.
      expect(find.text('Send 3 files'), findsOneWidget);
      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('Open with…'), findsNothing);
      expect(find.text('Open in new tab'), findsNothing);
    });

    testWidgets('Share is disabled when the album has no tracks',
        (tester) async {
      final client = _FakeSubsonicClient((method, params) => _ok({
            'album': {
              'id': 'al-1',
              'name': 'Empty',
            },
          }));
      await pumpAlbum(tester, client);

      final button = tester.widget<IconButton>(find
          .ancestor(
            of: find.byIcon(Icons.share),
            matching: find.byType(IconButton),
          )
          .first);
      expect(button.onPressed, isNull);
      expect(openedSheets, isEmpty);
    });

    testWidgets('the artist page has no Share button (FR-023a)',
        (tester) async {
      final client = _FakeSubsonicClient((method, params) => _ok({
            'artist': {
              'id': 'ar-1',
              'name': 'Ada Lovelace',
              'album': <Map<String, dynamic>>[],
            },
          }));
      await tester.pumpWidget(
        MaterialApp(
          home: ArtistDetailView(artistId: 'ar-1', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byTooltip('Share'), findsNothing);
      expect(find.byIcon(Icons.share), findsNothing);
    });
  });

  group('Album header scrolling (US4)', () {
    _FakeSubsonicClient bigAlbumClient({int tracks = 40}) =>
        _FakeSubsonicClient((method, params) {
          if (method != 'getAlbum') return _ok({});
          return _ok({
            'album': {
              'id': 'al-1',
              'name': 'Long Album',
              'songCount': tracks,
              'song': [
                for (var i = 1; i <= tracks; i++)
                  {'id': 't$i', 'title': 'Track $i'},
              ],
            },
          });
        });

    testWidgets('dragging scrolls the header away while the app bar stays', (
      tester,
    ) async {
      final client = bigAlbumClient();
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      expect(find.byType(SubsonicCoverArt), findsOneWidget);

      await tester.drag(find.byType(ListView), const Offset(0, -600));
      await tester.pumpAndSettle();

      // The cover is off screen — or the list disposed it entirely.
      final covers = find.byType(SubsonicCoverArt);
      if (covers.evaluate().isNotEmpty) {
        expect(tester.getRect(covers.first).bottom, lessThanOrEqualTo(0));
      }

      // The app bar stayed put, and the list is down among the tracks.
      expect(find.byType(AppBar), findsOneWidget);
      expect(tester.getRect(find.byType(AppBar)).top, 0);
      expect(find.text('Track 1'), findsNothing);
      var visibleTracks = 0;
      for (var i = 1; i <= 40; i++) {
        if (find.text('Track $i').evaluate().isNotEmpty) visibleTracks++;
      }
      expect(visibleTracks, greaterThan(0));
    });

    testWidgets('a highlighted track far down the album is scrolled into view',
        (
      tester,
    ) async {
      final client = bigAlbumClient();
      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(
            albumId: 'al-1',
            client: client,
            highlightTrackId: 't35',
          ),
        ),
      );
      await tester.pumpAndSettle();

      final highlighted = find.byWidgetPredicate(
        (widget) => widget is ListTile && widget.selected,
      );
      expect(highlighted, findsOneWidget);
      expect(
        find.descendant(
          of: highlighted,
          matching: find.text('Track 35'),
        ),
        findsOneWidget,
      );

      final screenHeight =
          tester.view.physicalSize.height / tester.view.devicePixelRatio;
      final rect = tester.getRect(find.text('Track 35'));
      expect(rect.top, greaterThanOrEqualTo(0));
      expect(rect.bottom, lessThanOrEqualTo(screenHeight));
    });

    testWidgets('an empty album shows the header and "No tracks"', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        if (method != 'getAlbum') return _ok({});
        return _ok({
          'album': {'id': 'al-1', 'name': 'Nothing', 'songCount': 0},
        });
      });
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      expect(find.byType(SubsonicCoverArt), findsOneWidget);
      expect(find.text('No tracks'), findsOneWidget);
    });

    testWidgets(
        'SC-003: at 360 px, scrolling past the header reveals at '
        'least 50% more track rows', (tester) async {
      tester.view.physicalSize = const Size(360, 640);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      const trackCount = 40;
      final client = bigAlbumClient();
      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      int fullyVisibleRows() {
        final height =
            tester.view.physicalSize.height / tester.view.devicePixelRatio;
        var count = 0;
        for (var i = 1; i <= trackCount; i++) {
          final found = find.text('Track $i');
          if (found.evaluate().isEmpty) continue;
          final rect = tester.getRect(found);
          if (rect.top >= 0 && rect.bottom <= height) count++;
        }
        return count;
      }

      // Rows above the fold with the header in place.
      final before = fullyVisibleRows();
      expect(before, greaterThan(0));

      // Scroll exactly past the header: jump so the header's bottom edge
      // meets the top of the list viewport, the cleanest position after
      // the header. The info line ends the header; its bottom padding is
      // the 8px of the surrounding Padding.
      final listTop = tester.getRect(find.byType(ListView)).top;
      final headerBottom =
          tester.getRect(find.text('$trackCount songs')).bottom + 8;
      tester
          .state<ScrollableState>(find.byType(Scrollable).last)
          .position
          .jumpTo(headerBottom - listTop);
      await tester.pumpAndSettle();

      final after = fullyVisibleRows();
      expect(after, greaterThanOrEqualTo((before * 1.5).ceil()));
    });
  });

  group('phone-width rows (US2)', () {
    testWidgets(
        'at 360 px an album track row has exactly three trailing '
        'buttons and a 25-character title is not ellipsized', (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      const title = 'My Very Long Track Title!'; // exactly 25 characters
      expect(title.length, 25);

      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getAlbum') {
          return _ok({
            'album': {
              'id': 'al-1',
              'name': 'Greatest',
              'song': [
                {'id': 't1', 'title': title},
              ],
            },
          });
        }
        return _ok({});
      });

      await tester.pumpWidget(
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      final row = find.ancestor(
        of: find.text(title),
        matching: find.byType(ListTile),
      );

      // FR-008: Star, Play next and the overflow menu, no more.
      final trailingButtons = find.descendant(
        of: row,
        matching: find.byWidgetPredicate(
          // The PopupMenuButton renders an IconButton inside itself; count
          // the menu once, as the PopupMenuButton.
          (w) =>
              (w is IconButton && w.tooltip != 'More actions') ||
              w is PopupMenuButton,
        ),
      );
      expect(trailingButtons, findsNWidgets(3));

      // SC-006: the 25-character title is fully rendered, not truncated.
      final titleRender = tester.renderObject<RenderParagraph>(
        find.descendant(of: row, matching: find.text(title)),
      );
      expect(titleRender.didExceedMaxLines, isFalse);
    });
  });

  group('track overflow navigation (US1)', () {
    testWidgets('album row menu offers Go to folder only and opens the folder',
        (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getAlbum':
            return _ok({
              'album': {
                'id': 'al-1',
                'name': 'Greatest',
                'song': [
                  {'id': 't1', 'title': 'First', 'parent': 'dir-9'},
                ],
              },
            });
          case 'getMusicDirectory':
            expect(params, {'id': 'dir-9'});
            return _ok({
              'directory': {
                'id': 'dir-9',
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
        MaterialApp(home: AlbumDetailView(albumId: 'al-1', client: client)),
      );
      await tester.pumpAndSettle();

      final row = find.ancestor(
        of: find.text('First'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(of: row, matching: find.byTooltip('More actions')),
      );
      await tester.pumpAndSettle();

      expect(find.text('Go to folder'), findsOneWidget);
      expect(find.text('Go to album'), findsNothing);

      await tester.tap(find.text('Go to folder'));
      await tester.pumpAndSettle();

      expect(find.byType(FolderDetailView), findsOneWidget);
      expect(client.callsOf('getMusicDirectory'), ['dir-9']);
      // The folder lists the track among its contents.
      expect(
        find.descendant(
          of: find.byType(FolderDetailView),
          matching: find.text('First'),
        ),
        findsOneWidget,
      );

      // Back returns to the album page (FR-006).
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.byType(FolderDetailView), findsNothing);
      expect(
        find.descendant(
          of: find.byType(AlbumDetailView),
          matching: find.text('First'),
        ),
        findsOneWidget,
      );
    });

    testWidgets(
        'folder row menu offers Go to album only and opens the album '
        'with the track highlighted', (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        switch (method) {
          case 'getMusicDirectory':
            return _ok({
              'directory': {
                'id': 'root',
                'name': 'Music',
                'child': [
                  {
                    'id': 'a1',
                    'title': 'Alpha',
                    'isDir': false,
                    'albumId': 'al-9',
                  },
                ],
              },
            });
          case 'getAlbum':
            expect(params, {'id': 'al-9'});
            return _ok({
              'album': {
                'id': 'al-9',
                'name': 'Album Nine',
                'song': [
                  {'id': 'a1', 'title': 'Alpha'},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(
        MaterialApp(
            home: FolderDetailView(directoryId: 'root', client: client)),
      );
      await tester.pumpAndSettle();

      final row = find.ancestor(
        of: find.text('Alpha'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(of: row, matching: find.byTooltip('More actions')),
      );
      await tester.pumpAndSettle();

      expect(find.text('Go to album'), findsOneWidget);
      expect(find.text('Go to folder'), findsNothing);

      await tester.tap(find.text('Go to album'));
      await tester.pumpAndSettle();

      expect(find.byType(AlbumDetailView), findsOneWidget);
      expect(client.callsOf('getAlbum'), ['al-9']);
      // The originating track is highlighted on the album page (FR-004).
      final albumRow = tester.widget<ListTile>(
        find.descendant(
          of: find.byType(AlbumDetailView),
          matching: find.byType(ListTile),
        ),
      );
      expect(albumRow.selected, isTrue);

      // Back returns to the folder page (FR-006).
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.byType(AlbumDetailView), findsNothing);
      expect(find.text('Alpha'), findsOneWidget);
    });
  });

  group('TrackMenuButton', () {
    const fullTrack = TrackChild(
      id: 't1',
      title: 'First',
      albumId: 'al-1',
      parent: 'dir-1',
    );

    Future<void> pumpMenu(
      WidgetTester tester, {
      required TrackChild track,
      bool showPlayNext = true,
      bool showGoToAlbum = true,
      bool showGoToFolder = true,
      PlayNextHandler? onPlayNext,
    }) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: TrackMenuButton(
              track: track,
              client: _FakeSubsonicClient((method, params) => _ok({})),
              showPlayNext: showPlayNext,
              showGoToAlbum: showGoToAlbum,
              showGoToFolder: showGoToFolder,
              onPlayNext: onPlayNext,
            ),
          ),
        ),
      );
      await tester.tap(find.byTooltip('More actions'));
      await tester.pumpAndSettle();
    }

    testWidgets('shows every item when every flag and field is present', (
      tester,
    ) async {
      await pumpMenu(tester, track: fullTrack, onPlayNext: (_) {});

      expect(find.text('Play next'), findsOneWidget);
      expect(find.text('Add to playlist'), findsOneWidget);
      expect(find.text('Go to album'), findsOneWidget);
      expect(find.text('Go to folder'), findsOneWidget);
    });

    testWidgets('"Go to album" hides when albumId is null', (tester) async {
      await pumpMenu(
        tester,
        track: const TrackChild(id: 't1', title: 'x', parent: 'dir-1'),
      );

      expect(find.text('Go to album'), findsNothing);
      expect(find.text('Go to folder'), findsOneWidget);
    });

    testWidgets('"Go to album" hides when showGoToAlbum is false', (
      tester,
    ) async {
      await pumpMenu(
        tester,
        track: fullTrack,
        showGoToAlbum: false,
      );

      expect(find.text('Go to album'), findsNothing);
      expect(find.text('Go to folder'), findsOneWidget);
    });

    testWidgets('"Go to folder" hides when parent is null', (tester) async {
      await pumpMenu(
        tester,
        track: const TrackChild(id: 't1', title: 'x', albumId: 'al-1'),
      );

      expect(find.text('Go to folder'), findsNothing);
      expect(find.text('Go to album'), findsOneWidget);
    });

    testWidgets('"Go to folder" hides when showGoToFolder is false', (
      tester,
    ) async {
      await pumpMenu(tester, track: fullTrack, showGoToFolder: false);

      expect(find.text('Go to folder'), findsNothing);
      expect(find.text('Go to album'), findsOneWidget);
    });

    testWidgets('"Add to playlist" hides without a track id', (tester) async {
      await pumpMenu(
        tester,
        track: const TrackChild(title: 'x', albumId: 'al-1'),
      );

      expect(find.text('Add to playlist'), findsNothing);
    });

    testWidgets('"Play next" calls the handler', (tester) async {
      final nextUp = <TrackChild>[];
      await pumpMenu(
        tester,
        track: fullTrack,
        onPlayNext: nextUp.add,
      );

      await tester.tap(find.text('Play next'));
      await tester.pumpAndSettle();

      expect(nextUp.single.id, 't1');
    });

    testWidgets('"Play next" hides when showPlayNext is false', (
      tester,
    ) async {
      await pumpMenu(
        tester,
        track: fullTrack,
        showPlayNext: false,
        onPlayNext: (_) {},
      );

      expect(find.text('Play next'), findsNothing);
      expect(find.text('Add to playlist'), findsOneWidget);
    });
  });

  group('FolderDetailView', () {
    testWidgets('songs show their cover art', (tester) async {
      final adapter = _CoverArtAdapter();
      final client = _FakeSubsonicClient(
        (method, p) => _ok({
          'directory': {
            'id': 'root',
            'name': 'Music',
            'child': [
              {
                'id': 't1',
                'title': 'Alpha',
                'isDir': false,
                'coverArt': 'cover-9',
              },
            ],
          },
        }),
        dio: Dio()..httpClientAdapter = adapter,
      );
      await tester.pumpWidget(
        MaterialApp(
          home: FolderDetailView(directoryId: 'root', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(adapter.requested.single.queryParameters['id'], 'cover-9');
      expect(find.byType(Image), findsOneWidget);
    });

    testWidgets('tapping a directory row loads its children', (tester) async {
      final client = _folderClient();

      await tester.pumpWidget(
        MaterialApp(
          home: FolderDetailView(directoryId: 'root', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Alpha'), findsOneWidget);
      expect(find.text('Subfolder'), findsOneWidget);
      expect(client.callsOf('getMusicDirectory'), ['root']);

      await tester.tap(find.text('Subfolder'));
      await tester.pumpAndSettle();

      expect(client.callsOf('getMusicDirectory'), ['root', 'sub']);
      expect(find.text('Slow Song'), findsOneWidget);

      // The back button steps up a level without leaving the page.
      await tester.tap(find.byTooltip('Back'));
      await tester.pumpAndSettle();
      expect(find.text('Alpha'), findsOneWidget);
    });

    testWidgets('play actions use the folder audio tracks in order', (
      tester,
    ) async {
      final playedAll = <List<TrackChild>>[];
      final played = <(List<TrackChild>, int)>[];
      final nextUp = <TrackChild>[];
      final client = _folderClient();

      await tester.pumpWidget(
        MaterialApp(
          home: FolderDetailView(
            directoryId: 'root',
            client: client,
            onPlayAll: playedAll.add,
            onPlay: (tracks, index) => played.add((tracks, index)),
            onPlayNext: nextUp.add,
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Play all'));
      await tester.pump();
      // Directories are excluded from the play list; only 'Alpha' remains.
      expect(playedAll.single.map((t) => t.id), ['a1']);

      await tester.tap(find.text('Alpha'));
      await tester.pump();
      expect(played.single.$2, 0);
      expect(played.single.$1.map((t) => t.id), ['a1']);

      await tester.tap(find.byTooltip('Play next'));
      await tester.pump();
      expect(nextUp.single.id, 'a1');
    });

    testWidgets('a tapped track keeps its position after rows are rebuilt', (
      tester,
    ) async {
      final played = <int>[];
      final client = _FakeSubsonicClient((method, params) => _ok({
            'directory': {
              'id': 'root',
              'name': 'Music',
              'child': [
                {'id': 'sub', 'title': 'Subfolder', 'isDir': true},
                for (var i = 0; i < 40; i++)
                  {'id': 't$i', 'title': 'Track $i', 'isDir': false},
              ],
            },
          }));
      await tester.pumpWidget(
        MaterialApp(
          home: FolderDetailView(
            directoryId: 'root',
            client: client,
            onPlay: (tracks, index) => played.add(index),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // scrolling away and back builds the same rows a second time
      await tester.drag(find.byType(ListView), const Offset(0, -2000));
      await tester.pumpAndSettle();
      await tester.drag(find.byType(ListView), const Offset(0, 2000));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Track 2'));

      expect(played, [2]);
    });
  });

  group('error handling', () {
    testWidgets('a SubsonicException renders an error state, not a crash', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        // Not code 70: that one is the deep link's "No longer available"
        // state (see test/music/music_routes_test.dart); any other failure
        // keeps the server message plus retry.
        throw const SubsonicException(2, "Couldn't find album");
      });

      await tester.pumpWidget(
        MaterialApp(
          home: AlbumDetailView(albumId: 'missing', client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text("Couldn't find album"), findsOneWidget);
      expect(find.text('Retry'), findsOneWidget);
    });
  });
}

// --- fixtures ---------------------------------------------------------------

_FakeSubsonicClient _artistClient() => _FakeSubsonicClient((method, params) {
      expect(method, 'getArtist');
      return _ok({
        'artist': {
          'id': 'ar-1',
          'name': 'Ada Lovelace',
          'album': [
            {
              'id': 'al-1',
              'name': 'Album One',
              'song': [
                {'id': 't1', 'title': 'Song A'},
                {'id': 't2', 'title': 'Song B'},
              ],
            },
          ],
        },
      });
    });

/// The album-level star icon (the app bar one), not a track row's.
Finder _albumStar(IconData icon) =>
    find.descendant(of: find.byType(AppBar), matching: find.byIcon(icon));

_FakeSubsonicClient _albumClient({Dio? dio}) =>
    _FakeSubsonicClient((method, params) {
      if (method != 'getAlbum') {
        // star/unstar and anything else: a plain ok reply.
        return _ok({});
      }
      expect(params, {'id': 'al-1'});
      return _ok({
        'album': {
          'id': 'al-1',
          'name': 'Greatest',
          'artist': 'Ada Lovelace',
          'year': 1999,
          'songCount': 3,
          'duration': 400,
          'coverArt': 'cover-1',
          'song': [
            {
              'id': 't1',
              'title': 'First',
              'track': 1,
              'duration': 100,
              'artist': 'Ada Lovelace',
            },
            {'id': 't2', 'title': 'Second', 'track': 2},
            {'id': 't3', 'title': 'Third', 'track': 3},
          ],
        },
      });
    }, dio: dio);

/// An album client for the app-bar menu tests: one track, plus whatever
/// artist references [artistId]/[artists] say. `getArtist` records its id.
_FakeSubsonicClient _albumMenuClient({
  String? artistId,
  List<Map<String, String>>? artists,
}) =>
    _FakeSubsonicClient((method, params) {
      switch (method) {
        case 'getAlbum':
          return _ok({
            'album': {
              'id': 'al-1',
              'name': 'Greatest',
              if (artistId != null) 'artistId': artistId,
              if (artists != null) 'artists': artists,
              'song': [
                {'id': 't1', 'title': 'First'},
              ],
            },
          });
        case 'getArtist':
          return _ok({
            'artist': {'id': params?['id'], 'name': 'Ada Lovelace'},
          });
        default:
          return _ok({});
      }
    });

_FakeSubsonicClient _folderClient() => _FakeSubsonicClient((method, params) {
      expect(method, 'getMusicDirectory');
      switch (params?['id']) {
        case 'root':
          return _ok({
            'directory': {
              'id': 'root',
              'name': 'Music',
              'child': [
                {'id': 'sub', 'title': 'Subfolder', 'isDir': true},
                {'id': 'a1', 'title': 'Alpha', 'duration': 60},
              ],
            },
          });
        case 'sub':
          return _ok({
            'directory': {
              'id': 'sub',
              'name': 'Subfolder',
              'child': [
                {'id': 's1', 'title': 'Slow Song', 'duration': 90},
              ],
            },
          });
        default:
          return _ok({
            'directory': {'id': '${params?['id']}', 'name': ''},
          });
      }
    });

// --- fixtures (playlist) ------------------------------------------------------

/// An album client that also answers the playlist calls of the
/// Add-to-playlist sheet and flow.
_FakeSubsonicClient _addToListClient() => _FakeSubsonicClient((method, params) {
      switch (method) {
        case 'getPlaylists':
          return _ok({
            'playlists': {
              'playlist': [
                {'id': 'pl-1', 'name': 'Morning Mix', 'songCount': 5},
              ],
            },
          });
        case 'createPlaylist':
          return _ok({
            'playlist': {'id': 'pl-new', 'name': '${params?['name']}'},
          });
        case 'updatePlaylist':
          return _ok({});
        default:
          return _albumResponder(method, params);
      }
    });

Map<String, dynamic> _albumResponder(
  String method,
  Map<String, dynamic>? params,
) {
  if (method != 'getAlbum') {
    // star/unstar and anything else: a plain ok reply.
    return _ok({});
  }
  expect(params, {'id': 'al-1'});
  return _ok({
    'album': {
      'id': 'al-1',
      'name': 'Greatest',
      'artist': 'Ada Lovelace',
      'songCount': 3,
      'song': [
        {'id': 't1', 'title': 'First', 'track': 1},
        {'id': 't2', 'title': 'Second', 'track': 2},
        {'id': 't3', 'title': 'Third', 'track': 3},
      ],
    },
  });
}

// --- fakes ------------------------------------------------------------------

/// A [SubsonicClient] whose `call` is answered by [responder] and recorded;
/// `dio` still works for real requests (cover art), via an injected adapter.
class _FakeSubsonicClient extends SubsonicClient {
  _FakeSubsonicClient(this._responder, {Dio? dio})
      : super(
          _FakeSettingsController('http://server.example.com'),
          _FakeLoginController(),
          dio: dio ?? Dio(),
        );

  final Map<String, dynamic> Function(
    String method,
    Map<String, dynamic>? params,
  ) _responder;

  /// Every `call` method name, in order.
  final List<String> calls = [];

  /// The params of every `call`, in order.
  final List<Map<String, dynamic>?> callParams = [];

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
}

/// Answers every request with the 1x1 PNG and records the requested URIs.
class _CoverArtAdapter implements HttpClientAdapter {
  final List<Uri> requested = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requested.add(options.uri);
    return ResponseBody.fromBytes(
      base64Decode(_pngBase64),
      200,
      headers: {
        Headers.contentTypeHeader: ['image/png'],
      },
    );
  }

  @override
  void close({bool force = false}) {}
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
