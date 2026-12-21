import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';
import 'package:seraph_app/src/share/send_files.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:webdav_client/webdav_client.dart' show File;

import '../gallery/gallery_test_support.dart';

/// A server-backed target: `serverPath` is `<spaceProviderId>/<path>`.
ShareTarget serverTarget(String name, {bool isDir = false}) => ShareTarget(
      name: name,
      serverPath: 'space/$name',
      isDir: isDir,
      mimeType: 'image/jpeg',
      size: 1024,
    );

/// A Device only Gallery Item: no `serverPath`, but a device copy.
ShareTarget deviceTarget(String name) => ShareTarget(
      name: name,
      deviceRef: (relativePath: 'photos/$name', displayName: name),
      mimeType: 'image/jpeg',
      size: 2048,
    );

/// A [ShareService] whose every seam is the test's: [existingShareFor],
/// [create] records its argument; the rest stays unimplemented (these
/// tests never reach it).
class _FakeShareService extends ShareService {
  _FakeShareService()
      : super(FakeSettingsController('https://seraph.test'));

  final creates = <Map<String, dynamic>>[];

  /// What [existingShareFor] answers; null = no existing share.
  ShareData? existing;

  @override
  Future<ShareData?> existingShareFor(String serverPath) async => existing;

  @override
  Future<void> create(Map<String, dynamic> body) async {
    creates.add(body);
  }
}

/// A [FileService] whose [stat] answers [statResult] (null = unknown).
class _StatFileService extends FileService {
  _StatFileService()
      : super(FakeSettingsController('https://seraph.test'),
            FakeLoginController(), FakeShareController());

  File? statResult;
  final statCalls = <String>[];

  @override
  Future<File?> stat(String path) async {
    statCalls.add(path);
    return statResult;
  }
}

/// A [SendFiles] whose send waits for the test: [started] holds the
/// callbacks it got, [result] completes it (or fails it).
class _BlockedSendFiles extends SendFiles {
  final result = Completer<void>();
  void Function(int, int)? onProgress;
  CancelToken? cancelToken;

  @override
  Future<List<ShareSendFile>?> send(
    List<ShareTarget> targets, {
    void Function(int received, int total)? onProgress,
    CancelToken? cancelToken,
  }) async {
    this.onProgress = onProgress;
    this.cancelToken = cancelToken;
    await result.future;
    return null;
  }

  @override
  Future<void> cleanupOldSendSessions() async {}
}

/// A [SendFiles] that refuses for lack of space.
class _FullDiskSendFiles extends SendFiles {
  @override
  Future<List<ShareSendFile>?> send(
    List<ShareTarget> targets, {
    void Function(int received, int total)? onProgress,
    CancelToken? cancelToken,
  }) async =>
      throw NotEnoughSpaceException(total: 5 * 1024 * 1024, free: 1024 * 1024);

  @override
  Future<void> cleanupOldSendSessions() async {}
}

/// A [SendFiles] that records what the sheet hands over instead of
/// downloading anything.
class _RecordingSendFiles extends SendFiles {
  final sends = <List<ShareTarget>>[];

  @override
  Future<List<ShareSendFile>?> send(
    List<ShareTarget> targets, {
    void Function(int received, int total)? onProgress,
    CancelToken? cancelToken,
  }) async {
    sends.add(targets);
    return [
      for (final target in targets)
        ShareSendFile(
            displayName: target.name,
            mimeType: target.mimeType ?? kUnknownMimeType),
    ];
  }

  @override
  Future<void> cleanupOldSendSessions() async {}
}

List<ShareSheetActionKind> kinds(List<ShareSheetAction> actions) =>
    actions.map((a) => a.kind).toList();

void main() {
  group('shareSheetActions: data-model.md Share Sheet rules', () {
    test('order is Send, Share link, Open with', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      expect(kinds(actions), [
        ShareSheetActionKind.send,
        ShareSheetActionKind.shareLink,
        ShareSheetActionKind.openWith,
      ]);
    });

    test('Send is hidden on Web (FR-010)', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: true,
        android: false,
        shareMode: false,
      );
      expect(kinds(actions), [
        ShareSheetActionKind.shareLink,
        ShareSheetActionKind.openWith,
      ]);
    });

    test('Send needs at least one non-folder target (FR-012)', () {
      final folderOnly = shareSheetActions(
        targets: [serverTarget('Docs', isDir: true)],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      expect(kinds(folderOnly), isNot(contains(ShareSheetActionKind.send)));

      final mixed = shareSheetActions(
        targets: [serverTarget('a.jpg'), serverTarget('Docs', isDir: true)],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      expect(kinds(mixed), contains(ShareSheetActionKind.send));
    });

    test('Send label counts the files it would send', () {
      ShareSheetAction sendFor(List<ShareTarget> targets) =>
          shareSheetActions(
            targets: targets,
            isWeb: false,
            android: true,
            shareMode: false,
          ).firstWhere((a) => a.kind == ShareSheetActionKind.send);

      expect(sendFor([serverTarget('a.jpg')]).label, 'Send file');
      expect(sendFor([serverTarget('a.jpg'), serverTarget('b.jpg')]).label,
          'Send 2 files');
      // Folders are dropped from the count, not sent.
      expect(
          sendFor([
            serverTarget('a.jpg'),
            serverTarget('Docs', isDir: true),
          ]).label,
          'Send file');
    });

    test('a partial selection keeps Share link enabled - its tap confirms '
        'before creating (FR-021, US5-AS4)', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg'), deviceTarget('b.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      // The tile stays choosable: FR-021's "say how many items are
      // excluded and offer to share the rest" happens in the tap's
      // confirmation (contracts/share-ui.md), which a disabled tile
      // could never reach.
      expect(shareLink.enabled, isTrue);
      expect(shareLink.disabledReason, isNull);
      // The rest is still offered: the enabled actions remain.
      expect(kinds(actions), contains(ShareSheetActionKind.send));
    });

    test('several excluded items still leave Share link offered', () {
      final actions = shareSheetActions(
        targets: [
          serverTarget('a.jpg'),
          deviceTarget('b.jpg'),
          deviceTarget('c.jpg'),
        ],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      expect(shareLink.enabled, isTrue);
    });

    test('Share link is shown DISABLED with its reason when every target '
        'is Device only (US2-AS3, FR-003, T016)', () {
      final actions = shareSheetActions(
        targets: [deviceTarget('a.jpg'), deviceTarget('b.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      // The tile is there, disabled, with the data-model.md reason -
      // not hidden (FR-003: unavailable for a fixable reason, so shown
      // disabled with that reason).
      expect(shareLink.enabled, isFalse);
      expect(shareLink.disabledReason, '2 items are not in Seraph yet');

      // US2-AS3's exact case: a single Device only Gallery Item keeps
      // the same shape.
      final single = shareSheetActions(
        targets: [deviceTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final singleShareLink =
          single.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      expect(singleShareLink.enabled, isFalse);
      expect(singleShareLink.disabledReason, '1 item is not in Seraph yet');
    });

    test('Open with only for exactly one non-folder target (FR-007)', () {
      List<ShareSheetAction> actionsFor(List<ShareTarget> targets,
              {bool isWeb = false}) =>
          shareSheetActions(
            targets: targets,
            isWeb: isWeb,
            android: !isWeb,
            shareMode: false,
          );

      expect(kinds(actionsFor([serverTarget('a.jpg')])),
          contains(ShareSheetActionKind.openWith));
      // Two items: no Open with, even when both are files.
      expect(kinds(actionsFor([serverTarget('a.jpg'), serverTarget('b.jpg')])),
          isNot(contains(ShareSheetActionKind.openWith)));
      // One folder: Share link only.
      expect(kinds(actionsFor([serverTarget('Docs', isDir: true)])),
          isNot(contains(ShareSheetActionKind.openWith)));
      // One file plus one folder is still two items.
      expect(
          kinds(actionsFor([
            serverTarget('a.jpg'),
            serverTarget('Docs', isDir: true),
          ])),
          isNot(contains(ShareSheetActionKind.openWith)));
    });

    test('Open with label per platform', () {
      final android = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      ).firstWhere((a) => a.kind == ShareSheetActionKind.openWith);
      final web = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: true,
        android: false,
        shareMode: false,
      ).firstWhere((a) => a.kind == ShareSheetActionKind.openWith);
      expect(android.label, 'Open with…');
      expect(web.label, 'Open in new tab');
    });

    test('the Open with failure message is platform-specific', () {
      // A Web launch failure must not read as the Android "no app handles
      // this type" answer.
      expect(shareOpenFailedMessage(isWeb: true),
          'The file could not be opened in a new tab');
      expect(shareOpenFailedMessage(isWeb: false),
          'No app on this device can open this file type');
    });

    test('no Share link in share mode (FR-024)', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: true,
      );
      expect(kinds(actions), isNot(contains(ShareSheetActionKind.shareLink)));
      // Send is a share-mode action too: nothing but Open with is left for
      // a single file; nothing at all for a folder.
      expect(kinds(actions), isNot(contains(ShareSheetActionKind.send)));
    });

    test('Share link reads "Show share link" for an existing one-item '
        'share (FR-015)', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
        existingShareId: 'abc123',
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      expect(shareLink.label, 'Show share link');

      // A multi-selection always creates a new link (FR-015).
      final multi = shareSheetActions(
        targets: [serverTarget('a.jpg'), serverTarget('b.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
        existingShareId: 'abc123',
      );
      expect(
          multi.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink).label,
          'Create share link');
    });

    test('Share link reads "Create share link" by default', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      expect(
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink).label,
          'Create share link');
    });
  });

  group('Share Sheet rendering', () {
    Future<void> pumpSheet(WidgetTester tester, List<ShareTarget> targets,
        {bool shareMode = false,
        TargetPlatform platform = TargetPlatform.android}) async {
      // The sheet derives Send from the platform at build time; reset the
      // override once the sheet is built, before the invariants check.
      Get.testMode = true;
      Get.reset();
      Get.put<ShareController>(FakeShareController()..shareMode.value = shareMode);
      addTearDown(Get.reset);
      debugDefaultTargetPlatformOverride = platform;
      try {
        await tester.pumpWidget(MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => ElevatedButton(
                onPressed: () =>
                    showShareSheet(context, targets),
                child: const Text('open sheet'),
              ),
            ),
          ),
        ));
        await tester.tap(find.text('open sheet'));
        await tester.pumpAndSettle();
      } finally {
        debugDefaultTargetPlatformOverride = null;
      }
    }

    testWidgets('tiles render in the order Send, Share link, Open with',
        (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg')]);

      final send = find.text('Send file');
      final shareLink = find.text('Create share link');
      final openWith = find.text('Open with…');
      expect(send, findsOneWidget);
      expect(shareLink, findsOneWidget);
      expect(openWith, findsOneWidget);
      expect(tester.getTopLeft(send).dy < tester.getTopLeft(shareLink).dy,
          isTrue);
      expect(tester.getTopLeft(shareLink).dy < tester.getTopLeft(openWith).dy,
          isTrue);
      // The contract's icons.
      expect(find.byIcon(Icons.send), findsOneWidget);
      expect(find.byIcon(Icons.link), findsOneWidget);
      expect(find.byIcon(Icons.open_in_new), findsOneWidget);
    });

    testWidgets('a partial selection renders an enabled Share link tile',
        (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg'), deviceTarget('b.jpg')]);

      expect(find.text('Create share link'), findsOneWidget);
      final tile = find.byWidgetPredicate((w) =>
          w is ListTile &&
          w.title is Text &&
          (w.title as Text).data == 'Create share link');
      expect(tile, findsOneWidget);
      expect(tester.widget<ListTile>(tile).enabled, isTrue);
    });

    testWidgets(
        'a multi-selection offers Send and Share link, no Open with '
        '(US5-AS1)', (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg'), serverTarget('b.jpg')]);

      expect(find.text('Send 2 files'), findsOneWidget);
      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('Open with…'), findsNothing);
    });

    testWidgets('a Device only selection renders the disabled Share link '
        'tile with its reason (US2-AS3, FR-003)', (tester) async {
      await pumpSheet(tester, [deviceTarget('a.jpg'), deviceTarget('b.jpg')]);

      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('2 items are not in Seraph yet'), findsOneWidget);
      final tile = find.byWidgetPredicate((w) =>
          w is ListTile &&
          w.title is Text &&
          (w.title as Text).data == 'Create share link');
      expect(tile, findsOneWidget);
      expect(tester.widget<ListTile>(tile).enabled, isFalse);
    });

    testWidgets('no Share link tile in share mode', (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg')], shareMode: true);

      expect(find.text('Create share link'), findsNothing);
      expect(find.text('Send file'), findsNothing);
      expect(find.text('Open with…'), findsOneWidget);
    });

    testWidgets('Share link only, on a non-Android platform', (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg')],
          platform: TargetPlatform.iOS);

      expect(find.text('Send file'), findsNothing);
      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('Open with…'), findsOneWidget);
    });
  });

  group('Share link and Send on a multi-selection (T041, T042)', () {
    late _FakeShareService shareService;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      shareService = _FakeShareService();
      // The sheet's Share link resolves the service through Get; everything
      // else the result dialog might touch is only reached by taps these
      // tests do not make.
      Get.put<ShareService>(shareService);
    });

    tearDown(Get.reset);

    Future<void> pumpSheetWith(WidgetTester tester, List<ShareTarget> targets,
        {SendFiles? sendFiles}) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () =>
                  showShareSheet(context, targets, sendFiles: sendFiles),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
    }

    testWidgets(
        'several server targets create ONE share of all items, titled '
        '"N items" (FR-016, US5-AS2)', (tester) async {
      await pumpSheetWith(tester, [
        serverTarget('a.jpg'),
        serverTarget('b.jpg'),
        serverTarget('Docs', isDir: true),
      ]);

      await tester.tap(find.text('Create share link'));
      await tester.pumpAndSettle();

      expect(shareService.creates, hasLength(1));
      final body = shareService.creates.single;
      expect(body['readOnly'], true);
      expect(body['title'], '3 items');
      expect(body['items'], hasLength(3));

      // The link result dialog came up with the share's title and link.
      expect(find.text('3 items'), findsOneWidget);
      expect(
          find.textContaining('https://seraph.test/app/#/share?path='),
          findsOneWidget);
    });

    testWidgets('a partial selection asks before sharing the rest '
        '(FR-021, US5-AS4)', (tester) async {
      await pumpSheetWith(tester,
          [serverTarget('a.jpg'), serverTarget('b.jpg'), deviceTarget('c.jpg')]);

      await tester.tap(find.text('Create share link'));
      await tester.pumpAndSettle();

      // Nothing created yet - the contract's confirmation is up.
      expect(shareService.creates, isEmpty);
      expect(
          find.text(
              '1 of 3 items is not in Seraph yet. Share the other 2?'),
          findsOneWidget);

      // Cancelling creates nothing.
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(shareService.creates, isEmpty);

      // Choosing to share confirms and creates the share of the other two.
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Create share link'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Share'));
      await tester.pumpAndSettle();

      expect(shareService.creates, hasLength(1));
      final body = shareService.creates.single;
      expect(body['title'], '2 items');
      final items = body['items'] as List;
      expect(items, hasLength(2));
      // The Device only item is not among them.
      expect(items.map((e) => (e as Map)['path']), containsAll([
        '/a.jpg',
        '/b.jpg',
      ]));
    });

    testWidgets(
        'Send with folders offers to send only the files (FR-012, '
        'US5-AS5)', (tester) async {
      final sendFiles = _RecordingSendFiles();
      await pumpSheetWith(tester,
          [serverTarget('a.jpg'), serverTarget('Docs', isDir: true)],
          sendFiles: sendFiles);

      // One file + one folder: the tile counts the files only.
      expect(find.text('Send file'), findsOneWidget);
      await tester.tap(find.text('Send file'));
      await tester.pumpAndSettle();

      // The notice: folders cannot be sent, only the files are offered.
      expect(
          find.text('1 folder cannot be sent. Send only the file?'),
          findsOneWidget);
      expect(sendFiles.sends, isEmpty);

      // Cancel sends nothing.
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(sendFiles.sends, isEmpty);

      // Confirming sends the files, the folder dropped.
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Send file'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Send files'));
      await tester.pumpAndSettle();

      expect(sendFiles.sends, hasLength(1));
      expect(sendFiles.sends.single.map((t) => t.name), ['a.jpg']);
    });

    testWidgets(
        'a single selection behaves as a single-item share (US5-AS3, '
        'FR-015)', (tester) async {
      shareService.existing = const ShareData(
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
      await pumpSheetWith(tester, [serverTarget('a.jpg')]);

      await tester.tap(find.text('Create share link'));
      await tester.pumpAndSettle();

      // The existing one-item share is shown, not duplicated.
      expect(shareService.creates, isEmpty);
      expect(
          find.text('https://seraph.test/app/#/share?path=existing1'),
          findsOneWidget);
    });
  });

  group('Share Sheet refreshes ShareController after creating (R2-F1)', () {
    late _FakeShareService shareService;
    late ShareController shareController;

    setUp(() {
      Get.testMode = true;
      Get.reset();
      shareService = _FakeShareService();
      Get.put<ShareService>(shareService);
      // The real controller: noteCreatedShare only touches sharedPaths, so
      // no server round-trip is needed for this group.
      shareController = ShareController();
      Get.put<ShareController>(shareController);
    });

    tearDown(Get.reset);

    testWidgets('after creating, the item reads as shared and the reopened '
        'sheet tile reads "Show share link" (FR-001 labels)', (tester) async {
      // The page opens the sheet the way the file browser placements do:
      // The existing share comes from the ShareController at open time.
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () => showShareSheet(context, [serverTarget('a.jpg')]),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();

      // No share yet: the tile reads 'Create share link'.
      expect(shareController.getShareFor('space/a.jpg'), isNull);
      expect(find.text('Create share link'), findsOneWidget);

      await tester.tap(find.text('Create share link'));
      await tester.pumpAndSettle();

      expect(shareService.creates, hasLength(1));
      final createdId = shareService.creates.single['shareId'] as String;
      // The controller now knows the item is shared.
      expect(shareController.getShareFor('space/a.jpg'), createdId);

      // Dismiss the result dialog (the sheet closed with the tap), reopen.
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();

      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      expect(find.text('Show share link'), findsOneWidget);
    });

    test('a multi-item share does not mark its items shared (R8 rule)', () {
      shareController.noteCreatedShare(const ShareData(
        shareId: 'multi1',
        title: '2 items',
        readOnly: true,
        items: [
          ShareItemData(
              providerId: 'space',
              path: '/a.jpg',
              isDir: false,
              recursive: false),
          ShareItemData(
              providerId: 'space',
              path: '/b.jpg',
              isDir: false,
              recursive: false),
        ],
      ));
      expect(shareController.getShareFor('space/a.jpg'), isNull);

      shareController.noteCreatedShare(const ShareData(
        shareId: 'single1',
        title: 'a.jpg',
        readOnly: true,
        items: [
          ShareItemData(
              providerId: 'space',
              path: '/a.jpg',
              isDir: false,
              recursive: false),
        ],
      ));
      expect(shareController.getShareFor('space/a.jpg'), 'single1');
    });
  });

  group('Open with on Web (T019, FR-006, research.md R11)', () {
    const channel = MethodChannel('plugins.flutter.io/url_launcher');
    final binding = TestDefaultBinaryMessengerBinding.instance;

    late List<MethodCall> launches;

    setUp(() {
      launches = [];
      binding.defaultBinaryMessenger.setMockMethodCallHandler(channel,
          (call) async {
        launches.add(call);
        return true;
      });
      Get.testMode = true;
      Get.reset();
      Get.put<SettingsController>(FakeSettingsController('https://seraph.test'));
      Get.put<LoginController>(FakeLoginController());
      Get.put<ShareController>(FakeShareController());
    });

    tearDown(() {
      binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, null);
      Get.reset();
    });

    test('opens the file URL from FileService in a new tab', () async {
      Get.put<FileService>(FileService(Get.find(), Get.find(), Get.find()));

      final opened = ShareOpenWith.fromServices();
      final result = await opened.openOnWeb(
          const ShareTarget(name: 'a.pdf', serverPath: 'space-a/docs/a.pdf'));

      expect(result, isTrue);
      expect(launches.single.method, 'launch');
      expect((launches.single.arguments as Map)['url'],
          'https://seraph.test/dav/p/space-a/docs/a.pdf');
    });

    test('uses the /dav/s URL in share mode (T030)', () async {
      Get.find<ShareController>().shareMode.value = true;
      Get.put<FileService>(FileService(Get.find(), Get.find(), Get.find()));

      final opened = ShareOpenWith.fromServices();
      await opened.openOnWeb(
          const ShareTarget(name: 'a.pdf', serverPath: 'space-a/docs/a.pdf'));

      expect((launches.single.arguments as Map)['url'],
          'https://seraph.test/dav/s/space-a/docs/a.pdf');
    });

    test('a target without a server path is not launched', () async {
      Get.put<FileService>(FileService(Get.find(), Get.find(), Get.find()));

      final opened = ShareOpenWith.fromServices();
      final result = await opened.openOnWeb(deviceTarget('b.jpg'));

      expect(result, isFalse);
      expect(launches, isEmpty);
    });
  });

  group('Open with on Android (T030)', () {
    late List<MethodCall> nativeCalls;

    setUp(() {
      nativeCalls = [];
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(
              const MethodChannel(AndroidShareBridge.kChannel), (call) async {
        nativeCalls.add(call);
        return true;
      });
      Get.testMode = true;
      Get.reset();
      Get.put<SettingsController>(FakeSettingsController('https://seraph.test'));
      Get.put<LoginController>(FakeLoginController());
      Get.put<ShareController>(FakeShareController());
      Get.put<FileService>(FileService(Get.find(), Get.find(), Get.find()));
    });

    tearDown(() {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(
              const MethodChannel(AndroidShareBridge.kChannel), null);
      Get.reset();
    });

    test('a device copy goes to openDeviceCopy', () async {
      final opened = ShareOpenWith.fromServices();

      final result = await opened.openOnAndroid(deviceTarget('b.jpg'));

      expect(result, isTrue);
      expect(nativeCalls.single.method, 'openDeviceCopy');
      expect(nativeCalls.single.arguments, {
        'relativePath': 'photos/b.jpg',
        'displayName': 'b.jpg',
        'mimeType': 'image/jpeg',
      });
    });

    test('a server file goes to openWith with the file URL', () async {
      final opened = ShareOpenWith.fromServices();

      final result = await opened.openOnAndroid(
          const ShareTarget(
              name: 'a.pdf',
              serverPath: 'space-a/docs/a.pdf',
              mimeType: 'application/pdf',
              size: 1024));

      expect(result, isTrue);
      expect(nativeCalls.single.method, 'openWith');
      expect(nativeCalls.single.arguments, {
        'url': 'https://seraph.test/dav/p/space-a/docs/a.pdf',
        'name': 'a.pdf',
        'mimeType': 'application/pdf',
        'size': 1024,
      });
    });

    testWidgets('the sheet hands the single target to the opener',
        (tester) async {
      final seen = <ShareTarget>[];
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () => showShareSheet(
                context,
                [serverTarget('a.jpg')],
                openWith: ShareOpenWith(
                  openOnWeb: (target) async {
                    seen.add(target);
                    return true;
                  },
                  openOnAndroid: (target) async {
                    seen.add(target);
                    return true;
                  },
                ),
              ),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Open with…'));
      await tester.pumpAndSettle();

      // The test host is not Web, so the Android half ran with the one
      // target the sheet was opened for.
      expect(seen.single.serverPath, 'space/a.jpg');
    });

    testWidgets('a false result says no app can open the type',
        (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () => showShareSheet(
                context,
                [serverTarget('a.jpg')],
                openWith: ShareOpenWith(
                  openOnWeb: (target) async => true,
                  openOnAndroid: (target) async => false,
                ),
              ),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Open with…'));
      await tester.pumpAndSettle();

      // The sheet closed with the tap, so the SnackBar is not hidden behind it.
      expect(find.text('Open with…'), findsNothing);
      expect(find.text('No app on this device can open this file type'),
          findsOneWidget);
      expect(find.text('No app on this device can open this file type')
          .hitTestable(), findsOneWidget);
    });

    testWidgets('any other failure says the file could not be opened',
        (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () => showShareSheet(
                context,
                [serverTarget('a.jpg')],
                openWith: ShareOpenWith(
                  openOnWeb: (target) async => true,
                  openOnAndroid: (target) async => throw StateError('boom'),
                ),
              ),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Open with…'));
      await tester.pumpAndSettle();

      expect(find.text('The file could not be opened').hitTestable(),
          findsOneWidget);
    });

    group('unknown size', () {
      late _StatFileService fileService;

      setUp(() {
        fileService = _StatFileService();
        Get.delete<FileService>(force: true);
        Get.put<FileService>(fileService);
      });

      test('is resolved with a stat before the relay is called', () async {
        fileService.statResult = File(name: 'a.pdf', size: 777);

        await ShareOpenWith.fromServices().openOnAndroid(const ShareTarget(
            name: 'a.pdf', serverPath: 'space-a/a.pdf', mimeType: 'application/pdf'));

        expect(fileService.statCalls, ['space-a/a.pdf']);
        expect(nativeCalls.single.arguments['size'], 777);
      });

      test('still unknown throws instead of opening an empty file', () async {
        await expectLater(
            ShareOpenWith.fromServices().openOnAndroid(const ShareTarget(
                name: 'a.pdf', serverPath: 'space-a/a.pdf')),
            throwsStateError);
        expect(nativeCalls, isEmpty);
      });
    });
  });

  group('no actions, no sheet', () {
    setUp(() {
      Get.testMode = true;
      Get.reset();
      Get.put<ShareController>(FakeShareController()..shareMode.value = true);
    });

    tearDown(Get.reset);

    test('a folder in share mode cannot be shared', () {
      expect(canShare([serverTarget('Docs', isDir: true)]), isFalse);
      expect(canShare([serverTarget('a.jpg')]), isTrue);
    });

    testWidgets('showShareSheet opens nothing for it', (tester) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () =>
                  showShareSheet(context, [serverTarget('Docs', isDir: true)]),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();

      expect(find.byType(ListTile), findsNothing);
    });
  });

  group('Send progress dialog', () {
    setUp(() {
      Get.testMode = true;
      Get.reset();
      Get.put<ShareController>(FakeShareController());
    });

    tearDown(Get.reset);

    Future<void> startSend(WidgetTester tester, SendFiles sendFiles) async {
      final target = ShareTarget(
          name: 'a.jpg',
          serverPath: 'space/a.jpg',
          mimeType: 'image/jpeg',
          size: 3 * 1024 * 1024);
      debugDefaultTargetPlatformOverride = TargetPlatform.android;
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => ElevatedButton(
              onPressed: () =>
                  showShareSheet(context, [target], sendFiles: sendFiles),
              child: const Text('open sheet'),
            ),
          ),
        ),
      ));
      await tester.tap(find.text('open sheet'));
      await tester.pumpAndSettle();
      debugDefaultTargetPlatformOverride = null;
      await tester.tap(find.text('Send file'));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
    }

    testWidgets('Back cancels the send and keeps the page underneath',
        (tester) async {
      final sendFiles = _BlockedSendFiles();
      await startSend(tester, sendFiles);
      expect(find.text('Preparing 1 file (3.0 MB)…'), findsOneWidget);

      sendFiles.onProgress!(1024 * 1024, 3 * 1024 * 1024);
      await tester.pump();
      expect(find.text('1.0 MB'), findsOneWidget);

      await tester.binding.handlePopRoute();
      await tester.pump();

      // Back acted as Cancel: the token is cancelled, the dialog stays until
      // the send ends.
      expect(sendFiles.cancelToken!.isCancelled, isTrue);
      expect(find.text('Preparing 1 file (3.0 MB)…'), findsOneWidget);

      sendFiles.result.completeError(DioException(
          requestOptions: RequestOptions(path: '/'),
          type: DioExceptionType.cancel));
      await tester.pumpAndSettle();

      expect(find.text('Preparing 1 file (3.0 MB)…'), findsNothing);
      expect(find.text('open sheet'), findsOneWidget);
      expect(find.text('Send cancelled').hitTestable(), findsOneWidget);

      // A late progress tick after the dialog is gone is harmless.
      sendFiles.onProgress!(2 * 1024 * 1024, 3 * 1024 * 1024);
      await tester.pump();
      expect(tester.takeException(), isNull);
    });

    testWidgets('not enough space is reported in MB', (tester) async {
      await startSend(tester, _FullDiskSendFiles());
      await tester.pumpAndSettle();

      expect(find.text('Not enough free space: 5.0 MB needed, 1.0 MB free')
          .hitTestable(), findsOneWidget);
      expect(find.text('open sheet'), findsOneWidget);
    });
  });
}
