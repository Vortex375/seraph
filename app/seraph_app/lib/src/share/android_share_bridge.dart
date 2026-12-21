import 'dart:io' show Platform;

import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/services.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';

/// One file the Send action hands to Android's share chooser
/// (contracts/android-platform-channel.md `send`).
///
/// Exactly one locator: [path] is a cache file under `<cacheDir>/send/`
/// (downloaded there by the share layer, research.md R3) shared through the
/// FileProvider; [relativePath] is a device copy shared as its MediaStore
/// URI, with no copy made. [displayName] and [mimeType] carry FR-009's
/// "original names and types".
class ShareSendFile {
  const ShareSendFile({
    this.path,
    this.relativePath,
    required this.displayName,
    required this.mimeType,
  });

  final String? path;
  final String? relativePath;
  final String displayName;
  final String mimeType;

  Map<String, Object?> toMap() => {
    if (path != null) 'path': path,
    if (relativePath != null) 'relativePath': relativePath,
    'displayName': displayName,
    'mimeType': mimeType,
  };
}

/// Dart client for the `seraph/share` MethodChannel (contract:
/// specs/006-consistent-sharing/contracts/android-platform-channel.md;
/// native side in `android/app/src/main/kotlin/net/umbasa/seraph/app/
/// MainActivity.kt` and `RelayProvider.kt`).
///
/// Not a plugin and not registered anywhere global: calls are made only when
/// [isSupported], and constructing the bridge registers its native→Dart
/// `authHeaders` handler - the relay's credential callback. The relay never
/// sees the token itself: Dart answers each request from the app's single
/// source of truth, [LoginController]'s refresh logic, so credentials only
/// ever live inside this process (FR-005, FR-007b).
class AndroidShareBridge {
  AndroidShareBridge({
    required Future<void> Function({bool force}) refreshTokenIfNeeded,
    required Future<Map<String, String>> Function() getRequestHeaders,
    MethodChannel? channel,
  })  : _channel = channel ?? const MethodChannel(kChannel),
        _refreshTokenIfNeeded = refreshTokenIfNeeded,
        _getRequestHeaders = getRequestHeaders {
    _channel.setMethodCallHandler(_onNativeCall);
  }

  /// Wires the bridge to the registered [FileService] and
  /// [LoginController]: `authHeaders` refreshes via
  /// [LoginController.refreshTokenIfNeeded] (with the requested `force`)
  /// and answers with [FileService.getRequestHeaders] - the same headers
  /// every other file request uses.
  factory AndroidShareBridge.fromServices({MethodChannel? channel}) =>
      AndroidShareBridge(
        refreshTokenIfNeeded: ({bool force = false}) =>
            Get.find<LoginController>().refreshTokenIfNeeded(force: force),
        getRequestHeaders: () => Get.find<FileService>().getRequestHeaders(),
        channel: channel,
      );

  /// Contract name of the channel.
  static const String kChannel = 'seraph/share';

  /// The contract's guard: calls are made only when
  /// `!kIsWeb && Platform.isAndroid`.
  static bool get isSupported => !kIsWeb && Platform.isAndroid;

  final MethodChannel _channel;
  final Future<void> Function({bool force}) _refreshTokenIfNeeded;
  final Future<Map<String, String>> Function() _getRequestHeaders;

  /// Registers a relay entry for [url] and opens it with another app
  /// through the system chooser. Returns `false` when no installed app
  /// handles [mimeType] (contract); a `PlatformException` with code
  /// `NOT_FOUND` or `NO_ACTIVITY` reports the contract's other failures.
  Future<bool> openWith(String url, String name, String mimeType, int size) async =>
      await _channel.invokeMethod<bool>('openWith', {
            'url': url,
            'name': name,
            'mimeType': mimeType,
            'size': size,
          }) ??
      false;

  /// Opens a device copy (Gallery Mode mirror) by its MediaStore identity -
  /// [relativePath] + [displayName] - through the system chooser. `false`
  /// when no app handles the type; `PlatformException` `NOT_FOUND` when the
  /// copy is gone.
  Future<bool> openDeviceCopy(
    String relativePath,
    String displayName,
    String mimeType,
  ) async =>
      await _channel.invokeMethod<bool>('openDeviceCopy', {
            'relativePath': relativePath,
            'displayName': displayName,
            'mimeType': mimeType,
          }) ??
      false;

  /// Hands [files] to the system share chooser: `ACTION_SEND` for one,
  /// `ACTION_SEND_MULTIPLE` for many, each granted read-only (FR-009).
  Future<void> send(List<ShareSendFile> files) => _channel.invokeMethod<void>(
        'send',
        {
          'files': files.map((file) => file.toMap()).toList(),
        },
      );

  /// `ACTION_SEND` `text/plain` through a chooser - Send link (US3).
  Future<void> sendText(String text) =>
      _channel.invokeMethod<void>('sendText', {'text': text});

  /// Native→Dart side of the channel: the relay's credential callback.
  /// Answers `authHeaders` with the app's current request headers, after
  /// [LoginController.refreshTokenIfNeeded] with the requested `force`
  /// (contract: `force: true` refreshes the token first).
  Future<Object?> _onNativeCall(MethodCall call) async {
    switch (call.method) {
      case 'authHeaders':
        final args = call.arguments as Map<Object?, Object?>?;
        final force = args?['force'] as bool? ?? false;
        await _refreshTokenIfNeeded(force: force);
        return _getRequestHeaders();
      default:
        throw MissingPluginException('No implementation for ${call.method}');
    }
  }
}