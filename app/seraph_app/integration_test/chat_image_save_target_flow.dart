import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/gallery/mirror/webdav_gallery_upload_backend.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

const _gatewayUrl = String.fromEnvironment('WP09_SAVE_SERVER_URL');
const _sessionId = String.fromEnvironment('WP09_SESSION_ID');
const _imageId = String.fromEnvironment('WP09_IMAGE_ID');
const _space = String.fromEnvironment('WP09_SPACE', defaultValue: 'wp09-save');
const _readOnlySpace = String.fromEnvironment('WP09_READ_ONLY_SPACE', defaultValue: 'wp09-readonly');
const _baseName = String.fromEnvironment('WP09_BASE_NAME');
const _secondName = String.fromEnvironment('WP09_SECOND_NAME');
const wp09SaveTarget = String.fromEnvironment('WP09_SAVE_TARGET', defaultValue: 'unknown');
final _onePixelPng = base64Decode(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==');
final _originalCollisionBytes = Uint8List.fromList(utf8.encode('original-image-must-survive'));

/// Quickstart §5 against the real non-paid Seraph dev stack. Only the
/// Generated Image bytes are a fixed fixture; metadata and bytes come through
/// the real chat API, and every folder/Save/reopen/delete crosses the real
/// gateway, Spaces service and file provider.
Future<void> runChatImageSaveTargetFlow(WidgetTester tester) async {
  expect(_gatewayUrl, isNotEmpty, reason: 'Pass WP09_SAVE_SERVER_URL for the real gateway');
  expect(_sessionId, isNotEmpty, reason: 'Pass the real fixture session id');
  expect(_imageId, isNotEmpty, reason: 'Pass the real fixture image id');
  expect(_baseName, isNotEmpty, reason: 'Pass the fixture base name');
  expect(_secondName, isNotEmpty, reason: 'Pass the fixture second name');

  Get.testMode = true;
  Get.reset();
  TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
  final settings = _SettingsController(_gatewayUrl);
  final login = _LoginController();
  final fileService = FileService(settings, login, _ShareController());
  final chatService = ChatService(settings, login);
  final backend = WebDavGalleryUploadBackend(fileService);
  Get.put<FileService>(fileService);
  Get.put<ChatService>(chatService);
  addTearDown(() async {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null);
    fileService.client?.c.close(force: true);
    fileService.dio.close(force: true);
    chatService.dio.close(force: true);
    chatService.httpClient.close();
    Get.reset();
  });

  debugPrint('[WP09-DEBUG] listing real messages');
  final messages = await tester.runAsync(() => chatService.listMessages(_sessionId));
  debugPrint('[WP09-DEBUG] listed real messages');
  expect(messages, isNotNull, reason: 'The real fixture chat must be readable');
  final image = messages!
      .expand((message) => message.images)
      .firstWhere((candidate) => candidate.id == _imageId);
  expect(image.sessionId, _sessionId);
  expect(image.mediaType, 'image/png');

  debugPrint('[WP09-DEBUG] pumping real preview');
  await tester.pumpWidget(GetMaterialApp(
    home: ChatImageView(
      sessionId: _sessionId,
      imageId: _imageId,
      image: image,
      fetchImage: chatService.fetchImage,
      uploadBackend: backend,
    ),
  ));

  final saveButton = find.byKey(const Key('chat-image-save-button'));
  final preview = find.byKey(const Key('chat-image-preview'));

  Future<void> realPump([Duration delay = const Duration(milliseconds: 100)]) async {
    await tester.runAsync(() => Future<void>.delayed(delay));
    await tester.pump();
    final error = tester.takeException();
    if (error != null) {
      debugPrint('[WP09-DEBUG] pump exception: $error');
      throw error;
    }
  }

  Future<void> waitFor(bool Function() condition, String description) async {
    for (var attempt = 0; attempt < 200; attempt++) {
      if (condition()) {
        await tester.pump();
        return;
      }
      await realPump();
    }
    final visible = tester
        .widgetList<Text>(find.byType(Text))
        .map((widget) => widget.data)
        .whereType<String>()
        .toList();
    fail('Timed out waiting for $description on $wp09SaveTarget; visible text: $visible');
  }

  bool saveIsEnabled() =>
      saveButton.evaluate().isNotEmpty && tester.widget<IconButton>(saveButton).onPressed != null;

  await waitFor(
    () => preview.evaluate().isNotEmpty && saveIsEnabled(),
    'the real Generated Image to load',
  );
  debugPrint('[WP09-DEBUG] real preview loaded');

  final directListing = await tester.runAsync<String>(() async {
    try {
      final files = await fileService.readDir('');
      return 'ok: ${files.map((f) => '${f.name} dir=${f.isDir}').toList()}';
    } catch (e) {
      return 'error: $e';
    }
  });
  debugPrint('[WP09-DEBUG] direct readDir: $directListing');

  Future<void> clearSnackBar() async {
    final context = tester.element(preview);
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..removeCurrentSnackBar();
    await tester.pump();
  }

  Future<Uint8List?> fetchBytes(String path) =>
      tester.runAsync<Uint8List?>(() => fileService.fetchFileBytes(path));

  Future<Uint8List> openSaved(String path) async {
    final bytes = await fetchBytes(path);
    expect(bytes, isNotNull, reason: 'Saved file must be readable through the real Space: $path');
    final context = tester.element(preview);
    PaintingBinding.instance.imageCache.clear();
    PaintingBinding.instance.imageCache.clearLiveImages();
    await precacheImage(MemoryImage(bytes!), context);
    expect(tester.takeException(), isNull, reason: 'Saved file must decode on $wp09SaveTarget');
    return bytes;
  }

  Future<void> openFolderDialog() async {
    await tester.tap(saveButton);
    await waitFor(
      () => find.byType(FolderPickerDialog).evaluate().isNotEmpty,
      'the real folder dialog',
    );
  }

  Future<void> saveTo(String space, String folder) async {
    await clearSnackBar();
    await openFolderDialog();
    await waitFor(() => find.text(space).evaluate().isNotEmpty, 'the real Space listing');
    await tester.tap(find.text(space));
    await waitFor(() => find.text(folder).evaluate().isNotEmpty, 'the real folder listing');
    await tester.tap(find.text(folder));
    await tester.pump();
    await tester.tap(find.text('Select'));
    await waitFor(
      () => find.byType(SnackBar).evaluate().isNotEmpty && saveIsEnabled(),
      'Save and independent size verification to finish',
    );
  }

  // Cancelling the real dialog does not write the candidate path.
  debugPrint('[WP09-DEBUG] opening cancel dialog');
  await openFolderDialog();
  await waitFor(() => find.text(_space).evaluate().isNotEmpty, 'the real Space listing');
  await tester.tap(find.text('Cancel'));
  await waitFor(
    () => find.byType(FolderPickerDialog).evaluate().isEmpty && saveIsEnabled(),
    'the cancelled dialog to close',
  );
  expect(find.byType(SnackBar), findsNothing);
  expect(await fetchBytes('/$_space/Photos/$_baseName'), isNull);
  debugPrint('[WP09-DEBUG] cancel completed');

  // Pick a real Space folder in the real dialog, then save twice. Both
  // complete copies reopen through the real provider and decode on target.
  debugPrint('[WP09-DEBUG] first real save');
  await saveTo(_space, 'Photos');
  debugPrint('[WP09-DEBUG] first real save returned');
  expect(find.text('Saved to /$_space/Photos/$_baseName'), findsOneWidget);
  expect(await openSaved('/$_space/Photos/$_baseName'), _onePixelPng);

  await saveTo(_space, 'Photos');
  expect(find.text('Saved to /$_space/Photos/$_secondName'), findsOneWidget);
  expect(await openSaved('/$_space/Photos/$_baseName'), _onePixelPng);
  expect(await openSaved('/$_space/Photos/$_secondName'), _onePixelPng);

  // The fixture's occupied name survives byte for byte; the new copy gets (1).
  await saveTo(_space, 'Collision');
  expect(find.text('Saved to /$_space/Collision/$_secondName'), findsOneWidget);
  expect(await fetchBytes('/$_space/Collision/$_baseName'), _originalCollisionBytes);
  expect(await openSaved('/$_space/Collision/$_secondName'), _onePixelPng);

  // The real read-only mount explains the failure and creates no file.
  await saveTo(_readOnlySpace, 'Photos');
  expect(find.textContaining('read-only'), findsOneWidget);
  expect(find.textContaining('Saved to'), findsNothing);
  expect(await fetchBytes('/$_readOnlySpace/Photos/$_baseName'), isNull);

  // Delete the actual chat through the production ChatService and real API.
  // The source image disappears, while every saved Space copy still opens.
  // fetchImage's 404 is caught inside the real-async callback because
  // tester.runAsync converts a thrown error into a null result.
  await tester.runAsync(() => chatService.deleteSession(_sessionId));
  Object? fetchError;
  await tester.runAsync(() async {
    try {
      await chatService.fetchImage(_sessionId, _imageId);
    } catch (error) {
      fetchError = error;
    }
  });
  expect(
    fetchError,
    isA<DioException>().having(
      (error) => error.response?.statusCode,
      'status',
      404,
    ),
    reason: 'The deleted chat\'s image must 404 through the real API',
  );
  expect(await openSaved('/$_space/Photos/$_baseName'), _onePixelPng);
  expect(await openSaved('/$_space/Photos/$_secondName'), _onePixelPng);
  expect(await openSaved('/$_space/Collision/$_secondName'), _onePixelPng);
  expect(await fetchBytes('/$_space/Collision/$_baseName'), _originalCollisionBytes);

  debugPrint('WP09 real-stack quickstart section 5 passed on $wp09SaveTarget');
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

class _ShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
