import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/share/send_files.dart';

import '../gallery/gallery_test_support.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('ChatImageView', () {
    late List<MethodCall> systemUiCalls;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      systemUiCalls = [];
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'SystemChrome.setEnabledSystemUIMode') {
          systemUiCalls.add(call);
        }
        return null;
      });
    });

    tearDown(() {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
      Get.reset();
    });

    Widget preview({bool withCoordinates = true}) => ChatImageView(
          sessionId: withCoordinates ? 'session-1' : null,
          imageId: withCoordinates ? 'image-1' : null,
          fetchImage: (sessionId, imageId) async {
            expect(sessionId, 'session-1');
            expect(imageId, 'image-1');
            return onePixelPng;
          },
        );

    testWidgets('the Source Image preview is titled "Original image"', (tester) async {
      await tester.pumpWidget(GetMaterialApp(
        home: ChatImageView(
          sessionId: 'session-1',
          imageId: 'source-1',
          image: ChatImage(
            id: 'source-1',
            sessionId: 'session-1',
            mediaType: 'image/jpeg',
            createdAt: DateTime.parse('2026-12-23T10:00:00Z'),
            isSource: true,
          ),
          fetchImage: (sessionId, imageId) async => onePixelPng,
        ),
      ));
      await tester.pumpAndSettle();

      expect(find.text('Original image'), findsOneWidget);
      expect(find.text('Generated image'), findsNothing);
    });

    testWidgets('Send hands over the image under its file name',
        (tester) async {
      final sendFiles = _RecordingSendFiles();
      await tester.pumpWidget(GetMaterialApp(
        home: ChatImageView(
          sessionId: 'session-1',
          imageId: 'image-1234567890',
          image: ChatImage(
            id: 'image-1234567890',
            sessionId: 'session-1',
            mediaType: 'image/png',
            createdAt: DateTime.parse('2026-12-24T10:00:00Z'),
          ),
          fetchImage: (sessionId, imageId) async => onePixelPng,
          sendFiles: sendFiles,
        ),
      ));
      await tester.pumpAndSettle();

      await tester.tap(find.byTooltip('Send'));
      await tester.pumpAndSettle();

      expect(sendFiles.sent,
          [('generated-20261224-100000-image-12.png', 'image/png')]);
    });

    testWidgets('no Send button off Android', (tester) async {
      await tester.pumpWidget(GetMaterialApp(home: preview()));
      await tester.pumpAndSettle();

      expect(find.byTooltip('Send'), findsNothing);
    });

    testWidgets('tap hides and shows the app bar and system bars', (tester) async {
      await tester.pumpWidget(GetMaterialApp(home: preview()));
      await tester.pumpAndSettle();

      expect(find.byType(AppBar), findsOneWidget);
      expect(find.text('Generated image'), findsOneWidget);
      expect(tester.widget<InteractiveViewer>(find.byType(InteractiveViewer)).maxScale, 4);

      await tester.tap(find.byKey(const Key('chat-image-preview')));
      await tester.pumpAndSettle();
      expect(find.byType(AppBar), findsNothing);
      expect(systemUiCalls.last.arguments.toString(), contains('immersive'));

      await tester.tap(find.byKey(const Key('chat-image-preview')));
      await tester.pumpAndSettle();
      expect(find.byType(AppBar), findsOneWidget);
      expect(systemUiCalls.last.arguments.toString(), contains('edgeToEdge'));
    });

    testWidgets('pinch zooms and a drag pans the image transformation', (tester) async {
      await tester.pumpWidget(GetMaterialApp(home: preview()));
      await tester.pumpAndSettle();

      InteractiveViewer viewer() =>
          tester.widget<InteractiveViewer>(find.byType(InteractiveViewer));
      final controller = viewer().transformationController!;
      expect(controller.value.getMaxScaleOnAxis(), 1);

      final first = TestPointer(1, PointerDeviceKind.touch);
      final second = TestPointer(2, PointerDeviceKind.touch);
      await tester.sendEventToBinding(first.down(const Offset(350, 300)));
      await tester.sendEventToBinding(second.down(const Offset(450, 300)));
      await tester.sendEventToBinding(first.move(const Offset(300, 300)));
      await tester.sendEventToBinding(second.move(const Offset(500, 300)));
      await tester.pump();
      await tester.sendEventToBinding(first.up());
      await tester.sendEventToBinding(second.up());
      await tester.pumpAndSettle();

      final zoomed = controller.value.clone();
      expect(zoomed.getMaxScaleOnAxis(), greaterThan(1));
      expect(viewer().panEnabled, isTrue);

      await tester.drag(
          find.byKey(const Key('chat-image-preview')), const Offset(80, 40));
      await tester.pumpAndSettle();

      final panned = controller.value;
      expect(panned.getMaxScaleOnAxis(),
          closeTo(zoomed.getMaxScaleOnAxis(), 0.001));
      final translationDelta = panned.getTranslation() - zoomed.getTranslation();
      expect(translationDelta.length, greaterThan(1));
    });

    testWidgets('closing while hidden restores edge-to-edge system bars', (tester) async {
      await tester.pumpWidget(GetMaterialApp(home: preview()));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('chat-image-preview')));
      await tester.pumpAndSettle();
      expect(find.byType(AppBar), findsNothing);

      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
      expect(systemUiCalls.last.arguments.toString(), contains('edgeToEdge'));
    });

    testWidgets('back pops to the previous chat route', (tester) async {
      await tester.pumpWidget(GetMaterialApp(
        home: Builder(
          builder: (context) => Scaffold(
            body: Column(
              children: [
                const Text('Previous chat'),
                ElevatedButton(
                  onPressed: () => Get.toNamed(
                      '/chat/image?session=session-1&image=image-1'),
                  child: const Text('Open image'),
                ),
              ],
            ),
          ),
        ),
        getPages: [
          GetPage(
            name: ChatImageView.routeName,
            page: () => preview(withCoordinates: false),
          ),
        ],
      ));
      await tester.tap(find.text('Open image'));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Back'));
      await tester.pumpAndSettle();

      expect(find.text('Previous chat'), findsOneWidget);
      expect(Get.currentRoute, isNot(startsWith(ChatImageView.routeName)));
    });

    testWidgets('back from a direct link lands on the chat', (tester) async {
      await tester.pumpWidget(GetMaterialApp(
        initialRoute: '/chat/image?session=session-1&image=image-1',
        getPages: [
          GetPage(
            name: ChatImageView.routeName,
            page: () => preview(withCoordinates: false),
          ),
          GetPage(
            name: '/chat',
            page: () => const Scaffold(body: Text('Chat list')),
          ),
        ],
      ));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('Back'));
      await tester.pumpAndSettle();

      expect(Get.currentRoute, startsWith('/chat'));
      expect(Get.currentRoute, isNot(startsWith(ChatImageView.routeName)));
      expect(find.textContaining('Chat'), findsOneWidget);
    });
  });
}

class _RecordingSendFiles extends SendFiles {
  final sent = <(String, String)>[];

  @override
  Future<void> cleanupOldSendSessions() async {}

  @override
  Future<void> sendBytes(Uint8List bytes, String name, String mimeType) async =>
      sent.add((name, mimeType));
}
