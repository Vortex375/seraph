import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/share/android_share_bridge.dart';

/// Covers the Dart client of the `seraph/share` channel against
/// specs/006-consistent-sharing/contracts/android-platform-channel.md: the
/// Dart→native method names and argument shapes, and the native→Dart
/// `authHeaders` credential callback (which must refresh through
/// LoginController's logic and answer with FileService's headers - here as
/// injected functions, the same wiring `fromServices` uses).
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  const channel = MethodChannel(AndroidShareBridge.kChannel);
  final binding = TestDefaultBinaryMessengerBinding.instance;

  late List<MethodCall> nativeCalls;
  late List<bool> refreshCalls;
  var headers = <String, String>{'Authorization': 'Bearer test-token'};

  AndroidShareBridge makeBridge() => AndroidShareBridge(
        refreshTokenIfNeeded: ({bool force = false}) async {
          refreshCalls.add(force);
        },
        getRequestHeaders: () async => headers,
      );

  setUp(() {
    nativeCalls = <MethodCall>[];
    refreshCalls = <bool>[];
    headers = {'Authorization': 'Bearer test-token'};
  });

  tearDown(() {
    binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, null);
  });

  /// Routes Dart→native calls to [handler] and records them.
  void mockNative(Future<Object?> Function(MethodCall) handler) {
    binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (call) async {
      nativeCalls.add(call);
      return handler(call);
    });
  }

  group('Dart → native', () {
    test('openWith sends the contract arguments and reports the result', () async {
      mockNative((call) async => call.method == 'openWith' &&
          (call.arguments as Map)['url'] == 'https://example.org/dav/p/a.pdf'
              ? true
              : false);
      final handled = await makeBridge().openWith(
        'https://example.org/dav/p/a.pdf',
        'a.pdf',
        'application/pdf',
        123,
      );
      expect(handled, isTrue);
      expect(nativeCalls.single.method, 'openWith');
      expect(nativeCalls.single.arguments, {
        'url': 'https://example.org/dav/p/a.pdf',
        'name': 'a.pdf',
        'mimeType': 'application/pdf',
        'size': 123,
      });
    });

    test('openWith returns false when no app handles the type', () async {
      mockNative((_) async => false);
      expect(
        await makeBridge().openWith(
          'https://example.org/dav/p/a.bin',
          'a.bin',
          'application/octet-stream',
          1,
        ),
        isFalse,
      );
    });

    test('openDeviceCopy sends the contract arguments', () async {
      mockNative((_) async => true);
      final handled = await makeBridge().openDeviceCopy(
        'Pictures/seraph/',
        'photo.jpg',
        'image/jpeg',
      );
      expect(handled, isTrue);
      expect(nativeCalls.single.method, 'openDeviceCopy');
      expect(nativeCalls.single.arguments, {
        'relativePath': 'Pictures/seraph/',
        'displayName': 'photo.jpg',
        'mimeType': 'image/jpeg',
      });
    });

    test('send maps cache paths and device copies to the contract shape', () async {
      mockNative((_) async => null);
      await makeBridge().send([
        const ShareSendFile(
          path: '/data/cache/send/s1/photo.jpg',
          displayName: 'photo.jpg',
          mimeType: 'image/jpeg',
        ),
        const ShareSendFile(
          relativePath: 'Pictures/seraph/',
          displayName: 'clip.mp4',
          mimeType: 'video/mp4',
        ),
      ]);
      expect(nativeCalls.single.method, 'send');
      expect(nativeCalls.single.arguments, {
        'files': [
          {
            'path': '/data/cache/send/s1/photo.jpg',
            'displayName': 'photo.jpg',
            'mimeType': 'image/jpeg',
          },
          {
            'relativePath': 'Pictures/seraph/',
            'displayName': 'clip.mp4',
            'mimeType': 'video/mp4',
          },
        ],
      });
    });

    test('sendText sends text/plain through the channel', () async {
      mockNative((_) async => null);
      await makeBridge().sendText('https://example.org/share/abc');
      expect(nativeCalls.single.method, 'sendText');
      expect(nativeCalls.single.arguments, {
        'text': 'https://example.org/share/abc',
      });
    });

    test('contract errors from native propagate as PlatformException', () async {
      mockNative((_) async =>
          throw PlatformException(code: 'NOT_FOUND', message: 'gone'));
      expect(
        () => makeBridge().openDeviceCopy('Pictures/', 'a.jpg', 'image/jpeg'),
        throwsA(isA<PlatformException>().having((e) => e.code, 'code', 'NOT_FOUND')),
      );
    });
  });

  group('native → Dart', () {
    /// Drives one native→Dart call and decodes the bridge's reply.
    Future<Object?> callNative(MethodCall call) async {
      final completer = Completer<Object?>();
      await binding.defaultBinaryMessenger.handlePlatformMessage(
        channel.name,
        channel.codec.encodeMethodCall(call),
        (data) {
          completer.complete(data == null
              ? null
              : channel.codec.decodeEnvelope(data));
        },
      );
      return completer.future;
    }

    test('authHeaders(force: true) refreshes first and answers with the headers',
        () async {
      final bridge = makeBridge();
      final reply = await callNative(
        MethodCall('authHeaders', {'force': true}),
      );
      expect(refreshCalls, [true]);
      expect(reply, {'Authorization': 'Bearer test-token'});
      // The bridge lives on: a second call still works.
      headers = {'Authorization': 'Bearer fresh'};
      final second = await callNative(
        const MethodCall('authHeaders', {'force': false}),
      );
      expect(refreshCalls, [true, false]);
      expect(second, {'Authorization': 'Bearer fresh'});
      expect(bridge, isNotNull);
    });

    test('authHeaders without arguments defaults force to false', () async {
      makeBridge();
      final reply = await callNative(const MethodCall('authHeaders', null));
      expect(refreshCalls, [false]);
      expect(reply, {'Authorization': 'Bearer test-token'});
    });

    test('an unknown native method gets no answer (MissingPluginException)',
        () async {
      makeBridge();
      final reply = await callNative(const MethodCall('somethingElse', null));
      expect(reply, isNull);
    });
  });
}