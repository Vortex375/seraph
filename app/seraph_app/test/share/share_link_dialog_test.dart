import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_dialog.dart';
import 'package:seraph_app/src/share/share_edit_controller.dart';
import 'package:seraph_app/src/share/share_link_dialog.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

import '../gallery/gallery_test_support.dart';
import '../music/fake_share_controller.dart' as music;

/// A [ShareService] whose every seam is the test's: [existingShareFor],
/// [create], [update] and [revoke] record their arguments and answer from
/// the test's knobs.
class _FakeShareService extends ShareService {
  _FakeShareService()
      : super(FakeSettingsController('https://seraph.test'));

  final creates = <Map<String, dynamic>>[];
  final updates = <(String, Map<String, dynamic>)>[];
  final revokes = <String>[];

  /// What [existingShareFor] answers; null = no existing share.
  ShareData? existing;

  /// What [create] throws, when the test wants a failed creation.
  Object? createError;

  /// What [revoke] throws; what [get] answers (null = no such share) or throws.
  Object? revokeError;
  ShareData? stored;
  Object? getError;

  @override
  Future<ShareData?> get(String shareId) async {
    if (getError != null) {
      throw getError!;
    }
    return stored;
  }

  @override
  Future<ShareData?> existingShareFor(String serverPath) async => existing;

  @override
  Future<void> create(Map<String, dynamic> body) async {
    creates.add(body);
    if (createError != null) {
      throw createError!;
    }
  }

  @override
  Future<void> update(String shareId, Map<String, dynamic> body) async =>
      updates.add((shareId, body));

  @override
  Future<void> revoke(String shareId) async {
    if (revokeError != null) {
      throw revokeError!;
    }
    revokes.add(shareId);
  }
}

/// A controller that records forgotten shares and can fail Edit.
class _TestShareController extends music.FakeShareController {
  final forgotten = <String>[];
  Object? editError;

  @override
  void forgetShare(String shareId) => forgotten.add(shareId);

  @override
  Future<void> editShare(String shareId) async {
    if (editError != null) {
      throw editError!;
    }
  }
}

/// The real [ShareController.editShare] over a fake service.
class _RealEditShareController extends ShareController {
  _RealEditShareController(this._service);

  final ShareService _service;

  @override
  ShareService get shareService => _service;
}

/// A bridge that records Send link texts instead of opening a chooser.
class _RecordingBridge extends AndroidShareBridge {
  _RecordingBridge()
      : super(
            refreshTokenIfNeeded: ({bool force = false}) async {},
            getRequestHeaders: () async => const {},
            channel: const MethodChannel('seraph/share-test'));

  final texts = <String>[];
  Object? sendError;

  @override
  Future<void> sendText(String text) async {
    if (sendError != null) {
      throw sendError!;
    }
    texts.add(text);
  }
}

/// One item the sheet's Share link tile was pressed on.
ShareTarget kFileTarget() => const ShareTarget(
  name: 'a.jpg',
  serverPath: 'space/a.jpg',
  mimeType: 'image/jpeg',
  size: 1024,
);

ShareTarget kFolderTarget() => const ShareTarget(
  name: 'Docs',
  serverPath: 'space/Docs',
  isDir: true,
);

late _FakeShareService _shareService;
late _RecordingBridge _bridge;
late List<MethodCall> platformCalls;

/// Pumps [ShareLinkResultDialog] for [shareId] with the fakes wired.
Future<void> pumpDialog(
  WidgetTester tester,
  String shareId, {
  String title = 'a.jpg',
  bool showSendLink = false,
  ShareService? service,
  AndroidShareBridge? shareBridge,
  void Function(String shareId)? onEdit,
}) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: Builder(
        builder: (context) => ElevatedButton(
          onPressed: () => showDialog<void>(
            context: context,
            builder: (_) => ShareLinkResultDialog(
              shareId: shareId,
              title: title,
              shareService: service ?? _shareService,
              bridge: shareBridge ?? _bridge,
              showSendLink: showSendLink,
              onEdit: onEdit,
            ),
          ),
          child: const Text('open'),
        ),
      ),
    ),
  ));
  await tester.tap(find.text('open'));
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  final binding = TestDefaultBinaryMessengerBinding.instance;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    _shareService = _FakeShareService();
    _bridge = _RecordingBridge();
    platformCalls = [];
    // Clipboard.setData and every other platform call is recorded.
    binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
      platformCalls.add(call);
      return null;
    });
  });

  tearDown(() {
    binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null);
    Get.reset();
  });

  group('create or show (FR-014, FR-015, T031)', () {
    test('a new target creates a read-only share titled with the item name',
        () async {
      final service = _FakeShareService();

      final created = await createShareLinkForTarget(
        service,
        kFileTarget(),
        shareIdGenerator: () => 'newshare123',
      );

      expect(service.creates, hasLength(1));
      final body = service.creates.single;
      expect(body['readOnly'], true);
      expect(body['title'], 'a.jpg');
      expect(body['items'], hasLength(1));
      final item = body['items'][0] as Map<String, dynamic>;
      expect(item['providerId'], 'space');
      expect(item['path'], '/a.jpg');
      expect(item['isDir'], false);
      expect(item['recursive'], false);
      expect(created, isNotNull);
      expect(created!.shareId, 'newshare123');
    });

    test('a folder target shares recursively (recursive: true)', () async {
      final service = _FakeShareService();

      final created = await createShareLinkForTarget(
        service,
        kFolderTarget(),
        shareIdGenerator: () => 'folderid1',
      );

      expect(service.creates, hasLength(1));
      final body = service.creates.single;
      expect(body['readOnly'], true);
      expect(body['title'], 'Docs');
      final item = body['items'][0] as Map<String, dynamic>;
      expect(item['isDir'], true);
      expect(item['recursive'], true);
      expect(created, isNotNull);
    });

    test('an existing one-item share is shown without a create call',
        () async {
      final service = _FakeShareService()
        ..existing = const ShareData(
          shareId: 'existing1',
          title: 'a.jpg',
          readOnly: true,
          items: [
            ShareItemData(
              providerId: 'space',
              path: '/a.jpg',
              isDir: false,
              recursive: false,
            ),
          ],
        );

      final result = await showShareLinkForTarget(service, kFileTarget());

      expect(service.creates, isEmpty);
      expect(result, isNotNull);
      expect(result!.shareId, 'existing1');
    });

    test('a failed creation surfaces the error, not a phantom share',
        () async {
      final service = _FakeShareService()..createError = Exception('boom');

      expect(
        () => createShareLinkForTarget(service, kFileTarget(),
            shareIdGenerator: () => 'x'),
        throwsA(isA<Exception>()),
      );
    });
  });

  group('multi-selection share (FR-016, US5-AS2, T041)', () {
    /// A Device only Gallery Item: no `serverPath`, a device copy instead.
    const deviceOnly = ShareTarget(
      name: 'd.jpg',
      deviceRef: (relativePath: 'photos/d.jpg', displayName: 'd.jpg'),
      mimeType: 'image/jpeg',
      size: 2048,
    );

    test('several targets create ONE read-only share with all items, '
        'titled "N items"', () async {
      final service = _FakeShareService();

      final created = await createMultiShareLink(
        service,
        [
          kFileTarget(),
          const ShareTarget(name: 'b.jpg', serverPath: 'space/b.jpg'),
          kFolderTarget(),
        ],
        shareIdGenerator: () => 'multi1',
      );

      expect(service.creates, hasLength(1));
      final body = service.creates.single;
      expect(body['readOnly'], true);
      expect(body['title'], '3 items');
      final items = body['items'] as List;
      expect(items, hasLength(3));
      expect(items[0]['providerId'], 'space');
      expect(items[0]['path'], '/a.jpg');
      expect(items[0]['isDir'], false);
      expect(items[0]['recursive'], false);
      // Folders are shared recursive, like single folder shares.
      expect(items[2]['path'], '/Docs');
      expect(items[2]['isDir'], true);
      expect(items[2]['recursive'], true);

      expect(created, isNotNull);
      expect(created!.shareId, 'multi1');
      expect(created.title, '3 items');
      expect(created.readOnly, true);
      expect(created.items, hasLength(3));
    });

    test('a caller-provided defaultTitle wins over "N items" (R12, T049: '
        'an album share is titled with the album name)', () async {
      final service = _FakeShareService();

      final created = await createMultiShareLink(
        service,
        [
          kFileTarget(),
          const ShareTarget(name: 'b.jpg', serverPath: 'space/b.jpg'),
        ],
        shareIdGenerator: () => 'album1',
        defaultTitle: 'Greatest',
      );

      expect(service.creates, hasLength(1));
      expect(service.creates.single['title'], 'Greatest');
      expect(created!.title, 'Greatest');
      expect(created.items, hasLength(2));
    });

    test('duplicate paths collapse to one entry; the title counts what '
        'the share holds', () async {
      final service = _FakeShareService();

      final created = await createMultiShareLink(
        service,
        [
          kFileTarget(), // space/a.jpg
          // The same item through a differently spelled path.
          const ShareTarget(name: 'a copy', serverPath: '/space//a.jpg'),
        ],
        shareIdGenerator: () => 'dup1',
      );

      expect(service.creates, hasLength(1));
      final body = service.creates.single;
      expect(body['items'], hasLength(1));
      // De-duplication left exactly one item: FR-014's item-name title.
      expect(body['title'], 'a.jpg');
      expect(created!.title, 'a.jpg');
    });

    test('partitionMultiTargets de-duplicates and counts exclusions '
        '(FR-021)', () {
      final partition = partitionMultiTargets([
        kFileTarget(),
        deviceOnly,
        kFileTarget(), // duplicate: collapses, not an exclusion
        kFolderTarget(),
      ]);

      expect(partition.excluded, 1);
      expect(partition.shareable.map((t) => t.serverPath),
          ['space/a.jpg', 'space/Docs']);
    });

    test('Device only items and malformed paths are excluded, never '
        'shared (FR-021)', () async {
      final service = _FakeShareService();

      // Only a Device only target: nothing to share, nothing created.
      final result = await createMultiShareLink(
        service,
        [deviceOnly],
        shareIdGenerator: () => 'x',
      );
      expect(result, isNull);
      expect(service.creates, isEmpty);

      // A malformed path is excluded like a Device only one.
      final mixed = partitionMultiTargets([
        kFileTarget(),
        const ShareTarget(name: 'broken', serverPath: 'spaceonly'),
      ]);
      expect(mixed.excluded, 1);
      expect(mixed.shareable, hasLength(1));
    });

    test('a failed creation surfaces the error, not a phantom share',
        () async {
      final service = _FakeShareService()..createError = Exception('boom');

      expect(
        () => createMultiShareLink(service, [kFileTarget()],
            shareIdGenerator: () => 'x'),
        throwsA(isA<Exception>()),
      );
    });

    test('a multi-selection never reuses an existing share (FR-015)',
        () async {
      final service = _FakeShareService()
        ..existing = const ShareData(
          shareId: 'existing1',
          title: 'a.jpg',
          readOnly: true,
          items: [
            ShareItemData(
              providerId: 'space',
              path: '/a.jpg',
              isDir: false,
              recursive: false,
            ),
          ],
        );

      final created = await createMultiShareLink(
        service,
        [kFileTarget(), const ShareTarget(name: 'b.jpg', serverPath: 'space/b.jpg')],
        shareIdGenerator: () => 'multi2',
      );

      // Despite the existing one-item share, a new share was created.
      expect(service.creates, hasLength(1));
      expect(created!.shareId, 'multi2');
    });
  });

  group('dialog surface (T032)', () {
    testWidgets('shows the title, the selectable link and the actions',
        (tester) async {
      await pumpDialog(tester, 'abc123');

      expect(find.text('a.jpg'), findsWidgets); // title
      expect(find.text('https://seraph.test/app/#/share?path=abc123'),
          findsOneWidget);
      expect(find.text('Copy'), findsOneWidget);
      expect(find.text('Edit…'), findsOneWidget);
      expect(find.text('Unshare'), findsOneWidget);
      // Send link is Android-only.
      expect(find.text('Send link'), findsNothing);
    });

    testWidgets('Send link goes through the bridge as text/plain',
        (tester) async {
      await pumpDialog(tester, 'abc123', showSendLink: true);

      expect(find.text('Send link'), findsOneWidget);
      await tester.tap(find.text('Send link'));
      await tester.pumpAndSettle();

      expect(_bridge.texts, ['https://seraph.test/app/#/share?path=abc123']);
    });

    testWidgets('Copy puts linkFor(id) on the clipboard', (tester) async {
      await pumpDialog(tester, 'abc123');

      await tester.tap(find.text('Copy'));
      await tester.pumpAndSettle();

      expect(find.text('Link copied'), findsOneWidget);
      final copies = platformCalls
          .where((c) => c.method == 'Clipboard.setData')
          .toList();
      expect(copies, hasLength(1));
      expect((copies.single.arguments as Map)['text'],
          'https://seraph.test/app/#/share?path=abc123');
    });

    testWidgets('Unshare asks before revoking', (tester) async {
      await pumpDialog(tester, 'abc123');

      await tester.tap(find.text('Unshare'));
      await tester.pumpAndSettle();

      // The confirmation is up; nothing was revoked yet.
      expect(_shareService.revokes, isEmpty);
      expect(find.textContaining('Revoke'), findsWidgets);

      // Confirm in the dialog.
      await tester.tap(find.text('Unshare').last);
      await tester.pumpAndSettle();

      expect(_shareService.revokes, ['abc123']);
      // The result dialog is gone with the confirmation flow.
      expect(find.text('https://seraph.test/app/#/share?path=abc123'),
          findsNothing);
    });

    testWidgets('a successful Unshare forgets the share in the controller',
        (tester) async {
      final controller = _TestShareController();
      Get.put<ShareController>(controller);
      await pumpDialog(tester, 'abc123');

      await tester.tap(find.text('Unshare'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Unshare').last);
      await tester.pumpAndSettle();

      expect(controller.forgotten, ['abc123']);
    });

    testWidgets('a failed Unshare shows the error inline and stays open',
        (tester) async {
      final controller = _TestShareController();
      Get.put<ShareController>(controller);
      _shareService.revokeError = Exception('network down');
      await pumpDialog(tester, 'abc123');

      await tester.tap(find.text('Unshare'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Unshare').last);
      await tester.pumpAndSettle();

      expect(find.textContaining('Could not revoke the share'),
          findsOneWidget);
      expect(find.text('https://seraph.test/app/#/share?path=abc123'),
          findsOneWidget);
      expect(controller.forgotten, isEmpty);
    });

    testWidgets('a failed Send link shows the error inline', (tester) async {
      _bridge.sendError = Exception('no chooser');
      await pumpDialog(tester, 'abc123', showSendLink: true);

      await tester.tap(find.text('Send link'));
      await tester.pumpAndSettle();

      expect(find.textContaining('Could not send the link'), findsOneWidget);
      expect(find.text('https://seraph.test/app/#/share?path=abc123'),
          findsOneWidget);
    });

    testWidgets('a failed Edit… shows the error inline', (tester) async {
      Get.put<ShareController>(
          _TestShareController()..editError = Exception('boom'));
      await pumpDialog(tester, 'abc123');

      await tester.tap(find.text('Edit…'));
      await tester.pumpAndSettle();

      expect(find.textContaining('Could not edit the share'), findsOneWidget);
    });

    group('ShareController.editShare', () {
      // Returns the editShare future wrapped, so `async` does not await it.
      Future<Future<void> Function()> pumpEdit(WidgetTester tester) async {
        final controller = _RealEditShareController(_shareService);
        Get.put<ShareController>(controller);
        late Future<void> done;
        await tester.pumpWidget(GetMaterialApp(
          home: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () => done = controller.editShare('abc123'),
              child: const Text('edit'),
            ),
          ),
        ));
        await tester.tap(find.text('edit'));
        await tester.pumpAndSettle();
        return () => done;
      }

      testWidgets('a missing share shows the message and opens no dialog',
          (tester) async {
        await pumpEdit(tester);

        expect(find.text('Share not found'), findsOneWidget);
        expect(find.text('Edit Share'), findsNothing);
        // Nothing underneath was closed.
        expect(find.text('edit'), findsOneWidget);
        expect(Get.isRegistered<ShareEditController>(), isFalse);
        // Let the snackbar's timer run out.
        await tester.pump(const Duration(seconds: 4));
        await tester.pumpAndSettle();
      });

      testWidgets('a load error shows a message instead of throwing',
          (tester) async {
        _shareService.getError = Exception('offline');
        await pumpEdit(tester);

        expect(find.text('Could not load the share'), findsOneWidget);
        expect(find.text('Edit Share'), findsNothing);
        await tester.pump(const Duration(seconds: 4));
        await tester.pumpAndSettle();
      });

      testWidgets('completes when the edit dialog closes', (tester) async {
        _shareService.stored = ShareData(
            shareId: 'abc123',
            title: 'a.jpg',
            readOnly: true,
            items: const []);
        final done = (await pumpEdit(tester))();
        var completed = false;
        done.then((_) => completed = true);
        await tester.pump();

        expect(find.text('Edit Share'), findsOneWidget);
        expect(completed, isFalse);

        Get.back();
        await tester.pumpAndSettle();
        expect(completed, isTrue);
      });
    });

    testWidgets('Edit… opens the ShareDialog for the share', (tester) async {
      final edited = <String>[];
      await pumpDialog(tester, 'abc123', onEdit: edited.add);

      await tester.tap(find.text('Edit…'));
      await tester.pumpAndSettle();

      expect(edited, ['abc123']);
    });

    testWidgets('Edit… opens ShareDialog seeded with the existing share',
        (tester) async {
      // The real Edit… path: ShareController.editShare -> ShareEditController
      // -> ShareDialog. Wire a seeded controller and pump the real dialog.
      final controller = ShareEditController();
      Get.put(controller);
      controller.shareId.text = 'abc123';
      controller.title.text = 'a.jpg';

      await tester.pumpWidget(const MaterialApp(home: ShareDialog()));
      await tester.pumpAndSettle();

      expect(find.text('Edit Share'), findsOneWidget);
      // The share ID field is read-only for existing shares.
      final field = tester.widget<TextField>(find.byType(TextField).first);
      expect(field.readOnly, isTrue);
    });
  });
}