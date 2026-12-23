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

  late List<List<int>?> pictures;
  late int started;
  setUp(() {
    pictures = [
      [1, 2, 3]
    ];
    started = 0;
  });

  final button = find.byTooltip('Refine this image with AI');
  final confirm = find.widgetWithText(FilledButton, 'Refine');

  Future<void> pump(WidgetTester tester) async {
    await tester.pumpWidget(GetMaterialApp(
      home: Scaffold(
        appBar: AppBar(actions: [
          RefineImageButton(
            sources: () async => [
              for (final bytes in pictures)
                (
                  filename: 'cat.jpg',
                  loadBytes: () async =>
                      bytes == null ? null : Uint8List.fromList(bytes),
                  preview: null,
                ),
            ],
            onStarted: () => started++,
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
    expect(started, 1);
  });

  testWidgets('several pictures are numbered, sent in order, all or nothing',
      (tester) async {
    pictures = [
      [1],
      null
    ];
    await pump(tester);
    await tester.tap(button);
    await tester.pumpAndSettle();
    expect(find.text('1'), findsOneWidget);
    expect(find.text('2'), findsOneWidget);
    await tester.enterText(find.byType(TextField), 'Combine');
    await tester.pump();

    await tester.tap(confirm);
    await tester.pumpAndSettle();
    expect(find.text('Picture 2: Could not read this image.'), findsOneWidget);
    expect(service.uploads, 0);

    pictures = [
      [1],
      [2]
    ];
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    await tester.pumpWidget(const SizedBox());
    await pump(tester);
    await tester.tap(button);
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'Combine');
    await tester.pump();
    service.failWith = 415;
    service.detail = {'picture': 2};
    await tester.tap(confirm);
    await tester.pumpAndSettle();
    expect(find.text('Picture 2: This image format cannot be read.'),
        findsOneWidget);
    expect(started, 0);

    service.failWith = null;
    await tester.tap(confirm);
    await tester.pumpAndSettle();
    expect(service.bytes, [
      [1],
      [2]
    ]);
    expect(started, 1);
  });
}

class _RefineService extends ChatService {
  _RefineService() : super(FakeSettingsController(), FakeLoginController());

  bool available = true;
  int? failWith;
  int uploads = 0;
  Map<String, int>? detail;
  List<List<int>> bytes = [];
  Completer<void>? gate;
  final List<String> sent = [];

  @override
  Future<bool> canRefineImages() async => available;

  @override
  Future<({ChatSession session, List<ChatImage> sourceImages})>
      createRefinement(
          List<({String filename, Uint8List bytes})> images) async {
    uploads++;
    bytes = [for (final image in images) image.bytes.toList()];
    await gate?.future;
    final status = failWith;
    if (status != null) {
      final request = RequestOptions(path: '/refinements');
      throw DioException(
        requestOptions: request,
        response: Response(
            requestOptions: request,
            statusCode: status,
            data: detail == null ? null : {'detail': detail}),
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
      sourceImages: [
        ChatImage(
          id: 'source-1',
          sessionId: 'session-9',
          mediaType: 'image/jpeg',
          createdAt: now,
          isSource: true,
        ),
      ],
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
