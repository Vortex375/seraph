import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_controller.dart';
import 'package:seraph_app/src/chat/chat_view.dart';
import 'package:seraph_app/src/chat/chat_widgets.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

/// One conversation as its own page (route `/chat/session?id=<sessionId>`,
/// US4). Its [Scaffold] [AppBar] holds the back button and the reactive
/// session title and replaces the main navigation bar while a chat is open
/// (FR-016): no second bar is stacked under it.
///
/// Back pops when there is a previous route; a chat opened directly by its
/// link (FR-017) lands back on the chat list instead of leaving the app. On
/// a large layout [ChatView]'s split view already shows the conversation, so
/// the route redirects to `/chat` with the session selected.
class ChatSessionView extends StatefulWidget {
  const ChatSessionView({super.key});

  static const routeName = '/chat/session';

  @override
  State<ChatSessionView> createState() => _ChatSessionViewState();
}

class _ChatSessionViewState extends State<ChatSessionView> {
  late final ChatController controller;
  bool _layoutHandled = false;

  @override
  void initState() {
    super.initState();
    controller = Get.find<ChatController>();
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final isLargeLayout = MediaQuery.sizeOf(context).width >= 800;
    final isCurrent = ModalRoute.of(context)?.isCurrent ?? true;
    // Width does not determine visibility here. The large-layout redirect is
    // one-time; until it replaces this route (and after a compact-to-large
    // resize when no redirect occurs), the conversation remains on screen.
    if (isCurrent) {
      controller.showConversation(this);
    } else {
      controller.hideConversation(this);
    }
    if (_layoutHandled) {
      return;
    }
    _layoutHandled = true;
    final sessionId = Get.parameters['id'];
    // Navigate from a post-frame callback: the route must not be replaced
    // while the first frame is still being built.
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) {
        return;
      }
      if (isLargeLayout) {
        if (_hasSessionId(sessionId)) {
          // selectSession sets activeSessionId synchronously, so the
          // replacement ChatView builds with the session already selected.
          unawaited(controller.selectSession(sessionId!));
        }
        Get.offNamed(ChatView.routeName);
        return;
      }
      if (_hasSessionId(sessionId) && sessionId != controller.activeSessionId.value) {
        unawaited(controller.selectSession(sessionId!));
      }
    });
  }

  @override
  void dispose() {
    controller.hideConversation(this);
    super.dispose();
  }

  bool _hasSessionId(String? sessionId) => sessionId != null && sessionId.isNotEmpty;

  void _handleBack() {
    if (Navigator.of(context).canPop()) {
      Get.back();
    } else {
      Get.offNamed(ChatView.routeName);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Builder(
      builder: (context) {
        // System back (browser back, Android back): pop when there is a
        // previous route, otherwise land on the chat list (FR-017).
        final canPop = Navigator.of(context).canPop();
        return PopScope(
          canPop: canPop,
          onPopInvokedWithResult: (didPop, _) {
            if (!didPop) {
              Get.offNamed(ChatView.routeName);
            }
          },
          child: Scaffold(
            bottomNavigationBar: const MediaBottomBar(),
            appBar: AppBar(
              leading: IconButton(
                icon: const Icon(Icons.arrow_back),
                onPressed: _handleBack,
              ),
              title: Obx(() {
                final activeSessionId = controller.activeSessionId.value;
                final activeSession = controller.sessions.firstWhereOrNull(
                  (session) => session.id == activeSessionId,
                );
                return Text(
                  activeSession?.headline ?? 'Conversation',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                );
              }),
            ),
            body: Obx(() {
              final activeSessionId = controller.activeSessionId.value;
              final activeSession = controller.sessions.firstWhereOrNull(
                (session) => session.id == activeSessionId,
              );
              return ChatConversationPane(
                sessionTitle: activeSession?.headline,
                messages: controller.messages.toList(growable: false),
                loading: controller.messagesLoading.value,
                errorText: controller.historyError.value,
                hasActiveSession: activeSessionId != null,
                isGenerating: controller.sending.value,
                draftController: controller.draftController,
                onSend: controller.sendCurrentMessage,
                onConfirmProposal: controller.confirmProposal,
                sessionId: activeSessionId,
              );
            }),
          ),
        );
      },
    );
  }
}
