import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/gallery/gallery_media.dart';
import 'package:seraph_app/src/music/music_routes.dart';

enum ChatSessionStatus { running, finished }

enum ChatMessageStatus { pending, failed, finished, running }

/// A link an agent's answer carries to the thing it mentions (data-model.md
/// "Chat citation / link"): `{provider_id, path, label, kind, target_id,
/// context_id, ref}`. Every key the feature added may be missing (legacy
/// rows); a link without a `kind` is a file link and behaves exactly as the
/// old `ChatCitation` did (FR-011).
class ChatLink {
  const ChatLink({
    this.providerId,
    this.path = '',
    required this.label,
    this.kind,
    this.targetId,
    this.contextId,
    this.ref,
  });

  final String? providerId;
  final String path;
  final String label;

  /// Raw `kind` as the server sent it: `file`, `folder`, `album`, `track` or
  /// `playlist`; null on legacy rows.
  final String? kind;

  /// The linked item's id (album/track/playlist); null for file links.
  final String? targetId;

  /// A track's containing album id; null otherwise.
  final String? contextId;

  /// The inline-reference token (`[label](ref:L2)`) this link answers to.
  final String? ref;

  /// The link's kind, normalized: anything missing or unrecognized is a
  /// `file` link, the legacy default.
  String get kindName => normalizeKind(kind);

  /// Normalizes a raw `kind` value; missing or unknown kinds are `file`.
  static String normalizeKind(String? kind) {
    switch (kind?.toLowerCase()) {
      case 'folder':
        return 'folder';
      case 'album':
        return 'album';
      case 'track':
        return 'track';
      case 'playlist':
        return 'playlist';
      default:
        return 'file';
    }
  }

  static bool _present(String? value) => value != null && value.isNotEmpty;

  /// Whether tapping this link can open anything. File links navigate with a
  /// Space (the legacy rule); music links navigate with the ids their kind
  /// needs.
  bool get isNavigable {
    switch (kindName) {
      case 'album':
      case 'playlist':
        return _present(targetId);
      case 'track':
        return _present(targetId) && _present(contextId);
      default:
        return _present(providerId);
    }
  }

  /// True when this link points at a photo the gallery shows: the path
  /// extension is one of [galleryPhotoExtensions] - the gallery's own list,
  /// reused through [isGalleryPhotoPath] rather than copied here.
  bool get isPhoto => isGalleryPhotoPath(path);

  factory ChatLink.fromJson(dynamic json) {
    if (json is String) {
      return ChatLink(providerId: null, path: json, label: json);
    }

    if (json is! Map) {
      throw FormatException('Unknown chat link payload: $json');
    }

    final parsed = json.cast<String, dynamic>();
    final path = parsed['path'] as String? ?? '';
    // Music links carry ids, not paths; file and folder links keep the
    // legacy requirement of a path.
    final linkKind = normalizeKind(parsed['kind'] as String?);
    if ((linkKind == 'file' || linkKind == 'folder') && path.isEmpty) {
      throw const FormatException('Chat link path is required');
    }

    final providerId = parsed['provider_id'] as String?;
    return ChatLink(
      providerId:
          providerId == null || providerId.isEmpty ? null : providerId,
      path: path,
      label: (parsed['label'] as String?) ?? path,
      kind: parsed['kind'] as String?,
      targetId: parsed['target_id'] as String?,
      contextId: parsed['context_id'] as String?,
      ref: parsed['ref'] as String?,
    );
  }

  String get viewerPath {
    final normalizedPath = path.startsWith('/') ? path : '/$path';
    final providerId = this.providerId;
    if (providerId == null || providerId.isEmpty) {
      return normalizedPath;
    }
    return '$providerId$normalizedPath';
  }

  /// The route this link opens (data-model.md "Chat citation / link"), with
  /// the path URL-encoded (`Uri.encodeQueryComponent`) so names with spaces,
  /// `#`, `?`, `%` or non-Latin letters survive the trip:
  ///
  /// - `file` (or missing): the file viewer, `/view?path=<space>/<path>`
  /// - `folder`: the file browser, `/files?path=/<space>/<path>`
  /// - `album`: `/music/album?id=<target_id>`
  /// - `track`: `/music/album?id=<context_id>&track=<target_id>`
  /// - `playlist`: `/music/playlist?id=<target_id>`
  String get destination {
    switch (kindName) {
      case 'folder':
        return '${FileBrowserView.routeName}'
            '?path=${Uri.encodeQueryComponent('/$viewerPath')}';
      case 'album':
        return '$kMusicAlbumRouteName'
            '?id=${Uri.encodeQueryComponent(targetId ?? '')}';
      case 'track':
        return '$kMusicAlbumRouteName'
            '?id=${Uri.encodeQueryComponent(contextId ?? '')}'
            '&track=${Uri.encodeQueryComponent(targetId ?? '')}';
      case 'playlist':
        return '$kMusicPlaylistRouteName'
            '?id=${Uri.encodeQueryComponent(targetId ?? '')}';
      default:
        return '${FileViewerView.routeName}'
            '?path=${Uri.encodeQueryComponent(viewerPath)}';
    }
  }
}

/// A library photo used as input to a Generated Image. These coordinates are
/// metadata only; the bytes remain in their original Space.
class ChatReferencePhoto {
  const ChatReferencePhoto({
    required this.providerId,
    required this.path,
  });

  final String providerId;
  final String path;

  factory ChatReferencePhoto.fromJson(dynamic json) {
    if (json is! Map) {
      throw FormatException('Unknown reference photo payload: $json');
    }
    final parsed = json.cast<String, dynamic>();
    return ChatReferencePhoto(
      providerId: parsed['provider_id'] as String? ?? '',
      path: parsed['path'] as String? ?? '',
    );
  }
}

enum ChatReferenceProposalStatus { open, confirmed, declined }

/// The exact set of Reference Photos an answer asks the user to confirm.
/// Confirmation is deliberately separate from the language model: only the
/// app's confirmation button supplies this proposal's id to the chat API.
class ChatReferenceProposal {
  const ChatReferenceProposal({
    required this.id,
    required this.status,
    required this.photos,
  });

  final String id;
  final ChatReferenceProposalStatus status;
  final List<ChatReferencePhoto> photos;

  bool get isOpen => status == ChatReferenceProposalStatus.open;

  static ChatReferenceProposalStatus _parseStatus(String? value) {
    switch (value) {
      case 'open':
        return ChatReferenceProposalStatus.open;
      case 'confirmed':
        return ChatReferenceProposalStatus.confirmed;
      case 'declined':
        return ChatReferenceProposalStatus.declined;
      default:
        throw FormatException('Unknown reference proposal status: $value');
    }
  }

  factory ChatReferenceProposal.fromJson(dynamic json) {
    if (json is! Map) {
      throw FormatException('Unknown reference proposal payload: $json');
    }
    final parsed = json.cast<String, dynamic>();
    return ChatReferenceProposal(
      id: parsed['id'] as String,
      status: _parseStatus(parsed['status'] as String?),
      photos: ((parsed['photos'] as List?) ?? const [])
          .map(ChatReferencePhoto.fromJson)
          .toList(),
    );
  }
}

/// A Generated Image belongs to a chat answer, not to a Gallery Item. The
/// app deliberately keeps only its id and metadata here; pixels are fetched
/// through the authenticated chat endpoint when they are displayed.
class ChatImage {
  const ChatImage({
    required this.id,
    this.sessionId = '',
    required this.mediaType,
    required this.createdAt,
    this.basedOnId,
    this.referencePhotos = const [],
    this.isSource = false,
  });

  final String id;
  final String sessionId;
  final String mediaType;
  final DateTime createdAt;
  final String? basedOnId;
  final List<ChatReferencePhoto> referencePhotos;

  /// True for a chat's Source Image: the user's own picture, not a generated
  /// one.
  final bool isSource;

  factory ChatImage.fromJson(dynamic json,
      {String? sessionId, bool isSource = false}) {
    if (json is! Map) {
      throw FormatException('Unknown chat image payload: $json');
    }
    final parsed = json.cast<String, dynamic>();
    final rawSessionId = parsed['session_id'] ?? parsed['sessionId'];
    return ChatImage(
      id: parsed['id'] as String,
      sessionId: rawSessionId is String && rawSessionId.isNotEmpty
          ? rawSessionId
          : sessionId ?? '',
      mediaType: parsed['media_type'] as String,
      createdAt: DateTime.parse(parsed['created_at'] as String),
      basedOnId: parsed['based_on_id'] as String?,
      referencePhotos: ((parsed['reference_photos'] as List?) ?? const [])
          .map(ChatReferencePhoto.fromJson)
          .toList(),
      isSource: isSource,
    );
  }
}

class ChatSession {
  ChatSession({
    required this.id,
    required this.title,
    required this.headline,
    required this.preview,
    required this.status,
    required this.userId,
    required this.createdAt,
    required this.updatedAt,
    required this.lastMessageAt,
  });

  final String id;
  final String title;
  final String headline;
  final String preview;
  final ChatSessionStatus status;
  final String userId;
  final DateTime createdAt;
  final DateTime updatedAt;
  final DateTime lastMessageAt;

  static ChatSessionStatus _parseStatus(String value) {
    switch (value) {
      case 'running':
        return ChatSessionStatus.running;
      case 'finished':
        return ChatSessionStatus.finished;
    }

    throw FormatException('Unknown chat session status: $value');
  }

  factory ChatSession.fromJson(Map json) {
    final parsed = json.cast();
    return ChatSession(
      id: parsed['id'] as String,
      title: parsed['title'] as String,
      headline: parsed['headline'] as String,
      preview: (parsed['preview'] as String?) ?? '',
      status: _parseStatus(parsed['status'] as String),
      userId: parsed['user_id'] as String,
      createdAt: DateTime.parse(parsed['created_at'] as String),
      updatedAt: DateTime.parse(parsed['updated_at'] as String),
      lastMessageAt: DateTime.parse(parsed['last_message_at'] as String),
    );
  }
}

class ChatMessage {
  static const Object _unset = Object();

  ChatMessage({
    required this.id,
    required this.role,
    required this.content,
    required this.createdAt,
    required this.citations,
    this.status = ChatMessageStatus.finished,
    this.error,
    this.images = const [],
    this.activity,
    this.proposal,
    this.sourceImages = const [],
  });

  final String id;
  final String role;
  final String content;
  final DateTime createdAt;
  final List<ChatLink> citations;
  final ChatMessageStatus status;
  final String? error;
  final List<ChatImage> images;
  final ChatReferenceProposal? proposal;

  /// The images the user chose to refine, in picture order; on the first user
  /// message only.
  final List<ChatImage> sourceImages;

  /// The current stream activity, if any. `generating_image` is the US1
  /// progress state; the next non-status event clears it.
  final String? activity;

  bool get isGeneratingImage => activity == 'generating_image';

  ChatMessage copyWith({
    String? id,
    String? role,
    String? content,
    DateTime? createdAt,
    List<ChatLink>? citations,
    ChatMessageStatus? status,
    String? error,
    List<ChatImage>? images,
    Object? activity = _unset,
    Object? proposal = _unset,
  }) {
    return ChatMessage(
      id: id ?? this.id,
      role: role ?? this.role,
      content: content ?? this.content,
      createdAt: createdAt ?? this.createdAt,
      citations: citations ?? this.citations,
      status: status ?? this.status,
      error: error ?? this.error,
      images: images ?? this.images,
      sourceImages: sourceImages,
      activity: identical(activity, _unset) ? this.activity : activity as String?,
      proposal: identical(proposal, _unset)
          ? this.proposal
          : proposal as ChatReferenceProposal?,
    );
  }

  static ChatMessageStatus _parseStatus(String? value) {
    switch (value) {
      case 'pending':
        return ChatMessageStatus.pending;
      case 'failed':
        return ChatMessageStatus.failed;
      case 'finished':
        return ChatMessageStatus.finished;
      case 'running':
        return ChatMessageStatus.running;
      case null:
        return ChatMessageStatus.finished;
    }

    throw FormatException('Unknown chat message status: $value');
  }

  factory ChatMessage.fromJson(Map json, {String? sessionId}) {
    final parsed = json.cast();
    return ChatMessage(
      id: parsed['id'] as String,
      role: parsed['role'] as String,
      content: parsed['content'] as String,
      createdAt: DateTime.parse(parsed['created_at'] as String),
      citations: ((parsed['citations'] as List?) ?? const [])
          .map(ChatLink.fromJson)
          .toList(),
      status: _parseStatus(parsed['status'] as String?),
      error: parsed['error'] as String?,
      images: ((parsed['images'] as List?) ?? const [])
          .map((image) => ChatImage.fromJson(image, sessionId: sessionId))
          .toList(),
      activity: parsed['activity'] as String?,
      proposal: parsed['proposal'] == null
          ? null
          : ChatReferenceProposal.fromJson(parsed['proposal']),
      // A server older than spec 011 sends only `source_image`.
      sourceImages: [
        for (final image in (parsed['source_images'] as List?) ??
            [if (parsed['source_image'] != null) parsed['source_image']])
          ChatImage.fromJson(image, sessionId: sessionId, isSource: true),
      ],
    );
  }
}
