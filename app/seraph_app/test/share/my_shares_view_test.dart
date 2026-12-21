import 'dart:async';

import 'package:dio/dio.dart' as dio;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/share/my_shares_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';

import '../gallery/gallery_test_support.dart' show FakeSettingsController;
import '../music/fake_share_controller.dart';

/// A [ShareService] whose every My Shares seam is the test's: [list] answers
/// [shares], [revoke] records and removes, [create] records (FR-028 asserts
/// nothing is ever created from the screen) and [isReachable] answers from
/// the [unreachable] set.
class _FakeShareService extends ShareService {
  _FakeShareService() : super(FakeSettingsController('https://seraph.test'));

  List<ShareData> shares = const [];
  final revokes = <String>[];
  final creates = <Map<String, dynamic>>[];
  final reachabilityCalls = <String>[];
  Set<String> unreachable = const {};
  Object? listError;
  Object? revokeError;

  @override
  Future<List<ShareData>> list() async {
    if (listError != null) {
      throw listError!;
    }
    return shares;
  }

  @override
  Future<void> revoke(String shareId) async {
    revokes.add(shareId);
    if (revokeError != null) {
      throw revokeError!;
    }
    shares = shares.where((s) => s.shareId != shareId).toList();
  }

  @override
  Future<void> create(Map<String, dynamic> body) async => creates.add(body);

  @override
  Future<bool> isReachable(ShareData share) async {
    reachabilityCalls.add(share.shareId);
    return !unreachable.contains(share.shareId);
  }
}

/// Records the shares the screen asked the controller to forget.
class _RecordingShareController extends FakeShareController {
  @override
  void forgetShare(String shareId) => forgottenShares.add(shareId);
}

ShareData kVacation() => ShareData(
      shareId: 's1',
      title: 'Vacation photos',
      readOnly: false,
      createdAt: DateTime.utc(2026, 12, 20, 10),
      items: const [
        ShareItemData(
            providerId: 'space',
            path: '/photos/a.jpg',
            isDir: false,
            recursive: false),
      ],
    );

ShareData kDocs() => ShareData(
      shareId: 's2',
      title: 'Docs',
      readOnly: true,
      createdAt: DateTime.utc(2026, 12, 19, 10),
      items: const [
        ShareItemData(
            providerId: 'space',
            path: '/Docs/report.pdf',
            isDir: false,
            recursive: false),
        ShareItemData(
            providerId: 'space',
            path: '/Docs/notes.txt',
            isDir: false,
            recursive: false),
      ],
    );

late _FakeShareService _shareService;
late List<MethodCall> platformCalls;
late List<String> openedShares;
late List<String> editedShares;
late List<String> forgottenShares;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  final binding = TestDefaultBinaryMessengerBinding.instance;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    _shareService = _FakeShareService();
    platformCalls = [];
    openedShares = [];
    editedShares = [];
    forgottenShares = [];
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

  Future<void> pumpView(
    WidgetTester tester, {
    Future<bool> Function(ShareData share)? checkReachable,
    Future<void> Function(String shareId)? editShare,
  }) async {
    Get.put<ShareController>(_RecordingShareController());
    await tester.pumpWidget(GetMaterialApp(
      home: MySharesView(
        shareService: _shareService,
        checkReachable: checkReachable,
        openShare: (shareId) async => openedShares.add(shareId),
        editShare: editShare ?? (shareId) async => editedShares.add(shareId),
      ),
    ));
    await tester.pumpAndSettle();
  }

  group('list (T045, FR-026, US7-AS1)', () {
    testWidgets('newest first, with title, target label, date and "Editable"',
        (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      await pumpView(tester);

      // Titles.
      expect(find.text('Vacation photos'), findsOneWidget);
      expect(find.text('Docs'), findsOneWidget);

      // Target labels (data-model.md): item name for one item, "N items".
      expect(find.text('a.jpg'), findsOneWidget);
      expect(find.text('2 items'), findsOneWidget);

      // Creation date (yMMMd shape: "Dec 20, 2026").
      expect(find.text('Dec 20, 2026'), findsOneWidget);
      expect(find.text('Dec 19, 2026'), findsOneWidget);

      // "Editable" only for the share that allows editing.
      expect(find.text('Editable'), findsOneWidget);

      // Newest first: Vacation (Dec 20) above Docs (Dec 19).
      final titles = tester
          .widgetList<ListTile>(find.byType(ListTile))
          .map((tile) =>
              (tile.title as Text).data!)
          .toList();
      expect(titles, ['Vacation photos', 'Docs']);

      // The lazy reachability check ran per visible row (R9).
      expect(_shareService.reachabilityCalls, containsAll(['s1', 's2']));

      // FR-028: the screen never creates a share.
      expect(_shareService.creates, isEmpty);
    });
  });

  group('filter (T045, FR-031)', () {
    testWidgets('the filter matches title or target label, case-insensitive',
        (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      await pumpView(tester);

      // By title.
      await tester.enterText(find.byType(TextField).first, 'vacation');
      await tester.pumpAndSettle();
      expect(find.text('Vacation photos'), findsOneWidget);
      expect(find.text('Docs'), findsNothing);

      // By target label.
      await tester.enterText(find.byType(TextField).first, '2 ITEMS');
      await tester.pumpAndSettle();
      expect(find.text('Docs'), findsOneWidget);
      expect(find.text('Vacation photos'), findsNothing);

      // Clearing shows everything again.
      await tester.enterText(find.byType(TextField).first, '');
      await tester.pumpAndSettle();
      expect(find.text('Vacation photos'), findsOneWidget);
      expect(find.text('Docs'), findsOneWidget);
    });
  });

  group('revoke (T045, FR-027, US7-AS5)', () {
    testWidgets('Revoke confirms, removes the row and calls revoke',
        (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      await pumpView(tester);

      // Open the first row's overflow menu.
      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();

      await tester.tap(find.text('Revoke'));
      await tester.pumpAndSettle();

      // The confirmation asks first; nothing was revoked yet.
      expect(_shareService.revokes, isEmpty);
      expect(find.textContaining('The link stops working; your files stay'),
          findsOneWidget);

      // Confirm.
      await tester.tap(find.text('Revoke').last);
      await tester.pumpAndSettle();

      expect(_shareService.revokes, ['s1']);
      // The file browser's share state forgets it too.
      expect(forgottenShares, ['s1']);
      // The row is gone; the other share stays.
      expect(find.text('Vacation photos'), findsNothing);
      expect(find.text('Docs'), findsOneWidget);
    });
  });

  group('empty state (T045, US7-AS2)', () {
    testWidgets('no shares shows the contract\'s empty-state text',
        (tester) async {
      _shareService.shares = const [];
      await pumpView(tester);

      expect(
        find.text(
            'No shares yet. Use the Share button on a file, photo or track to create one.'),
        findsOneWidget,
      );
    });
  });

  group('reachability (T045, FR-030, US7-AS6)', () {
    testWidgets('an unreachable row shows the chip', (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      _shareService.unreachable = {'s2'};
      await pumpView(tester);

      expect(find.text('Unreachable'), findsOneWidget);
      // The reachable row has no chip.
      expect(find.byType(Chip), findsOneWidget);
    });

    testWidgets('a transient failure shows no chip; a 404 or 403 does',
        (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      dio.DioException status(int code) => dio.DioException(
            requestOptions: dio.RequestOptions(),
            response: dio.Response(
                requestOptions: dio.RequestOptions(), statusCode: code),
          );
      await pumpView(tester,
          checkReachable: (share) async => throw switch (share.shareId) {
                's1' => status(503),
                _ => status(404),
              });
      // s2 is gone, s1 only had a server hiccup.
      expect(find.text('Unreachable'), findsOneWidget);
      expect(find.byType(Chip), findsOneWidget);
    });

    testWidgets('Refresh rechecks and drops a stale in-flight result',
        (tester) async {
      _shareService.shares = [kVacation()];
      final first = Completer<bool>();
      var calls = 0;
      await pumpView(tester, checkReachable: (share) {
        calls++;
        return calls == 1 ? first.future : Future.value(false);
      });
      expect(calls, 1);

      // Pull to refresh: the row is checked again despite the pending check.
      await tester.fling(find.byType(ListView), const Offset(0, 400), 1000);
      await tester.pumpAndSettle();
      expect(calls, 2);
      expect(find.text('Unreachable'), findsOneWidget);

      // The check from before the reload answers late: it changes nothing.
      first.complete(true);
      await tester.pumpAndSettle();
      expect(find.text('Unreachable'), findsOneWidget);
    });
  });

  group('row actions (FR-027, US7-AS3, US7-AS4)', () {
    testWidgets('the overflow offers Copy link, Open, Edit and Revoke',
        (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester);

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();

      expect(find.text('Copy link'), findsOneWidget);
      expect(find.text('Open'), findsOneWidget);
      expect(find.text('Edit'), findsOneWidget);
      expect(find.text('Revoke'), findsOneWidget);
    });

    testWidgets('Copy link puts linkFor(shareId) on the clipboard',
        (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester);

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Copy link'));
      await tester.pumpAndSettle();

      final copies = platformCalls
          .where((c) => c.method == 'Clipboard.setData')
          .toList();
      expect(copies, hasLength(1));
      expect(
          (copies.single.arguments as Map)['text'],
          'https://seraph.test/app/#/share?path=s1');
      expect(find.text('Link copied'), findsOneWidget);
    });

    testWidgets('Open goes to the share view', (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester);

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Open'));
      await tester.pumpAndSettle();

      expect(openedShares, ['s1']);
    });

    testWidgets('Edit opens the share for editing', (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester);

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Edit'));
      await tester.pumpAndSettle();

      expect(editedShares, ['s1']);
    });

    testWidgets('the list reloads after the edit dialog closes',
        (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester, editShare: (shareId) async {
        _shareService.shares = [
          ShareData(
              shareId: 's1',
              title: 'Renamed',
              readOnly: false,
              createdAt: DateTime.utc(2026, 12, 20, 10),
              items: kVacation().items),
        ];
      });

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Edit'));
      await tester.pumpAndSettle();

      expect(find.text('Renamed'), findsOneWidget);
      expect(find.text('Vacation photos'), findsNothing);
    });

    testWidgets('a failed revoke keeps the row and tells the user',
        (tester) async {
      _shareService.shares = [kVacation(), kDocs()];
      _shareService.revokeError = Exception('network down');
      await pumpView(tester);

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Revoke'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Revoke').last);
      await tester.pumpAndSettle();

      // The failure is visible and the row stays.
      expect(find.textContaining('Could not revoke the share'),
          findsOneWidget);
      expect(find.text('Vacation photos'), findsOneWidget);
    });

    testWidgets('a failed Open tells the user', (tester) async {
      _shareService.shares = [kVacation()];
      Get.reset();
      Get.put<ShareController>(_RecordingShareController());
      await tester.pumpWidget(GetMaterialApp(
        home: MySharesView(
          shareService: _shareService,
          openShare: (shareId) async => throw Exception('no browser'),
          editShare: (shareId) async => editedShares.add(shareId),
        ),
      ));
      await tester.pumpAndSettle();

      await tester.tap(find.byIcon(Icons.more_vert).first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Open'));
      await tester.pumpAndSettle();

      expect(find.textContaining('Could not open the share'), findsOneWidget);
    });

    testWidgets('tapping a row opens the share result dialog',
        (tester) async {
      _shareService.shares = [kVacation()];
      await pumpView(tester);

      await tester.tap(find.text('Vacation photos'));
      await tester.pumpAndSettle();

      // The share result dialog (contracts/share-ui.md) is up.
      expect(find.text('https://seraph.test/app/#/share?path=s1'),
          findsOneWidget);
      expect(find.text('Copy'), findsOneWidget);
    });
  });
}