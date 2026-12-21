import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/gallery/hdr_photo_view.dart';
import 'package:seraph_app/src/gallery/web_photo_view.dart';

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
    this.fetchImage,
  });

  static const routeName = '/chat/image';

  final String? sessionId;
  final String? imageId;
  final ChatImageFetcher? fetchImage;

  @override
  State<ChatImageView> createState() => _ChatImageViewState();
}

class _ChatImageViewState extends State<ChatImageView> {
  late String _sessionId;
  late String _imageId;
  late final TransformationController _transformationController;
  Uint8List? _bytes;
  Object? _error;
  bool _loading = true;
  bool _uiVisible = true;
  bool _zoomed = false;
  int _uiGeneration = 0;
  int _loadGeneration = 0;

  @override
  void initState() {
    super.initState();
    _sessionId = widget.sessionId ?? Get.parameters['session'] ?? '';
    _imageId = widget.imageId ?? Get.parameters['image'] ?? '';
    _transformationController = TransformationController()
      ..addListener(_handleTransform);
    unawaited(_load());
  }

  @override
  void didUpdateWidget(covariant ChatImageView oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.sessionId != widget.sessionId ||
        oldWidget.imageId != widget.imageId ||
        oldWidget.fetchImage != widget.fetchImage) {
      _sessionId = widget.sessionId ?? Get.parameters['session'] ?? '';
      _imageId = widget.imageId ?? Get.parameters['image'] ?? '';
      unawaited(_load());
    }
  }

  @override
  void dispose() {
    // Leaving by app-bar back, system back, or route removal must never
    // strand the rest of the app in immersive mode.
    _uiGeneration++;
    _loadGeneration++;
    unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge));
    _transformationController
      ..removeListener(_handleTransform)
      ..dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final generation = ++_loadGeneration;
    if (mounted) {
      setState(() {
        _loading = true;
        _error = null;
        _bytes = null;
      });
    }
    try {
      if (_sessionId.isEmpty || _imageId.isEmpty) {
        throw StateError('Missing chat image coordinates');
      }
      final fetcher = widget.fetchImage;
      final bytes = fetcher != null
          ? await fetcher(_sessionId, _imageId)
          : await Get.find<ChatService>().fetchImage(_sessionId, _imageId);
      if (bytes.isEmpty) {
        throw StateError('Empty image response');
      }
      if (!mounted || generation != _loadGeneration) return;
      setState(() {
        _bytes = bytes;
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
                title: const Text('Generated image'),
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
