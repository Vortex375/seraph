import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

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

    test('Share link is disabled with its reason when a target lacks '
        'serverPath (FR-003, FR-021)', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg'), deviceTarget('b.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      expect(shareLink.enabled, isFalse);
      expect(shareLink.disabledReason, '1 item is not in Seraph yet');
      // The rest is still offered: the enabled actions remain.
      expect(kinds(actions), contains(ShareSheetActionKind.send));
    });

    test('the disabled reason counts every excluded item', () {
      final actions = shareSheetActions(
        targets: [serverTarget('a.jpg'), deviceTarget('b.jpg'), deviceTarget('c.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      final shareLink =
          actions.firstWhere((a) => a.kind == ShareSheetActionKind.shareLink);
      expect(shareLink.enabled, isFalse);
      expect(shareLink.disabledReason, '2 items are not in Seraph yet');
    });

    test('Share link is not offered when every target is Device only '
        '(FR-021)', () {
      final actions = shareSheetActions(
        targets: [deviceTarget('a.jpg'), deviceTarget('b.jpg')],
        isWeb: false,
        android: true,
        shareMode: false,
      );
      expect(kinds(actions), isNot(contains(ShareSheetActionKind.shareLink)));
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
      debugDefaultTargetPlatformOverride = platform;
      try {
        await tester.pumpWidget(MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => ElevatedButton(
                onPressed: () =>
                    showShareSheet(context, targets, shareMode: shareMode),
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

    testWidgets('a disabled Share link shows its reason as the subtitle '
        'and cannot be tapped', (tester) async {
      await pumpSheet(tester, [serverTarget('a.jpg'), deviceTarget('b.jpg')]);

      expect(find.text('Create share link'), findsOneWidget);
      expect(find.text('1 item is not in Seraph yet'), findsOneWidget);
      final disabled = find.byWidgetPredicate(
          (w) => w is ListTile && !w.enabled && w.title is Text && (w.title as Text).data == 'Create share link');
      expect(disabled, findsOneWidget);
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
}
