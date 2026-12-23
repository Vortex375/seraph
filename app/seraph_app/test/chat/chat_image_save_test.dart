import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_save.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/gallery/folder_picker_dialog.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_upload_backend.dart';
import 'package:webdav_client/webdav_client.dart' show File;

import '../gallery/gallery_test_support.dart'
    show
        FakeGalleryUploadBackend,
        FakeLoginController,
        FakeSettingsController,
        onePixelPng;

class FakeSaveBackend implements GalleryCreateOnlyBackend {
  final Map<String, Uint8List> files = {};
  final List<String> statCalls = [];
  final List<String> putCalls = [];
  final List<String> createOnlyAttempts = [];
  final List<String> unconditionalPutCalls = [];
  final List<String> removeCalls = [];
  GalleryUploadException? putError;
  int? verificationSize;
  bool gatePut = false;
  void Function(String path)? onCreateOnly;
  void Function(String path)? onStat;
  final allowPut = Completer<void>();

  static String key(String spaceProviderId, String path) =>
      '$spaceProviderId\x00$path';

  void seed(String spaceProviderId, String path, Uint8List bytes) {
    files[key(spaceProviderId, path)] = Uint8List.fromList(bytes);
  }

  Uint8List? contentAt(String spaceProviderId, String path) =>
      files[key(spaceProviderId, path)];

  @override
  Future<int?> statSize(String spaceProviderId, String path) async {
    final callKey = key(spaceProviderId, path);
    statCalls.add(callKey);
    onStat?.call(path);
    final reportedSize = verificationSize;
    if (reportedSize != null && putCalls.contains(callKey)) {
      return reportedSize;
    }
    return files[callKey]?.length;
  }

  @override
  Future<void> put(
      String spaceProviderId, String path, Uint8List bytes) async {
    final callKey = key(spaceProviderId, path);
    unconditionalPutCalls.add(callKey);
    if (gatePut) await allowPut.future;
    final error = putError;
    if (error != null) throw error;
    // Ordinary PUT retains the production backend's replacement semantics.
    files[callKey] = Uint8List.fromList(bytes);
  }

  @override
  Future<bool> putIfAbsent(
      String spaceProviderId, String path, Uint8List bytes) async {
    final callKey = key(spaceProviderId, path);
    createOnlyAttempts.add(callKey);
    onCreateOnly?.call(path);
    if (gatePut) await allowPut.future;
    final error = putError;
    if (error != null) throw error;
    if (files.containsKey(callKey)) return false;
    // The existence check and publication are one atomic fake operation.
    files[callKey] = Uint8List.fromList(bytes);
    putCalls.add(callKey);
    return true;
  }

  @override
  Future<void> remove(String spaceProviderId, String path) async {
    final callKey = key(spaceProviderId, path);
    removeCalls.add(callKey);
    files.remove(callKey);
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  final createdAt = DateTime.utc(2026, 12, 21, 18, 4, 11);
  const folder = PickedFolder('space-a', '/Photos');
  const bytes = [1, 2, 3, 4, 5];

  ChatImage image(String mediaType) => ChatImage(
        id: '123456789abcdef',
        sessionId: 'session-1',
        mediaType: mediaType,
        createdAt: createdAt,
      );

  Future<ChatImageSaveResult> save(
    FakeSaveBackend backend, {
    String mediaType = 'image/png',
    PickedFolder destination = folder,
    Uint8List? data,
  }) {
    return saveChatImage(
      image: image(mediaType),
      bytes: data ?? Uint8List.fromList(bytes),
      folder: destination,
      backend: backend,
    );
  }

  group('saveChatImage', () {
    for (final media in {
      'image/png': 'png',
      'image/jpeg': 'jpg',
      'image/webp': 'webp',
    }.entries) {
      test('uses the contract name for ${media.key}', () async {
        final backend = FakeSaveBackend();

        final result = await save(backend, mediaType: media.key);

        const stem = 'generated-20261221-180411-12345678';
        expect(result.name, '$stem.${media.value}');
        expect(result.path, '/Photos/$stem.${media.value}');
        expect(result.displayPath, '/space-a/Photos/$stem.${media.value}');
        expect(backend.putCalls, [
          FakeSaveBackend.key('space-a', '/Photos/$stem.${media.value}'),
        ]);
        // This stat is independent evidence after the conditional PUT, not
        // the PUT response itself.
        expect(backend.statCalls, [
          FakeSaveBackend.key('space-a', '/Photos/$stem.${media.value}'),
        ]);
      });
    }

    test('a same-size collision gets (1) and is never written', () async {
      final backend = FakeSaveBackend();
      const baseName = 'generated-20261221-180411-12345678.png';
      final original = Uint8List.fromList([9, 9, 9, 9, 9]);
      backend.seed('space-a', '/Photos/$baseName', original);

      final result = await save(backend);

      expect(result.name, 'generated-20261221-180411-12345678 (1).png');
      expect(backend.contentAt('space-a', '/Photos/$baseName'), original);
      expect(backend.putCalls, [
        FakeSaveBackend.key(
            'space-a', '/Photos/generated-20261221-180411-12345678 (1).png'),
      ]);
    });

    test('a collision before conditional PUT advances without replacing',
        () async {
      final backend = FakeSaveBackend();
      const basePath = '/Photos/generated-20261221-180411-12345678.png';
      final competitor = Uint8List.fromList([8, 8, 8, 8, 8]);
      backend.onCreateOnly = (path) {
        if (path == basePath &&
            backend.contentAt('space-a', basePath) == null) {
          backend.seed('space-a', basePath, competitor);
        }
      };

      final result = await save(backend);

      expect(result.name, 'generated-20261221-180411-12345678 (1).png');
      expect(backend.contentAt('space-a', basePath), competitor);
      expect(backend.createOnlyAttempts, [
        FakeSaveBackend.key('space-a', basePath),
        FakeSaveBackend.key(
            'space-a', '/Photos/generated-20261221-180411-12345678 (1).png'),
      ]);
      expect(backend.unconditionalPutCalls, isEmpty);
    });

    test('a server that never accepts a name ends the save with an error',
        () async {
      final backend = FakeSaveBackend();
      backend.onCreateOnly =
          (path) => backend.seed('space-a', path, Uint8List.fromList(bytes));

      await expectLater(save(backend), throwsA(isA<GalleryUploadException>()));
      expect(backend.createOnlyAttempts, hasLength(maxChatImageSaveAttempts));
      expect(backend.putCalls, isEmpty);
    });

    test('the next free suffix is used and repeated saves keep both copies',
        () async {
      final backend = FakeSaveBackend();

      final first = await save(backend);
      final second = await save(backend);

      expect(first.name, 'generated-20261221-180411-12345678.png');
      expect(second.name, 'generated-20261221-180411-12345678 (1).png');
      expect(backend.contentAt('space-a', '/Photos/${first.name}'), isNotNull);
      expect(backend.contentAt('space-a', '/Photos/${second.name}'), isNotNull);
      expect(backend.putCalls, hasLength(2));

      final third = await save(backend);
      expect(third.name, 'generated-20261221-180411-12345678 (2).png');
      expect(backend.putCalls, hasLength(3));
    });

    test('size mismatch reports a verification failure and never deletes the '
        'current path', () async {
      final backend = FakeSaveBackend();
      backend.verificationSize = bytes.length - 1;

      await expectLater(
        save(backend),
        throwsA(isA<GalleryUploadException>().having(
          (error) => error.message,
          'message',
          contains('could not be verified'),
        )),
      );
      const path = '/Photos/generated-20261221-180411-12345678.png';
      expect(backend.putCalls, hasLength(1));
      expect(backend.statCalls, hasLength(1));
      // D010: the mismatch is a verification failure, not a partial file.
      // The path is left in place so a concurrent writer's replacement can
      // never be deleted by cleanup.
      expect(backend.removeCalls, isEmpty);
      expect(backend.contentAt('space-a', path), bytes);
    });

    test('a competitor replacing the path before verification is preserved',
        () async {
      final backend = FakeSaveBackend();
      backend.verificationSize = bytes.length - 1;
      const path = '/Photos/generated-20261221-180411-12345678.png';
      final competitor = Uint8List.fromList([9, 9, 9, 9, 9]);
      // Between the create-only PUT and statSize another writer replaces the
      // path; saveChatImage must report the mismatch and leave it untouched.
      backend.onStat = (statPath) {
        if (statPath == path && backend.contentAt('space-a', path) != null) {
          backend.onStat = null;
          backend.seed('space-a', path, competitor);
        }
      };

      await expectLater(
        save(backend),
        throwsA(isA<GalleryUploadException>().having(
          (error) => error.message,
          'message',
          contains('could not be verified'),
        )),
      );
      expect(backend.contentAt('space-a', path), competitor);
      expect(backend.removeCalls, isEmpty);
      expect(backend.unconditionalPutCalls, isEmpty);
    });

    test('a read-only PUT shows its reason and leaves no partial file',
        () async {
      final backend = FakeSaveBackend();
      backend.putError = const GalleryUploadException(
        'This Space is read-only - uploading is not allowed here.',
        readOnly: true,
        bucket: GalleryUploadFailureBucket.permanent,
      );

      await expectLater(
        save(backend),
        throwsA(isA<GalleryUploadException>().having(
          (error) => error.message,
          'message',
          contains('read-only'),
        )),
      );
      expect(
        backend.contentAt(
          'space-a',
          '/Photos/generated-20261221-180411-12345678.png',
        ),
        isNull,
      );
    });

    test('a backend without atomic create-only support is rejected',
        () async {
      final backend = FakeGalleryUploadBackend();

      await expectLater(
        saveChatImage(
          image: image('image/png'),
          bytes: Uint8List.fromList(bytes),
          folder: folder,
          backend: backend,
        ),
        throwsA(isA<GalleryUploadException>().having(
          (error) => error.message,
          'message',
          contains('cannot guarantee'),
        )),
      );
      expect(backend.statCalls, isEmpty);
      expect(backend.putCalls, isEmpty);
    });

    test('an unsupported media type is not written', () async {
      final backend = FakeSaveBackend();

      await expectLater(
        save(backend, mediaType: 'image/gif'),
        throwsA(isA<GalleryUploadException>()),
      );
      expect(backend.statCalls, isEmpty);
      expect(backend.putCalls, isEmpty);
    });
  });

  group('ChatImageView Save', () {
    late FakeSaveBackend backend;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      backend = FakeSaveBackend();
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
    });

    tearDown(() {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
      Get.reset();
    });

    Widget preview(
      Future<PickedFolder?> Function(BuildContext context) pickFolder,
    ) {
      final chatImage = image('image/png');
      return ChatImageView(
        sessionId: 'session-1',
        imageId: chatImage.id,
        image: chatImage,
        fetchImage: (sessionId, imageId) async => onePixelPng,
        uploadBackend: backend,
        pickFolder: pickFolder,
      );
    }

    Finder saveButton() => find.byKey(const Key('chat-image-save-button'));

    testWidgets('saves to the picked folder and tells the user where',
        (tester) async {
      await tester.pumpWidget(GetMaterialApp(
        home: preview((context) async => folder),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      await tester.pumpAndSettle();

      const name = 'generated-20261221-180411-12345678.png';
      expect(find.text('Saved to /space-a/Photos/$name'), findsOneWidget);
      expect(backend.contentAt('space-a', '/Photos/$name'), onePixelPng);
    });

    testWidgets('the saved copy opens after the chat source is removed',
        (tester) async {
      var chatSourceAvailable = true;
      final chatImage = image('image/png');
      Future<Uint8List> fetchImage(String sessionId, String imageId) async {
        if (!chatSourceAvailable) throw StateError('Chat deleted');
        return onePixelPng;
      }

      await tester.pumpWidget(GetMaterialApp(
        home: ChatImageView(
          sessionId: 'session-1',
          imageId: chatImage.id,
          image: chatImage,
          fetchImage: fetchImage,
          uploadBackend: backend,
          pickFolder: (context) async => folder,
        ),
      ));
      await tester.pumpAndSettle();
      await tester.tap(saveButton());
      await tester.pumpAndSettle();

      const name = 'generated-20261221-180411-12345678.png';
      final savedBytes = backend.contentAt('space-a', '/Photos/$name');
      chatSourceAvailable = false;
      expect(savedBytes, onePixelPng);
      await expectLater(
        fetchImage('session-1', chatImage.id),
        throwsStateError,
      );

      await tester.pumpWidget(GetMaterialApp(
        home: Scaffold(body: Image.memory(savedBytes!)),
      ));
      await tester.pumpAndSettle();

      expect(find.byType(Image), findsOneWidget);
      expect(tester.takeException(), isNull);
    });

    testWidgets('a read-only Space shows the reason and no success message',
        (tester) async {
      backend.putError = const GalleryUploadException(
        'This Space is read-only - uploading is not allowed here.',
        readOnly: true,
        bucket: GalleryUploadFailureBucket.permanent,
      );
      await tester.pumpWidget(GetMaterialApp(
        home: preview((context) async => folder),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      await tester.pumpAndSettle();

      expect(
        find.text('This Space is read-only - uploading is not allowed here.'),
        findsOneWidget,
      );
      expect(find.textContaining('Saved to'), findsNothing);
      expect(backend.files, isEmpty);
    });

    testWidgets('cancelling the real folder dialog does nothing',
        (tester) async {
      Get.put<FileService>(_PickerFileService());
      final chatImage = image('image/png');
      await tester.pumpWidget(GetMaterialApp(
        home: ChatImageView(
          sessionId: 'session-1',
          imageId: chatImage.id,
          image: chatImage,
          fetchImage: (sessionId, imageId) async => onePixelPng,
          uploadBackend: backend,
        ),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      // The Save progress indicator animates while the dialog is open, so
      // advance its opening animation instead of waiting for idle.
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(find.byType(FolderPickerDialog), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();

      expect(backend.statCalls, isEmpty);
      expect(backend.putCalls, isEmpty);
      expect(find.byType(SnackBar), findsNothing);
      expect(tester.widget<IconButton>(saveButton()).onPressed, isNotNull);
    });

    testWidgets('Save is disabled until the upload and verification finish',
        (tester) async {
      // Create the gate inside the widget test's fake-async zone.
      backend = FakeSaveBackend()..gatePut = true;
      await tester.pumpWidget(GetMaterialApp(
        home: preview((context) async => folder),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      await tester.pump();
      await tester.pump();
      final putCalled = backend.createOnlyAttempts.isNotEmpty;
      final disabled = tester.widget<IconButton>(saveButton()).onPressed == null;
      // Always release the fake before asserting, so a failed expectation
      // cannot leave its progress indicator animating forever.
      backend.allowPut.complete();
      expect(putCalled, isTrue);
      expect(disabled, isTrue);

      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(tester.widget<IconButton>(saveButton()).onPressed, isNotNull);
    });

    testWidgets('a direct-link preview loads the metadata needed to Save',
        (tester) async {
      final chatImage = image('image/png');
      Get.put<ChatService>(_DirectLinkChatService(chatImage));
      await tester.pumpWidget(GetMaterialApp(
        home: ChatImageView(
          sessionId: 'session-1',
          imageId: chatImage.id,
          uploadBackend: backend,
          pickFolder: (context) async => folder,
        ),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      await tester.pumpAndSettle();

      const name = 'generated-20261221-180411-12345678.png';
      expect(backend.contentAt('space-a', '/Photos/$name'), onePixelPng);
      expect(find.text('Saved to /space-a/Photos/$name'), findsOneWidget);
    });

    testWidgets('a size mismatch never reports success', (tester) async {
      backend.verificationSize = onePixelPng.length - 1;
      await tester.pumpWidget(GetMaterialApp(
        home: preview((context) async => folder),
      ));
      await tester.pumpAndSettle();

      await tester.tap(saveButton());
      await tester.pumpAndSettle();

      expect(find.textContaining('could not be verified'), findsOneWidget);
      expect(find.textContaining('Saved to'), findsNothing);
    });
  });
}

class _PickerFileService implements FileService {
  @override
  Future<List<File>> readDir(String path) async => [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _DirectLinkChatService extends ChatService {
  _DirectLinkChatService(this.chatImage)
      : super(FakeSettingsController(), FakeLoginController());

  final ChatImage chatImage;

  @override
  Future<Uint8List> fetchImage(String sessionId, String imageId) async {
    return onePixelPng;
  }

  @override
  Future<List<ChatMessage>> listMessages(String sessionId) async {
    return [
      ChatMessage(
        id: 'message-1',
        role: 'assistant',
        content: '',
        createdAt: chatImage.createdAt,
        citations: const [],
        images: [chatImage],
      ),
    ];
  }
}
