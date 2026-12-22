import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/gallery/mirror/webdav_gallery_upload_backend.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:webdav_client/webdav_client.dart' show File;

const _serverUrl = String.fromEnvironment('WP09_SAVE_SERVER_URL');
const wp09SaveTarget = String.fromEnvironment('WP09_SAVE_TARGET', defaultValue: 'unknown');
const _baseName = 'generated-20261221-180411-12345678.png';
final _onePixelPng = base64Decode(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==');
final _originalCollisionBytes = Uint8List.fromList(utf8.encode('original-image-must-survive'));
final _createdAt = DateTime.utc(2026, 12, 21, 18, 4, 11);

/// The same quickstart §5 flow runs on Android and Chromium. The Generated
/// Image is fixed fake-provider data; the Space is the local fake WebDAV
/// server, while Save, its production backend and byte reopening are real.
Future<void> runChatImageSaveTargetFlow(WidgetTester tester) async {
  expect(_serverUrl, isNotEmpty, reason: 'Pass WP09_SAVE_SERVER_URL for the local fake WebDAV Space');
  final control = Dio();
  await control.post('$_serverUrl/__reset');

  Get.testMode = true;
  Get.reset();
  Get.put<FileService>(_PickerFileService());
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
  final fileService = FileService(
    _SettingsController(_serverUrl),
    _LoginController(),
    _ShareController(),
  );
  final backend = WebDavGalleryUploadBackend(fileService);
  addTearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null);
    fileService.client?.c.close(force: true);
    fileService.dio.close(force: true);
    control.close(force: true);
    Get.reset();
  });

  final image = ChatImage(
    id: '123456789abcdef',
    sessionId: 'session-1',
    mediaType: 'image/png',
    createdAt: _createdAt,
  );
  var chatSourceAvailable = true;
  var useRealPicker = true;
  PickedFolder? nextFolder;
  await tester.pumpWidget(GetMaterialApp(
    home: ChatImageView(
      sessionId: 'session-1',
      imageId: image.id,
      image: image,
      fetchImage: (sessionId, imageId) async {
        if (!chatSourceAvailable) throw StateError('Chat deleted');
        return _onePixelPng;
      },
      uploadBackend: backend,
      pickFolder: (context) async {
        if (!useRealPicker) return nextFolder;
        return showDialog<PickedFolder>(
          context: context,
          builder: (context) => const FolderPickerDialog(),
        );
      },
    ),
  ));
  await tester.pumpAndSettle();

  final saveButton = find.byKey(const Key('chat-image-save-button'));
  Future<void> saveTo(PickedFolder? folder) async {
    useRealPicker = false;
    nextFolder = folder;
    await tester.tap(saveButton);
    await tester.pumpAndSettle();
  }

  Future<Uint8List> openSaved(String path) async {
    final bytes = await fileService.fetchFileBytes(path);
    expect(bytes, isNotNull, reason: 'Saved file must be readable from $path');
    final context = tester.element(find.byKey(const Key('chat-image-preview')));
    PaintingBinding.instance.imageCache.clear();
    PaintingBinding.instance.imageCache.clearLiveImages();
    await precacheImage(MemoryImage(bytes!), context);
    expect(tester.takeException(), isNull, reason: 'Saved file must decode on $wp09SaveTarget');
    return bytes;
  }

  // The real folder dialog cancels without writing or reporting a result.
  await tester.tap(saveButton);
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 300));
  expect(find.byType(FolderPickerDialog), findsOneWidget);
  await tester.tap(find.text('Cancel'));
  await tester.pumpAndSettle();
  expect(find.byType(SnackBar), findsNothing);
  expect(tester.widget<IconButton>(saveButton).onPressed, isNotNull);

  // Pick space-a/Photos in that same real dialog, then save twice. Both
  // complete copies open by GET+decode. Later cases inject their destination
  // to keep the failure scenarios deterministic.
  const chosen = PickedFolder('space-a', '/Photos');
  await tester.tap(saveButton);
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 300));
  await tester.tap(find.text('space-a'));
  await tester.pump(const Duration(milliseconds: 300));
  await tester.tap(find.text('Photos'));
  await tester.pump(const Duration(milliseconds: 300));
  await tester.tap(find.text('Select'));
  await tester.pumpAndSettle();
  expect(find.text('Saved to /space-a/Photos/$_baseName'), findsOneWidget);
  expect(await openSaved('/space-a/Photos/$_baseName'), _onePixelPng);

  await saveTo(chosen);
  const secondName = 'generated-20261221-180411-12345678 (1).png';
  expect(find.text('Saved to /space-a/Photos/$secondName'), findsOneWidget);
  expect(await openSaved('/space-a/Photos/$_baseName'), _onePixelPng);
  expect(await openSaved('/space-a/Photos/$secondName'), _onePixelPng);

  // An occupied name is preserved byte for byte and the new copy gets (1).
  await saveTo(const PickedFolder('space-collision', '/Photos'));
  expect(find.text('Saved to /space-collision/Photos/$secondName'), findsOneWidget);
  final original = await fileService.fetchFileBytes('/space-collision/Photos/$_baseName');
  expect(original, _originalCollisionBytes);
  expect(await openSaved('/space-collision/Photos/$secondName'), _onePixelPng);

  // A wrong statSize never reports success and removes the unverified copy.
  await saveTo(const PickedFolder('space-mismatch', '/Photos'));
  expect(find.textContaining('could not be verified'), findsOneWidget);
  expect(find.textContaining('Saved to'), findsNothing);
  expect(await fileService.fetchFileBytes('/space-mismatch/Photos/$_baseName'), isNull);

  // A read-only Space explains the failure and creates nothing.
  await saveTo(const PickedFolder('space-readonly', '/Photos'));
  expect(
    find.text('This Space is read-only - uploading is not allowed here.'),
    findsOneWidget,
  );
  expect(find.textContaining('Saved to'), findsNothing);
  expect(await fileService.fetchFileBytes('/space-readonly/Photos/$_baseName'), isNull);

  // The chat source can now disappear; the independent saved copies still open.
  chatSourceAvailable = false;
  expect(await openSaved('/space-a/Photos/$_baseName'), _onePixelPng);
  expect(await openSaved('/space-a/Photos/$secondName'), _onePixelPng);

  debugPrint(
      'WP09 quickstart section 5 passed on $wp09SaveTarget with fake Generated Image and local WebDAV Space');
}

class _SettingsController extends GetxController implements SettingsController {
  _SettingsController(String url) : _serverUrl = url.obs;

  final Rx<String> _serverUrl;
  final Rx<bool> _serverUrlConfirmed = true.obs;

  @override
  Rx<String> get serverUrl => _serverUrl;

  @override
  Rx<bool> get serverUrlConfirmed => _serverUrlConfirmed;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _LoginController extends GetxController implements LoginController {
  final Rx<bool> _isInitialized = true.obs;
  final Rx<OidcUser?> _currentUser = Rx<OidcUser?>(null);

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  Future<void> refreshTokenIfNeeded({bool force = false}) async {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _PickerFileService implements FileService {
  @override
  Future<List<File>> readDir(String path) async {
    if (path.isEmpty) return [_folder('space-a')];
    if (path == '/space-a') return [_folder('Photos')];
    return [];
  }

  File _folder(String name) => File(name: name, path: '/$name/', isDir: true);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _ShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
