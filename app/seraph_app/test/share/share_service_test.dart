import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_service.dart';

/// Records every request and answers from [responses], keyed by the URL
/// path. Unknown paths answer an empty list. [rawResponses] serves canned
/// non-JSON bodies (PROPFIND multistatus XML) with their own status codes.
class _FakeAdapter implements HttpClientAdapter {
  _FakeAdapter(this.responses, {this.rawResponses = const {}});

  final Map<String, List<dynamic>> responses;
  final Map<String, ({String body, int status})> rawResponses;
  final requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(RequestOptions options,
      Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    requests.add(options);
    final raw = rawResponses[options.uri.path];
    if (raw != null) {
      return ResponseBody.fromString(raw.body, raw.status, headers: {
        Headers.contentTypeHeader: ['application/xml; charset=utf-8'],
      });
    }
    final data = responses[options.uri.path] ?? const <dynamic>[];
    return ResponseBody.fromString(jsonEncode(data), 200, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}

/// A PROPFIND multistatus body: one `<d:response>` per [entries], the first
/// of which is the share root.
String kMultistatus(List<String> hrefs) => '''
<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
${hrefs.map((href) => '''  <d:response>
    <d:href>$href</d:href>
    <d:propstat>
      <d:prop>
        <d:resourcetype><d:collection/></d:resourcetype>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
''').join()}
</d:multistatus>
''';

class _FakeSettingsController extends GetxController
    implements SettingsController {
  static const url = 'https://seraph.test';

  @override
  Rx<String> get serverUrl => url.obs;

  @override
  Rx<bool> get serverUrlConfirmed => false.obs;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeLoginController extends GetxController
    implements LoginController {
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// A [FileService] whose HTTP seams are the test's: headers are recorded,
/// and the token retry runs the operation as-is.
class _TestFileService extends FileService {
  _TestFileService(super.settings, super.login, super.share);

  final requestHeadersCalls = <int>[];

  @override
  Future<Map<String, String>> getRequestHeaders() async {
    requestHeadersCalls.add(1);
    return {'Authorization': 'Bearer test-token'};
  }

  @override
  Future<T> withTokenRecovery<T>(Future<T> Function() op) => op();
}

void main() {
  late _FakeSettingsController settings;
  late _TestFileService fileService;
  late _FakeAdapter adapter;
  late ShareService service;

  ShareService buildService(Map<String, List<dynamic>> responses,
      {Map<String, ({String body, int status})> rawResponses = const {}}) {
    adapter = _FakeAdapter(responses, rawResponses: rawResponses);
    final dio = Dio(BaseOptions(baseUrl: _FakeSettingsController.url));
    dio.httpClientAdapter = adapter;
    return ShareService(settings, dio: dio);
  }

  setUp(() {
    Get.testMode = true;
    Get.reset();
    settings = _FakeSettingsController();
    fileService =
        _TestFileService(settings, _FakeLoginController(), _FakeShareController());    Get.put<SettingsController>(settings);
    Get.put<LoginController>(_FakeLoginController());
    Get.put<ShareController>(_FakeShareController());
    Get.put<FileService>(fileService);
  });

  tearDown(Get.reset);

  group('ShareService HTTP', () {
    test('list() authenticates and maps items and createdAt', () async {
      service = buildService({
        '/api/shares': [
          {
            'shareId': 's1',
            'title': 'Holiday',
            'description': '',
            'readOnly': true,
            'createdAt': '2026-12-21T10:04:00Z',
            'items': [
              {
                'providerId': 'home',
                'path': '/Photos/IMG_1.jpg',
                'isDir': false,
                'recursive': false,
              },
              {
                'providerId': 'home',
                'path': '/Docs',
                'isDir': true,
                'recursive': true,
              },
            ],
          },
        ],
      });

      final shares = await service.list();
      expect(shares, hasLength(1));
      final share = shares.single;
      expect(share.shareId, 's1');
      expect(share.title, 'Holiday');
      expect(share.createdAt, DateTime.parse('2026-12-21T10:04:00Z'));
      expect(share.items, hasLength(2));
      expect(share.items[1].providerId, 'home');
      expect(share.items[1].isDir, isTrue);
      expect(share.items[1].recursive, isTrue);

      final request = adapter.requests.single;
      expect(request.method, 'GET');
      expect(request.headers['Authorization'], 'Bearer test-token');
      expect(fileService.requestHeadersCalls, isNotEmpty);
    });

    test('get() reads the one-element array and maps null when empty',
        () async {
      service = buildService({
        '/api/shares/s1': [
          {
            'shareId': 's1',
            'title': 'T',
            'readOnly': false,
            'items': [
              {
                'providerId': 'home',
                'path': '/a.txt',
                'isDir': false,
                'recursive': false,
              },
            ],
          },
        ],
      });
      final share = await service.get('s1');
      expect(share, isNotNull);
      expect(share!.title, 'T');
      expect(share.readOnly, isFalse);

      final empty = buildService({});
      expect(await empty.get('missing'), isNull);
    });

    test('create() posts the body with auth headers', () async {
      service = buildService({});
      await service.create({
        'shareId': 'new1',
        'title': 'New',
        'readOnly': true,
        'items': [
          {
            'providerId': 'home',
            'path': '/a.txt',
            'isDir': false,
            'recursive': false,
          },
        ],
      });
      final request = adapter.requests.single;
      expect(request.method, 'POST');
      expect(request.uri.path, '/api/shares');
      expect(request.headers['Authorization'], 'Bearer test-token');
      expect(request.headers['Content-Type'], contains('application/json'));
    });

    test('update() puts to the share id and revoke() deletes it', () async {
      service = buildService({});
      await service.update('s1', {'title': 'Renamed'});
      await service.revoke('s1');
      expect(adapter.requests[0].method, 'PUT');
      expect(adapter.requests[0].uri.path, '/api/shares/s1');
      expect(adapter.requests[1].method, 'DELETE');
      expect(adapter.requests[1].uri.path, '/api/shares/s1');
    });

    test('publicShare() answers the public view and null for an unknown '
        'share', () async {
      service = buildService({
        '/public-api/shares/s1': [
          {
            'shareId': 's1',
            'title': 'Holiday',
            'description': 'd',
            'readOnly': true,
            'isDir': true,
          },
        ],
      });
      final meta = await service.publicShare('s1');
      expect(meta, isNotNull);
      expect(meta!.title, 'Holiday');
      expect(meta.isDir, isTrue);
      // The public view never carries owner or items.
      expect(
          adapter.requests.single.headers.containsKey('Authorization'), isFalse);

      final unknown = buildService({'/public-api/shares/x': []});
      expect(await unknown.publicShare('x'), isNull);
    });
  });

  group('ShareService helpers', () {
    test('linkFor builds the share URL', () {
      service = buildService({});
      expect(service.linkFor('abc123'),
          'https://seraph.test/app/#/share?path=abc123');
    });

    test('existingShareFor matches only one-item shares (FR-015, R8)',
        () async {
      service = buildService({
        '/api/shares': [
          {
            'shareId': 'multi',
            'title': 'Multi',
            'readOnly': true,
            'items': [
              {
                'providerId': 'home',
                'path': '/a.txt',
                'isDir': false,
                'recursive': false,
              },
              {
                'providerId': 'home',
                'path': '/Docs',
                'isDir': true,
                'recursive': true,
              },
            ],
          },
          {
            'shareId': 'single',
            'title': 'Single',
            'readOnly': true,
            'items': [
              {
                'providerId': 'home',
                'path': '/a.txt',
                'isDir': false,
                'recursive': false,
              },
            ],
          },
        ],
      });

      // A file inside a multi-item share is not "already shared".
      expect(await service.existingShareFor('home/a.txt'), isNotNull);
      final match = await service.existingShareFor('home/a.txt');
      expect(match!.shareId, 'single');
      // A path no share covers: nothing.
      expect(await service.existingShareFor('home/other.txt'), isNull);
      // Leading slashes and trailing slashes normalise.
      expect(await service.existingShareFor('/home//a.txt/'), isNotNull);
    });

    group('propfindResponseCount (FR-030, R9)', () {
      test('counts <d:response> elements with the DAV prefix', () {
        expect(
          ShareService.propfindResponseCount(kMultistatus(
              ['/dav/s/s1/', '/dav/s/s1/a.txt', '/dav/s/s1/b.txt'])),
          3,
        );
      });

      test('counts unprefixed <response> elements', () {
        const body = '<D:response xmlns:D="DAV:"><D:href>/x</D:href>'
            '</D:response><D:response><D:href>/y</D:href></D:response>';
        expect(ShareService.propfindResponseCount(body), 2);
      });

      test('a root-only body counts 1 and an empty body 0', () {
        expect(
          ShareService.propfindResponseCount(kMultistatus(['/dav/s/s1/'])),
          1,
        );
        expect(ShareService.propfindResponseCount(''), 0);
      });

      test('only opening tags count, not closing ones', () {
        expect(ShareService.propfindResponseCount('</d:response>'), 0);
        expect(ShareService.propfindResponseCount('</d:response></d:response>'),
            0);
        expect(ShareService.propfindResponseCount('<d:response>'), 1);
        expect(ShareService.propfindResponseCount('<d:response attr="1">'), 1);
      });
    });

    group('isReachable (FR-030, R9)', () {
      const folderShare = ShareData(
        shareId: 's1',
        title: 'Docs',
        readOnly: true,
        items: [
          ShareItemData(
              providerId: 'home',
              path: '/Docs',
              isDir: true,
              recursive: true),
        ],
      );
      const oneFileShare = ShareData(
        shareId: 's2',
        title: 'a.txt',
        readOnly: true,
        items: [
          ShareItemData(
              providerId: 'home',
              path: '/a.txt',
              isDir: false,
              recursive: false),
        ],
      );
      const multiItemShare = ShareData(
        shareId: 's3',
        title: 'Mixed',
        readOnly: true,
        items: [
          ShareItemData(
              providerId: 'home',
              path: '/a.txt',
              isDir: false,
              recursive: false),
          ShareItemData(
              providerId: 'home', path: '/Docs', isDir: true, recursive: true),
        ],
      );

      test('sends PROPFIND Depth:1 on /dav/s/<id>/ with auth headers',
          () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s1/': (
            body: kMultistatus(['/dav/s/s1/', '/dav/s/s1/a.txt']),
            status: 207,
          ),
        });
        await service.isReachable(folderShare);

        final request = adapter.requests.single;
        expect(request.method, 'PROPFIND');
        expect(request.uri.path, '/dav/s/s1/');
        expect(request.headers['Depth'], '1');
        expect(request.headers['Authorization'], 'Bearer test-token');
      });

      test('a folder share with at least one entry is reachable', () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s1/': (
            body: kMultistatus(['/dav/s/s1/', '/dav/s/s1/a.txt']),
            status: 207,
          ),
        });
        expect(await service.isReachable(folderShare), isTrue);
      });

      test('a folder share whose root lists nothing is unreachable',
          () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s1/': (
            body: kMultistatus(['/dav/s/s1/']),
            status: 207,
          ),
        });
        expect(await service.isReachable(folderShare), isFalse);
      });

      test('a multi-item share follows the folder rule', () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s3/': (
            body: kMultistatus(['/dav/s/s3/', '/dav/s/s3/a.txt']),
            status: 207,
          ),
        });
        expect(await service.isReachable(multiItemShare), isTrue);
      });

      test('a one-file share is reachable when the file answers', () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s2/': (
            body: kMultistatus(['/dav/s/s2/a.txt']),
            status: 207,
          ),
        });
        expect(await service.isReachable(oneFileShare), isTrue);
      });

      test('a one-file share with no answer is unreachable', () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s2/': (body: '', status: 207),
        });
        expect(await service.isReachable(oneFileShare), isFalse);
      });

      test('a failing request (404: gone or inaccessible) throws, which the '
          'caller reads as unreachable', () async {
        service = buildService({}, rawResponses: {
          '/dav/s/s1/': (body: '', status: 404),
        });
        await expectLater(
          service.isReachable(folderShare),
          throwsA(isA<DioException>()),
        );
      });
    });
  });
}
