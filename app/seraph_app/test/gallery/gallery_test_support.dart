import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:drift/drift.dart';
import 'package:drift/native.dart';
import 'package:flutter/material.dart';
import 'package:get/get.dart' hide Value;
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/gallery_service.dart';
import 'package:seraph_app/src/gallery/local/local_source.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_upload_backend.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

/// A [LocalSource] driven entirely by the test - what ticket 15's mirror-seam
/// coverage requirement ("a fake Local Source") asks for. [items] can be
/// reassigned between scans, so a test can simulate a device photo appearing
/// or disappearing across two calls to [LocalScanService.scan]
/// (`local_scan_service.dart`).
///
/// [permissionStatus] can likewise be reassigned between reads, so a ticket
/// 16 test can drive the same fake through granted, partial and denied
/// without standing up three separate sources - see [setPermissionStatus].
class FakeLocalSource implements LocalSource {
  FakeLocalSource([
    List<LocalMediaItem> items = const [],
    LocalPermissionStatus permissionStatus = LocalPermissionStatus.granted,
  ])  : _items = items,
        _permissionStatus = permissionStatus;

  List<LocalMediaItem> _items;
  LocalPermissionStatus _permissionStatus;
  int scanCount = 0;
  int requestCount = 0;
  int openSettingsCount = 0;

  /// What the next [requestPermission] resolves to. Defaults to whatever
  /// [setPermissionStatus] last set, mirroring the real
  /// `AndroidLocalSource`: asking again reports the grant the platform now
  /// holds. A test can override this independently (e.g. "still partial
  /// after the user adds one more photo") by setting it after
  /// [setPermissionStatus].
  LocalPermissionStatus? nextRequestResult;

  /// Replaces what the next [fullScan] returns.
  void setItems(List<LocalMediaItem> items) => _items = items;

  /// Replaces what [permissionStatus] and, unless overridden by
  /// [nextRequestResult], [requestPermission] report.
  void setPermissionStatus(LocalPermissionStatus status) =>
      _permissionStatus = status;

  @override
  Future<List<LocalMediaItem>> fullScan() async {
    scanCount++;
    return _items;
  }

  @override
  Future<LocalPermissionStatus> permissionStatus() async => _permissionStatus;

  @override
  Future<LocalPermissionStatus> requestPermission() async {
    requestCount++;
    _permissionStatus = nextRequestResult ?? _permissionStatus;
    return _permissionStatus;
  }

  @override
  Future<void> openAppSettings() async {
    openSettingsCount++;
  }

  // --- Ticket 17: incremental scan and the content-observer trigger ---

  /// What [currentGeneration] reports and, by default, what
  /// [incrementalScan] advances the watermark to - a test that wants to
  /// simulate "MediaStore's counter moved on" sets this directly.
  int generation = 0;

  /// What the next [incrementalScan] returns, regardless of `since` - a test
  /// drives this the same way it drives [setItems] for [fullScan]. Defaults
  /// to empty, matching a Local Source with nothing new to report.
  List<LocalMediaItem> incrementalItems = const [];

  /// Every `sinceGeneration` an [incrementalScan] call was made with, in
  /// order - what a test asserts against to verify the fast path only ever
  /// asked for what changed after the last watermark, never replayed the
  /// whole thing.
  final List<int> incrementalScanSinceCalls = [];
  int incrementalScanCount = 0;

  final StreamController<void> _changesController =
      StreamController<void>.broadcast();

  /// Simulates one content-observer notification - ticket 17's trigger only,
  /// carrying no information about what changed. A test drives bursts by
  /// calling this more than once in quick succession.
  ///
  /// A no-op once [dispose] has closed the underlying controller - mirrors
  /// `AndroidLocalSource` never delivering a native call that arrives after
  /// its own disposal (see [LocalSource.dispose]), so a test simulating a
  /// stray notification racing disposal does not hit a spurious "Cannot add
  /// new events after calling close" instead of exercising what it means to.
  void emitChange() {
    if (!_changesController.isClosed) {
      _changesController.add(null);
    }
  }

  @override
  Stream<void> get changes => _changesController.stream;

  /// How many times [dispose] has been called - what a test asserts against
  /// to check [LocalScanService.dispose] reaches the source at all, even
  /// though this fake (unlike `AndroidLocalSource`) has no method-channel
  /// handler to release.
  int disposeCount = 0;

  @override
  void dispose() {
    disposeCount++;
    if (!_changesController.isClosed) {
      unawaited(_changesController.close());
    }
  }

  // --- Ticket 26: free up space ---

  /// Whether the next [trash] call's system dialog is confirmed. A test sets
  /// this to false to simulate the user cancelling.
  bool confirmTrash = true;

  /// Every batch [trash] was called with, in order - what a test asserts
  /// against to check a non-Verified item never reached the platform.
  final List<List<LocalMediaItem>> trashCalls = [];

  /// Confirmed trash removes the photos from what the next [fullScan] sees
  /// (MediaStore excludes trashed items); a cancelled dialog changes nothing.
  @override
  Future<bool> trash(List<LocalMediaItem> items) async {
    trashCalls.add(items);
    if (!confirmTrash) {
      return false;
    }
    final gone = {
      for (final i in items) _localKey(i.relativePath, i.displayName),
    };
    _items = [
      for (final i in _items)
        if (!gone.contains(_localKey(i.relativePath, i.displayName))) i,
    ];
    return true;
  }

  @override
  Future<int> currentGeneration() async => generation;

  @override
  Future<LocalIncrementalScanResult> incrementalScan(
      int sinceGeneration) async {
    incrementalScanCount++;
    incrementalScanSinceCalls.add(sinceGeneration);
    return LocalIncrementalScanResult(
      items: incrementalItems,
      generation: generation,
    );
  }

  // --- Ticket 28: device photo previews ---

  /// What [loadThumbnail] returns for a given (relativePath, displayName) -
  /// unset (or returning null) is exactly the real contract's "cannot
  /// currently be read" case, so a test drives both the decode-failure and
  /// deleted-mid-render cases by simply leaving an identity out of this map,
  /// or removing one between two calls.
  final Map<String, Uint8List?> thumbnailBytes = {};

  /// Same idea as [thumbnailBytes], for [loadOriginal].
  final Map<String, Uint8List?> originalBytes = {};

  /// Every (relativePath, displayName, width, height) [loadThumbnail] was
  /// called with, in order - what a test asserts against to check a request
  /// was made at tile size rather than some other size.
  final List<(String, String, int, int)> thumbnailCalls = [];

  /// Every (relativePath, displayName) [loadOriginal] was called with.
  final List<(String, String)> originalCalls = [];

  static String _localKey(String relativePath, String displayName) =>
      '$relativePath\x00$displayName';

  /// Sets what [loadThumbnail] and [loadOriginal] return for one photo -
  /// the success case. A test simulating a photo that cannot be read simply
  /// never calls this for that identity, or calls [forgetLocalBytes]
  /// afterward to simulate it vanishing mid-render.
  void setLocalBytes(String relativePath, String displayName, Uint8List bytes) {
    final key = _localKey(relativePath, displayName);
    thumbnailBytes[key] = bytes;
    originalBytes[key] = bytes;
  }

  /// Simulates a photo deleted (or otherwise made unreadable) between the
  /// scan that found it and a later render: whatever [setLocalBytes] set
  /// for this identity is withdrawn, and the next [loadThumbnail]/
  /// [loadOriginal] call for it returns null exactly as the real
  /// [AndroidLocalSource] would for a vanished file.
  void forgetLocalBytes(String relativePath, String displayName) {
    final key = _localKey(relativePath, displayName);
    thumbnailBytes.remove(key);
    originalBytes.remove(key);
  }

  @override
  Future<Uint8List?> loadThumbnail({
    required String relativePath,
    required String displayName,
    required int width,
    required int height,
  }) async {
    thumbnailCalls.add((relativePath, displayName, width, height));
    return thumbnailBytes[_localKey(relativePath, displayName)];
  }

  @override
  Future<Uint8List?> loadOriginal({
    required String relativePath,
    required String displayName,
  }) async {
    originalCalls.add((relativePath, displayName));
    return originalBytes[_localKey(relativePath, displayName)];
  }
}

/// Ticket 19's "covered at the app's mirror seam with a stubbed backend" -
/// an in-memory stand-in for [GalleryUploadBackend], driven entirely by the
/// test, so [GalleryUploadService](../../lib/src/gallery/mirror/gallery_upload_service.dart)'s
/// never-overwrite/disambiguation/mark-synced logic can be exercised without
/// a real WebDAV server or `webdav_client`'s own Dio adapter plumbing.
class FakeGalleryUploadBackend implements GalleryUploadBackend {
  final Map<String, Uint8List> _remote = {};

  /// Every (spaceProviderId, path, bytes) [put] was called with, in order -
  /// what a test asserts against to check exactly one PUT happened (ticket
  /// 19's "no client-side staging" criterion - one write, straight to the
  /// final path, never a staging name followed by a move) and that it
  /// carried exactly the bytes the fake Local Source reported (the
  /// byte-identical criterion).
  final List<(String, String, Uint8List)> putCalls = [];

  /// Every (spaceProviderId, path) [statSize] was asked about, in order -
  /// what a test asserts against to check the never-overwrite/disambiguation
  /// loop walked exactly the candidate names it should have, and no more.
  final List<(String, String)> statCalls = [];

  /// When set, the next [statSize] call throws this instead of consulting
  /// [_remote] - simulates a failure (a read-only Space, in particular)
  /// discovered on the existence check itself, before any PUT is attempted.
  GalleryUploadException? statError;

  /// When set, the next [put] call throws this instead of writing to
  /// [_remote] - simulates a connection lost mid-upload, or a failure only
  /// discovered on the write. Because the fake never writes to [_remote]
  /// before throwing, this is also what stands in for server-side atomic PUT
  /// (ADR 0002's amendment): a failed [put] leaves nothing at the target
  /// path, exactly as the ticket's "leaves no partial file" criterion
  /// requires.
  GalleryUploadException? putError;

  /// Called synchronously every [put], right after it is recorded in
  /// [putCalls] - ticket 22's mirror-seam coverage for
  /// [GallerySyncEngine.requestPause] ("pausing takes effect promptly")
  /// needs a way to call [GallerySyncEngine.requestPause] at an exact,
  /// known point in a multi-item run, deterministically, rather than racing
  /// real timing this zero-delay fake has none of - a test sets this to call
  /// [GallerySyncEngine.requestPause] once [putCalls] reaches the count it
  /// wants paused after.
  void Function()? onPut;

  /// Awaited from inside [put], right after [onPut] and before checking
  /// [putError] - what a test uses instead of [onPut] when the side effect
  /// itself needs to be asynchronous (e.g. [GalleryMirror.removeSyncPair],
  /// a DB write) and must be GUARANTEED complete before [put] returns and
  /// the caller moves on to its next item - a plain synchronous [onPut]
  /// cannot express that ordering, only trigger a fire-and-forget Future a
  /// test would otherwise have no reliable way to wait on.
  Future<void> Function()? onPutAsync;

  /// Every (spaceProviderId, path) [remove] was called with, in order - what
  /// ticket 20's mismatch-retry tests assert against to check the untrusted
  /// remote file was actually deleted before the retry PUT.
  final List<(String, String)> removeCalls = [];

  /// When set, the next [remove] call throws this instead of deleting from
  /// [_remote].
  GalleryUploadException? removeError;

  static String _key(String spaceProviderId, String path) =>
      '$spaceProviderId\x00$path';

  /// Seeds [_remote] as though [bytes] already occupied (spaceProviderId,
  /// path) before any upload runs - a test's way of setting up a collision,
  /// same-size or different-size.
  void seed(String spaceProviderId, String path, Uint8List bytes) {
    _remote[_key(spaceProviderId, path)] = bytes;
  }

  /// What currently sits at (spaceProviderId, path) in the fake, or null -
  /// read back to confirm an upload actually happened (or didn't), and that
  /// a disambiguated upload left the original path's content untouched.
  Uint8List? contentAt(String spaceProviderId, String path) =>
      _remote[_key(spaceProviderId, path)];

  @override
  Future<int?> statSize(String spaceProviderId, String path) async {
    statCalls.add((spaceProviderId, path));
    final error = statError;
    if (error != null) {
      throw error;
    }
    return _remote[_key(spaceProviderId, path)]?.length;
  }

  @override
  Future<void> put(String spaceProviderId, String path, Uint8List bytes) async {
    putCalls.add((spaceProviderId, path, bytes));
    onPut?.call();
    await onPutAsync?.call();
    final error = putError;
    if (error != null) {
      throw error;
    }
    _remote[_key(spaceProviderId, path)] = bytes;
  }

  @override
  Future<void> remove(String spaceProviderId, String path) async {
    removeCalls.add((spaceProviderId, path));
    final error = removeError;
    if (error != null) {
      throw error;
    }
    _remote.remove(_key(spaceProviderId, path));
  }
}

/// Ticket 30's mirror-seam clock fake: a settable "now" for
/// [GalleryGridController]'s sync throttle and full-scan backstop, so a test
/// can assert on both without actually waiting out a 60-second throttle or a
/// 6-hour backstop. Pass [call] itself as `GalleryGridController(now: ...)`'s
/// clock; advance time between calls with [advance] or by setting [current]
/// directly.
class FakeClock {
  FakeClock([DateTime? start]) : current = start ?? DateTime(2026);

  DateTime current;

  /// Moves the clock forward by [duration] - the usual way a test simulates
  /// "some time passed" between two sync calls without a real delay.
  void advance(Duration duration) => current = current.add(duration);

  DateTime call() => current;
}

/// A [LocalMediaItem] with sensible defaults, for tests that only care about
/// a couple of fields.
LocalMediaItem localMediaItem({
  String relativePath = 'DCIM/Camera/',
  String displayName = 'IMG_0001.jpg',
  int size = 1024,
  int dateTakenMillis = 1000000,
  int? dateModifiedMillis,
  int? mediaStoreId,
}) {
  return LocalMediaItem(
    relativePath: relativePath,
    displayName: displayName,
    size: size,
    dateTakenMillis: dateTakenMillis,
    dateModifiedMillis: dateModifiedMillis ?? dateTakenMillis,
    mediaStoreId: mediaStoreId,
  );
}

/// A 1x1 PNG - enough for a widget test to have real, decodable bytes coming
/// back from the stubbed preview endpoint.
final Uint8List onePixelPng = base64Decode(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==');

/// A 40x20 JPEG carrying EXIF Orientation 6 (rotate 90 clockwise), so that
/// displayed it is 20x40. Used to pin down whether the decoder applies the
/// orientation tag itself - which decides whether the app has to.
final Uint8List exifOrientation6Jpeg = base64Decode(
    '/9j/4AAQSkZJRgABAQAAAQABAAD/4QAiRXhpZgAATU0AKgAAAAgAAQESAAMAAAABAAYA'
    'AAAAAAD/2wBDAA0JCgsKCA0LCgsODg0PEyAVExISEyccHhcgLikxMC4pLSwzOko+MzZG'
    'NywtQFdBRkxOUlNSMj5aYVpQYEpRUk//2wBDAQ4ODhMREyYVFSZPNS01T09PT09PT09P'
    'T09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT0//wAARCAAUACgD'
    'ASIAAhEBAxEB/8QAHwAAAQUBAQEBAQEAAAAAAAAAAAECAwQFBgcICQoL/8QAtRAAAgED'
    'AwIEAwUFBAQAAAF9AQIDAAQRBRIhMUEGE1FhByJxFDKBkaEII0KxwRVS0fAkM2JyggkK'
    'FhcYGRolJicoKSo0NTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqD'
    'hIWGh4iJipKTlJWWl5iZmqKjpKWmp6ipqrKztLW2t7i5usLDxMXGx8jJytLT1NXW19jZ'
    '2uHi4+Tl5ufo6erx8vP09fb3+Pn6/8QAHwEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcI'
    'CQoL/8QAtREAAgECBAQDBAcFBAQAAQJ3AAECAxEEBSExBhJBUQdhcRMiMoEIFEKRobHB'
    'CSMzUvAVYnLRChYkNOEl8RcYGRomJygpKjU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVm'
    'Z2hpanN0dXZ3eHl6goOEhYaHiImKkpOUlZaXmJmaoqOkpaanqKmqsrO0tba3uLm6wsPE'
    'xcbHyMnK0tPU1dbX2Nna4uPk5ebn6Onq8vP09fb3+Pn6/9oADAMBAAIRAxEAPwDCooor'
    'zj7EKKKKACiiigAooooAKKKKACiiigD/2Q==');

/// An empty in-memory mirror.
GalleryMirrorDatabase openTestMirrorDatabase() =>
    GalleryMirrorDatabase(NativeDatabase.memory());

/// Writes one gallery item straight into the mirror.
///
/// Tests that are about the gallery view pre-populate the mirror this way
/// rather than by driving the delta feed: how rows get there is ticket 12's
/// question and is covered by its own tests, and going through the feed here
/// would only make these tests slower and less direct.
Future<void> insertMirrorItem(
  GalleryMirrorDatabase db, {
  String providerId = 'space-a',
  required String path,
  required int capturedAt,
  String capturedAtSource = 'exif',
  int width = 4000,
  int height = 3000,
  int orientation = 1,
  int size = 1024,
  String mime = 'image/jpeg',
  String unsupported = '',
  bool metadataPending = false,
  int? capturedAtOffset,
  double? lat,
  double? lon,
  String placeCountryCode = '',
  String placeCountry = '',
  String placeAdmin1Code = '',
  String placeAdmin1 = '',
  int placeLocalityId = 0,
  String placeLocality = '',
}) async {
  await db.into(db.galleryItems).insertOnConflictUpdate(
        GalleryItemsCompanion.insert(
          providerId: Value(providerId),
          path: Value(path),
          capturedAt: capturedAt,
          capturedAtSource: Value(capturedAtSource),
          width: Value(width),
          height: Value(height),
          orientation: Value(orientation),
          size: Value(size),
          mime: Value(mime),
          unsupported: Value(unsupported),
          metadataPending: Value(metadataPending),
          capturedAtOffset: Value(capturedAtOffset),
          lat: Value(lat),
          lon: Value(lon),
          placeCountryCode: Value(_placeText(placeCountryCode)),
          placeCountry: Value(_placeText(placeCountry)),
          placeAdmin1Code: Value(_placeText(placeAdmin1Code)),
          placeAdmin1: Value(_placeText(placeAdmin1)),
          placeLocalityId: Value(_placeId(placeLocalityId)),
          placeLocality: Value(_placeText(placeLocality)),
        ),
      );
}

/// The mirror's own empty-means-null rule for the place text columns - the
/// same conversion [GalleryMirror] applies on the delta-feed write path, so
/// a test helper that names a place and one that does not produce rows the
/// filter predicates treat identically.
String? _placeText(String v) => v.isEmpty ? null : v;

int? _placeId(int v) => v <= 0 ? null : v;

/// Fills the mirror with [count] items, one per day going back from
/// [newestCapturedAt] (epoch seconds), newest first.
/// Every item carries the same Place when [placeCountryCode] and friends are
/// given, so a test can put a Place filter over a filled mirror (photos with
/// no Place never match one).
Future<void> populateMirror(
  GalleryMirrorDatabase db, {
  required int count,
  int newestCapturedAt = 1770000000,
  String providerId = 'space-a',
  String placeCountryCode = '',
  String placeAdmin1Code = '',
  int placeLocalityId = 0,
  String placeLocality = '',
}) async {
  const secondsPerDay = 24 * 60 * 60;
  for (var i = 0; i < count; i++) {
    await insertMirrorItem(
      db,
      providerId: providerId,
      path: '/Photos/photo-$i.jpg',
      capturedAt: newestCapturedAt - i * secondsPerDay,
      placeCountryCode: placeCountryCode,
      placeAdmin1Code: placeAdmin1Code,
      placeLocalityId: placeLocalityId,
      placeLocality: placeLocality,
    );
  }
}

/// Reads back the mirror's own ordering, for tests that want to assert
/// against the same order the grid will show.
Future<List<GalleryItem>> mirrorInOrder(GalleryMirror mirror) =>
    mirror.queryItems(offset: 0, limit: 10000);

class FakeSettingsController extends GetxController
    implements SettingsController {
  FakeSettingsController([String url = 'https://seraph.test'])
      : _serverUrl = url.obs;

  final Rx<String> _serverUrl;
  final Rx<bool> _serverUrlConfirmed = true.obs;
  final Rx<String?> _oidcIssuer = Rx<String?>(null);
  final Rx<String?> _oidcClientId = Rx<String?>(null);
  final Rx<ThemeMode> _themeMode = Rx<ThemeMode>(ThemeMode.light);
  final Rx<String> _fileBrowserViewMode = 'list'.obs;

  // Ticket 24's three backup constraint settings - defaults mirror
  // SettingsController's own (unmetered-only and battery-not-low on,
  // charging off), overridable per-test via the setters below rather than
  // the constructor, since most tests that use this fake do not care.
  final Rx<bool> _backupRequireUnmeteredNetwork = true.obs;
  final Rx<bool> _backupRequireCharging = false.obs;
  final Rx<bool> _backupRequireBatteryNotLow = true.obs;

  @override
  Rx<String> get serverUrl => _serverUrl;

  @override
  Rx<bool> get serverUrlConfirmed => _serverUrlConfirmed;

  @override
  Rx<String?> get oidcIssuer => _oidcIssuer;

  @override
  Rx<String?> get oidcClientId => _oidcClientId;

  @override
  Rx<ThemeMode> get themeMode => _themeMode;

  @override
  Rx<String> get fileBrowserViewMode => _fileBrowserViewMode;

  @override
  Rx<bool> get backupRequireUnmeteredNetwork => _backupRequireUnmeteredNetwork;

  @override
  Rx<bool> get backupRequireCharging => _backupRequireCharging;

  @override
  Rx<bool> get backupRequireBatteryNotLow => _backupRequireBatteryNotLow;

  @override
  void setBackupRequireUnmeteredNetwork(bool value) =>
      _backupRequireUnmeteredNetwork.value = value;

  @override
  void setBackupRequireCharging(bool value) =>
      _backupRequireCharging.value = value;

  @override
  void setBackupRequireBatteryNotLow(bool value) =>
      _backupRequireBatteryNotLow.value = value;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class FakeLoginController extends GetxController implements LoginController {
  final Rx<bool> _isInitialized = true.obs;
  final Rx<bool> _isNoAuth = false.obs;
  final Rx<bool> _isSpaceAdmin = false.obs;
  final Rx<OidcUser?> _currentUser = Rx<OidcUser?>(null);

  /// How many times [refreshTokenIfNeeded] has been called, and the `force`
  /// flag each call carried - what a token-recovery regression test asserts
  /// against to check the gallery's image fetches refreshed exactly once on
  /// a 401/403 (and zero times on any other failure).
  final List<bool> refreshTokenIfNeededCalls = [];

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<bool> get isNoAuth => _isNoAuth;

  @override
  Rx<bool> get isSpaceAdmin => _isSpaceAdmin;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  Future<void> refreshTokenIfNeeded({bool force = false}) async {
    refreshTokenIfNeededCalls.add(force);
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class FakeShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  final RxBool fail = false.obs;

  @override
  final RxBool ready = true.obs;

  @override
  final Rx<String?> title = Rx<String?>(null);

  @override
  final RxBool isDir = false.obs;

  @override
  final RxMap<String, String> sharedPaths = <String, String>{}.obs;

  @override
  String? getShareFor(String path) =>
      sharedPaths[path.startsWith('/') ? path : '/$path'];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// One [GalleryService.search] call exactly as the controller made it - what
/// a test asserts against to check which parts (Person, Place, Capture Date)
/// went to the server, and which did not.
typedef GallerySearchCall = ({
  String q,
  String? tag,
  List<String> personIds,
  DateTime? from,
  DateTime? to,
  int? utcOffset,
  String? country,
  String? admin1,
  int? locality,
  int? limit,
});

/// A [GalleryService] the test drives directly: [parseQuery] answers whatever
/// [parseAnswer] holds, [search] records every call and answers with [hits].
///
/// The point of the fake is the *seam*, not the wire: a test can answer with a
/// parsed query, with a failure, or with a future that never completes (the
/// "the server never answered" case FR-015 is about), and can read back
/// exactly which parameters the controller sent - things a Dio interceptor
/// can only do by re-implementing the response shape.
class FakeGalleryService extends GalleryService {
  FakeGalleryService()
      : super(FakeSettingsController(), FakeLoginController(), dio: Dio());

  /// What the next [parseQuery] answers: a [GalleryParsedQuery], a `Future`
  /// of one (completed by the test, to keep the call in flight), or an
  /// exception to throw - which is how a timeout, a 502 and an
  /// ai-unavailable all reach the controller.
  Object? parseAnswer;

  /// Every [parseQuery] argument, in order.
  final List<String> parsedQueries = [];

  /// What every [search] answers instead of [hits]: a `List<String>` of
  /// paths, a `Future` of one, or an exception to throw.
  Object? searchAnswer;

  /// Every [search] call, in order, with the parameters it carried.
  final List<GallerySearchCall> searches = [];

  /// The paths [search] answers with when [searchAnswer] does not override
  /// it - Space keys into the pre-populated mirror.
  List<String> hits = const [];

  GallerySearchCall get lastSearch => searches.last;

  @override
  Future<GalleryParsedQuery> parseQuery(String q) async {
    parsedQueries.add(q);
    final answer = parseAnswer;
    if (answer is Future<GalleryParsedQuery>) {
      return await answer;
    }
    if (answer is GalleryParsedQuery) {
      return answer;
    }
    if (answer == null) {
      return const GalleryParsedQuery();
    }
    if (answer is Exception) {
      throw answer;
    }
    throw StateError('FakeGalleryService.parseAnswer takes a query, a '
        'future of one, or an exception');
  }

  @override
  Future<List<GallerySearchHit>> search({
    String q = '',
    String? tag,
    List<String>? personIds,
    DateTime? from,
    DateTime? to,
    int? utcOffset,
    String? country,
    String? admin1,
    int? locality,
    int? limit,
  }) async {
    searches.add((
      q: q,
      tag: tag,
      personIds: personIds ?? const [],
      from: from,
      to: to,
      utcOffset: utcOffset,
      country: country,
      admin1: admin1,
      locality: locality,
      limit: limit,
    ));
    var paths = hits;
    final answer = searchAnswer;
    if (answer is Future<List<String>>) {
      paths = await answer;
    } else if (answer is List<String>) {
      paths = answer;
    } else if (answer is Exception) {
      throw answer;
    }
    return [
      for (final path in paths)
        GallerySearchHit(providerId: 'space-a', path: path, score: 1),
    ];
  }
}
