import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/chat/chat_controller.dart';
import 'package:seraph_app/src/chat/chat_session_view.dart';
import 'package:seraph_app/src/chat/chat_widgets.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

class ChatView extends StatefulWidget {
  const ChatView({super.key});

  static const routeName = '/chat';

  @override
  State<ChatView> createState() => _ChatViewState();
}

class _ChatViewState extends State<ChatView> {
  late final ChatController controller;

  @override
  void initState() {
    super.initState();
    controller = Get.find<ChatController>();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      controller.loadSessions();
    });
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final isLargeLayout = MediaQuery.sizeOf(context).width >= 800;
    final isCurrent = ModalRoute.of(context)?.isCurrent ?? true;
    if (isLargeLayout && isCurrent) {
      controller.showConversation(this);
    } else {
      // A compact ChatView is only the session list. In particular, it must
      // not keep polling after ChatSessionView backs out to this route.
      controller.hideConversation(this);
    }
  }

  @override
  void dispose() {
    controller.hideConversation(this);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final isLargeLayout = MediaQuery.sizeOf(context).width >= 800;
    return Obx(() {
      final sessions = controller.sessions.toList(growable: false);
      final messages = controller.messages.toList(growable: false);
      final activeSessionId = controller.activeSessionId.value;
      final activeSession = sessions.firstWhereOrNull(
        (session) => session.id == activeSessionId,
      );

      final sessionList = ChatSessionList(
        sessions: sessions,
        activeSessionId: activeSessionId,
        isGenerating: controller.sending.value,
        onSelectSession: (sessionId) async {
          await controller.selectSession(sessionId);
          // US4: on a compact layout the conversation opens as its own page
          // with its own top bar; the large layout shows the split view.
          if (!isLargeLayout && mounted) {
            Get.toNamed('${ChatSessionView.routeName}?id=$sessionId');
          }
        },
        onNewChat: () async {
          final previousSessionId = controller.activeSessionId.value;
          await controller.createSession('New chat');
          final createdSuccessfully = controller.activeSessionId.value != null &&
              controller.activeSessionId.value != previousSessionId &&
              controller.appError.value == null;
          final createdSessionId = controller.activeSessionId.value;
          if (!isLargeLayout && mounted && createdSuccessfully && createdSessionId != null) {
            Get.toNamed('${ChatSessionView.routeName}?id=$createdSessionId');
          }
        },
        onDeleteSession: (sessionId) async {
          final shouldDelete = await Get.dialog<bool>(
            AlertDialog(
              title: const Text('Delete chat?'),
              content: const Text('This conversation will be removed.'),
              actions: [
                TextButton(
                  onPressed: () => Get.back(result: false),
                  child: const Text('Cancel'),
                ),
                FilledButton(
                  onPressed: () => Get.back(result: true),
                  child: const Text('Delete'),
                ),
              ],
            ),
          );
          if (shouldDelete == true) {
            await controller.deleteSession(sessionId);
          }
        },
        loading: controller.sessionsLoading.value,
        errorText: controller.appError.value,
      );

      final conversationPane = ChatConversationPane(
        sessionTitle: activeSession?.headline,
        messages: messages,
        loading: controller.messagesLoading.value,
        errorText: controller.historyError.value,
        hasActiveSession: activeSessionId != null,
        isGenerating: controller.sending.value,
        draftController: controller.draftController,
        onSend: controller.sendCurrentMessage,
        onConfirmProposal: controller.confirmProposal,
        sessionId: activeSessionId,
        // The pane is only rendered on the large layout, where the title
        // shows as an in-pane heading; ChatSessionView carries it in its
        // app bar instead.
        showTitleHeading: isLargeLayout,
      );

      return Scaffold(
        bottomNavigationBar: const MediaBottomBar(),
        appBar: seraphAppBar(
          context,
          name: 'Chat',
          routeName: ChatView.routeName,
        ),
        body: isLargeLayout
            ? Row(
                children: [
                  SizedBox(
                    width: 360,
                    child: sessionList,
                  ),
                  const VerticalDivider(width: 1),
                  Expanded(child: conversationPane),
                ],
              )
            : sessionList,
      );
    });
  }
}
