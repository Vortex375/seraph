import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/chat/chat_widgets.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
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
import 'package:seraph_app/src/music/music_routes.dart';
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

  group('generated images', () {
    ChatMessage imageMessage({String activity = ''}) => ChatMessage(
          id: 'msg-image',
          role: 'assistant',
          content: 'Here is the image.',
          activity: activity.isEmpty ? null : activity,
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: const [
            ChatLink(providerId: 'space-a', path: '/Photos/library.jpg', label: 'Library photo'),
          ],
          images: [
            ChatImage(
              id: 'image-1',
              sessionId: 'session-1',
              mediaType: 'image/png',
              createdAt: DateTime.parse('2026-04-12T00:00:01Z'),
            ),
          ],
        );

    Widget wrap(ChatMessage message, ChatImageFetcher fetcher) => MaterialApp(
          home: Scaffold(
            body: SingleChildScrollView(
              child: ChatMessageCard(
                message: message,
                sessionId: 'session-1',
                fetchImage: fetcher,
              ),
            ),
          ),
        );

    testWidgets('shows creation progress until the status is cleared', (tester) async {
      await tester.pumpWidget(wrap(
        imageMessage(activity: 'generating_image'),
        (sessionId, imageId) async => onePixelPng,
      ));
      expect(find.text('Creating image…'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsAtLeastNWidgets(1));

      await tester.pumpWidget(wrap(
        imageMessage(),
        (sessionId, imageId) async => onePixelPng,
      ));
      await tester.pump();
      expect(find.text('Creating image…'), findsNothing);
    });

    testWidgets('renders a large labelled generated image apart from library thumbnails',
        (tester) async {
      await tester.pumpWidget(wrap(
        imageMessage(),
        (sessionId, imageId) async {
          expect(sessionId, 'session-1');
          expect(imageId, 'image-1');
          return onePixelPng;
        },
      ));
      await tester.pump();
      await tester.pump();

      expect(find.byType(ChatGeneratedImageCard), findsOneWidget);
      expect(find.text('Generated image'), findsOneWidget);
      expect(find.byType(ChatPhotoThumbnail), findsOneWidget,
          reason: 'library citations keep their separate small photo strip');
      await decodeGeneratedImages(tester);
      final cardBox = find.descendant(
          of: find.byType(ChatGeneratedImageCard),
          matching: find.byType(IntrinsicWidth));
      final cardSize = tester.getSize(cardBox);
      expect(cardSize.width, greaterThan(88));
      expect(cardSize.height, greaterThan(88));
      // The card hugs the 1:1 image (240 high, 12 px inset) instead of
      // letterboxing it across the whole message bubble.
      expect(cardSize.width, lessThan(300));
      expect(
          tester.getSize(find.byType(ChatGeneratedImageCard)).width,
          greaterThan(cardSize.width));
    });

    testWidgets('a failed image load offers retry and a 404 says no longer available',
        (tester) async {
      var attempts = 0;
      Future<Uint8List> fetcher(String sessionId, String imageId) async {
        attempts++;
        if (attempts == 1) {
          throw StateError('offline');
        }
        return onePixelPng;
      }
      await tester.pumpWidget(wrap(imageMessage(), fetcher));
      await tester.pump();
      expect(find.text('Failed to load image'), findsOneWidget);
      expect(find.text('Retry'), findsOneWidget);

      await tester.tap(find.text('Retry'));
      await tester.pump();
      await tester.pump();
      expect(attempts, 2);
      expect(find.text('Failed to load image'), findsNothing);

      await tester.pumpWidget(wrap(imageMessage(), (sessionId, imageId) async {
        throw DioException(
          requestOptions: RequestOptions(path: '/image'),
          response: Response(
            requestOptions: RequestOptions(path: '/image'),
            statusCode: 404,
          ),
          type: DioExceptionType.badResponse,
        );
      }));
      await tester.pump();
      expect(find.text('No longer available'), findsOneWidget);
    });

    testWidgets('tapping the generated image opens its full-screen route', (tester) async {
      Get.testMode = true;
      Get.reset();
      await tester.pumpWidget(GetMaterialApp(
        home: Scaffold(
          body: ChatMessageCard(
            message: imageMessage(),
            sessionId: 'session-1',
            fetchImage: (sessionId, imageId) async => onePixelPng,
          ),
        ),
        getPages: [
          GetPage(
            name: ChatImageView.routeName,
            page: () => const Scaffold(body: Text('Preview')),
          ),
        ],
      ));
      await tester.pump();
      await tester.pump();
      await decodeGeneratedImages(tester);
      await tester.tap(find.descendant(
          of: find.byType(ChatGeneratedImageCard),
          matching: find.byType(Image)));
      await tester.pumpAndSettle();

      expect(Get.currentRoute, startsWith(ChatImageView.routeName));
      expect(Get.parameters['session'], 'session-1');
      expect(Get.parameters['image'], 'image-1');
      final openedImage = Get.arguments as ChatImage;
      expect(openedImage.id, 'image-1');
      expect(openedImage.mediaType, 'image/png');
      expect(openedImage.createdAt, DateTime.parse('2026-04-12T00:00:01Z'));
      Get.reset();
    });
  });

  testWidgets('the source image shows on the user message as the original',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SingleChildScrollView(
          child: ChatMessageCard(
            message: ChatMessage(
              id: 'user-1',
              role: 'user',
              content: 'Make the sky pink',
              createdAt: DateTime.parse('2026-12-23T10:00:00Z'),
              citations: const [],
              sourceImages: [ChatImage(
                id: 'source-1',
                sessionId: 'session-1',
                mediaType: 'image/jpeg',
                createdAt: DateTime.parse('2026-12-23T10:00:00Z'),
                isSource: true,
              )],
            ),
            fetchImage: (sessionId, imageId) async => onePixelPng,
          ),
        ),
      ),
    ));
    await tester.pump();

    expect(find.text('Make the sky pink'), findsOneWidget);
    expect(find.text('Original image'), findsOneWidget);
    expect(find.text('Generated image'), findsNothing);
  });

  testWidgets('several source images are numbered in order', (tester) async {
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SingleChildScrollView(
          child: ChatMessageCard(
            message: ChatMessage(
              id: 'user-1',
              role: 'user',
              content: 'Combine them',
              createdAt: DateTime.utc(2026, 12, 23),
              citations: const [],
              sourceImages: [
                for (final id in ['source-1', 'source-2'])
                  ChatImage(
                    id: id,
                    sessionId: 'session-1',
                    mediaType: 'image/jpeg',
                    createdAt: DateTime.utc(2026, 12, 23),
                    isSource: true,
                  ),
              ],
            ),
            fetchImage: (sessionId, imageId) async => onePixelPng,
          ),
        ),
      ),
    ));
    await tester.pump();

    expect(find.text('Picture 1'), findsOneWidget);
    expect(find.text('Picture 2'), findsOneWidget);
  });

  group('reference photo proposals', () {
    const photos = [
      ChatReferencePhoto(
        providerId: 'photos',
        path: '/2024/anna.jpg',
      ),
      ChatReferencePhoto(
        providerId: 'photos',
        path: '/2024/ben.jpg',
      ),
    ];

    ChatMessage proposalMessage(ChatReferenceProposalStatus status) => ChatMessage(
          id: 'msg-proposal',
          role: 'assistant',
          content: 'Shall I use these reference photos?',
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: const [],
          proposal: ChatReferenceProposal(
            id: 'proposal-1',
            status: status,
            photos: photos,
          ),
        );

    Widget wrap(
      ChatMessage message, {
      bool isAnswerRunning = false,
      ValueChanged<String>? onConfirmProposal,
      ChatImageFetcher? fetchImage,
    }) =>
        MaterialApp(
          home: Scaffold(
            body: SingleChildScrollView(
              child: ChatMessageCard(
                message: message,
                sessionId: 'session-1',
                isAnswerRunning: isAnswerRunning,
                onConfirmProposal: onConfirmProposal,
                fetchImage: fetchImage,
              ),
            ),
          ),
        );

    testWidgets('an open proposal shows exact photos, external-service notice and confirm button',
        (tester) async {
      String? confirmedId;
      await tester.pumpWidget(wrap(
        proposalMessage(ChatReferenceProposalStatus.open),
        onConfirmProposal: (id) => confirmedId = id,
      ));

      expect(find.byType(ChatReferenceProposalCard), findsOneWidget);
      expect(find.byType(ChatPhotoThumbnail), findsNWidgets(2));
      expect(find.text('anna.jpg'), findsOneWidget);
      expect(find.text('ben.jpg'), findsOneWidget);
      expect(
        find.text('These photos will be sent to the external image service'),
        findsOneWidget,
      );
      final button = tester.widget<FilledButton>(
        find.widgetWithText(FilledButton, 'Use these photos'),
      );
      expect(button.onPressed, isNotNull);

      await tester.tap(find.text('Use these photos'));
      await tester.pump();
      expect(confirmedId, 'proposal-1');
    });

    testWidgets('a confirmed proposal shows Confirmed and no confirm button', (tester) async {
      await tester.pumpWidget(
        wrap(proposalMessage(ChatReferenceProposalStatus.confirmed)),
      );

      expect(find.text('Confirmed'), findsOneWidget);
      expect(find.text('Use these photos'), findsNothing);
      expect(find.byType(ChatPhotoThumbnail), findsNWidgets(2));
    });

    testWidgets('a declined proposal shows Not used and no confirm button', (tester) async {
      await tester.pumpWidget(
        wrap(proposalMessage(ChatReferenceProposalStatus.declined)),
      );

      expect(find.text('Not used'), findsOneWidget);
      expect(find.text('Use these photos'), findsNothing);
      expect(find.byType(ChatPhotoThumbnail), findsNWidgets(2));
    });

    testWidgets('confirm is disabled while an answer is running', (tester) async {
      var confirmationCount = 0;
      await tester.pumpWidget(wrap(
        proposalMessage(ChatReferenceProposalStatus.open),
        isAnswerRunning: true,
        onConfirmProposal: (_) => confirmationCount++,
      ));

      final button = tester.widget<FilledButton>(
        find.widgetWithText(FilledButton, 'Use these photos'),
      );
      expect(button.onPressed, isNull);
      expect(confirmationCount, 0);
    });

    testWidgets('Based on these photos renders reference thumbnails under the generated image',
        (tester) async {
      final message = ChatMessage(
        id: 'msg-based-on',
        role: 'assistant',
        content: 'Here is the generated image.',
        createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
        citations: const [],
        images: [
          ChatImage(
            id: 'image-1',
            sessionId: 'session-1',
            mediaType: 'image/png',
            createdAt: DateTime.parse('2026-04-12T00:00:01Z'),
            referencePhotos: [photos[0]],
          ),
        ],
      );

      await tester.pumpWidget(wrap(
        message,
        fetchImage: (sessionId, imageId) async => onePixelPng,
      ));
      await tester.pump();
      await tester.pump();

      expect(find.text('Generated image'), findsOneWidget);
      expect(find.text('Based on these photos'), findsOneWidget);
      expect(find.byType(ChatPhotoThumbnail), findsOneWidget);
      expect(find.text('anna.jpg'), findsOneWidget);
      final imageBottom = tester.getBottomLeft(find.byType(Image)).dy;
      final basedOnTop = tester.getTopLeft(find.text('Based on these photos')).dy;
      expect(basedOnTop, greaterThanOrEqualTo(imageBottom));
    });
  });

  // T033 (US3): photo citations render as a thumbnail strip (at most 50),
  // non-photo citations keep their text links, and tapping a thumbnail
  // opens Gallery Mode with a "From chat" filter over the reply's photos,
  // viewer parked on the tapped photo.
  group('photo citations', () {
    late GalleryMirrorDatabase db;
    late GalleryMirror mirror;
    late GalleryGridController controller;

    ChatMessage photoMessage(List<ChatLink> citations) => ChatMessage(
          id: 'msg-photos',
          role: 'assistant',
          content: 'Here are the photos.',
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: citations,
        );

    ChatLink photo(String path, {String providerId = 'space-a'}) =>
        ChatLink(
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
        const ChatLink(path: 'RFC-101', label: 'RFC-101'),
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

    for (final path in ['/Documents/scan.jpg', '/Documents/scan.bmp']) {
      testWidgets('a reference that is not a Gallery Item opens in the file viewer: $path',
          (tester) async {
        await setUpGallery(itemCount: 3);
        // Only a synced mirror can tell that a path is not a Gallery Item.
        await mirror.recordSyncedAt(1);
        await tester.pumpWidget(wrap(ChatMessage(
          id: 'msg-proposal',
          role: 'assistant',
          content: 'Use this?',
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: const [],
          proposal: ChatReferenceProposal(
            id: 'proposal-1',
            status: ChatReferenceProposalStatus.open,
            photos: [ChatReferencePhoto(providerId: 'space-a', path: path)],
          ),
        )));
        await tester.pumpAndSettle();

        await tester.tap(find.byType(ChatPhotoThumbnail));
        await tester.pumpAndSettle();

        expect(Get.currentRoute, startsWith(FileViewerView.routeName));
        expect(Get.parameters['path'], 'space-a$path');
        expect(controller.filter.value.ai, isNull);
      });
    }

    testWidgets('a reply with only document citations shows no thumbnail strip',
        (tester) async {
      await setUpGallery();

      final message = photoMessage(const [
        ChatLink(path: 'RFC-101', label: 'RFC-101'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pumpAndSettle();

      expect(find.byType(ChatPhotoThumbnail), findsNothing);
      expect(find.text('Sources'), findsOneWidget);
    });
  });

  // T014 (US2): links in the answer open the matching page. An inline
  // `[x](ref:L2)` resolves against the message's own links and nothing
  // else: unknown refs render as plain text, other schemes are not
  // followed, every kind shows its icon and opens its destination, and a
  // legacy citation without a kind keeps opening the file viewer.
  group('answer links', () {
    late _RecordingObserver observer;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      observer = _RecordingObserver();
    });

    tearDown(() {
      Get.reset();
    });

    Widget wrap(ChatMessage message) {
      return GetMaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(child: ChatMessageCard(message: message)),
        ),
        getPages: [
          for (final route in [
            FileViewerView.routeName,
            FileBrowserView.routeName,
            kMusicAlbumRouteName,
            kMusicPlaylistRouteName,
          ])
            GetPage(name: route, page: () => const Scaffold(body: SizedBox.shrink())),
        ],
        navigatorObservers: [observer],
      );
    }

    ChatMessage assistant(String content, List<ChatLink> links) => ChatMessage(
          id: 'msg-links',
          role: 'assistant',
          content: content,
          createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
          citations: links,
        );

    testWidgets('a resolved ref: link is tappable and opens its destination',
        (tester) async {
      final message = assistant('[Kid A](ref:L2)', [
        const ChatLink(
            label: 'Kid A', kind: 'album', targetId: 'al-42', ref: 'L2'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pump();

      expect(find.text('Kid A'), findsOneWidget);
      await tester.tap(find.text('Kid A'));
      await tester.pumpAndSettle();

      expect(observer.pushedRoutes, contains('/music/album?id=al-42'));
    });

    testWidgets('an unknown ref: renders as plain text and opens nothing',
        (tester) async {
      final message = assistant('[ghost](ref:L9)', [
        const ChatLink(
            label: 'Kid A', kind: 'album', targetId: 'al-42', ref: 'L2'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pump();

      // The unresolved link collapsed to its plain label.
      expect(find.text('ghost'), findsOneWidget);
      await tester.tap(find.text('ghost'));
      await tester.pumpAndSettle();

      expect(observer.pushedRoutes.where((r) => r != '/'), isEmpty);
    });

    testWidgets('http: and file: links in an answer are not followed',
        (tester) async {
      final message = assistant('[site](https://example.com)', const []);

      await tester.pumpWidget(wrap(message));
      await tester.pump();
      await tester.tap(find.text('site'));
      await tester.pumpAndSettle();
      expect(observer.pushedRoutes.where((r) => r != '/'), isEmpty);

      final fileMessage = assistant('[local](file:/tmp/secret.txt)', const []);
      await tester.pumpWidget(wrap(fileMessage));
      await tester.pump();
      await tester.tap(find.text('local'));
      await tester.pumpAndSettle();
      expect(observer.pushedRoutes.where((r) => r != '/'), isEmpty);
    });

    testWidgets('every kind shows its icon and opens its destination',
        (tester) async {
      final message = assistant('Links:', const [
        ChatLink(
            providerId: 'space-a',
            path: '/docs/spec.md',
            label: 'spec.md'),
        ChatLink(
            providerId: 'space-a',
            path: '/docs',
            label: 'docs',
            kind: 'folder'),
        ChatLink(label: 'Kid A', kind: 'album', targetId: 'al-42'),
        ChatLink(
            label: 'Tree in the Field',
            kind: 'track',
            targetId: 'tr-7',
            contextId: 'al-42'),
        ChatLink(label: 'Road trip', kind: 'playlist', targetId: 'pl-3'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pump();

      // The link list shows one icon per kind next to each label.
      await tester.tap(find.text('Sources'));
      await tester.pumpAndSettle();
      expect(
          find.byIcon(Icons.insert_drive_file_outlined), findsOneWidget);
      expect(find.byIcon(Icons.folder_outlined), findsOneWidget);
      expect(find.byIcon(Icons.album_outlined), findsOneWidget);
      expect(find.byIcon(Icons.music_note_outlined), findsOneWidget);
      expect(find.byIcon(Icons.queue_music_outlined), findsOneWidget);
      expect(find.text('Road trip'), findsOneWidget);

      // Each row opens its destination.
      final expectations = <String, String>{
        'spec.md': '/view?path=space-a%2Fdocs%2Fspec.md',
        'docs': '/files?path=%2Fspace-a%2Fdocs',
        'Kid A': '/music/album?id=al-42',
        'Tree in the Field': '/music/album?id=al-42&track=tr-7',
        'Road trip': '/music/playlist?id=pl-3',
      };
      for (final entry in expectations.entries) {
        await tester.tap(find.text(entry.key));
        await tester.pumpAndSettle();
        expect(observer.pushedRoutes.last, entry.value);
        Get.back();
        await tester.pumpAndSettle();
      }
    });

    testWidgets('a legacy citation without kind opens the file viewer',
        (tester) async {
      final message = assistant('Links:', const [
        ChatLink(
            providerId: 'space-a',
            path: '/team/spec.md',
            label: '/team/spec.md'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pump();

      await tester.tap(find.text('Sources'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('/team/spec.md'));
      await tester.pumpAndSettle();

      expect(observer.pushedRoutes, contains('/view?path=space-a%2Fteam%2Fspec.md'));
      expect(Get.currentRoute, startsWith(FileViewerView.routeName));
      expect(Get.parameters['path'], 'space-a/team/spec.md');
    });

    testWidgets('a legacy citation without a Space renders but does not navigate',
        (tester) async {
      final message = assistant('Links:', const [
        ChatLink(path: '/legacy/path.txt', label: '/legacy/path.txt'),
      ]);

      await tester.pumpWidget(wrap(message));
      await tester.pump();

      await tester.tap(find.text('Sources'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('/legacy/path.txt'));
      await tester.pumpAndSettle();

      expect(observer.pushedRoutes.where((r) => r != '/'), isEmpty);
    });
  });
}

class _RecordingObserver extends NavigatorObserver {
  final List<String?> pushedRoutes = <String?>[];

  @override
  void didPush(Route<dynamic> route, Route<dynamic>? previousRoute) {
    super.didPush(route, previousRoute);
    pushedRoutes.add(route.settings.name);
  }
}

/// Image.memory decodes outside the fake-async zone; the card only takes the
/// image's width once it has, so wait for the real decode before measuring
/// or tapping.
Future<void> decodeGeneratedImages(WidgetTester tester) async {
  final element = tester.element(find.byType(ChatGeneratedImageCard).first);
  await tester.runAsync(
      () => precacheImage(MemoryImage(onePixelPng), element));
  await tester.pump();
}
