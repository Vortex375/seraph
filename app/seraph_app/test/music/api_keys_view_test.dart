import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response, Value;
import 'package:seraph_app/src/music/api_keys_view.dart';
import 'package:seraph_app/src/music/music_service.dart';

import '../gallery/gallery_test_support.dart';

/// The Subsonic API keys screen (T076, US2, FR-024): a created key's
/// plaintext is shown *exactly once* in the create dialog - never re-rendered
/// after the dialog closes and never part of the list - and revoking a key
/// only happens behind the confirmation dialog, with cancellation issuing no
/// DELETE. These tests keep that contract from being lost: the stubbed
/// backend serves `/api/subsonic/api-keys` and, like the real gateway,
/// includes the plaintext `key` only in the create response, so a regression
/// that starts storing or re-fetching the secret fails here.
///
/// The backend is faked the same way `music_folders_view_test.dart` fakes
/// it: a real [MusicService] over a stubbed [Dio], registered via `Get.put`,
/// exercising the view's real `Get.find` fallback - no monkeypatching.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  /// The plaintext the stub hands back once, on the create response.
  const String plaintext = 'seraph_plain_9f8e7d6c5b4a';

  /// Every request the stubbed backend received, as
  /// (method, path, body), so a test can assert the exact HTTP calls the
  /// screen made (e.g. no DELETE when a revoke is cancelled).
  late List<({String method, String path, Object? data})> requests;

  /// The keys the stub currently serves. The stub mutates this in response
  /// to POST/DELETE, so a re-read shows the effect of the action. Entries
  /// never carry a `key` field - mirroring the contract that the list
  /// endpoint never returns plaintext.
  late List<Map<String, dynamic>> keys;

  /// Every platform-channel call the view made, so a test can assert what
  /// 'Copy key' actually copied without letting the real clipboard run.
  late List<MethodCall> platformCalls;

  void setUpService() {
    Get.testMode = true;
    Get.reset();
    requests = [];
    platformCalls = [];
    keys = [
      {
        'id': 'key-1',
        'name': 'Phone',
        'prefix': 'seraph_ab12',
        'createdAt': 1748908800000, // 3 Jun 2025
      },
    ];

    // Mock the platform channel so `Clipboard.setData` (the Copy key
    // button) records instead of hitting the real clipboard.
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
      platformCalls.add(call);
      return null;
    });

    final dio = Dio();
    dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
      requests.add((
        method: options.method,
        path: options.path,
        data: options.data,
      ));
      final method = options.method;
      final path = options.path;
      if (method == 'GET' && path == '/api/subsonic/api-keys') {
        // The list endpoint never carries a plaintext `key` (contract in
        // contracts/rest-api.md), so serving `keys` verbatim is faithful.
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          data: [for (final k in keys) Map<String, dynamic>.from(k)],
        ));
      } else if (method == 'POST' && path == '/api/subsonic/api-keys') {
        final name = (options.data as Map)['name'] as String;
        final stored = {
          'id': 'key-2',
          'name': name,
          'prefix': 'seraph_cd34',
          'createdAt': 1748995200000, // 4 Jun 2025
        };
        keys.add(stored);
        // The plaintext appears only here - on the create response.
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          statusCode: 201,
          data: {...stored, 'key': plaintext},
        ));
      } else if (method == 'DELETE') {
        keys.removeWhere((k) => path == '/api/subsonic/api-keys/${k['id']}');
        handler.resolve(Response<dynamic>(
          requestOptions: options,
          statusCode: 204,
        ));
      } else {
        handler.reject(DioException(
          requestOptions: options,
          response: Response<dynamic>(requestOptions: options, statusCode: 404),
        ));
      }
    }));

    Get.put(MusicService(
      FakeSettingsController(), // serverUrl 'https://seraph.test'
      FakeLoginController(),
      dio: dio,
    ));
  }

  tearDown(() {
    Get.reset();
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null);
  });

  Widget wrap() => const MaterialApp(home: ApiKeysView());

  /// Pumps far enough for dialog open/close animations and the stubbed HTTP
  /// round trips they trigger, but never settles: the create flow chains a
  /// dialog pop, a POST, a list re-read and another dialog open, and
  /// `pumpAndSettle` across those pending futures is what this avoids (the
  /// pumpBriefly pattern from `music_folders_view_test.dart`).
  Future<void> pumpBriefly(WidgetTester tester) async {
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
  }

  /// Runs the create flow up to (but not including) the created-key dialog:
  /// New key -> enter the name -> Create. Returns after the dialog is up.
  Future<void> createKey(WidgetTester tester, String name) async {
    await tester.tap(find.byType(FloatingActionButton));
    await pumpBriefly(tester);
    await tester.enterText(find.byType(TextField), name);
    await tester.tap(find.widgetWithText(FilledButton, 'Create'));
    await pumpBriefly(tester);
  }

  /// The Revoke icon on the row titled [name], scoped so another row's
  /// identically-tooltipped button can never satisfy the tap.
  Finder revokeOn(String name) => find.descendant(
        of: find.ancestor(of: find.text(name), matching: find.byType(ListTile)),
        matching: find.byTooltip('Revoke'),
      );

  group('create shows the key once', () {
    testWidgets(
        'the created key\'s plaintext is shown once in the dialog, '
        'with the shown-only-once note and the server URL', (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      // The pre-existing key is listed; its plaintext never exists.
      expect(find.text('Phone'), findsOneWidget);
      expect(find.textContaining('seraph_ab12...'), findsOneWidget);
      expect(find.text(plaintext), findsNothing);

      await createKey(tester, 'Laptop');

      expect(find.text('API key created'), findsOneWidget);
      // The plaintext itself, as a SelectableText in the dialog.
      expect(
        find.text(plaintext),
        findsOneWidget,
        reason: 'the create response\'s plaintext must be shown in the '
            'dialog - this is its only appearance',
      );
      expect(
        find.textContaining('shown only this once'),
        findsOneWidget,
        reason: 'the dialog must tell the user the key cannot be '
            'retrieved later',
      );
      // The URL to hand to third-party clients derives from the configured
      // server URL (FakeSettingsController default: https://seraph.test).
      expect(find.text('Server URL for your Subsonic client:'), findsOneWidget);
      expect(
          find.textContaining('https://seraph.test/subsonic'), findsOneWidget);
      expect(find.text('Copy key'), findsOneWidget);

      // The exact HTTP calls: one POST with the entered name, and the view
      // re-listed after creation.
      final posts = requests.where((r) => r.method == 'POST').toList();
      expect(posts, hasLength(1));
      expect(posts.single.path, '/api/subsonic/api-keys');
      expect(posts.single.data, {'name': 'Laptop'});
      expect(
        requests.where((r) => r.method == 'GET'),
        hasLength(2),
        reason: 'the view must re-read the list after creating a key',
      );
    });

    testWidgets(
        'after the dialog closes the plaintext is gone for good - the '
        'row is in the list but the key itself appears nowhere',
        (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await createKey(tester, 'Laptop');
      expect(find.text(plaintext), findsOneWidget);

      // Close the dialog (Done), then keep pumping: the plaintext must not
      // come back, and the list payload the view re-reads never carried it.
      await tester.tap(find.widgetWithText(FilledButton, 'Done'));
      await pumpBriefly(tester);
      await tester.pump(const Duration(seconds: 1));

      expect(
        find.text(plaintext),
        findsNothing,
        reason: 'the plaintext is dialog-scoped: once the dialog closes it '
            'must not be re-rendered anywhere in the tree',
      );
      // The new key's row is in the list by name/prefix only.
      expect(find.text('Laptop'), findsOneWidget);
      expect(find.textContaining('seraph_cd34...'), findsOneWidget);
      expect(find.text('Phone'), findsOneWidget,
          reason: 'the list reload must keep the pre-existing key');
    });

    testWidgets('Copy key copies the plaintext via the platform clipboard',
        (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await createKey(tester, 'Laptop');
      expect(find.text('Copy key'), findsOneWidget);

      await tester.tap(find.text('Copy key'));
      await pumpBriefly(tester);

      final setData =
          platformCalls.where((c) => c.method == 'Clipboard.setData');
      expect(setData, isNotEmpty,
          reason: 'Copy key must write to the platform clipboard');
      expect(
        (setData.single.arguments as Map)['text'],
        plaintext,
        reason: 'the clipboard must receive exactly the shown plaintext',
      );
      // Copying closes the dialog; the plaintext is gone with it.
      expect(find.text('API key created'), findsNothing);
      expect(find.text(plaintext), findsNothing);
    });
  });

  group('revoke removes the row', () {
    testWidgets(
        'confirming the dialog DELETEs the key and the row disappears '
        'after the reload', (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(revokeOn('Phone'));
      await pumpBriefly(tester);

      expect(find.text('Revoke API key?'), findsOneWidget);
      expect(find.textContaining('"Phone"'), findsOneWidget);
      // Nothing confirmed yet - no DELETE has been issued.
      expect(requests.where((r) => r.method == 'DELETE'), isEmpty);

      await tester.tap(find.widgetWithText(FilledButton, 'Revoke'));
      await pumpBriefly(tester);

      final deletes = requests.where((r) => r.method == 'DELETE').toList();
      expect(deletes, hasLength(1));
      expect(deletes.single.path, '/api/subsonic/api-keys/key-1');
      expect(find.text('Phone'), findsNothing,
          reason: 'the revoked key is gone from the re-read list');
      expect(find.textContaining('seraph_ab12...'), findsNothing);
    });

    testWidgets(
        'cancelling the confirmation records no DELETE and keeps '
        'the row', (tester) async {
      setUpService();
      await tester.pumpWidget(wrap());
      await pumpBriefly(tester);

      await tester.tap(revokeOn('Phone'));
      await pumpBriefly(tester);
      expect(find.text('Revoke API key?'), findsOneWidget);

      await tester.tap(find.text('Cancel'));
      await pumpBriefly(tester);

      expect(requests.where((r) => r.method == 'DELETE'), isEmpty,
          reason: 'a cancelled confirmation must never reach the API');
      expect(find.text('Phone'), findsOneWidget);
      expect(find.textContaining('seraph_ab12...'), findsOneWidget);
    });
  });
}
