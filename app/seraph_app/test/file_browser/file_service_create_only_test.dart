import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';

import '../gallery/gallery_test_support.dart'
    show FakeLoginController, FakeSettingsController, FakeShareController;

class _CreateOnlyAdapter implements HttpClientAdapter {
  _CreateOnlyAdapter(this.status);

  final int status;
  RequestOptions? request;
  List<int> body = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    request = options;
    final stream = requestStream;
    if (stream != null) {
      body = (await stream.toList()).expand((chunk) => chunk).toList();
    }
    return ResponseBody.fromString('', status);
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  for (final example in [
    (status: 201, created: true),
    (status: 204, created: true),
    (status: 412, created: false),
    (status: 423, created: false),
  ]) {
    test('create-only PUT maps ${example.status} to ${example.created}',
        () async {
      final service = FileService(
        FakeSettingsController('https://seraph.test'),
        FakeLoginController(),
        FakeShareController(),
      );
      final adapter = _CreateOnlyAdapter(example.status);
      service.dio.httpClientAdapter = adapter;
      addTearDown(() => service.dio.close(force: true));
      final bytes = Uint8List.fromList([1, 2, 3, 4]);

      final created = await service.writeBytesIfAbsent(
        '/space-a/Photos/generated (1).png',
        bytes,
      );

      expect(created, example.created);
      final request = adapter.request!;
      expect(request.method, 'PUT');
      expect(request.uri.host, 'seraph.test');
      expect(request.uri.pathSegments, [
        'dav',
        'p',
        'space-a',
        'Photos',
        'generated (1).png',
      ]);
      expect(request.headers['If-None-Match'], '*');
      expect(request.headers['Content-Type'], 'application/octet-stream');
      expect(adapter.body, bytes);
    });
  }
}
