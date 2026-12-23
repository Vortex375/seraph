import 'dart:typed_data';

import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_upload_backend.dart';

/// A Generated Image copy verified in a Space after saving.
class ChatImageSaveResult {
  const ChatImageSaveResult({
    required this.spaceProviderId,
    required this.path,
    required this.name,
  });

  final String spaceProviderId;
  final String path;
  final String name;

  String get displayPath => '/$spaceProviderId$path';
}

String _twoDigits(int value) => value.toString().padLeft(2, '0');

/// The contract's candidate name. [attempt] is zero for the original name,
/// then 1, 2, … for ` (1)`, ` (2)`, … before the extension.
/// The stored instant is formatted in UTC so every device derives the same
/// name from the same Generated Image.
String generatedImageFileName(ChatImage image, [int attempt = 0]) {
  if (attempt < 0) throw ArgumentError.value(attempt, 'attempt');
  const extensions = {
    'image/png': 'png',
    'image/jpeg': 'jpg',
    'image/webp': 'webp',
  };
  final extension = extensions[image.mediaType.toLowerCase()];
  if (extension == null) {
    throw GalleryUploadException(
      'This image type (${image.mediaType}) cannot be saved.',
    );
  }
  if (image.id.isEmpty) {
    throw const GalleryUploadException(
      'This image has no id and cannot be saved.',
    );
  }

  final created = image.createdAt.toUtc();
  final timestamp = '${created.year.toString().padLeft(4, '0')}'
      '${_twoDigits(created.month)}${_twoDigits(created.day)}-'
      '${_twoDigits(created.hour)}${_twoDigits(created.minute)}'
      '${_twoDigits(created.second)}';
  final id = image.id.length <= 8 ? image.id : image.id.substring(0, 8);
  final suffix = attempt == 0 ? '' : ' ($attempt)';
  return 'generated-$timestamp-$id$suffix.$extension';
}

String _targetPath(PickedFolder folder, String name) {
  var directory = folder.path.isEmpty ? '/' : folder.path;
  if (!directory.startsWith('/')) directory = '/$directory';
  if (directory.length > 1 && directory.endsWith('/')) {
    directory = directory.substring(0, directory.length - 1);
  }
  return directory == '/' ? '/$name' : '$directory/$name';
}

/// How many candidate names Save tries before giving up, so a server that
/// keeps answering 412/423 (e.g. a stuck lock) cannot keep it busy forever.
const maxChatImageSaveAttempts = 100;

/// Saves a complete copy without replacing an existing file.
///
/// Every occupied name is skipped regardless of its size. Conditional
/// create-only publication makes that check atomic with the write, so a
/// collision cannot replace a file created concurrently.
/// Success is returned only after a separate [GalleryUploadBackend.statSize]
/// call confirms the exact uploaded byte count. A size mismatch is a
/// verification failure and is never repaired by deleting the path: another
/// writer may have replaced it since this PUT. Failures propagate to the
/// caller for display.
Future<ChatImageSaveResult> saveChatImage({
  required ChatImage image,
  required Uint8List bytes,
  required PickedFolder folder,
  required GalleryUploadBackend backend,
}) async {
  if (bytes.isEmpty) {
    throw const GalleryUploadException('An empty image cannot be saved.');
  }
  if (backend is! GalleryCreateOnlyBackend) {
    throw const GalleryUploadException(
      'This upload backend cannot guarantee non-overwriting saves.',
    );
  }

  for (var attempt = 0; attempt < maxChatImageSaveAttempts; attempt++) {
    final name = generatedImageFileName(image, attempt);
    final path = _targetPath(folder, name);
    final created = await backend.putIfAbsent(
        folder.spaceProviderId, path, bytes);
    if (!created) continue;

    final storedSize = await backend.statSize(folder.spaceProviderId, path);
    if (storedSize != bytes.length) {
      // Never delete the current path here. The create-only PUT published
      // atomically, so a mismatch is a verification failure rather than a
      // partial file, and a concurrent writer may have replaced the path
      // since this PUT; deleting it could destroy that replacement.
      throw GalleryUploadException(
        'The saved file could not be verified (expected ${bytes.length} bytes, '
        'found ${storedSize ?? 'no file'}). Please try again.',
      );
    }
    return ChatImageSaveResult(
      spaceProviderId: folder.spaceProviderId,
      path: path,
      name: name,
    );
  }
  throw const GalleryUploadException(
    'No free file name was found in this folder. Please pick another folder '
    'or try again later.',
  );
}
