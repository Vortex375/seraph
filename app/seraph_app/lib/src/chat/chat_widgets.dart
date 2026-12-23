import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_navigation.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/gallery/gallery_image_loader.dart';

class ChatSessionList extends StatelessWidget {
  const ChatSessionList({
    super.key,
    required this.sessions,
    required this.activeSessionId,
    required this.isGenerating,
    required this.onSelectSession,
    required this.onNewChat,
    required this.onDeleteSession,
    required this.loading,
    required this.errorText,
  });

  final List<ChatSession> sessions;
  final String? activeSessionId;
  final bool isGenerating;
  final ValueChanged<String> onSelectSession;
  final VoidCallback onNewChat;
  final ValueChanged<String> onDeleteSession;
  final bool loading;
  final String? errorText;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
          child: FilledButton.icon(
            onPressed: onNewChat,
            icon: const Icon(Icons.add_comment_outlined),
            label: const Text('New chat'),
          ),
        ),
        if (errorText != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
            child: Text(
              errorText!,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
            ),
          ),
        Expanded(
          child: loading
              ? const Center(child: CircularProgressIndicator())
              : sessions.isEmpty
                  ? const Center(child: Text('No conversations yet'))
                  : ListView.builder(
                      itemCount: sessions.length,
                      itemBuilder: (context, index) {
                        final session = sessions[index];
                        final selected = session.id == activeSessionId;
                        final isRunning = selected
                            ? isGenerating
                            : session.status == ChatSessionStatus.running;
                        return ListTile(
                          selected: selected,
                          leading: Icon(
                            isRunning ? Icons.sync : Icons.check_circle_outline,
                            color: isRunning ? Theme.of(context).colorScheme.primary : null,
                          ),
                          title: Text(session.headline),
                          subtitle: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              if (session.preview.isNotEmpty) Text(session.preview, maxLines: 2, overflow: TextOverflow.ellipsis),
                              Text(isRunning ? 'Running' : 'Finished'),
                            ],
                          ),
                          trailing: IconButton(
                            icon: const Icon(Icons.delete_outline),
                            tooltip: 'Delete chat',
                            onPressed: () => onDeleteSession(session.id),
                          ),
                          onTap: () => onSelectSession(session.id),
                        );
                      },
                    ),
        ),
      ],
    );
  }
}

class ChatConversationPane extends StatefulWidget {
  const ChatConversationPane({
    super.key,
    required this.sessionTitle,
    required this.messages,
    required this.loading,
    required this.errorText,
    required this.hasActiveSession,
    required this.isGenerating,
    required this.draftController,
    required this.onSend,
    this.showTitleHeading = false,
    this.sessionId,
    this.fetchImage,
    this.onConfirmProposal,
  });

  final String? sessionTitle;
  final List<ChatMessage> messages;
  final bool loading;
  final String? errorText;
  final bool hasActiveSession;
  final bool isGenerating;
  final TextEditingController draftController;
  final VoidCallback onSend;
  final String? sessionId;
  final ChatImageFetcher? fetchImage;
  final ValueChanged<String>? onConfirmProposal;

  /// Whether the session title shows as an in-pane heading. Only the large
  /// layout (ChatView's split view) sets it; inside [ChatSessionView] the
  /// app bar carries the title instead (US4).
  final bool showTitleHeading;

  @override
  State<ChatConversationPane> createState() => _ChatConversationPaneState();
}

class _ChatConversationPaneState extends State<ChatConversationPane> {
  late final ScrollController _scrollController;
  late final FocusNode _composerFocusNode;

  @override
  void initState() {
    super.initState();
    _scrollController = ScrollController();
    _composerFocusNode = FocusNode(onKeyEvent: _handleComposerKey);
  }

  @override
  void didUpdateWidget(covariant ChatConversationPane oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.hasActiveSession &&
        (!oldWidget.hasActiveSession ||
            oldWidget.messages.length != widget.messages.length ||
            _lastMessageChanged(oldWidget.messages, widget.messages))) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!_scrollController.hasClients) {
          return;
        }
        _scrollController.animateTo(
          _scrollController.position.maxScrollExtent,
          duration: const Duration(milliseconds: 150),
          curve: Curves.easeOut,
        );
      });
    }
  }

  bool _lastMessageChanged(List<ChatMessage> previous, List<ChatMessage> next) {
    if (previous.isEmpty || next.isEmpty) {
      return false;
    }
    final oldLast = previous.last;
    final newLast = next.last;
    return oldLast.content != newLast.content ||
        oldLast.citations != newLast.citations ||
        oldLast.images != newLast.images ||
        oldLast.proposal != newLast.proposal ||
        oldLast.activity != newLast.activity;
  }

  @override
  void dispose() {
    _composerFocusNode.dispose();
    _scrollController.dispose();
    super.dispose();
  }

  KeyEventResult _handleComposerKey(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent) {
      return KeyEventResult.ignored;
    }

    if (event.logicalKey != LogicalKeyboardKey.enter) {
      return KeyEventResult.ignored;
    }

    if (HardwareKeyboard.instance.isShiftPressed) {
      return KeyEventResult.ignored;
    }

    widget.onSend();
    return KeyEventResult.handled;
  }

  @override
  Widget build(BuildContext context) {
    if (!widget.hasActiveSession) {
      return const Center(
        child: Column(
          mainAxisAlignment: MainAxisAlignment.center,
          children: [
            Icon(Icons.chat_bubble_outline, size: 48),
            SizedBox(height: 12),
            Text('Select a conversation'),
          ],
        ),
      );
    }

    return Column(
      children: [
        if (widget.showTitleHeading)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(
                widget.sessionTitle ?? 'Conversation',
                style: Theme.of(context).textTheme.titleLarge,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
          ),
        if (widget.errorText != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(
                widget.errorText!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
          ),
        Expanded(
          child: widget.loading
              ? const Center(child: CircularProgressIndicator())
              : widget.messages.isEmpty
                  ? const Center(child: Text('No messages yet'))
                  : SelectionArea(
                      child: ListView.builder(
                        controller: _scrollController,
                        padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
                        itemCount: widget.messages.length,
                        itemBuilder: (context, index) {
                          final message = widget.messages[index];
                          final showLoading = widget.isGenerating &&
                              index == widget.messages.length - 1 &&
                              message.role == 'assistant';
                          return ChatMessageCard(
                            message: message,
                            showGeneratingIndicator: showLoading,
                            sessionId: widget.sessionId,
                            fetchImage: widget.fetchImage,
                            isAnswerRunning: widget.isGenerating,
                            onConfirmProposal: widget.onConfirmProposal,
                          );
                        },
                      ),
                    ),
        ),
        SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
                Expanded(
                  child: TextField(
                    focusNode: _composerFocusNode,
                    controller: widget.draftController,
                    minLines: 1,
                    maxLines: 4,
                    onSubmitted: (_) => widget.onSend(),
                    decoration: const InputDecoration(
                      border: OutlineInputBorder(),
                      hintText: 'Message',
                    ),
                  ),
                ),
                const SizedBox(width: 12),
                IconButton.filled(
                  onPressed: widget.isGenerating ? null : widget.onSend,
                  tooltip: 'Send message',
                  icon: const Icon(Icons.send),
                ),
              ],
            ),
          ),
        ),
      ],
    );
  }
}

class ChatMessageCard extends StatelessWidget {
  const ChatMessageCard({
    super.key,
    required this.message,
    this.showGeneratingIndicator = false,
    this.sessionId,
    this.fetchImage,
    this.isAnswerRunning = false,
    this.onConfirmProposal,
  });

  final ChatMessage message;
  final bool showGeneratingIndicator;
  final String? sessionId;
  final ChatImageFetcher? fetchImage;
  final bool isAnswerRunning;
  final ValueChanged<String>? onConfirmProposal;

  /// An inline markdown link `[label](ref:TOKEN)` - the answer's link to one
  /// of the message's own [ChatLink]s (contracts/app.md Inline links).
  static final _inlineRefPattern = RegExp(r'\[([^\]]*)\]\(ref:([^)]*)\)');

  /// The message's markdown with unresolved `ref:` links stripped down to
  /// their label: an unknown reference renders as plain text instead of a
  /// link that leads nowhere (T016). Resolved refs keep their link syntax.
  String _renderableContent() {
    final refs = message.citations
        .map((link) => link.ref)
        .whereType<String>()
        .toSet();
    return message.content.replaceAllMapped(_inlineRefPattern, (match) {
      final label = match.group(1)!;
      return refs.contains(match.group(2)) ? match.group(0)! : label;
    });
  }

  /// The icon a link list row shows for the link's kind (T016).
  static IconData _iconFor(String kindName) {
    switch (kindName) {
      case 'folder':
        return Icons.folder_outlined;
      case 'album':
        return Icons.album_outlined;
      case 'track':
        return Icons.music_note_outlined;
      case 'playlist':
        return Icons.queue_music_outlined;
      default:
        return Icons.insert_drive_file_outlined;
    }
  }

  /// Opens [link] the way the message's links open: photos go through
  /// Gallery Mode (US3), everything else to its [ChatLink.destination].
  void _open(ChatLink link) {
    if (!link.isNavigable) {
      return;
    }
    if (link.isPhoto) {
      openChatPhoto(message.citations, message.citations.indexOf(link));
    } else {
      openChatLink(link);
    }
  }

  @override
  Widget build(BuildContext context) {
    final isAssistant = message.role == 'assistant';
    final colorScheme = Theme.of(context).colorScheme;
    // Photo citations render as a thumbnail strip (US3); everything else
    // keeps its text link. The strip is capped at 50 - the photos past the
    // cap stay reachable as text links.
    final photoEntries = <int>[];
    for (var i = 0; i < message.citations.length; i++) {
      final citation = message.citations[i];
      if (citation.isPhoto && citation.isNavigable) {
        photoEntries.add(i);
      }
    }
    final stripIndices = photoEntries.take(50).toList();
    final overflowIndices = photoEntries.skip(50).toList();
    final linkIndices = <int>[
      for (var i = 0; i < message.citations.length; i++)
        if (!photoEntries.contains(i)) i,
      ...overflowIndices,
    ];
    return Align(
      alignment: isAssistant ? Alignment.centerLeft : Alignment.centerRight,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 640),
        child: Card(
          color: isAssistant ? colorScheme.surfaceContainerHighest : colorScheme.primaryContainer,
          margin: const EdgeInsets.only(bottom: 12),
          child: Padding(
            padding: const EdgeInsets.all(12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  isAssistant
                      ? (message.status == ChatMessageStatus.failed
                          ? 'Assistant failed'
                          : 'Assistant')
                      : 'You',
                  style: Theme.of(context).textTheme.labelLarge,
                ),
                const SizedBox(height: 8),
                if (isAssistant && message.content.isNotEmpty)
                  MarkdownBody(
                    data: _renderableContent(),
                    // Only `ref:` links against THIS message's own links are
                    // followed (contracts/app.md); every other scheme
                    // (`http:`, `file:`, ...) is ignored, and an unresolved
                    // `ref:` never reaches here - it rendered as plain text.
                    onTapLink: (text, href, title) {
                      if (href == null || !href.startsWith('ref:')) {
                        return;
                      }
                      final ref = href.substring('ref:'.length);
                      for (final link in message.citations) {
                        if (link.ref == ref) {
                          _open(link);
                          return;
                        }
                      }
                    },
                    styleSheet: MarkdownStyleSheet(
                      p: Theme.of(context).textTheme.bodyMedium,
                      code: TextStyle(
                        fontFamily: 'monospace',
                        backgroundColor: colorScheme.surfaceContainerHighest,
                      ),
                      codeblockDecoration: BoxDecoration(
                        color: colorScheme.surfaceContainerHighest,
                        borderRadius: BorderRadius.circular(8),
                      ),
                    ),
                  )
                else if (!isAssistant)
                  Text(message.content),
                for (final (index, source) in message.sourceImages.indexed) ...[
                  const SizedBox(height: 8),
                  if (message.sourceImages.length > 1) ...[
                    Text('Picture ${index + 1}',
                        style: Theme.of(context).textTheme.labelMedium),
                    const SizedBox(height: 4),
                  ],
                  ChatGeneratedImageCard(
                    image: source,
                    sessionId: sessionId ?? source.sessionId,
                    fetchImage: fetchImage,
                  ),
                ],
                if (isAssistant &&
                    message.status != ChatMessageStatus.failed &&
                    (showGeneratingIndicator ||
                        message.content.isEmpty ||
                        message.isGeneratingImage)) ...[
                  const SizedBox(height: 8),
                  Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const SizedBox(
                        width: 20,
                        height: 20,
                        child: CircularProgressIndicator.adaptive(strokeWidth: 2),
                      ),
                      if (message.isGeneratingImage) ...[
                        const SizedBox(width: 8),
                        const Text('Creating image…'),
                      ],
                    ],
                  ),
                ],
                if (isAssistant && message.status == ChatMessageStatus.failed && message.error != null) ...[
                  const SizedBox(height: 8),
                  Text(
                    message.error!,
                    style: TextStyle(
                      color: colorScheme.error,
                      fontSize: Theme.of(context).textTheme.bodySmall?.fontSize,
                    ),
                  ),
                ],
                if (isAssistant && message.proposal != null) ...[
                  const SizedBox(height: 8),
                  ChatReferenceProposalCard(
                    proposal: message.proposal!,
                    isAnswerRunning: isAnswerRunning,
                    onConfirm: onConfirmProposal,
                  ),
                ],
                if (isAssistant && message.images.isNotEmpty) ...[
                  for (final image in message.images)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: ChatGeneratedImageCard(
                        image: image,
                        sessionId: sessionId ?? image.sessionId,
                        fetchImage: fetchImage,
                      ),
                    ),
                ],
                if (isAssistant && stripIndices.isNotEmpty) ...[
                  const SizedBox(height: 8),
                  ChatPhotoCitationStrip(
                    citations: message.citations,
                    photoIndices: stripIndices,
                    onOpen: (index) =>
                        openChatPhoto(message.citations, index),
                  ),
                ],
                if (linkIndices.isNotEmpty) ...[
                  const SizedBox(height: 8),
                  ExpansionTile(
                    tilePadding: EdgeInsets.zero,
                    childrenPadding: EdgeInsets.zero,
                    title: const Text('Sources'),
                    children: linkIndices
                        .map(
                          (index) => ListTile(
                            contentPadding: EdgeInsets.zero,
                            leading: Icon(
                                _iconFor(message.citations[index].kindName)),
                            title: Text(message.citations[index].label),
                            dense: true,
                            enabled: message.citations[index].isNavigable,
                            onTap: () {
                              _open(message.citations[index]);
                            },
                          ),
                        )
                        .toList(),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// The exact Reference Photos proposed for one Generated Image. Only an
/// open proposal offers confirmation; confirmed and declined proposals stay
/// visible as history but cannot be confirmed again from this card.
class ChatReferenceProposalCard extends StatelessWidget {
  const ChatReferenceProposalCard({
    super.key,
    required this.proposal,
    this.isAnswerRunning = false,
    this.onConfirm,
  });

  final ChatReferenceProposal proposal;
  final bool isAnswerRunning;
  final ValueChanged<String>? onConfirm;

  @override
  Widget build(BuildContext context) {
    final colorScheme = Theme.of(context).colorScheme;
    final onConfirm = this.onConfirm;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: colorScheme.surface,
        border: Border.all(color: colorScheme.outlineVariant),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(Icons.photo_library_outlined,
                  size: 18, color: colorScheme.secondary),
              const SizedBox(width: 6),
              Text(
                'Reference photos',
                style: Theme.of(context).textTheme.titleSmall,
              ),
            ],
          ),
          const SizedBox(height: 8),
          ChatReferencePhotoRow(photos: proposal.photos),
          if (proposal.isOpen) ...[
            const SizedBox(height: 12),
            const Text(
              'These photos will be sent to the external image service',
            ),
            const SizedBox(height: 8),
            FilledButton.icon(
              onPressed: isAnswerRunning || onConfirm == null
                  ? null
                  : () => onConfirm(proposal.id),
              icon: const Icon(Icons.check_outlined),
              label: const Text('Use these photos'),
            ),
          ] else ...[
            const SizedBox(height: 8),
            Text(
              proposal.status == ChatReferenceProposalStatus.confirmed
                  ? 'Confirmed'
                  : 'Not used',
              style: Theme.of(context).textTheme.labelLarge?.copyWith(
                    color: colorScheme.secondary,
                    fontWeight: FontWeight.bold,
                  ),
            ),
          ],
        ],
      ),
    );
  }
}

/// A labelled strip of library Reference Photos. These remain small gallery
/// thumbnails, unlike the large, explicitly labelled Generated Image card.
class ChatReferencePhotoRow extends StatelessWidget {
  const ChatReferencePhotoRow({
    super.key,
    required this.photos,
    this.heading,
  });

  final List<ChatReferencePhoto> photos;
  final String? heading;

  @override
  Widget build(BuildContext context) {
    final citations = photos
        .map(
          (photo) => ChatLink(
            providerId: photo.providerId,
            path: photo.path,
            label: photo.path.split('/').last,
          ),
        )
        .toList();
    final heading = this.heading;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (heading != null) ...[
          Text(
            heading,
            style: Theme.of(context).textTheme.labelLarge,
          ),
          const SizedBox(height: 8),
        ],
        SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              for (var index = 0; index < photos.length; index++)
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: Column(
                    children: [
                      ChatPhotoThumbnail(
                        key: ValueKey(
                            '${photos[index].providerId}:${photos[index].path}'),
                        citation: citations[index],
                        onTap: () => openChatPhoto(citations, index),
                      ),
                      const SizedBox(height: 4),
                      SizedBox(
                        width: 88,
                        child: Text(
                          citations[index].label,
                          textAlign: TextAlign.center,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: Theme.of(context).textTheme.bodySmall,
                        ),
                      ),
                    ],
                  ),
                ),
            ],
          ),
        ),
      ],
    );
  }
}

/// A Generated Image in an answer, or the chat's Source Image on the first
/// user message ([ChatImage.isSource]). It is intentionally not a
/// [ChatPhotoThumbnail]: the larger canvas, explicit label and separate
/// authenticated chat fetch keep generated pixels visually and structurally
/// distinct from library photos (FR-011).
class ChatGeneratedImageCard extends StatefulWidget {
  const ChatGeneratedImageCard({
    super.key,
    required this.image,
    this.sessionId,
    this.fetchImage,
    this.onTap,
  });

  final ChatImage image;
  final String? sessionId;
  final ChatImageFetcher? fetchImage;
  final VoidCallback? onTap;

  @override
  State<ChatGeneratedImageCard> createState() => _ChatGeneratedImageCardState();
}

class _ChatGeneratedImageCardState extends State<ChatGeneratedImageCard> {
  static const double _imageHeight = 240;
  static const double _placeholderWidth = 320;
  late Future<Uint8List> _future;

  String get _sessionId =>
      widget.sessionId ??
      (widget.image.sessionId.isNotEmpty ? widget.image.sessionId : null) ??
      Get.parameters['session'] ??
      '';

  @override
  void initState() {
    super.initState();
    _future = _load();
  }

  @override
  void didUpdateWidget(covariant ChatGeneratedImageCard oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.image.id != widget.image.id ||
        oldWidget.sessionId != widget.sessionId ||
        oldWidget.fetchImage != widget.fetchImage) {
      _future = _load();
    }
  }

  Future<Uint8List> _load() async {
    final fetcher = widget.fetchImage;
    if (fetcher != null) {
      return fetcher(_sessionId, widget.image.id);
    }
    if (!Get.isRegistered<ChatService>()) {
      throw StateError('Chat service is not registered');
    }
    return Get.find<ChatService>().fetchImage(_sessionId, widget.image.id);
  }

  void _retry() {
    setState(() {
      _future = _load();
    });
  }

  void _open() {
    final onTap = widget.onTap;
    if (onTap != null) {
      onTap();
      return;
    }
    Get.toNamed(
      '${ChatImageView.routeName}'
      '?session=${Uri.encodeQueryComponent(_sessionId)}'
      '&image=${Uri.encodeQueryComponent(widget.image.id)}',
      arguments: widget.image,
    );
  }

  bool _isMissing(Object error) =>
      error is DioException && error.response?.statusCode == 404;

  @override
  Widget build(BuildContext context) {
    final colorScheme = Theme.of(context).colorScheme;
    // The card shrinks to the image's own width, so a wide or narrow image
    // sits evenly inside it instead of being letterboxed in a full-width box.
    return Align(
      alignment: Alignment.centerLeft,
      child: IntrinsicWidth(
        child: Container(
          decoration: BoxDecoration(
            color: colorScheme.surface,
            border: Border.all(color: colorScheme.primary, width: 1.5),
            borderRadius: BorderRadius.circular(12),
          ),
          clipBehavior: Clip.antiAlias,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(12, 10, 12, 8),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(
                        widget.image.isSource
                            ? Icons.image_outlined
                            : Icons.auto_awesome_outlined,
                        size: 18,
                        color: colorScheme.primary),
                    const SizedBox(width: 6),
                    Text(
                      widget.image.isSource
                          ? 'Original image'
                          : 'Generated image',
                      style: Theme.of(context).textTheme.labelLarge?.copyWith(
                            color: colorScheme.primary,
                            fontWeight: FontWeight.bold,
                          ),
                    ),
                  ],
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                child: FutureBuilder<Uint8List>(
                  future: _future,
                  builder: (context, snapshot) {
                    if (snapshot.connectionState != ConnectionState.done) {
                      return const SizedBox(
                        width: _placeholderWidth,
                        height: _imageHeight,
                        child: Center(child: CircularProgressIndicator()),
                      );
                    }
                    if (snapshot.hasError) {
                      return _errorPlaceholder(context, snapshot.error!);
                    }
                    final bytes = snapshot.data;
                    if (bytes == null || bytes.isEmpty) {
                      return _errorPlaceholder(
                          context, StateError('Empty image response'));
                    }
                    return GestureDetector(
                      onTap: _open,
                      behavior: HitTestBehavior.opaque,
                      child: ClipRRect(
                        borderRadius: BorderRadius.circular(8),
                        child: Image.memory(
                          bytes,
                          height: _imageHeight,
                          fit: BoxFit.contain,
                          gaplessPlayback: true,
                          errorBuilder: (context, error, stackTrace) =>
                              _errorPlaceholder(context, error),
                        ),
                      ),
                    );
                  },
                ),
              ),
              if (widget.image.referencePhotos.isNotEmpty) ...[
                const Divider(height: 1),
                Padding(
                  padding: const EdgeInsets.all(12),
                  child: ChatReferencePhotoRow(
                    key: ValueKey(widget.image.id),
                    photos: widget.image.referencePhotos,
                    heading: 'Based on these photos',
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _errorPlaceholder(BuildContext context, Object error) {
    final missing = _isMissing(error);
    return SizedBox(
      width: _placeholderWidth,
      height: _imageHeight,
      child: Center(
        child: Padding(
          padding: const EdgeInsets.all(16),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                missing ? Icons.image_not_supported_outlined : Icons.broken_image_outlined,
                size: 36,
                color: Theme.of(context).colorScheme.outline,
              ),
              const SizedBox(height: 8),
              Text(missing ? 'No longer available' : 'Failed to load image'),
              if (!missing) ...[
                const SizedBox(height: 8),
                TextButton.icon(
                  onPressed: _retry,
                  icon: const Icon(Icons.refresh),
                  label: const Text('Retry'),
                ),
              ],
            ],
          ),
      ),
      ),
    );
  }
}

/// The horizontal thumbnail strip a reply's photo citations render as (US3):
/// at most 50 thumbnails in the reply's order, each opening its photo in
/// Gallery Mode via [onOpen] (an index into [citations], which may mix
/// photos and documents).
class ChatPhotoCitationStrip extends StatelessWidget {
  const ChatPhotoCitationStrip({
    super.key,
    required this.citations,
    required this.photoIndices,
    required this.onOpen,
  });

  final List<ChatLink> citations;

  /// Positions in [citations] of the photo citations to show - already
  /// capped at 50 by the caller.
  final List<int> photoIndices;

  final ValueChanged<int> onOpen;

  @override
  Widget build(BuildContext context) {
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      child: Row(
        children: [
          for (final index in photoIndices)
            Padding(
              padding: const EdgeInsets.only(right: 8),
              child: ChatPhotoThumbnail(
                citation: citations[index],
                onTap: () => onOpen(index),
              ),
            ),
        ],
      ),
    );
  }
}

/// One photo citation's thumbnail: loaded through the gallery's cloud
/// thumbnail loader with the citation's Space coordinates, so the same cache
/// and token recovery the gallery grid uses backs it. Falls back to a
/// placeholder when no loader is registered (or the bytes never arrive).
class ChatPhotoThumbnail extends StatefulWidget {
  const ChatPhotoThumbnail({
    super.key,
    required this.citation,
    required this.onTap,
  });

  final ChatLink citation;
  final VoidCallback onTap;

  @override
  State<ChatPhotoThumbnail> createState() => _ChatPhotoThumbnailState();
}

class _ChatPhotoThumbnailState extends State<ChatPhotoThumbnail> {
  static const double _extent = 88;

  /// Requested at 256 px so the tile stays crisp on high-DPI screens; the
  /// thumbnailer snaps the size up to its own ladder.
  static const int _thumbSize = 256;

  late final Future<Uint8List>? _thumbnail = _load();

  Future<Uint8List>? _load() {
    if (!Get.isRegistered<GalleryImageLoader>()) {
      return null;
    }
    final loader = Get.find<GalleryImageLoader>();
    return loader.thumbnail(
      widget.citation.providerId!,
      widget.citation.path,
      _thumbSize,
    );
  }

  @override
  Widget build(BuildContext context) {
    final thumbnail = _thumbnail;
    return GestureDetector(
      onTap: widget.onTap,
      child: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: SizedBox(
          width: _extent,
          height: _extent,
          child: thumbnail == null
              ? _placeholder(context)
              : FutureBuilder<Uint8List>(
                  future: thumbnail,
                  builder: (context, snapshot) {
                    final bytes = snapshot.data;
                    if (bytes == null) {
                      return _placeholder(context);
                    }
                    return Image.memory(
                      bytes,
                      width: _extent,
                      height: _extent,
                      fit: BoxFit.cover,
                      gaplessPlayback: true,
                    );
                  },
                ),
        ),
      ),
    );
  }

  Widget _placeholder(BuildContext context) {
    return ColoredBox(
      color: Theme.of(context).colorScheme.surfaceContainerHighest,
      child: Icon(
        Icons.image_outlined,
        size: _extent / 2,
        color: Theme.of(context).colorScheme.outline,
      ),
    );
  }
}
