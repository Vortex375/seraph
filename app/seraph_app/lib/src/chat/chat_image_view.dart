import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_save.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/gallery/hdr_photo_view.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_upload_backend.dart';
import 'package:seraph_app/src/gallery/mirror/webdav_gallery_upload_backend.dart';
import 'package:seraph_app/src/gallery/web_photo_view.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/send_files.dart';

typedef ChatImageFolderPicker = Future<PickedFolder?> Function(
    BuildContext context);

/// Full-screen preview of one Generated Image (`/chat/image`).
///
/// The image is fetched through the owner-scoped chat endpoint, never through
/// a Space or the Gallery. The renderer order mirrors GalleryPhotoPage:
/// browser HDR, native Android HDR, then Flutter's InteractiveViewer.
class ChatImageView extends StatefulWidget {
  const ChatImageView({
    super.key,
    this.sessionId,
    this.imageId,
    this.image,
    this.fetchImage,
    this.uploadBackend,
    this.pickFolder,
    this.sendFiles,
  });

  static const routeName = '/chat/image';

  final String? sessionId;
  final String? imageId;
  final ChatImage? image;
  final ChatImageFetcher? fetchImage;
  final GalleryUploadBackend? uploadBackend;
  final ChatImageFolderPicker? pickFolder;

  /// The Send seam; null uses the real one, on Android only.
  final SendFiles? sendFiles;

  @override
  State<ChatImageView> createState() => _ChatImageViewState();
}

class _ChatImageViewState extends State<ChatImageView> {
  late String _sessionId;
  late String _imageId;
  late final TransformationController _transformationController;
  Uint8List? _bytes;
  ChatImage? _image;
  Object? _error;
  bool _loading = true;
  bool _saving = false;
  bool _uiVisible = true;
  bool _zoomed = false;
  int _uiGeneration = 0;
  int _loadGeneration = 0;
  int _saveGeneration = 0;

  @override
  void initState() {
    super.initState();
    _sessionId = widget.sessionId ?? Get.parameters['session'] ?? '';
    _imageId = widget.imageId ?? Get.parameters['image'] ?? '';
    _image = _routeImage();
    _transformationController = TransformationController()
      ..addListener(_handleTransform);
    unawaited(_load());
  }

  @override
  void didUpdateWidget(covariant ChatImageView oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.sessionId != widget.sessionId ||
        oldWidget.imageId != widget.imageId ||
        oldWidget.image != widget.image ||
        oldWidget.fetchImage != widget.fetchImage) {
      _sessionId = widget.sessionId ?? Get.parameters['session'] ?? '';
      _imageId = widget.imageId ?? Get.parameters['image'] ?? '';
      _image = _routeImage();
      unawaited(_load());
    }
  }

  @override
  void dispose() {
    // Leaving by app-bar back, system back, or route removal must never
    // strand the rest of the app in immersive mode.
    _uiGeneration++;
    _loadGeneration++;
    _saveGeneration++;
    unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge));
    _transformationController
      ..removeListener(_handleTransform)
      ..dispose();
    super.dispose();
  }

  ChatImage? _routeImage() {
    final direct = widget.image;
    if (direct != null) return direct;
    final arguments = Get.arguments;
    if (arguments is ChatImage && arguments.id == _imageId) return arguments;
    return null;
  }

  Future<void> _load() async {
    final generation = ++_loadGeneration;
    _saveGeneration++;
    if (mounted) {
      setState(() {
        _loading = true;
        _saving = false;
        _error = null;
        _bytes = null;
      });
    }
    try {
      if (_sessionId.isEmpty || _imageId.isEmpty) {
        throw StateError('Missing chat image coordinates');
      }
      final chatService = Get.isRegistered<ChatService>()
          ? Get.find<ChatService>()
          : null;
      final fetcher = widget.fetchImage;
      final bytes = fetcher != null
          ? await fetcher(_sessionId, _imageId)
          : await (chatService ?? Get.find<ChatService>())
              .fetchImage(_sessionId, _imageId);
      if (bytes.isEmpty) {
        throw StateError('Empty image response');
      }

      var image = _image;
      if (image == null && chatService != null) {
        try {
          final messages = await chatService.listMessages(_sessionId);
          for (final message in messages) {
            for (final candidate in [
              ...message.sourceImages,
              ...message.images,
            ]) {
              if (candidate.id == _imageId) {
                image = candidate;
                break;
              }
            }
            if (image != null) break;
          }
        } catch (_) {
          // A direct-link preview can still display its bytes if metadata is
          // unavailable. Save explains that it needs the image details.
        }
      }
      if (!mounted || generation != _loadGeneration) return;
      setState(() {
        _bytes = bytes;
        _image = image;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || generation != _loadGeneration) return;
      setState(() {
        _error = error;
        _loading = false;
      });
    }
  }

  void _handleTransform() {
    final zoomed = _transformationController.value.getMaxScaleOnAxis() > 1.0;
    if (zoomed != _zoomed && mounted) {
      setState(() => _zoomed = zoomed);
    }
  }

  void _resetZoom() {
    _transformationController.value = Matrix4.identity();
    if (mounted) {
      setState(() => _zoomed = false);
    }
  }

  Future<void> _toggleUi() async {
    if (!mounted) return;
    final generation = ++_uiGeneration;
    setState(() => _uiVisible = !_uiVisible);
    final mode = _uiVisible ? SystemUiMode.edgeToEdge : SystemUiMode.immersive;
    await SystemChrome.setEnabledSystemUIMode(mode);
    // If disposal won the race with this platform call, restore again rather
    // than allowing an old immersive request to win after dispose().
    if (!mounted || generation != _uiGeneration) {
      unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge));
    }
  }

  void _goToChat() {
    // Match ChatSessionView's direct-link behavior: never leave the app to
    // an external previous page, and land on its chat route instead.
    Get.offNamed('/chat');
  }

  void _handleBack() {
    if (Navigator.of(context).canPop()) {
      Navigator.of(context).pop();
    } else {
      _goToChat();
    }
  }

  bool _saveIsCurrent(int generation) =>
      mounted && generation == _saveGeneration;

  Future<void> _save() async {
    if (_saving) return;
    final bytes = _bytes;
    if (bytes == null) return;

    final messenger = ScaffoldMessenger.of(context);
    final generation = ++_saveGeneration;
    setState(() => _saving = true);
    try {
      final image = _image;
      if (image == null) {
        throw const GalleryUploadException(
          'Image details are unavailable. Reopen the image from its chat and try again.',
        );
      }

      final picker = widget.pickFolder;
      final folder = picker != null
          ? await picker(context)
          : await showDialog<PickedFolder>(
              context: context,
              builder: (context) => const FolderPickerDialog(),
            );
      if (folder == null) return;

      final backend = widget.uploadBackend ??
          WebDavGalleryUploadBackend(Get.find<FileService>());
      final result = await saveChatImage(
        image: image,
        bytes: bytes,
        folder: folder,
        backend: backend,
      );
      if (!_saveIsCurrent(generation)) return;
      messenger
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(
          content: Text('Saved to ${result.displayPath}'),
        ));
    } catch (error) {
      if (!_saveIsCurrent(generation)) return;
      final message = error is GalleryUploadException
          ? error.message
          : 'Could not save image: $error';
      messenger
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(content: Text(message)));
    } finally {
      if (_saveIsCurrent(generation)) {
        setState(() => _saving = false);
      }
    }
  }

  /// Hands the image to another app without saving it to a Space. There is
  /// no Share link: a link needs a file in a Space.
  Future<void> _send() async {
    final bytes = _bytes;
    if (bytes == null) return;
    final messenger = ScaffoldMessenger.of(context);
    try {
      final image = _image;
      if (image == null) {
        throw const GalleryUploadException(
          'Image details are unavailable. Reopen the image from its chat and try again.',
        );
      }
      final sendFiles = widget.sendFiles ?? SendFiles();
      await sendFiles.cleanupOldSendSessions();
      await sendFiles.sendBytes(
          bytes, generatedImageFileName(image), image.mediaType);
    } catch (error) {
      final message = error is GalleryUploadException
          ? error.message
          : 'Send failed: $error';
      messenger
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(content: Text(message)));
    }
  }

  bool _isMissing(Object error) =>
      error is DioException && error.response?.statusCode == 404;

  @override
  Widget build(BuildContext context) {
    final canPop = Navigator.of(context).canPop();
    return PopScope(
      canPop: canPop,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) _goToChat();
      },
      child: Scaffold(
        backgroundColor: Colors.black,
        extendBodyBehindAppBar: true,
        appBar: _uiVisible
            ? AppBar(
                backgroundColor: Colors.transparent,
                foregroundColor: Colors.white,
                automaticallyImplyLeading: false,
                leading: IconButton(
                  icon: const Icon(Icons.arrow_back),
                  tooltip: 'Back',
                  onPressed: _handleBack,
                ),
                title: Text(_image?.isSource == true
                    ? 'Original image'
                    : 'Generated image'),
                actions: [
                  if (widget.sendFiles != null || AndroidShareBridge.isSupported)
                    IconButton(
                      key: const Key('chat-image-send-button'),
                      tooltip: 'Send',
                      onPressed:
                          _bytes == null ? null : () => unawaited(_send()),
                      icon: const Icon(Icons.share),
                    ),
                  IconButton(
                    key: const Key('chat-image-save-button'),
                    tooltip: 'Save',
                    onPressed: !_loading &&
                            _error == null &&
                            _bytes != null &&
                            !_saving
                        ? () => unawaited(_save())
                        : null,
                    icon: _saving
                        ? const SizedBox(
                            width: 20,
                            height: 20,
                            child: CircularProgressIndicator(
                              color: Colors.white,
                              strokeWidth: 2,
                            ),
                          )
                        : const Icon(Icons.save_outlined),
                  ),
                ],
              )
            : null,
        body: _buildBody(),
      ),
    );
  }

  Widget _buildBody() {
    if (_loading) {
      return const Center(
        child: CircularProgressIndicator(color: Colors.white),
      );
    }
    final error = _error;
    if (error != null) {
      final missing = _isMissing(error);
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                missing ? 'No longer available' : 'Failed to load image',
                style: const TextStyle(color: Colors.white),
              ),
              if (!missing) ...[
                const SizedBox(height: 12),
                TextButton.icon(
                  onPressed: () => unawaited(_load()),
                  icon: const Icon(Icons.refresh, color: Colors.white),
                  label: const Text('Retry', style: TextStyle(color: Colors.white)),
                ),
              ],
            ],
          ),
        ),
      );
    }
    final bytes = _bytes;
    if (bytes == null) {
      return const SizedBox.expand();
    }
    return GestureDetector(
      key: const Key('chat-image-preview'),
      onTap: _toggleUi,
      behavior: HitTestBehavior.opaque,
      child: SizedBox.expand(child: _buildPhoto(bytes)),
    );
  }

  Widget _buildPhoto(Uint8List bytes) {
    final thumbnail = SizedBox.expand(
      child: Image.memory(bytes, fit: BoxFit.contain, gaplessPlayback: true),
    );
    if (useWebPhotoView) {
      return HdrPhotoPageWeb(
        fetch: () async => bytes,
        thumbnail: thumbnail,
        onToggleUi: _toggleUi,
        onZoomChanged: (zoomed) {
          if (mounted) setState(() => _zoomed = zoomed);
        },
        onResetZoom: _resetZoom,
      );
    }
    if (hdrPhotoNativeAvailable) {
      return HdrPhotoPage(
        fetch: () async => bytes,
        thumbnail: thumbnail,
        onToggleUi: _toggleUi,
        onZoomChanged: (zoomed) {
          if (mounted) setState(() => _zoomed = zoomed);
        },
        onResetZoom: _resetZoom,
      );
    }
    return InteractiveViewer(
      transformationController: _transformationController,
      maxScale: 4,
      panEnabled: _zoomed,
      child: SizedBox.expand(
        child: Image.memory(bytes, fit: BoxFit.contain, gaplessPlayback: true),
      ),
    );
  }
}
