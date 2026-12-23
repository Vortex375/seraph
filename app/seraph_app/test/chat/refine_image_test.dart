import 'dart:async';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/chat/chat_controller.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/chat/chat_session_view.dart';
import 'package:seraph_app/src/chat/refine_image.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import '../gallery/gallery_test_support.dart';

void main() {
  late _RefineService service;
  late ChatController controller;
  late FakeShareController share;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    service = _RefineService();
    controller = ChatController(service);
    share = FakeShareController();
    Get.put<ChatService>(service);
    Get.put<ChatController>(controller);
    Get.put<ShareController>(share);
  });

  tearDown(() {
    controller.onClose();
    Get.reset();
  });

  final button = find.byTooltip('Refine this image with AI');
  final confirm = find.widgetWithText(FilledButton, 'Refine');

  Future<void> pump(WidgetTester tester) async {
    await tester.pumpWidget(GetMaterialApp(
      home: Scaffold(
        appBar: AppBar(actions: [
          RefineImageButton(
            filename: 'cat.jpg',
            loadBytes: () async => Uint8List.fromList([1, 2, 3]),
          ),
        ]),
      ),
      getPages: [
        GetPage(
            name: ChatSessionView.routeName,
            page: () => const Scaffold(body: Text('The chat'))),
      ],
    ));
    await tester.pumpAndSettle();
  }

  testWidgets('no button when the server cannot refine', (tester) async {
    service.available = false;
    await pump(tester);
    expect(button, findsNothing);
  });

  testWidgets('no button in share mode', (tester) async {
    share.shareMode.value = true;
    await pump(tester);
    expect(button, findsNothing);
  });

  testWidgets('cancel and an empty prompt create nothing', (tester) async {
    await pump(tester);
    await tester.tap(button);
    await tester.pumpAndSettle();

    expect(find.textContaining('external image service'), findsOneWidget);
    expect(tester.widget<FilledButton>(confirm).onPressed, isNull);
    await tester.enterText(find.byType(TextField), '   ');
    await tester.pump();
    expect(tester.widget<FilledButton>(confirm).onPressed, isNull);

    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(service.uploads, 0);
  });

  testWidgets('errors keep the prompt; success opens the chat and sends it',
      (tester) async {
    await pump(tester);
    await tester.tap(button);
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'Pink sky');
    await tester.pump();

    for (final (status, message) in [
      (413, 'too large'),
      (415, 'format cannot be read'),
      (409, 'not available'),
      (500, 'Check your connection'),
    ]) {
      service.failWith = status;
      await tester.tap(confirm);
      await tester.pumpAndSettle();
      expect(find.textContaining(message), findsOneWidget);
      expect(find.text('Pink sky'), findsOneWidget);
    }

    service.failWith = null;
    service.uploads = 0;
    final gate = service.gate = Completer<void>();
    await tester.tap(confirm);
    await tester.pump();
    expect(tester.widget<FilledButton>(confirm).onPressed, isNull);
    await tester.tap(confirm, warnIfMissed: false);
    gate.complete();
    await tester.pumpAndSettle();

    expect(service.uploads, 1);
    expect(find.text('The chat'), findsOneWidget);
    expect(Get.parameters['id'], 'session-9');
    expect(controller.activeSessionId.value, 'session-9');
    expect(service.sent, ['Pink sky']);
  });
}

class _RefineService extends ChatService {
  _RefineService() : super(FakeSettingsController(), FakeLoginController());

  bool available = true;
  int? failWith;
  int uploads = 0;
  Completer<void>? gate;
  final List<String> sent = [];

  @override
  Future<bool> canRefineImages() async => available;

  @override
  Future<({ChatSession session, ChatImage sourceImage})> createRefinement(
      Uint8List bytes, String filename) async {
    uploads++;
    await gate?.future;
    final status = failWith;
    if (status != null) {
      final request = RequestOptions(path: '/refinements');
      throw DioException(
        requestOptions: request,
        response: Response(requestOptions: request, statusCode: status),
      );
    }
    final now = DateTime.utc(2026, 12, 23);
    return (
      session: ChatSession(
        id: 'session-9',
        title: 'New chat',
        headline: 'New chat',
        preview: '',
        status: ChatSessionStatus.finished,
        userId: 'alice',
        createdAt: now,
        updatedAt: now,
        lastMessageAt: now,
      ),
      sourceImage: ChatImage(
        id: 'source-1',
        sessionId: 'session-9',
        mediaType: 'image/jpeg',
        createdAt: now,
        isSource: true,
      ),
    );
  }

  @override
  Future<List<ChatSession>> listSessions() async => [];

  @override
  Future<List<ChatMessage>> listMessages(String sessionId) async => [];

  @override
  Stream<Map<String, dynamic>> sendMessageAndStreamReply(
    String sessionId,
    String message, {
    String? confirmProposalId,
  }) {
    sent.add(message);
    return const Stream.empty();
  }
}
