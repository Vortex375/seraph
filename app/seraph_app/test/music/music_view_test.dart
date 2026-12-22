import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_playback.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';

import 'fake_audio_player.dart';
import 'fake_share_controller.dart';

/// Wraps [payload] into the envelope contents `SubsonicClient.call` returns.
Map<String, dynamic> _ok(Map<String, dynamic> payload) => {
      'status': 'ok',
      ...payload,
    };

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late FakeAudioPlayer player;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    Get.put<ShareController>(FakeShareController());
    player = FakeAudioPlayer();
    Get.put<AudioPlayerController>(player);
    Get.put(MusicPlayback());
  });
  tearDown(Get.reset);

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
          case 'getStarred2':
            return _ok({'starred2': {}});
          default:
            throw StateError('unexpected call: $method');
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();

      // The Starred tab is the initial one; it fetches starred + recent.
      expect(client.callsOf('getStarred2'), hasLength(1));
      expect(client.callParamsOf('getAlbumList2').single?['type'], 'recent');

      // Switching tabs issues the matching call and renders its list.
      await tester.tap(find.text('Artists'));
      await tester.pumpAndSettle();
      expect(find.text('Ada Lovelace'), findsOneWidget);
      expect(client.callsOf('getArtists'), hasLength(1));

      await tester.tap(find.text('Albums'));
      await tester.pumpAndSettle();
      expect(find.text('Album One'), findsOneWidget);
      expect(find.text('Album Two'), findsOneWidget);
      expect(
        client
            .callParamsOf('getAlbumList2')
            .singleWhere((p) => p?['type'] == 'alphabeticalByName'),
        {'type': 'alphabeticalByName', 'size': 500, 'offset': 0},
      );

      await tester.tap(find.text('Years'));
      await tester.pumpAndSettle();
      expect(
        client.callParamsOf('getAlbumList2').map((p) => p?['type']),
        contains('byYear'),
      );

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
    testWidgets('typing shows debounced search3 results while typing', (
      tester,
    ) async {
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
      // No search field until the app-bar button opens it.
      expect(find.byType(TextField), findsNothing);

      await tester.tap(find.byTooltip('Search music'));
      await tester.pumpAndSettle();
      // The tab bar hides while the search is open.
      expect(find.byType(TabBar), findsNothing);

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

      // Closing the search removes the field and keeps the tabs.
      await tester.enterText(find.byType(TextField), 'ada');
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Close search'));
      await tester.pumpAndSettle();
      expect(find.byType(TextField), findsNothing);
      expect(find.text('Ada Lovelace'), findsNothing);
      expect(find.byType(TabBar), findsOneWidget);
      expect(find.byType(TabBarView), findsOneWidget);
    });
  });

  group('MusicView Starred tab', () {
    Map<String, dynamic> respond(String method, Map<String, dynamic>? params) {
      switch (method) {
        case 'getMusicFolders':
          return _ok({
            'musicFolders': {
              'musicFolder': [
                {'id': 1, 'name': 'Music'},
              ],
            },
          });
        case 'getStarred2':
          return _ok({
            'starred2': {
              'album': [
                {'id': 'al-9', 'name': 'Starred Album', 'artist': 'Ada'},
              ],
              'song': [
                {'id': 't9', 'title': 'Starred Song', 'artist': 'Ada'},
              ],
            },
          });
        case 'getAlbumList2':
          expect(params?['type'], 'recent');
          return _ok({
            'albumList2': {
              'album': [
                {'id': 'al-8', 'name': 'Recent Album'},
              ],
            },
          });
        case 'getAlbum':
          return _ok({
            'album': {'id': params?['id'], 'name': 'Starred Album', 'song': []},
          });
        default:
          return _ok({});
      }
    }

    testWidgets('is the default and lists starred and recently played items', (
      tester,
    ) async {
      final client = _FakeSubsonicClient(respond);
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();

      expect(find.text('Starred albums'), findsOneWidget);
      expect(find.text('Starred Album'), findsOneWidget);
      expect(find.text('Starred tracks'), findsOneWidget);
      expect(find.text('Starred Song'), findsOneWidget);
      expect(find.text('Recently played'), findsOneWidget);
      expect(find.text('Recent Album'), findsOneWidget);

      // A starred album opens its detail page.
      await tester.tap(find.text('Starred Album'));
      await tester.pumpAndSettle();
      expect(client.callsOf('getAlbum'), ['al-9']);
    });

    testWidgets('shows the empty state when nothing is starred or played', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getMusicFolders') {
          return _ok({
            'musicFolders': {
              'musicFolder': [
                {'id': 1, 'name': 'Music'},
              ],
            },
          });
        }
        return _ok({});
      });
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();

      expect(find.text('Nothing here yet.'), findsOneWidget);
      expect(client.callsOf('getStarred2'), hasLength(1));
    });
  });

  group('MusicView search navigation', () {
    testWidgets('artist and album results open their detail pages', (
      tester,
    ) async {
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
            return _ok({
              'searchResult3': {
                'artist': [
                  {'id': 'ar-1', 'name': 'Ada Lovelace'},
                ],
                'album': [
                  {'id': 'al-1', 'name': 'Greatest Hits', 'artist': 'Ada'},
                ],
              },
            });
          case 'getArtist':
            return _ok({
              'artist': {'id': 'ar-1', 'name': 'Ada Lovelace', 'album': []},
            });
          case 'getAlbum':
            return _ok({
              'album': {'id': 'al-1', 'name': 'Greatest Hits', 'song': []},
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Search music'));
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'ada');
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Ada Lovelace'));
      await tester.pumpAndSettle();
      expect(client.callsOf('getArtist'), ['ar-1']);
      await tester.pageBack();
      await tester.pumpAndSettle();

      await tester.tap(find.text('Greatest Hits'));
      await tester.pumpAndSettle();
      expect(client.callsOf('getAlbum'), ['al-1']);
    });
  });

  group('MusicView track overflow navigation (US1)', () {
    testWidgets(
        'a search result track goes to its album highlighted, and '
        'back returns to the same results', (tester) async {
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
            return _ok({
              'searchResult3': {
                'song': [
                  {
                    'id': 't1',
                    'title': 'Analytical Engine',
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
                'name': 'Greatest Hits',
                'song': [
                  {'id': 't1', 'title': 'Analytical Engine'},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Search music'));
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'ada');
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();
      expect(find.text('Analytical Engine'), findsOneWidget);

      final row = find.ancestor(
        of: find.text('Analytical Engine'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(of: row, matching: find.byTooltip('More actions')),
      );
      await tester.pumpAndSettle();

      expect(find.text('Go to album'), findsOneWidget);
      expect(find.text('Go to folder'), findsOneWidget);
      await tester.tap(find.text('Go to album'));
      await tester.pumpAndSettle();

      expect(find.byType(AlbumDetailView), findsOneWidget);
      expect(client.callsOf('getAlbum'), ['al-1']);
      // The originating track is highlighted (FR-004).
      final albumRow = tester.widget<ListTile>(
        find.descendant(
          of: find.byType(AlbumDetailView),
          matching: find.byType(ListTile),
        ),
      );
      expect(albumRow.selected, isTrue);

      // Back restores the search results as they were (FR-006, US1-AS3).
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.byType(AlbumDetailView), findsNothing);
      expect(find.text('Analytical Engine'), findsOneWidget);
      expect(
        tester.widget<TextField>(find.byType(TextField)).controller?.text,
        'ada',
      );
      expect(client.callsOf('search3'), hasLength(1));
    });

    testWidgets(
        'the search track menu queues Play next and opens the '
        'add-to-playlist sheet', (tester) async {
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
            return _ok({
              'searchResult3': {
                'song': [
                  {
                    'id': 't1',
                    'title': 'Analytical Engine',
                    'path': 'spc-1/music/first.flac',
                    'albumId': 'al-1',
                  },
                ],
              },
            });
          case 'getPlaylists':
            return _ok({
              'playlists': {
                'playlist': [
                  {'id': 'pl-1', 'name': 'Morning Mix'},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Search music'));
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'ada');
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pumpAndSettle();

      final row = find.ancestor(
        of: find.text('Analytical Engine'),
        matching: find.byType(ListTile),
      );
      Future<void> openMenu() async {
        await tester.tap(
          find.descendant(
            of: row,
            matching: find.byTooltip('More actions'),
          ),
        );
        await tester.pumpAndSettle();
      }

      // Play next queues the track with playNext: true, the same effect the
      // inline button had before (FR-007, US2-AS4).
      await openMenu();
      await tester.tap(find.text('Play next'));
      await tester.pumpAndSettle();
      expect(player.enqueues, hasLength(1));
      expect(player.enqueues.single.$2, isTrue);
      expect(player.enqueues.single.$1, ['spc-1/music/first.flac']);

      // Add to playlist opens the existing sheet (FR-007, US2-AS4).
      await openMenu();
      await tester.tap(find.text('Add to playlist'));
      await tester.pumpAndSettle();
      expect(find.text('Morning Mix'), findsOneWidget);
    });

    testWidgets('a Starred track goes to the folder holding its file', (
      tester,
    ) async {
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
          case 'getStarred2':
            return _ok({
              'starred2': {
                'song': [
                  {
                    'id': 't9',
                    'title': 'Starred Song',
                    'artist': 'Ada',
                    'parent': 'dir-9',
                  },
                ],
              },
            });
          case 'getMusicDirectory':
            expect(params, {'id': 'dir-9'});
            return _ok({
              'directory': {
                'id': 'dir-9',
                'name': 'Music Folder',
                'child': [
                  {'id': 't9', 'title': 'Starred Song', 'isDir': false},
                ],
              },
            });
          default:
            return _ok({});
        }
      });

      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      expect(find.text('Starred Song'), findsOneWidget);

      final row = find.ancestor(
        of: find.text('Starred Song'),
        matching: find.byType(ListTile),
      );
      await tester.tap(
        find.descendant(of: row, matching: find.byTooltip('More actions')),
      );
      await tester.pumpAndSettle();

      expect(find.text('Go to album'), findsNothing);
      expect(find.text('Go to folder'), findsOneWidget);
      await tester.tap(find.text('Go to folder'));
      await tester.pumpAndSettle();

      expect(find.byType(FolderDetailView), findsOneWidget);
      expect(client.callsOf('getMusicDirectory'), ['dir-9']);
      expect(
        find.descendant(
          of: find.byType(FolderDetailView),
          matching: find.text('Starred Song'),
        ),
        findsOneWidget,
      );

      // Back returns to the Starred tab (FR-006).
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.text('Starred Song'), findsOneWidget);
    });
  });

  group('MusicView playback', () {
    testWidgets(
      'playing an album hands Space paths and the index to the player',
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
            case 'getAlbumList2':
              return _ok({
                'albumList2': {
                  'album': [
                    {'id': 'al-1', 'name': 'Greatest', 'artist': 'Ada'},
                  ],
                },
              });
            case 'getAlbum':
              return _ok({
                'album': {
                  'id': 'al-1',
                  'name': 'Greatest',
                  'song': [
                    {
                      'id': 't1',
                      'title': 'First',
                      'path': 'spc-1/music/first.flac',
                    },
                    {
                      'id': 't2',
                      'title': 'Second',
                      'path': 'spc-1/music/second.flac',
                    },
                  ],
                },
              });
            default:
              return _ok({});
          }
        });
        Get.put<SubsonicClient>(client);

        await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
        await tester.pumpAndSettle();

        await tester.tap(find.text('Albums'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Greatest'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Second'));
        await tester.pump();

        const paths = ['spc-1/music/first.flac', 'spc-1/music/second.flac'];
        expect(player.playlists, hasLength(1));
        expect(player.playlists.single.$1, paths);
        expect(player.playlists.single.$2, 1);

        await tester.pageBack();
        await tester.pumpAndSettle();
        await tester.tap(find.byTooltip('Play album'));
        await tester.pump();

        expect(player.playlists.last.$1, paths);
        expect(player.playlists.last.$2, 0);
      },
    );
  });

  group('MusicView browsing', () {
    Map<String, dynamic> respond(String method, Map<String, dynamic>? params) {
      switch (method) {
        case 'getMusicFolders':
          return _ok({
            'musicFolders': {
              'musicFolder': [
                {'id': 1, 'name': 'Music'},
              ],
            },
          });
        case 'getGenres':
          return _ok({
            'genres': {
              'genre': [
                {'value': 'Rock', 'songCount': 5},
              ],
            },
          });
        case 'getAlbumList2':
          final offset = params?['offset'] as int? ?? 0;
          final size = params?['size'] as int;
          const all = 60;
          return _ok({
            'albumList2': {
              'album': [
                for (var i = offset; i < all && i < offset + size; i++)
                  {'id': 'al-$i', 'name': 'Album $i', 'year': 2000 + i % 20},
              ],
            },
          });
        case 'getPlaylists':
          return _ok({
            'playlists': {
              'playlist': [
                {'id': 'pl-1', 'name': 'Road trip', 'songCount': 3},
              ],
            },
          });
        default:
          return _ok({});
      }
    }

    testWidgets('A genre\'s albums load incrementally while scrolling', (tester) async {
      final client = _FakeSubsonicClient(respond);
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Genres'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Rock'));
      await tester.pumpAndSettle();

      int pages() => client
          .callParamsOf('getAlbumList2')
          .where((p) => p?['type'] == 'byGenre')
          .length;
      expect(pages(), 1);
      await tester.drag(find.byType(ListView).last, const Offset(0, -3000));
      await tester.pumpAndSettle();

      final calls = client
          .callParamsOf('getAlbumList2')
          .where((p) => p?['type'] == 'byGenre')
          .toList();
      expect(calls, hasLength(2));
      expect(calls.last?['offset'], 50);
      expect(calls.last?['size'], 50);
    });

    testWidgets('Albums are read to the end without scrolling', (tester) async {
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getAlbumList2' &&
            params?['type'] == 'alphabeticalByName') {
          final offset = params?['offset'] as int;
          return _ok({
            'albumList2': {
              'album': [
                for (var i = offset; i < 501 && i < offset + 500; i++)
                  {'id': 'al-$i', 'name': 'Album $i'},
              ],
            },
          });
        }
        return respond(method, params);
      });
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Albums'));
      await tester.pumpAndSettle();

      expect(
        client
            .callParamsOf('getAlbumList2')
            .where((p) => p?['type'] == 'alphabeticalByName')
            .map((p) => p?['offset']),
        [0, 500],
      );
    });

    testWidgets('Years sends explicit bounds and groups albums by year', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getAlbumList2' && params?['type'] == 'byYear') {
          return _ok({
            'albumList2': {
              'album': [
                {'id': 'a', 'name': 'Newer', 'year': 2021},
                {'id': 'b', 'name': 'Newer too', 'year': 2021},
                {'id': 'c', 'name': 'Older', 'year': 1999},
              ],
            },
          });
        }
        return respond(method, params);
      });
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Years'));
      await tester.pumpAndSettle();

      final call = client
          .callParamsOf('getAlbumList2')
          .singleWhere((p) => p?['type'] == 'byYear');
      expect(call?['fromYear'], DateTime.now().year);
      expect(call?['toYear'], 0);
      // One header per run of equal years (subtitles carry the year too).
      expect(find.text('2021'), findsNWidgets(1 + 2));
      expect(find.text('1999'), findsNWidgets(1 + 1));
    });

    testWidgets('after a failed page only Retry reloads, not scrolling', (
      tester,
    ) async {
      var failing = false;
      final client = _FakeSubsonicClient((method, params) {
        if (method == 'getAlbumList2' &&
            params?['type'] == 'byGenre') {
          if (failing && params?['offset'] == 50) {
            throw const SubsonicException(70, 'boom');
          }
        }
        return respond(method, params);
      });
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Genres'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Rock'));
      await tester.pumpAndSettle();

      failing = true;
      await tester.drag(find.byType(ListView).last, const Offset(0, -3000));
      await tester.pumpAndSettle();
      int pages() => client
          .callParamsOf('getAlbumList2')
          .where((p) => p?['offset'] == 50)
          .length;
      expect(pages(), 1);

      await tester.drag(find.byType(ListView).last, const Offset(0, 300));
      await tester.drag(find.byType(ListView).last, const Offset(0, -3000));
      await tester.pumpAndSettle();
      expect(pages(), 1);

      failing = false;
      await tester.tap(find.text('Retry'));
      await tester.pumpAndSettle();
      expect(pages(), 2);
    });

    testWidgets('a genre row opens that genre\'s albums', (tester) async {
      final client = _FakeSubsonicClient(respond);
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Genres'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Rock'));
      await tester.pumpAndSettle();

      final call = client
          .callParamsOf('getAlbumList2')
          .singleWhere((p) => p?['type'] == 'byGenre');
      expect(call?['genre'], 'Rock');
      expect(find.text('Album 0'), findsOneWidget);
    });

    testWidgets(
        'the Playlists tab lists playlists and the app bar has no '
        'playlists button', (tester) async {
      final client = _FakeSubsonicClient(respond);
      await tester.pumpWidget(MaterialApp(home: MusicView(client: client)));
      await tester.pumpAndSettle();

      // The tab order is contractual (FR-012, US5-AS1).
      final tabBar = tester.widget<TabBar>(find.byType(TabBar));
      expect(
        tabBar.tabs.map((tab) => (tab as Tab).text).toList(),
        [
          'Starred',
          'Playlists',
          'Artists',
          'Albums',
          'Years',
          'Genres',
          'Folders',
        ],
      );

      // Starred is the initial tab and its content is what shows first.
      expect(client.callsOf('getStarred2'), hasLength(1));
      expect(find.text('Recently played'), findsOneWidget);

      // The app-bar Playlists button is gone (FR-014, US5-AS3); Search and
      // API keys remain.
      expect(find.byTooltip('Playlists'), findsNothing);
      expect(find.byTooltip('Search music'), findsOneWidget);
      expect(find.byTooltip('API keys'), findsOneWidget);

      // The Playlists tab itself lists playlists and offers the create row
      // (FR-013, US5-AS2).
      await tester.tap(find.text('Playlists'));
      await tester.pumpAndSettle();
      expect(find.text('Road trip'), findsOneWidget);
      expect(find.text('New playlist'), findsOneWidget);
    });
  });

  group('MusicView empty library', () {
    testWidgets('prompts to add a Music Folder when there are none', (
      tester,
    ) async {
      final client = _FakeSubsonicClient((method, params) {
        expect(method, 'getMusicFolders');
        return _ok({}); // no musicFolder entries at all
      });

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

  /// The full params seen for one method, in order.
  List<Map<String, dynamic>?> callParamsOf(String method) => [
        for (var i = 0; i < calls.length; i++)
          if (calls[i] == method) callParams[i],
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
