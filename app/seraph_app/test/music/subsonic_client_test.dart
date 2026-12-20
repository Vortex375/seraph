import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

/// Parses a captured form-encoded request body into query-parameter style
/// maps, keeping repeated keys (one per list item) in order.
Map<String, List<String>> _parseForm(String body) {
  final form = <String, List<String>>{};
  for (final pair in body.split('&')) {
    if (pair.isEmpty) continue;
    final split = pair.indexOf('=');
    final key = Uri.decodeComponent(
      split < 0 ? pair : pair.substring(0, split),
    );
    final value = Uri.decodeComponent(
      split < 0 ? '' : pair.substring(split + 1),
    );
    form.putIfAbsent(key, () => []).add(value);
  }
  return form;
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  SubsonicClient buildClient(_FakeAdapter adapter) {
    final settings = _FakeSettingsController('http://server.example.com');
    final dio = Dio(BaseOptions(baseUrl: settings.serverUrl.value))
      ..httpClientAdapter = adapter;
    return SubsonicClient(settings, _FakeLoginController(), dio: dio);
  }

  test('request carries f, v, c, caller params and auth headers', () async {
    final adapter = _FakeAdapter({
      'subsonic-response': {'status': 'ok', 'v': '1.16.1'},
    });
    final client = buildClient(adapter);

    await client.call('ping', params: {'x': '42'});

    final request = adapter.lastRequest!;
    expect(request.uri.path, '/subsonic/rest/ping');
    expect(request.uri.queryParameters, {
      'f': 'json',
      'v': '1.16.1',
      'c': 'seraph-app',
      'x': '42',
    });
    expect(request.headers['Authorization'], contains('Bearer '));
  });

  test(
    'call with post sends the parameters form-encoded in the body',
    () async {
      final adapter = _FakeAdapter({
        'subsonic-response': {'status': 'ok', 'v': '1.16.1'},
      });
      final client = buildClient(adapter);

      await client.call('ping', params: {'x': '42'}, post: true);

      final request = adapter.lastRequest!;
      expect(request.method, 'POST');
      expect(request.uri.path, '/subsonic/rest/ping');
      expect(request.uri.queryParameters, isEmpty);
      expect(
        request.headers['content-type'],
        contains('application/x-www-form-urlencoded'),
      );
      expect(_parseForm(adapter.lastBody!), {
        'x': ['42'],
        'f': ['json'],
        'v': ['1.16.1'],
        'c': ['seraph-app'],
      });
      expect(request.headers['Authorization'], contains('Bearer '));
    },
  );

  test('updatePlaylist sends its parameters as a form-encoded POST', () async {
    final adapter = _FakeAdapter({
      'subsonic-response': {'status': 'ok', 'v': '1.16.1'},
    });
    final client = buildClient(adapter);

    await client.updatePlaylist(id: 'pl-1', songIdsToAdd: ['t1', 't2']);
    expect(adapter.lastRequest!.method, 'POST');
    var form = _parseForm(adapter.lastBody!);
    expect(form['playlistId'], ['pl-1']);
    expect(
        form['songIdToAdd'],
        [
          't1',
          't2',
        ],
        reason: 'one repeated songIdToAdd per song, as the server reads it');

    await client.updatePlaylist(id: 'pl-1', songIndexToRemove: 2);
    form = _parseForm(adapter.lastBody!);
    expect(form['songIndexToRemove'], ['2']);
    expect(form.containsKey('songIdToAdd'), isFalse);
  });

  test('getSongsByPath POSTs one path field per path', () async {
    final adapter = _FakeAdapter({
      'subsonic-response': {
        'status': 'ok',
        'v': '1.16.1',
        'songsByPath': {
          'song': [
            {'id': 's1', 'path': 'sp1/Music/A.flac'},
            {'id': 's2', 'path': 'sp1/Music/B.mp3'},
          ],
        },
      },
    });
    final client = buildClient(adapter);

    final result = await client.getSongsByPath([
      'sp1/Music/A.flac',
      'sp1/Music/B.mp3',
      'sp1/Music/A.flac',
    ]);

    expect(result, {'sp1/Music/A.flac': 's1', 'sp1/Music/B.mp3': 's2'});
    final request = adapter.lastRequest!;
    expect(request.method, 'POST');
    expect(request.uri.path, '/subsonic/rest/getSongsByPath');
    final form = _parseForm(adapter.lastBody!);
    expect(
        form['path'],
        [
          'sp1/Music/A.flac',
          'sp1/Music/B.mp3',
          'sp1/Music/A.flac',
        ],
        reason: 'one repeated path field per requested path');
  });

  test('getSongsByPath ignores song entries missing id or path', () async {
    final adapter = _FakeAdapter({
      'subsonic-response': {
        'status': 'ok',
        'v': '1.16.1',
        'songsByPath': {
          'song': [
            {'id': 's1', 'path': 'sp1/Music/A.flac'},
            {'id': 's2'},
            {'path': 'sp1/Music/B.mp3'},
            'not a map',
          ],
        },
      },
    });
    final client = buildClient(adapter);

    final result = await client.getSongsByPath(['sp1/Music/A.flac']);

    expect(result, {'sp1/Music/A.flac': 's1'});
  });

  test('ok envelope returns the unwrapped response map', () async {
    final adapter = _FakeAdapter({
      'subsonic-response': {
        'status': 'ok',
        'version': '1.16.1',
        'albumCount': 3,
        'album': [
          {'id': 'a-1', 'name': 'Best Of'},
        ],
      },
    });
    final client = buildClient(adapter);

    final result = await client.call('getAlbumList2');

    expect(result['status'], 'ok');
    expect(result['albumCount'], 3);
    expect(result['album'], isA<List>());
  });

  test(
    'failed envelope throws SubsonicException with code and message',
    () async {
      final adapter = _FakeAdapter({
        'subsonic-response': {
          'status': 'failed',
          'error': {'code': 40, 'message': "Couldn't find album"},
        },
      });
      final client = buildClient(adapter);

      expect(
        () => client.call('getAlbum', params: {'id': 'missing'}),
        throwsA(
          isA<SubsonicException>()
              .having((e) => e.code, 'code', 40)
              .having((e) => e.message, 'message', "Couldn't find album"),
        ),
      );
    },
  );

  test('coverArtUrl builds the expected URL with size', () {
    final adapter = _FakeAdapter({});
    final client = buildClient(adapter);

    expect(
      client.coverArtUrl('art-1', size: 300),
      'http://server.example.com/subsonic/rest/getCoverArt'
      '?id=art-1&v=1.16.1&c=seraph-app&size=300',
    );
  });

  test('coverArtUrl omits size when not given', () {
    final adapter = _FakeAdapter({});
    final client = buildClient(adapter);

    final url = client.coverArtUrl('art-2');

    expect(
      url,
      'http://server.example.com/subsonic/rest/getCoverArt'
      '?id=art-2&v=1.16.1&c=seraph-app',
    );
    expect(url, isNot(contains('size')));
  });
}

/// An [HttpClientAdapter] that answers every request with [body] as JSON and
/// records the last [RequestOptions] it saw.
class _FakeAdapter implements HttpClientAdapter {
  _FakeAdapter(this.body);

  final Map<String, dynamic> body;
  RequestOptions? lastRequest;

  /// The request body as a string, when the request carried one.
  String? lastBody;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    lastRequest = options;
    lastBody = requestStream == null
        ? null
        : utf8.decode(
            (await requestStream.toList()).expand((chunk) => chunk).toList(),
          );
    return ResponseBody.fromString(
      jsonEncode(body),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

class _FakeSettingsController implements SettingsController {
  _FakeSettingsController(String url) : _url = Rx<String>(url);

  @override
  Rx<String> get serverUrl => _url;
  final Rx<String> _url;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Fakes just enough of [LoginController] for the `AuthHeaders` extension to
/// hand out a Bearer header, mirroring `test/login/auth_headers_test.dart`.
class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController() : _currentUser = Rx<OidcUser?>(_FakeUser('token-abc'));

  final Rx<OidcUser?> _currentUser;
  final Rx<bool> _isInitialized = true.obs;

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeUser implements OidcUser {
  _FakeUser(String accessToken) : token = _FakeToken(accessToken);

  @override
  final OidcToken token;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeToken implements OidcToken {
  _FakeToken(this.accessToken);

  @override
  final String accessToken;

  @override
  Duration? get expiresIn => const Duration(minutes: 5);

  @override
  bool isAccessTokenAboutToExpire({
    DateTime? now,
    DateTime? overrideCreationTime,
    Duration tolerance = const Duration(minutes: 1),
  }) =>
      false;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
