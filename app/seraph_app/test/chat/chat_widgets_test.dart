import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_widgets.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_image_loader.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/gallery/local/local_image_loader.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_erase_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import '../gallery/gallery_test_support.dart';

void main() {
  testWidgets('assistant message card renders markdown body', (tester) async {
    final message = ChatMessage(
      id: 'msg-1',
      role: 'assistant',
      content: '## Hello\n\nThis is **bold**.',
      createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
      citations: const [],
    );

    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: ChatMessageCard(message: message),
        ),
      ),
    );

    expect(find.byType(MarkdownBody), findsOneWidget);
  });

  testWidgets('user message card renders plain text', (tester) async {
    final message = ChatMessage(
      id: 'msg-2',
      role: 'user',
      content: 'Plain text',
      createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
      citations: const [],
    );

    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: ChatMessageCard(message: message),
        ),
      ),
    );

    expect(find.byType(MarkdownBody), findsNothing);
    expect(find.text('Plain text'), findsOneWidget);
  });

  testWidgets('conversation pane wraps messages in SelectionArea', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: ChatConversationPane(
            sessionTitle: 'Test',
            messages: [
              ChatMessage(
                id: 'msg-1',
                role: 'assistant',
                content: 'Selectable text',
                createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
                citations: const [],
              ),
            ],
            loading: false,
            errorText: null,
            hasActiveSession: true,
            isGenerating: false,
            draftController: TextEditingController(),
            onSend: () {},
          ),
        ),
      ),
    );

    expect(find.byType(SelectionArea), findsOneWidget);
    expect(find.text('Selectable text'), findsOneWidget);
  });

  testWidgets('pending assistant message shows a loading indicator', (tester) async {
    final message = ChatMessage(
      id: 'msg-1',
      role: 'assistant',
      content: '',
      status: ChatMessageStatus.running,
      createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
      citations: const [],
    );

    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: ChatMessageCard(message: message),
        ),
      ),
    );

    expect(find.byType(CircularProgressIndicator), findsOneWidget);
  });

  testWidgets('assistant message with content does not show a loading indicator', (tester) async {
    final message = ChatMessage(
      id: 'msg-2',
      role: 'assistant',
      content: 'Hello world',
      status: ChatMessageStatus.running,
      createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
      citations: const [],
    );

    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: ChatMessageCard(message: message),
        ),
      ),
    );

    expect(find.byType(CircularProgressIndicator), findsNothing);
    expect(find.text('Hello world'), findsOneWidget);
  });

  // T033 (US3): photo citations render as a thumbnail strip (at most 50),
  // non-photo citations keep their text links, and tapping a thumbnail
  // opens Gallery Mode with a "From chat" filter over the reply's photos,
  // viewer parked on the tapped photo.
  group('photo citations', () {
    late GalleryMirrorDatabase db;
    late GalleryMirror mirror;
    late GalleryGridController controller;

    ChatMessage photoMessage(List<ChatCitation> citations) => ChatMessage(
          id: 'msg-photos',
          role: 'assistant',
          content: 'Here are the photos.',
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: citations,
        );

    ChatCitation photo(String path, {String providerId = 'space-a'}) =>
        ChatCitation(
          providerId: providerId,
          path: path,
          label: path,
        );

    Future<void> setUpGallery({int itemCount = 0}) async {
      Get.testMode = true;
      Get.reset();

      db = openTestMirrorDatabase();
      mirror = GalleryMirror(db);
      // openChatPhoto reads the filtered grid order from the registered
      // mirror to compute the viewer's index.
      Get.put<GalleryMirror>(mirror);
      if (itemCount > 0) {
        await populateMirror(db, count: itemCount);
      }

      final dio = Dio();
      dio.interceptors.add(InterceptorsWrapper(
          onRequest: (options, handler) {
        handler.resolve(
            Response(requestOptions: options, data: onePixelPng));
      }));

      Get.put<ShareController>(FakeShareController());
      Get.put<SettingsController>(FakeSettingsController());
      Get.put<LoginController>(FakeLoginController());
      Get.put(FileBrowserController());
      Get.put(GalleryImageLoader(
        Get.find<SettingsController>(),
        Get.find<LoginController>(),
        db,
        dio: dio,
      ));
      Get.put(LocalImageLoader(FakeLocalSource()));

      controller = GalleryGridController(
        mirror: mirror,
        eraseService:
            GalleryEraseService(mirror, FakeGalleryUploadBackend(), null),
        localScanService: null,
      );
      Get.put(controller);
      await controller.open();
    }

    Widget wrap(ChatMessage message) {
      return GetMaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(
            child: ChatMessageCard(message: message),
          ),
        ),
        getPages: [
          GetPage(
            name: GalleryView.routeName,
            page: () => const GalleryView(),
          ),
          GetPage(
            name: GalleryPhotoViewerView.routeName,
            page: () => GalleryPhotoViewerView(
              initialIndex:
                  int.tryParse(Get.parameters['index'] ?? '') ?? 0,
            ),
          ),
          // The chat's document links and the file viewer are not what these
          // tests assert; the stand-in keeps the route resolvable.
          GetPage(
            name: FileViewerView.routeName,
            page: () => const Scaffold(body: SizedBox.shrink()),
          ),
        ],
      );
    }

    tearDown(() async {
      await db.close();
      Get.reset();
      PaintingBinding.instance.imageCache.clear();
      PaintingBinding.instance.imageCache.clearLiveImages();
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
    });

    testWidgets(
        'photo citations show a thumbnail strip while non-photo citations keep text links',
        (tester) async {
      await setUpGallery();

      final message = photoMessage([
        photo('/Photos/photo-0.jpg'),
        const ChatCitation(path: 'RFC-101', label: 'RFC-101'),
        photo('/Photos/photo-1.jpg'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pumpAndSettle();

      // Two photo citations: two thumbnails, no text link for them.
      expect(find.byType(ChatPhotoThumbnail), findsNWidgets(2));
      expect(find.text('/Photos/photo-0.jpg'), findsNothing);
      expect(find.text('/Photos/photo-1.jpg'), findsNothing);

      // The document citation stays a text link in Sources.
      await tester.tap(find.text('Sources'));
      await tester.pumpAndSettle();
      expect(find.text('RFC-101'), findsOneWidget);
    });

    testWidgets('the thumbnail strip shows at most 50 thumbnails, the rest as text links',
        (tester) async {
      await setUpGallery();

      final message = photoMessage([
        for (var i = 0; i < 60; i++) photo('/Photos/photo-$i.jpg'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pumpAndSettle();

      expect(find.byType(ChatPhotoThumbnail), findsNWidgets(50));

      await tester.tap(find.text('Sources'));
      await tester.pumpAndSettle();
      // The 10 photos past the cap keep text links.
      expect(find.text('/Photos/photo-50.jpg'), findsOneWidget);
      expect(find.text('/Photos/photo-59.jpg'), findsOneWidget);
      expect(find.text('/Photos/photo-0.jpg'), findsNothing);
    });

    testWidgets(
        'tapping a thumbnail opens Gallery with a "From chat" filter and the viewer at the tapped photo',
        (tester) async {
      await setUpGallery(itemCount: 3);

      // Three mirrored photos. The reply cites them out of grid order:
      // oldest first. The grid orders Capture Date descending, so grid order
      // is photo-0 (0), photo-1 (1), photo-2 (2).
      final message = photoMessage([
        photo('/Photos/photo-2.jpg'),
        photo('/Photos/photo-0.jpg'),
        photo('/Photos/photo-1.jpg'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pumpAndSettle();

      // Tap the FIRST thumbnail - the oldest photo, which sits LAST in the
      // grid's Capture Date order. A reply-order fallback would open the
      // viewer on index 0, so this asserts the computed-index lookup.
      await tester.tap(find.byType(ChatPhotoThumbnail).at(0));
      await tester.pumpAndSettle();

      // The gallery grid holds a "From chat" filter over the reply's photos.
      final ai = controller.filter.value.ai;
      expect(ai, isNotNull);
      expect(ai!.label, 'From chat');
      expect(
        ai.keys.toSet(),
        {
          ('space-a', '/Photos/photo-2.jpg'),
          ('space-a', '/Photos/photo-0.jpg'),
          ('space-a', '/Photos/photo-1.jpg'),
        },
      );

      // The viewer opened on the tapped (oldest, grid-last) photo.
      final viewer = tester.widget<GalleryPhotoViewerView>(
          find.byType(GalleryPhotoViewerView));
      expect(viewer.initialIndex, 2);

      // Back on the gallery: the pill bar shows the label pill; removing it
      // clears the filter.
      Get.back(); // leave the viewer
      await tester.pumpAndSettle();
      expect(find.text('From chat'), findsOneWidget);
      await tester.tap(find.byIcon(Icons.cancel).first);
      await tester.pumpAndSettle();
      expect(controller.filter.value.ai, isNull);
    });

    testWidgets('a reply with only document citations shows no thumbnail strip',
        (tester) async {
      await setUpGallery();

      final message = photoMessage(const [
        ChatCitation(path: 'RFC-101', label: 'RFC-101'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pumpAndSettle();

      expect(find.byType(ChatPhotoThumbnail), findsNothing);
      expect(find.text('Sources'), findsOneWidget);
    });
  });
}
