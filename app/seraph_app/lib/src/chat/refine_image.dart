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
  ChatImage sourceImage,
  String prompt
});

/// The viewers' "Refine this image with AI" toolbar button. It is empty in
/// share mode and unless the server says it can refine images.
class RefineImageButton extends StatefulWidget {
  const RefineImageButton({
    super.key,
    required this.loadBytes,
    required this.filename,
  });

  /// The bytes of the image on screen; null when they cannot be read.
  final Future<Uint8List?> Function() loadBytes;
  final String filename;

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
    final result = await showDialog<_Refinement>(
      context: context,
      builder: (context) => _RefineImageDialog(
        loadBytes: widget.loadBytes,
        filename: widget.filename,
      ),
    );
    if (result == null) {
      return;
    }
    // Not awaited: it completes only when the whole reply has arrived.
    unawaited(Get.find<ChatController>().startRefinement(
        result.session, result.sourceImage, result.prompt));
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

/// Asks for the prompt and hands the image over; it stays open, with the
/// prompt, until that succeeded or the user cancels.
class _RefineImageDialog extends StatefulWidget {
  const _RefineImageDialog({required this.loadBytes, required this.filename});

  final Future<Uint8List?> Function() loadBytes;
  final String filename;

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
      final bytes = await widget.loadBytes();
      if (bytes != null && bytes.isNotEmpty) {
        final created = await Get.find<ChatService>()
            .createRefinement(bytes, widget.filename);
        if (mounted) {
          Navigator.of(context).pop<_Refinement>((
            session: created.session,
            sourceImage: created.sourceImage,
            prompt: prompt,
          ));
        }
        return;
      }
      error = 'Could not read this image.';
    } catch (e) {
      error = switch (e is DioException ? e.response?.statusCode : null) {
        409 => 'Image refinement is not available on this server.',
        413 => 'This image is too large to be refined.',
        415 => 'This image format cannot be read.',
        _ => 'Could not send the image. Check your connection and try again.',
      };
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
            const Text('The image will be sent to an external image service.'),
            const SizedBox(height: 12),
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
