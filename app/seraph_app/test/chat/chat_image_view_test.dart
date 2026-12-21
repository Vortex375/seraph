import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';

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
