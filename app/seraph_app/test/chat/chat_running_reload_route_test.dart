import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_controller.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/chat/chat_session_view.dart';
import 'package:seraph_app/src/chat/chat_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import '../gallery/gallery_test_support.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _RouteChatService service;
  late ChatController controller;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    service = _RouteChatService();
    controller = ChatController(service);
    Get.put<ChatController>(controller);
    Get.put<ShareController>(FakeShareController());
  });

  tearDown(() {
    controller.onClose();
    Get.reset();
  });

  testWidgets('back closes running-chat polling and reopening restarts it', (tester) async {
    await tester.pumpWidget(_routeApp());
    await tester.pumpAndSettle();

    expect(controller.activeSessionId.value, 'session-1');
    final readsWhileOpen = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsWhileOpen),
        reason: 'the visible running conversation must poll');

    await tester.tap(find.byIcon(Icons.arrow_back));
    await tester.pumpAndSettle();
    expect(Get.currentRoute, ChatView.routeName);
    final readsAfterBack = service.messageReads;

    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, readsAfterBack,
        reason: 'Back must dispose the conversation polling lifecycle');

    await tester.tap(find.text('Running chat'));
    await tester.pumpAndSettle();
    expect(Get.currentRoute, startsWith(ChatSessionView.routeName));
    final readsAfterReopen = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsAfterReopen),
        reason: 'reopening the conversation must restart polling');
  });

  for (final size in const [Size(420, 900), Size(1200, 900)]) {
    testWidgets('opening the active chat keeps its running reply (${size.width})',
        (tester) async {
      await controller.selectSession('session-1');
      controller.sending.value = true;
      final readsBefore = service.messageReads;

      await tester.pumpWidget(_routeApp(size: size));
      await tester.pump();
      await tester.pump(const Duration(seconds: 1));

      expect(service.messageReads, readsBefore,
          reason: 'reselecting would cancel the reply stream');
      expect(controller.sending.value, isTrue);
    });
  }

  testWidgets('leaving and returning to large ChatView controls polling', (tester) async {
    await tester.pumpWidget(_routeApp(
      initialRoute: ChatView.routeName,
      size: const Size(1200, 900),
    ));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Running chat'));
    await tester.pumpAndSettle();

    final readsWhileOpen = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsWhileOpen));

    Get.offNamed('/other');
    await tester.pumpAndSettle();
    final readsAfterLeaving = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, readsAfterLeaving);

    Get.offNamed(ChatView.routeName);
    await tester.pumpAndSettle();
    final readsAfterReturn = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsAfterReturn));
  });

  testWidgets('compact-to-large resize keeps the visible conversation polling', (tester) async {
    tester.view.devicePixelRatio = 1;
    tester.view.physicalSize = const Size(420, 900);
    addTearDown(tester.view.reset);
    await tester.pumpWidget(_routeApp(size: null));
    await tester.pumpAndSettle();

    final readsBeforeResize = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsBeforeResize));

    tester.view.physicalSize = const Size(1200, 900);
    await tester.pump();
    await tester.pumpAndSettle();
    final readsAfterResize = service.messageReads;
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(service.messageReads, greaterThan(readsAfterResize),
        reason: 'a resize must not hide a conversation that remains on screen');
  });
}

Widget _routeApp({
  String initialRoute = '${ChatSessionView.routeName}?id=session-1',
  Size? size = const Size(420, 900),
}) {
  final app = GetMaterialApp(
    initialRoute: initialRoute,
    getPages: [
      GetPage(name: ChatView.routeName, page: () => const ChatView()),
      GetPage(
          name: ChatSessionView.routeName,
          page: () => const ChatSessionView()),
      GetPage(
        name: '/other',
        page: () => const Scaffold(body: Text('Other route')),
      ),
    ],
  );
  if (size == null) {
    return app;
  }
  return MediaQuery(
    data: MediaQueryData(size: size),
    child: app,
  );
}

class _RouteChatService extends ChatService {
  _RouteChatService() : super(FakeSettingsController(), FakeLoginController());

  int messageReads = 0;
  final List<ChatSession> sessions = [
    ChatSession(
      id: 'session-1',
      title: 'Running chat',
      headline: 'Running chat',
      preview: 'Working',
      status: ChatSessionStatus.running,
      userId: 'alice',
      createdAt: DateTime.parse('2026-04-12T00:00:00Z'),
      updatedAt: DateTime.parse('2026-04-12T00:00:01Z'),
      lastMessageAt: DateTime.parse('2026-04-12T00:00:02Z'),
    ),
  ];
  final List<ChatMessage> messages = [
    ChatMessage(
      id: 'assistant-1',
      role: 'assistant',
      content: 'Working',
      createdAt: DateTime.parse('2026-04-12T00:00:03Z'),
      citations: const [],
      status: ChatMessageStatus.running,
    ),
  ];

  @override
  Future<List<ChatSession>> listSessions() async => List.from(sessions);

  @override
  Future<List<ChatMessage>> listMessages(String sessionId) async {
    messageReads++;
    return List.from(messages);
  }
}
