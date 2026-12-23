import 'dart:async';

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';

class ChatController extends GetxController {
  ChatController(this.chatService);

  final ChatService chatService;

  final TextEditingController draftController = TextEditingController();
  final RxList<ChatSession> sessions = RxList<ChatSession>([]);
  final RxList<ChatMessage> messages = RxList<ChatMessage>([]);
  final RxnString activeSessionId = RxnString();
  final RxnString appError = RxnString();
  final RxnString historyError = RxnString();
  final RxBool sessionsLoading = false.obs;
  final RxBool messagesLoading = false.obs;
  final RxBool sending = false.obs;

  /// Reactive alias for whether the assistant is currently generating a reply.
  /// This is the single source of truth used by both the conversation list
  /// and the conversation view.
  RxBool get isGenerating => sending;

  StreamSubscription<Map<String, dynamic>>? _replySubscription;
  Completer<void>? _replyCompleter;
  int _selectionRequestId = 0;
  int _replyGeneration = 0;
  Timer? _runningReloadTimer;
  String? _runningReloadSessionId;
  Object? _conversationOwner;
  // Controller-only users (including unit tests) retain the original
  // behaviour until a route explicitly registers its visibility.
  bool _conversationVisible = true;
  int _runningReloadGeneration = 0;
  bool _runningReloadInFlight = false;

  @override
  void onClose() {
    _conversationVisible = false;
    _conversationOwner = null;
    _stopRunningReload();
    draftController.dispose();
    _cancelReplySubscription(resetSending: true);
    super.onClose();
  }

  Future<void> loadSessions() async {
    sessionsLoading.value = true;
    appError.value = null;
    try {
      sessions.assignAll(await chatService.listSessions());
    } catch (_) {
      appError.value = 'Failed to load chat sessions';
    } finally {
      sessionsLoading.value = false;
    }
  }

  Future<void> selectSession(String sessionId) async {
    final requestId = ++_selectionRequestId;
    _stopRunningReload();
    _cancelReplySubscription(resetSending: true);
    activeSessionId.value = sessionId;
    messagesLoading.value = true;
    historyError.value = null;
    try {
      final sessionMessages = await chatService.listMessages(sessionId);
      if (requestId != _selectionRequestId || activeSessionId.value != sessionId) {
        return;
      }
      messages.assignAll(sessionMessages);
      _updateRunningReload(sessionId, sessionMessages);
    } catch (_) {
      if (requestId != _selectionRequestId || activeSessionId.value != sessionId) {
        return;
      }
      messages.clear();
      historyError.value = 'Failed to load chat history';
    } finally {
      if (requestId == _selectionRequestId && activeSessionId.value == sessionId) {
        messagesLoading.value = false;
      }
    }
  }

  Future<void> createSession(String title) async {
    appError.value = null;
    try {
      final session = await chatService.createSession(title);
      sessions.insert(0, session);
      await selectSession(session.id);
    } catch (_) {
      appError.value = 'Failed to create chat session';
    }
  }

  Future<void> deleteSession(String sessionId) async {
    appError.value = null;
    try {
      final wasActive = activeSessionId.value == sessionId;
      if (wasActive) {
        _stopRunningReload();
        _cancelReplySubscription(resetSending: true);
      }
      await chatService.deleteSession(sessionId);
      sessions.removeWhere((session) => session.id == sessionId);
      if (wasActive) {
        clearActiveSession();
      }
    } catch (_) {
      appError.value = 'Failed to delete chat session';
    }
  }

  Future<void> sendCurrentMessage() {
    return _sendMessage(
      draftController.text.trim(),
      clearDraft: true,
    );
  }

  /// Opens the chat created for [sourceImages] and sends the prompt as its
  /// first message. A failed send leaves the prompt in the composer.
  Future<void> startRefinement(
      ChatSession session, List<ChatImage> sourceImages, String prompt) async {
    sessions.removeWhere((existing) => existing.id == session.id);
    sessions.insert(0, session);
    await selectSession(session.id);
    // The user may have opened another chat while this one was loading.
    if (activeSessionId.value != session.id) {
      return;
    }
    await _sendMessage(prompt, sourceImages: sourceImages, clearDraft: true);
  }

  /// Confirms exactly one server-side proposal. The fixed message and id go
  /// to the same stream endpoint; typed prose never confirms a proposal.
  Future<void> confirmProposal(String proposalId) {
    if (proposalId.isEmpty) {
      return Future<void>.value();
    }
    return _sendMessage(
      'Use these photos',
      confirmProposalId: proposalId,
      clearDraft: false,
    );
  }

  Future<void> _sendMessage(
    String draft, {
    String? confirmProposalId,
    List<ChatImage> sourceImages = const [],
    required bool clearDraft,
  }) async {
    final sessionId = activeSessionId.value;
    if (sessionId == null || draft.isEmpty || sending.value) {
      return;
    }

    _stopRunningReload();

    final userMessage = ChatMessage(
      id: 'local-user-${DateTime.now().microsecondsSinceEpoch}',
      role: 'user',
      content: draft,
      createdAt: DateTime.now().toUtc(),
      citations: const [],
      sourceImages: sourceImages,
    );
    final assistantMessage = ChatMessage(
      id: 'local-assistant-${DateTime.now().microsecondsSinceEpoch}',
      role: 'assistant',
      content: '',
      createdAt: DateTime.now().toUtc(),
      citations: const [],
      status: ChatMessageStatus.running,
    );

    messages.add(userMessage);
    messages.add(assistantMessage);
    if (clearDraft) {
      draftController.clear();
    }
    sending.value = true;
    appError.value = null;
    historyError.value = null;
    var replyStarted = false;
    var failedBeforeStart = false;

    try {
      _cancelReplySubscription();
      final replyGeneration = ++_replyGeneration;
      _replyCompleter = Completer<void>();
      _replySubscription = chatService.sendMessageAndStreamReply(
        sessionId,
        draft,
        confirmProposalId: confirmProposalId,
      ).listen(
        (event) async {
          if (replyGeneration != _replyGeneration ||
              activeSessionId.value != sessionId ||
              messages.isEmpty) {
            return;
          }
          final last = messages.last;
          if (last.role != 'assistant') {
            return;
          }
          final type = event['type'] as String?;
          final content = _extractStreamContent(event['content']);
          final citations = _extractStreamCitations(
              event['citations'], last.citations);
          final images = _extractStreamImages(
              event['images'], last.images, sessionId);
          final proposal = _extractStreamProposal(
              event['proposal'], last.proposal);
          replyStarted = true;

          if (type == 'status') {
            // A status event is progress, not answer text. It leaves the
            // current content and cumulative images untouched and is cleared
            // by the next event of any other type.
            messages.removeLast();
            messages.add(last.copyWith(
              id: event['id'] as String? ?? last.id,
              citations: citations,
              images: images,
              proposal: proposal,
              status: ChatMessageStatus.running,
              activity: event['activity'] as String?,
            ));
            messages.refresh();
            return;
          }

          final nextContent = type == 'error' || content == null
              ? last.content
              : type == 'delta'
                  ? '${last.content}$content'
                  : content;
          messages.removeLast();
          messages.add(last.copyWith(
            id: event['id'] as String? ?? last.id,
            content: nextContent,
            citations: citations,
            images: images,
            proposal: proposal,
            status: type == 'error'
                ? ChatMessageStatus.failed
                : ChatMessageStatus.running,
            error: type == 'error' ? event['content'] as String? : null,
            activity: null,
          ));
          messages.refresh();
          if (type == 'error') {
            historyError.value = 'Failed to stream assistant reply';
            unawaited(_finalizeReply(replyGeneration, sessionId));
          } else {
            unawaited(_refreshSessionMetadata(sessionId));
          }
        },
        onError: (Object error) async {
          if (replyGeneration != _replyGeneration || activeSessionId.value != sessionId) {
            return;
          }
          if (!replyStarted) {
            failedBeforeStart = true;
            messages.remove(userMessage);
            messages.remove(assistantMessage);
            if (_isProposalConflict(error, confirmProposalId)) {
              await _reloadAfterProposalConflict(sessionId, replyGeneration);
              return;
            }
            if (clearDraft) {
              draftController.text = draft;
            }
            appError.value = 'Failed to send message';
            sending.value = false;
            _completeReply();
            return;
          }
          historyError.value = 'Failed to stream assistant reply';
          final last = messages.removeLast();
          messages.add(
            last.copyWith(
              status: ChatMessageStatus.failed,
              activity: null,
            ),
          );
          messages.refresh();
          unawaited(_finalizeReply(replyGeneration, sessionId));
        },
        onDone: () {
          if (failedBeforeStart ||
              replyGeneration != _replyGeneration ||
              activeSessionId.value != sessionId) {
            return;
          }
          unawaited(_finalizeReply(replyGeneration, sessionId));
        },
      );
      await _replyCompleter?.future;
    } catch (error) {
      messages.remove(userMessage);
      messages.remove(assistantMessage);
      if (_isProposalConflict(error, confirmProposalId)) {
        await _reloadAfterProposalConflict(sessionId, _replyGeneration);
        return;
      }
      if (clearDraft) {
        draftController.text = draft;
      }
      appError.value = 'Failed to send message';
      sending.value = false;
    }
  }

  bool _isProposalConflict(Object error, String? confirmProposalId) =>
      confirmProposalId != null &&
      error is ChatRequestException &&
      error.statusCode == 409;

  /// A stale, foreign or already-confirmed proposal starts no turn. Replace
  /// the optimistic confirmation with the server's current conversation.
  Future<void> _reloadAfterProposalConflict(
      String sessionId, int replyGeneration) async {
    try {
      final latestMessages = await chatService.listMessages(sessionId);
      if (replyGeneration != _replyGeneration ||
          activeSessionId.value != sessionId) {
        return;
      }
      sending.value = false;
      messages.assignAll(latestMessages);
      _updateRunningReload(sessionId, latestMessages);
    } catch (_) {
      if (replyGeneration == _replyGeneration &&
          activeSessionId.value == sessionId) {
        sending.value = false;
        historyError.value = 'Failed to load chat history';
      }
    } finally {
      _completeReply();
    }
  }

  String? _extractStreamContent(dynamic rawContent) {
    if (rawContent is String) {
      return rawContent;
    }

    if (rawContent is Map<dynamic, dynamic>) {
      final type = rawContent['type'];
      final text = rawContent['text'];
      return type == 'text' && text is String ? text : null;
    }

    if (rawContent is List<dynamic>) {
      final text = rawContent
          .whereType<Map<dynamic, dynamic>>()
          .map((block) {
            final type = block['type'];
            final text = block['text'];
            return type == 'text' && text is String ? text : null;
          })
          .whereType<String>()
          .join();
      return text.isEmpty ? null : text;
    }

    return null;
  }

  /// Marks the route owned by [owner] as showing a conversation. Only the
  /// current owner may hide it, so a compact ChatView underneath a pushed
  /// ChatSessionView cannot accidentally stop the conversation's poll.
  void showConversation(Object owner) {
    _conversationOwner = owner;
    _conversationVisible = true;
    final sessionId = activeSessionId.value;
    if (sessionId != null) {
      _updateRunningReload(sessionId, messages.toList(growable: false));
    }
  }

  /// Hides the conversation owned by [owner] and cancels its poll. A route
  /// that is not the current owner leaves the visible conversation alone.
  void hideConversation(Object owner) {
    if (_conversationOwner != null && !identical(_conversationOwner, owner)) {
      return;
    }
    _conversationOwner = null;
    _conversationVisible = false;
    _stopRunningReload();
  }

  void clearActiveSession() {
    _stopRunningReload();
    _cancelReplySubscription(resetSending: true);
    activeSessionId.value = null;
    messages.clear();
    messagesLoading.value = false;
    sending.value = false;
    historyError.value = null;
  }

  void _cancelReplySubscription({bool resetSending = false}) {
    _replyGeneration++;
    _replySubscription?.cancel();
    _replySubscription = null;
    if (resetSending) {
      sending.value = false;
    }
    _completeReply();
  }

  void _completeReply() {
    final completer = _replyCompleter;
    _replyCompleter = null;
    if (completer != null && !completer.isCompleted) {
      completer.complete();
    }
  }

  Future<void> _finalizeReply(int replyGeneration, String sessionId) async {
    if (replyGeneration != _replyGeneration || activeSessionId.value != sessionId) {
      return;
    }
    _completeReply();
    sending.value = false;

    final last = messages.isEmpty ? null : messages.last;
    if (last != null && last.role == 'assistant' && last.status != ChatMessageStatus.failed) {
      messages.removeLast();
      messages.add(last.copyWith(
        status: ChatMessageStatus.finished,
        activity: null,
      ));
      messages.refresh();
    }

    await _refreshCurrentSession(sessionId, replyGeneration);
    await _refreshSessionMetadata(sessionId);
  }

  Future<void> _refreshCurrentSession(String sessionId, int replyGeneration) async {
    if (replyGeneration != _replyGeneration || activeSessionId.value != sessionId) {
      return;
    }
    try {
      final latestMessages = await chatService.listMessages(sessionId);
      if (replyGeneration != _replyGeneration || activeSessionId.value != sessionId) {
        return;
      }
      // On the first message of a new session the server may not have persisted
      // the turn yet. Keep the optimistic streamed copy in that case.
      final mergedMessages = _mergeRefreshedMessages(latestMessages);
      if (mergedMessages.isNotEmpty) {
        messages.assignAll(mergedMessages);
      }
      _updateRunningReload(
        sessionId,
        mergedMessages.isNotEmpty ? mergedMessages : messages.toList(),
      );
    } catch (_) {
      // Keep the locally streamed copy if the server refresh fails.
    }
  }

  /// A history response can race the last stream event and predate its
  /// cumulative fields. Keep same-message images (and progress only while the
  /// status is unchanged) instead of letting that stale response erase them.
  List<ChatMessage> _mergeRefreshedMessages(List<ChatMessage> latestMessages) {
    final previousMessages = messages.toList(growable: false);
    return latestMessages.map((latest) {
      final previous = previousMessages.firstWhereOrNull(
        (message) => message.id == latest.id,
      );
      if (previous == null) {
        return latest;
      }
      return latest.copyWith(
        images: latest.images.isEmpty ? previous.images : latest.images,
        proposal: latest.proposal ?? previous.proposal,
        activity: latest.activity ??
            (latest.status == previous.status ? previous.activity : null),
      );
    }).toList();
  }

  ChatReferenceProposal? _extractStreamProposal(
      dynamic rawProposal, ChatReferenceProposal? fallback) {
    if (rawProposal is! Map<dynamic, dynamic>) {
      return fallback;
    }
    final normalized = rawProposal.map(
      (key, value) => MapEntry(key.toString(), value),
    );
    try {
      return ChatReferenceProposal.fromJson(normalized);
    } on FormatException {
      return fallback;
    } on TypeError {
      return fallback;
    }
  }

  List<ChatImage> _extractStreamImages(
      dynamic rawImages, List<ChatImage> fallback, String sessionId) {
    if (rawImages is! List<dynamic>) {
      return fallback;
    }
    return rawImages
        .map((image) {
          if (image is! Map<dynamic, dynamic>) {
            return null;
          }
          final normalized = image.map(
            (key, value) => MapEntry(key.toString(), value),
          );
          try {
            return ChatImage.fromJson(normalized, sessionId: sessionId);
          } on FormatException {
            return null;
          } on TypeError {
            return null;
          }
        })
        .whereType<ChatImage>()
        .toList();
  }

  List<ChatLink> _extractStreamCitations(dynamic rawCitations, List<ChatLink> fallback) {
    if (rawCitations is! List<dynamic>) {
      return fallback;
    }

    return rawCitations
        .map(_extractCitation)
        .whereType<ChatLink>()
        .toList();
  }

  ChatLink? _extractCitation(dynamic citation) {
    if (citation is String && citation.isNotEmpty) {
      return ChatLink.fromJson(citation);
    }

    if (citation is Map<dynamic, dynamic>) {
      final normalized = citation.map(
        (key, value) => MapEntry(key.toString(), value),
      );
      try {
        return ChatLink.fromJson(normalized);
      } on FormatException {
        return null;
      }
    }

    return null;
  }

  /// Starts the R10 poll only for an opened chat whose last message is still
  /// running. A single timer belongs to the active session; selecting another
  /// chat, closing it, or disposing the controller invalidates its callbacks.
  void _updateRunningReload(String sessionId, List<ChatMessage> latestMessages) {
    if (!_conversationVisible ||
        activeSessionId.value != sessionId ||
        sending.value) {
      _stopRunningReload();
      return;
    }
    final last = latestMessages.isEmpty ? null : latestMessages.last;
    if (last == null || last.status != ChatMessageStatus.running) {
      _stopRunningReload();
      return;
    }
    if (_runningReloadTimer != null && _runningReloadSessionId == sessionId) {
      return;
    }

    _stopRunningReload();
    final generation = _runningReloadGeneration;
    _runningReloadSessionId = sessionId;
    _runningReloadTimer = Timer.periodic(const Duration(seconds: 3), (_) {
      unawaited(_reloadRunningSession(sessionId, generation));
    });
  }

  Future<void> _reloadRunningSession(String sessionId, int generation) async {
    if (generation != _runningReloadGeneration ||
        activeSessionId.value != sessionId ||
        _runningReloadInFlight) {
      return;
    }
    _runningReloadInFlight = true;
    try {
      final latestMessages = await chatService.listMessages(sessionId);
      if (generation != _runningReloadGeneration ||
          activeSessionId.value != sessionId) {
        return;
      }
      final mergedMessages = _mergeRefreshedMessages(latestMessages);
      if (mergedMessages.isNotEmpty) {
        messages.assignAll(mergedMessages);
      }
      _updateRunningReload(
        sessionId,
        mergedMessages.isNotEmpty ? mergedMessages : messages.toList(),
      );
    } catch (_) {
      // A transient reload failure must not stop the next three-second poll.
    } finally {
      if (generation == _runningReloadGeneration) {
        _runningReloadInFlight = false;
      }
    }
  }

  void _stopRunningReload() {
    _runningReloadGeneration++;
    _runningReloadTimer?.cancel();
    _runningReloadTimer = null;
    _runningReloadSessionId = null;
    _runningReloadInFlight = false;
  }

  Future<void> _refreshSessionMetadata(String sessionId) async {
    try {
      final latestSessions = await chatService.listSessions();
      final latestSession = latestSessions.firstWhereOrNull((session) => session.id == sessionId);
      if (latestSession == null) {
        return;
      }

      final index = sessions.indexWhere((session) => session.id == sessionId);
      if (index >= 0) {
        sessions[index] = latestSession;
      } else {
        sessions.insert(0, latestSession);
      }
    } catch (_) {
      // Keep the current sidebar state when refresh fails.
    }
  }
}
