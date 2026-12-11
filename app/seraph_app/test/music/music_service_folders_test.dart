import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/music/music_service.dart';

import '../gallery/gallery_test_support.dart';

/// `GET`/`POST /api/music/folders` follow `contracts/rest-api.md`: a plain
/// array, and the created folder itself.
void main() {
  Future<MusicService> service(dynamic Function(RequestOptions) body) async {
    final dio = Dio();
    dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
      handler.resolve(Response<dynamic>(
        requestOptions: options,
        statusCode: 200,
        data: body(options),
      ));
    }));
    return MusicService(FakeSettingsController(), FakeLoginController(),
        dio: dio);
  }

  const folder = {
    'id': 'f1',
    'spaceProviderId': 'sp',
    'path': '/Music',
    'trackCount': 3,
    'scanState': 'idle',
  };

  test('listFolders reads the array', () async {
    final folders = await (await service((_) => [folder])).listFolders();
    expect(folders.single.id, 'f1');
  });

  test('listFolders no longer unwraps the old envelope', () async {
    final folders = await (await service((_) => {
              'folders': [folder],
            }))
        .listFolders();
    expect(folders, isEmpty);
  });

  test('addFolder returns the created folder', () async {
    final created =
        await (await service((_) => folder)).addFolder('sp', '/Music');
    expect(created.id, 'f1');
    expect(created.path, '/Music');
  });
}
