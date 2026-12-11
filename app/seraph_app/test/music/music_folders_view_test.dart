import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response, Value;
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/jobs/jobs_view.dart';
import 'package:seraph_app/src/music/music_folders_view.dart';
import 'package:seraph_app/src/music/music_service.dart';
import 'package:webdav_client/webdav_client.dart' show File;

import '../gallery/gallery_test_support.dart';

/// The Music Folders screen (US4/T059): the list shows each folder's track
/// count and scan state, add goes through the shared folder picker, remove is
/// only issued after a confirmation that states no files are deleted (FR-006),
/// and rescan is a real POST to the rescan endpoint. These tests keep all four
/// from being lost when the screen is rearranged - the same contract
/// `gallery_source_folders_view_test.dart` keeps for the gallery's folders.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  /// Every request the stubbed backend received, as
  /// (method, path, body), so a test can assert the exact HTTP call the
  /// screen made - not merely that the list refreshed.
  late List<({String method, String path, Object? data})> requests;

  /// The folders the stub currently serves. The stub mutates this in response
  /// to DELETE and rescan, so a re-read shows the effect of the action.
  late List<Map<String, dynamic>> folders;

  void setUpService() {
    Get.testMode = true;
    Get.reset();
    requests = [];
    folders = [
      {
        'id': 'folder-1',
        'spaceProviderId': 'space-a',
        'path': '/Music',
        'trackCount': 12,
        'scanState': 'idle',
      },
      {
        'id': 'folder-2',
        'spaceProviderId': 'space-b',
        'path': '/Podcasts',
        'trackCount': 3,
        'scanState': 'idle',
      },
    ];

    final dio = Dio();
    dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
      requests.add((
        method: options.method,
        path: options.path,
        data: options.data,
      ));
      final method = options.method;
      final path = options.path;
      if (method == 'GET' && path == '/api/music/folders') {
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          data: [for (final f in folders) Map<String, dynamic>.from(f)],
        ));
      } else if (method == 'POST' && path == '/api/music/folders') {
        final created = {
          'id': 'folder-3',
          'spaceProviderId': 'space-c',
          'path': '/New',
          'trackCount': 0,
          'scanState': 'backfilling',
        };
        folders.add(created);
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          statusCode: 201,
          data: created,
        ));
      } else if (method == 'DELETE') {
        folders.removeWhere((f) => path == '/api/music/folders/${f['id']}');
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          statusCode: 204,
        ));
      } else if (method == 'POST' && path.endsWith('/rescan')) {
        for (final f in folders) {
          if (path == '/api/music/folders/${f['id']}/rescan') {
            f['scanState'] = 'rescanning';
          }
        }
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          statusCode: 202,
        ));
      } else {
        handler.reject(DioException(
          requestOptions: options,
          response: Response<dynamic>(requestOptions: options, statusCode: 404),
        ));
      }
    }));

    Get.put(MusicService(
      FakeSettingsController(),
      FakeLoginController(),
      dio: dio,
    ));
  }

  tearDown(() {
    Get.reset();
  });

  Widget wrap() => const MaterialApp(home: MusicFoldersView());

  /// Pumps far enough for a stubbed HTTP round trip and the rebuild it
  /// causes, but not far enough to reach the next scan poll.
  ///
  /// `pumpAndSettle` is unusable while a scan poll is armed: as long as the
  /// server reports a folder scanning, the poll re-arms itself every 3
  /// seconds, so there is no frame at which the tree settles. Tests that
  /// leave a folder scanning drain the poll by flipping the stub back to
  /// idle and pumping past one interval (see the list test).
  Future<void> pumpBriefly(WidgetTester tester) async {
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
  }

  /// The action button on the row showing [displayPath], scoped so a second
  /// folder's identically-tooltipped button can never satisfy the tap.
  Finder actionOn(String displayPath, String tooltip) => find.descendant(
        of: find.ancestor(
            of: find.text(displayPath), matching: find.byType(ListTile)),
        matching: find.byTooltip(tooltip),
      );

  group('folders list', () {
    testWidgets('renders each folder\'s track count and scan state',
        (tester) async {
      setUpService();
      folders[1]['scanState'] = 'backfilling';
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      expect(
        requests
            .where((r) => r.method == 'GET' && r.path == '/api/music/folders'),
        hasLength(1),
        reason: 'the list comes from a real GET of /api/music/folders',
      );
      expect(find.text('/space-a/Music'), findsOneWidget);
      expect(find.textContaining('12 tracks'), findsOneWidget);
      expect(find.textContaining('Up to date'), findsOneWidget);
      expect(find.text('/space-b/Podcasts'), findsOneWidget);
      expect(find.textContaining('3 tracks'), findsOneWidget);
      expect(find.textContaining('Backfilling…'), findsOneWidget,
          reason: 'a non-idle scanState must be visible');

      // The backfilling folder keeps a scan poll armed; let the server
      // report it done and let the poll see it and stop, so no timer
      // outlives the test.
      folders[1]['scanState'] = 'idle';
      await tester.pump(const Duration(seconds: 3));
      await pumpBriefly(tester);
    });
  });

  group('add', () {
    testWidgets('Add opens the folder picker', (tester) async {
      setUpService();
      // The picker reads the same tree the file browser shows through
      // Get.find<FileService>(); a fake stands in - its browsing UX is out
      // of scope here (the gallery folders test documents the same).
      Get.put<FileService>(_FakeFileService());
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(find.byTooltip('Add folder'));
      await pumpBriefly(tester);

      expect(find.byType(FolderPickerDialog), findsOneWidget);
      expect(find.text('Select Folder'), findsOneWidget);

      // Cancelling adds nothing.
      await tester.tap(find.text('Cancel'));
      await pumpBriefly(tester);
      expect(requests.where((r) => r.method == 'POST'), isEmpty);
    });
  });

  group('remove', () {
    testWidgets(
        'asks for confirmation stating no files are deleted, and only '
        'deletes after confirming', (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(actionOn('/space-a/Music', 'Remove'));
      await pumpBriefly(tester);

      expect(find.text('Remove folder?'), findsOneWidget);
      expect(find.textContaining('No files are deleted'), findsOneWidget);
      // Nothing confirmed yet - no DELETE has been issued.
      expect(requests.where((r) => r.method == 'DELETE'), isEmpty);

      await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
      await pumpBriefly(tester);

      final deletes = requests.where((r) => r.method == 'DELETE').toList();
      expect(deletes, hasLength(1));
      expect(deletes.single.path, '/api/music/folders/folder-1');
      expect(find.text('/space-a/Music'), findsNothing,
          reason: 'the removed folder is gone from the re-read list');
    });

    testWidgets('cancelling the confirmation records no DELETE',
        (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(actionOn('/space-a/Music', 'Remove'));
      await pumpBriefly(tester);
      expect(find.text('Remove folder?'), findsOneWidget);

      await tester.tap(find.text('Cancel'));
      await pumpBriefly(tester);

      expect(requests.where((r) => r.method == 'DELETE'), isEmpty,
          reason: 'a cancelled confirmation must never reach the API');
      expect(find.text('/space-a/Music'), findsOneWidget);
    });
  });

  group('jobs link', () {
    testWidgets('AppBar action navigates to the jobs view route',
        (tester) async {
      setUpService();
      final observer = _RouteObserver();
      await tester.pumpWidget(MaterialApp(
        home: const MusicFoldersView(),
        navigatorObservers: [observer],
        // The jobs screen itself is out of scope here; a stub stands in for
        // whatever the real '/jobs' route resolves to, and the assertion is
        // on the route name the screen pushed.
        onGenerateRoute: (settings) => MaterialPageRoute<void>(
          settings: settings,
          builder: (_) => const Scaffold(body: Text('Jobs stub')),
        ),
      ));
      await pumpBriefly(tester);

      await tester.tap(find.byTooltip('Jobs'));
      await tester.pumpAndSettle();

      expect(observer.pushedNames,
          contains(JobsView.routeName),
          reason: 'the AppBar action must push JobsView.routeName');
      expect(find.text('Jobs stub'), findsOneWidget);
    });
  });

  group('rescan', () {
    testWidgets('POSTs the folder\'s rescan endpoint', (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(actionOn('/space-a/Music', 'Rescan folder'));
      await pumpBriefly(tester);

      final posts = requests.where((r) => r.method == 'POST').toList();
      expect(
        posts.map((r) => r.path),
        contains('/api/music/folders/folder-1/rescan'),
        reason: 'the action must POST to the rescan endpoint, not merely '
            'refresh the list',
      );

      // Drain: the server finishes the rescan, the scan poll must see it
      // and stop, and the snackbar timers must time out before the test
      // ends.
      folders[0]['scanState'] = 'idle';
      await tester.pump(const Duration(seconds: 3));
      await pumpBriefly(tester);
      await tester.pump(const Duration(seconds: 5));
      await tester.pumpAndSettle();
    });
  });
}

// --- fakes ------------------------------------------------------------------

/// Records the names of the routes pushed on the navigator, so a test can
/// assert which route the screen navigated to.
class _RouteObserver extends NavigatorObserver {
  final List<String?> pushedNames = [];

  @override
  void didPush(Route<dynamic> route, Route<dynamic>? previousRoute) {
    pushedNames.add(route.settings.name);
  }
}

/// A [FileService] that serves a two-level tree to the picker
/// (`/space-a/Music`) and nothing else - enough for the picker to open; the
/// browsing UX itself is out of scope here (see the add test).
class _FakeFileService implements FileService {
  @override
  Future<List<File>> readDir(String path) async {
    if (path.isEmpty) {
      return [File(name: 'space-a', isDir: true)];
    }
    if (path == 'space-a') {
      return [File(name: 'Music', isDir: true)];
    }
    return [];
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
