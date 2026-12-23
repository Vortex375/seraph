import 'dart:async';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_controller.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/chat/chat_session_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';

typedef _Refinement = ({
  ChatSession session,
  List<ChatImage> sourceImages,
  String prompt
});

/// One picture to refine: [loadBytes] gives null when it cannot be read;
/// [preview] is shown in the dialog when there are several pictures.
typedef RefineSource = ({
  String filename,
  Future<Uint8List?> Function() loadBytes,
  Widget? preview,
});

/// The "Refine this image with AI" button of the viewers and of the gallery
/// selection. It is empty in share mode and unless the server says it can
/// refine images.
class RefineImageButton extends StatefulWidget {
  const RefineImageButton({
    super.key,
    required this.sources,
    this.onStarted,
  });

  /// The pictures to refine, in picture order, asked for on each press.
  final Future<List<RefineSource>> Function() sources;

  /// Called once the chat exists.
  final VoidCallback? onStarted;

  @override
  State<RefineImageButton> createState() => _RefineImageButtonState();
}

class _RefineImageButtonState extends State<RefineImageButton> {
  late final Future<bool> _available = _checkAvailable();

  Future<bool> _checkAvailable() async {
    final shared = Get.isRegistered<ShareController>() &&
        Get.find<ShareController>().shareMode.value;
    if (shared || !Get.isRegistered<ChatService>()) {
      return false;
    }
    return Get.find<ChatService>().canRefineImages();
  }

  Future<void> _refine() async {
    final sources = await widget.sources();
    if (!mounted || sources.isEmpty) {
      return;
    }
    final onStarted = widget.onStarted;
    final result = await showDialog<_Refinement>(
      context: context,
      builder: (context) => _RefineImageDialog(sources: sources),
    );
    if (result == null) {
      return;
    }
    // Not awaited: it completes only when the whole reply has arrived.
    unawaited(Get.find<ChatController>().startRefinement(
        result.session, result.sourceImages, result.prompt));
    onStarted?.call();
    Get.toNamed('${ChatSessionView.routeName}?id=${result.session.id}');
  }

  @override
  Widget build(BuildContext context) {
    return FutureBuilder<bool>(
      future: _available,
      builder: (context, snapshot) => snapshot.data != true
          ? const SizedBox.shrink()
          : IconButton(
              icon: const Icon(Icons.auto_awesome_outlined),
              tooltip: 'Refine this image with AI',
              onPressed: _refine,
            ),
    );
  }
}

/// Asks for the prompt and hands the pictures over, all or none; it stays open, with the
/// prompt, until that succeeded or the user cancels.
class _RefineImageDialog extends StatefulWidget {
  const _RefineImageDialog({required this.sources});

  final List<RefineSource> sources;

  @override
  State<_RefineImageDialog> createState() => _RefineImageDialogState();
}

class _RefineImageDialogState extends State<_RefineImageDialog> {
  final TextEditingController _prompt = TextEditingController();
  bool _sending = false;
  String? _error;

  @override
  void dispose() {
    _prompt.dispose();
    super.dispose();
  }

  /// "Picture n" only means something when there are several.
  String _naming(Object? picture, String message) =>
      widget.sources.length > 1 && picture != null
          ? 'Picture $picture: $message'
          : message;

  String _uploadError(Object error) {
    final response = error is DioException ? error.response : null;
    final data = response?.data;
    final detail = data is Map ? data['detail'] : null;
    final picture = detail is Map ? detail['picture'] : null;
    final limit = detail is Map ? detail['limit'] : null;
    return switch (response?.statusCode) {
      409 => 'Image refinement is not available on this server.',
      413 when limit != null => 'At most $limit pictures can be sent at once.',
      413 => _naming(picture, 'This image is too large to be refined.'),
      415 => _naming(picture, 'This image format cannot be read.'),
      _ => 'Could not send the image. Check your connection and try again.',
    };
  }

  Future<void> _submit() async {
    final prompt = _prompt.text.trim();
    if (prompt.isEmpty || _sending) {
      return;
    }
    setState(() {
      _sending = true;
      _error = null;
    });
    String error;
    try {
      final images = <({String filename, Uint8List bytes})>[];
      for (final source in widget.sources) {
        final bytes = await source.loadBytes();
        if (bytes == null || bytes.isEmpty) {
          break;
        }
        images.add((filename: source.filename, bytes: bytes));
      }
      if (images.length == widget.sources.length) {
        final created =
            await Get.find<ChatService>().createRefinement(images);
        if (mounted) {
          Navigator.of(context).pop<_Refinement>((
            session: created.session,
            sourceImages: created.sourceImages,
            prompt: prompt,
          ));
        }
        return;
      }
      error = _naming(images.length + 1, 'Could not read this image.');
    } catch (e) {
      error = _uploadError(e);
    }
    if (mounted) {
      setState(() {
        _sending = false;
        _error = error;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final error = _error;
    // Closing mid-upload would leave a chat behind that nobody opens.
    return PopScope(
      canPop: !_sending,
      child: AlertDialog(
        title: const Text('Refine this image with AI'),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(widget.sources.length > 1
                ? 'The pictures will be sent to an external image service.'
                : 'The image will be sent to an external image service.'),
            const SizedBox(height: 12),
            if (widget.sources.length > 1) ...[
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final (index, source) in widget.sources.indexed)
                    Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        SizedBox.square(
                          dimension: 64,
                          // The grid behind shows the same pictures: no second
                          // Hero for them.
                          child: HeroMode(
                              enabled: false,
                              child: source.preview ??
                                  const Icon(Icons.image_outlined)),
                        ),
                        Text('${index + 1}'),
                      ],
                    ),
                ],
              ),
              const SizedBox(height: 12),
            ],
            TextField(
              controller: _prompt,
              autofocus: true,
              readOnly: _sending,
              minLines: 1,
              maxLines: 4,
              onSubmitted: (_) => _submit(),
              decoration: const InputDecoration(
                border: OutlineInputBorder(),
                hintText: 'What should change?',
              ),
            ),
            if (_sending) ...[
              const SizedBox(height: 12),
              const LinearProgressIndicator(),
            ],
            if (error != null) ...[
              const SizedBox(height: 12),
              Text(
                error,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ],
          ],
        ),
        actions: [
          TextButton(
            onPressed: _sending ? null : () => Navigator.of(context).pop(),
            child: const Text('Cancel'),
          ),
          ValueListenableBuilder<TextEditingValue>(
            valueListenable: _prompt,
            builder: (context, value, _) => FilledButton(
              onPressed:
                  _sending || value.text.trim().isEmpty ? null : _submit,
              child: const Text('Refine'),
            ),
          ),
        ],
      ),
    );
  }
}
