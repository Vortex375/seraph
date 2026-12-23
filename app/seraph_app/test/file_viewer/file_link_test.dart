// T015 (US2): the links in an answer open the right item, whatever the
// path looks like. A path with spaces, `#`, `?`, `%` or non-Latin letters
// round-trips through the link's destination and opens that file (or
// folder); a path that no longer exists shows "No longer available"
// instead of an error page (FR-009), in both the file viewer and the file
// browser.
//
// The viewer and the browser run for real here; only the WebDAV layer is
// a stub (_StubFileService), so link -> route -> decoded path -> stat /
// readDir is the chain under test.

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_navigation.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/file_browser/selection_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/video_player_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:webdav_client/webdav_client.dart';

import '../gallery/gallery_test_support.dart';
import '../music/fake_audio_player.dart';

/// A path with everything the spec's edge case names: spaces, `#`, `?`,
/// `%`, guillemets, non-ASCII letters.
const String kSpecialPath =
    '/docs/invoice #3 (final)? draft 100% «été» 日本語.md';

DioException _notFound() => DioException(
      requestOptions: RequestOptions(path: '/dav'),
      response: Response(
        requestOptions: RequestOptions(path: '/dav'),
        statusCode: 404,
      ),
    );

/// [FileService] with the WebDAV answers a test dictates; every path the
/// controllers ask for is recorded, decoded, exactly as the router handed
/// it over.
class _StubFileService extends FileService {
  _StubFileService(super.settings, super.login, super.share);

  File? statFile;
  Object? statError;
  final statPaths = <String>[];

  List<File> dirFiles = const [];
  Object? readDirError;
  final readDirPaths = <String>[];

  @override
  Future<File?> stat(String path) async {
    statPaths.add(path);
    if (statError != null) {
      throw statError!;
    }
    return statFile;
  }

  @override
  Image getImage(String path, [ImageLoadingBuilder? loadingBuilder]) =>
      Image.memory(onePixelPng);

  @override
  Future<List<File>> readDir(String path) async {
    readDirPaths.add(path);
    if (readDirError != null) {
      throw readDirError!;
    }
    return dirFiles;
  }
}

/// [FakeShareController] plus the one answer the file list's row asks for.
class _NoSharesShareController extends FakeShareController {
  @override
  bool isShared(String path) => false;
}

class _RefiningChatService extends ChatService {
  _RefiningChatService() : super(FakeSettingsController(), FakeLoginController());

  @override
  Future<bool> canRefineImages() async => true;
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('link destination encoding', () {
    test('a file destination round-trips special characters', () {
      final link = ChatLink(
        providerId: 'space-a',
        path: kSpecialPath,
        label: 'invoice',
      );

      final uri = Uri.parse(link.destination);
      expect(uri.path, FileViewerView.routeName);
      expect(uri.queryParameters['path'], 'space-a$kSpecialPath');
    });

    test('a folder destination round-trips special characters', () {
      const folder = '/docs/special #1 100% «été» 日本語';
      final link = ChatLink(
        providerId: 'space-a',
        path: folder,
        label: 'folder',
        kind: 'folder',
      );

      final uri = Uri.parse(link.destination);
      expect(uri.path, FileBrowserView.routeName);
      expect(uri.queryParameters['path'], '/space-a$folder');
    });

    testWidgets('openChatLink navigates to the encoded destinations',
        (tester) async {
      Get.testMode = true;
      Get.reset();
      addTearDown(Get.reset);

      await tester.pumpWidget(GetMaterialApp(
        home: const Scaffold(body: SizedBox.shrink()),
        getPages: [
          for (final route in [
            FileViewerView.routeName,
            FileBrowserView.routeName,
          ])
            GetPage(name: route, page: () => const Scaffold(body: SizedBox.shrink())),
        ],
      ));

      final file = ChatLink(
        providerId: 'space-a',
        path: kSpecialPath,
        label: 'invoice',
      );
      openChatLink(file);
      await tester.pumpAndSettle();

      expect(Get.currentRoute, startsWith(FileViewerView.routeName));
      expect(Get.parameters['path'], 'space-a$kSpecialPath');

      final folder = ChatLink(
        providerId: 'space-a',
        path: '/docs',
        label: 'docs',
        kind: 'folder',
      );
      openChatLink(folder);
      await tester.pumpAndSettle();

      expect(Get.currentRoute, startsWith(FileBrowserView.routeName));
      expect(Get.parameters['path'], '/space-a/docs');
    });
  });

  group('file viewer link', () {
    late _StubFileService fileService;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      Get.put<SettingsController>(FakeSettingsController());
      Get.put<ShareController>(FakeShareController());
      Get.put<LoginController>(FakeLoginController());
      Get.put<AudioPlayerController>(FakeAudioPlayer());
      Get.put(FileBrowserController());
      Get.put(VideoPlayerController());
      fileService = _StubFileService(
        Get.find(),
        Get.find(),
        Get.find(),
      );
      Get.put<FileService>(fileService);
    });

    tearDown(() {
      Get.reset();
    });

    Future<void> pumpViewer(WidgetTester tester, String path) async {
      await tester.pumpWidget(GetMaterialApp(
        initialRoute:
            '${FileViewerView.routeName}?path=${Uri.encodeQueryComponent(path)}',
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

    testWidgets('a special-character path opens the right file',
        (tester) async {
      fileService.statFile = File(
        name: 'invoice #3 (final)? draft 100% «été» 日本語.md',
        mimeType: 'text/plain',
      );

      await pumpViewer(tester, 'space-a$kSpecialPath');

      // The router handed the fully decoded path to the WebDAV stat.
      expect(fileService.statPaths, ['space-a$kSpecialPath']);

      final controller = Get.find<FileViewerController>();
      expect(controller.isMissing.value, isFalse);
      expect(controller.files.single.path, 'space-a$kSpecialPath');
      expect(find.text('No longer available'), findsNothing);
      expect(find.textContaining('invoice #3'), findsWidgets);
    });

    testWidgets('the refine button follows the page, for images only',
        (tester) async {
      Get.put<ChatService>(_RefiningChatService());
      fileService.statFile = File(name: 'notes.txt', mimeType: 'text/plain');
      await pumpViewer(tester, 'space-a/notes.txt');
      final button = find.byTooltip('Refine this image with AI');
      expect(button, findsNothing);

      final controller = Get.find<FileViewerController>();
      controller.files.add(File(
          name: 'cat.jpg', path: 'space-a/cat.jpg', mimeType: 'image/jpeg'));
      await tester.pumpAndSettle();
      controller.pageController.jumpToPage(1);
      await tester.pumpAndSettle();
      expect(button, findsOneWidget);
    });

    testWidgets('a missing file shows "No longer available"', (tester) async {
      fileService.statError = _notFound();

      await pumpViewer(tester, 'space-a/gone.txt');

      expect(Get.find<FileViewerController>().isMissing.value, isTrue);
      expect(find.text('No longer available'), findsOneWidget);
    });

    testWidgets('a stat without an answer shows "No longer available"',
        (tester) async {
      // A null stat (no client / no such file) is gone too, not a crash.
      fileService.statFile = null;

      await pumpViewer(tester, 'space-a/gone.txt');

      expect(Get.find<FileViewerController>().isMissing.value, isTrue);
      expect(find.text('No longer available'), findsOneWidget);
    });
  });

  group('file browser link', () {
    late _StubFileService fileService;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      Get.put<SettingsController>(FakeSettingsController());
      Get.put<ShareController>(_NoSharesShareController());
      Get.put<LoginController>(FakeLoginController());
      Get.put<AudioPlayerController>(FakeAudioPlayer());
      Get.put(SelectionController());
      fileService = _StubFileService(
        Get.find(),
        Get.find(),
        Get.find(),
      );
      Get.put<FileService>(fileService);
      Get.put(FileBrowserController());
    });

    tearDown(() {
      Get.reset();
    });

    testWidgets('a missing folder shows "No longer available"',
        (tester) async {
      fileService.readDirError = _notFound();

      await tester.pumpWidget(GetMaterialApp(
        initialRoute:
            '${FileBrowserView.routeName}?path=${Uri.encodeQueryComponent('/space-a/gone')}',
        getPages: [
          GetPage(
            name: FileBrowserView.routeName,
            page: () {
              Get.find<FileBrowserController>()
                  .setPathFromRoute(Get.parameters['path']);
              return const FileBrowserView();
            },
          ),
        ],
      ));
      await tester.pumpAndSettle();

      expect(Get.find<FileBrowserController>().isMissing.value, isTrue);
      expect(find.text('No longer available'), findsOneWidget);
      // The breadcrumb and progress line must not squeeze the toolbar.
      expect(tester.getCenter(find.byType(SeraphWordmark)).dy,
          kToolbarHeight / 2);
    });

    testWidgets('a missing folder in share mode shows the share wording',
        (tester) async {
      Get.find<ShareController>().shareMode.value = true;
      fileService.readDirError = _notFound();

      await tester.pumpWidget(GetMaterialApp(
        initialRoute:
            '${FileBrowserView.routeName}?path=${Uri.encodeQueryComponent('/space-a/gone')}',
        getPages: [
          GetPage(
            name: FileBrowserView.routeName,
            page: () {
              Get.find<FileBrowserController>()
                  .setPathFromRoute(Get.parameters['path']);
              return const FileBrowserView();
            },
          ),
        ],
      ));
      await tester.pumpAndSettle();

      expect(find.text(kNothingHere), findsOneWidget);
      expect(find.text(kNoLongerAvailable), findsNothing);
    });

    testWidgets('a special-character folder path lists that folder',
        (tester) async {
      const folder = '/space-a/docs/special #1 100% «été» 日本語';
      fileService.dirFiles = [
        File(
          path: '$folder/report.txt',
          name: 'report.txt',
          isDir: false,
          mimeType: 'text/plain',
        ),
      ];
      final controller = Get.find<FileBrowserController>();

      // The router handed the fully decoded path to the listing call; the
      // rows come from that folder.
      controller.setPath(folder);
      await tester.pumpAndSettle();

      expect(fileService.readDirPaths, [folder]);
      expect(controller.isMissing.value, isFalse);
      expect(controller.path.value, folder);
      expect(controller.files.value.single.name, 'report.txt');
    });
  });
}