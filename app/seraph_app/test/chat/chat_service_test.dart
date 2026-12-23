import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response, FormData, MultipartFile;
import 'package:http/http.dart' as http;
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('chat session and message decode backend payloads', () {
    final session = ChatSession.fromJson({
      'id': 'session-1',
      'title': 'Inbox',
      'headline': 'Inbox',
      'preview': 'Last preview line',
      'status': 'finished',
      'user_id': 'alice',
      'created_at': '2026-04-12T00:00:00Z',
      'updated_at': '2026-04-12T00:00:01Z',
      'last_message_at': '2026-04-12T00:00:02Z',
    });

    final message = ChatMessage.fromJson({
      'id': 'assistant-1',
      'role': 'assistant',
      'content': 'I found these documents.',
      'created_at': '2026-04-12T00:00:03Z',
      'status': 'failed',
      'error': 'upstream provider error',
      'citations': [
        {
          'provider_id': 'space-a',
          'path': '/Music/example.url',
          'label': 'Example URL',
        },
        '/legacy/path.txt',
      ],
    });

    expect(session.headline, 'Inbox');
    expect(session.status, ChatSessionStatus.finished);
    expect(message.citations, hasLength(2));
    expect(message.citations[0].providerId, 'space-a');
    expect(message.citations[0].path, '/Music/example.url');
    expect(message.citations[0].label, 'Example URL');
    expect(message.citations[0].viewerPath, 'space-a/Music/example.url');
    expect(message.citations[0].isNavigable, isTrue);
    expect(message.citations[1].providerId, isNull);
    expect(message.citations[1].path, '/legacy/path.txt');
    expect(message.citations[1].label, '/legacy/path.txt');
    expect(message.citations[1].viewerPath, '/legacy/path.txt');
    expect(message.citations[1].isNavigable, isFalse);
    expect(message.status, ChatMessageStatus.failed);
    expect(message.error, 'upstream provider error');
    expect(message.images, isEmpty,
        reason: 'messages from older servers have no images field');
    expect(message.proposal, isNull,
        reason: 'messages from older servers have no proposal field');
  });

  test('chat message decodes a reference photo proposal', () {
    final message = ChatMessage.fromJson({
      'id': 'assistant-proposal',
      'role': 'assistant',
      'content': 'Use these photos?',
      'created_at': '2026-04-12T00:00:03Z',
      'citations': [],
      'proposal': {
        'id': 'proposal-1',
        'status': 'open',
        'photos': [
          {'provider_id': 'photos', 'path': '/2024/a.jpg'},
          {'provider_id': 'photos', 'path': '/2024/b.jpg'},
        ],
      },
    });

    final proposal = message.proposal;
    expect(proposal, isNotNull);
    expect(proposal!.id, 'proposal-1');
    expect(proposal.status, ChatReferenceProposalStatus.open);
    expect(proposal.photos, hasLength(2));
    expect(proposal.photos[0].providerId, 'photos');
    expect(proposal.photos[0].path, '/2024/a.jpg');
    expect(proposal.photos[1].path, '/2024/b.jpg');
  });

  test('chat message decodes generated images and keeps their metadata', () {
    final message = ChatMessage.fromJson({
      'id': 'assistant-image',
      'role': 'assistant',
      'content': 'Here it is.',
      'created_at': '2026-04-12T00:00:03Z',
      'citations': [],
      'images': [
        {
          'id': 'image-1',
          'session_id': 'session-1',
          'media_type': 'image/png',
          'created_at': '2026-04-12T00:00:04Z',
          'based_on_id': null,
          'reference_photos': [
            {'provider_id': 'photos', 'path': '/2024/a.jpg'},
          ],
        },
      ],
    }, sessionId: 'session-1');

    expect(message.images, hasLength(1));
    final image = message.images.single;
    expect(image.id, 'image-1');
    expect(image.sessionId, 'session-1');
    expect(image.mediaType, 'image/png');
    expect(image.createdAt, DateTime.parse('2026-04-12T00:00:04Z'));
    expect(image.basedOnId, isNull);
    expect(image.referencePhotos.single.providerId, 'photos');
    expect(image.referencePhotos.single.path, '/2024/a.jpg');
  });

  test('chat message decode recognizes running status', () {
    final runningMessage = ChatMessage.fromJson({
      'id': 'assistant-2',
      'role': 'assistant',
      'content': 'Working...',
      'created_at': '2026-04-12T00:00:04Z',
      'status': 'running',
      'citations': [],
    });
    expect(runningMessage.status, ChatMessageStatus.running);
  });

  test('chat message decode recognizes running status', () {
    final runningMessage = ChatMessage.fromJson({
      'id': 'assistant-2',
      'role': 'assistant',
      'content': 'Working...',
      'created_at': '2026-04-12T00:00:04Z',
      'status': 'running',
      'citations': [],
    });
    expect(runningMessage.status, ChatMessageStatus.running);
  });

  test('chat session decode rejects unknown backend status', () {
    expect(
      () => ChatSession.fromJson({
        'id': 'session-1',
        'title': 'Inbox',
        'headline': 'Inbox',
        'preview': 'Last preview line',
        'status': 'queued',
        'user_id': 'alice',
        'created_at': '2026-04-12T00:00:00Z',
        'updated_at': '2026-04-12T00:00:01Z',
        'last_message_at': '2026-04-12T00:00:02Z',
      }),
      throwsA(isA<FormatException>()),
    );
  });

  group('ChatService', () {
    late SettingsController settingsController;
    late _FakeLoginController loginController;
    late Dio dio;
    late _FakeStreamHttpClient httpClient;
    late ChatService service;

    setUp(() {
      Get.testMode = true;
      settingsController = _FakeSettingsController('https://seraph.test');
      loginController = _FakeLoginController.initialized('access-token');
      dio = Dio(BaseOptions(baseUrl: settingsController.serverUrl.value));
      httpClient = _FakeStreamHttpClient();
      service = ChatService(settingsController, loginController, dio: dio, httpClient: httpClient);
    });

    test('listSessions decodes backend session metadata', () async {
      dio.interceptors.add(
        InterceptorsWrapper(
          onRequest: (options, handler) {
            expect(options.path, '/api/v1/chat/sessions');
            expect(options.headers['Authorization'], 'Bearer access-token');

            handler.resolve(
              Response<List<dynamic>>(
                requestOptions: options,
                data: [
                  {
                    'id': 'session-1',
                    'title': 'Inbox summary',
                    'headline': 'Inbox summary',
                    'preview': 'Latest assistant response',
                    'status': 'running',
                    'user_id': 'alice',
                    'created_at': '2026-04-12T00:00:00Z',
                    'updated_at': '2026-04-12T00:00:10Z',
                    'last_message_at': '2026-04-12T00:00:20Z',
                  }
                ],
              ),
            );
          },
        ),
      );

      final sessions = await service.listSessions();

      expect(sessions, hasLength(1));
      expect(sessions.single.id, 'session-1');
      expect(sessions.single.preview, 'Latest assistant response');
      expect(sessions.single.status, ChatSessionStatus.running);
      expect(sessions.single.lastMessageAt.toUtc(), DateTime.parse('2026-04-12T00:00:20Z'));
    });

    test('fetchImage authenticates and retries once after a token refresh', () async {
      var attempts = 0;
      final authorizationHeaders = <String?>[];
      dio.interceptors.add(
        InterceptorsWrapper(
          onRequest: (options, handler) {
            attempts++;
            authorizationHeaders.add(options.headers['Authorization'] as String?);
            expect(options.path, '/api/v1/chat/sessions/session-1/images/image-1');
            expect(options.responseType, ResponseType.bytes);
            if (attempts == 1) {
              handler.reject(DioException(
                requestOptions: options,
                response: Response(requestOptions: options, statusCode: 401),
                type: DioExceptionType.badResponse,
              ));
            } else {
              handler.resolve(Response<List<int>>(
                requestOptions: options,
                data: Uint8List.fromList([1, 2, 3]),
                statusCode: 200,
              ));
            }
          },
        ),
      );

      final bytes = await service.fetchImage('session-1', 'image-1');

      expect(bytes, Uint8List.fromList([1, 2, 3]));
      expect(attempts, 2);
      expect(authorizationHeaders, ['Bearer access-token', 'Bearer refreshed-token']);
      expect(loginController.refreshTokenIfNeededCalls, [true]);
    });

    test('fetchImage does not retry a missing image', () async {
      var attempts = 0;
      dio.interceptors.add(
        InterceptorsWrapper(
          onRequest: (options, handler) {
            attempts++;
            handler.reject(DioException(
              requestOptions: options,
              response: Response(requestOptions: options, statusCode: 404),
              type: DioExceptionType.badResponse,
            ));
          },
        ),
      );

      await expectLater(
        service.fetchImage('session-1', 'missing'),
        throwsA(isA<DioException>()),
      );
      expect(attempts, 1);
      expect(loginController.refreshTokenIfNeededCalls, isEmpty);
    });

    test('canRefineImages caches an answer but not a failure', () async {
      var requests = 0;
      dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
        expect(options.path, '/api/v1/chat/capabilities');
        expect(options.headers['Authorization'], 'Bearer access-token');
        if (++requests == 1) {
          handler.reject(DioException(requestOptions: options));
          return;
        }
        handler.resolve(Response<Map<String, dynamic>>(
          requestOptions: options,
          data: {'image_refinement': true},
        ));
      }));

      expect(await service.canRefineImages(), isFalse);
      expect(await service.canRefineImages(), isTrue);
      expect(await service.canRefineImages(), isTrue);
      expect(requests, 2);
    });

    test('createRefinement uploads the image and decodes the new chat', () async {
      dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
        expect(options.method, 'POST');
        expect(options.path, '/api/v1/chat/refinements');
        final files = (options.data as FormData).files;
        expect([for (final file in files) file.key], ['image', 'image']);
        expect([for (final file in files) file.value.filename],
            ['cat.jpg', 'lake.jpg']);
        expect(files.first.value.length, 3);
        handler.resolve(Response<Map<String, dynamic>>(
          requestOptions: options,
          statusCode: 201,
          data: {
            'session': {
              'id': 'session-9',
              'title': 'New chat',
              'headline': 'New chat',
              'preview': '',
              'status': 'finished',
              'user_id': 'alice',
              'created_at': '2026-12-23T10:00:00Z',
              'updated_at': '2026-12-23T10:00:00Z',
              'last_message_at': '2026-12-23T10:00:00Z',
            },
            'source_images': [
              for (final id in ['source-1', 'source-2'])
                {
                  'id': id,
                  'media_type': 'image/jpeg',
                  'created_at': '2026-12-23T10:00:00Z',
                },
            ],
          },
        ));
      }));

      final created = await service.createRefinement([
        (filename: 'cat.jpg', bytes: Uint8List.fromList([1, 2, 3])),
        (filename: 'lake.jpg', bytes: Uint8List.fromList([4])),
      ]);

      expect(created.session.id, 'session-9');
      expect([for (final image in created.sourceImages) image.id],
          ['source-1', 'source-2']);
      expect(created.sourceImages.first.sessionId, 'session-9');
      expect(created.sourceImages.first.isSource, isTrue);
    });

    test('history decodes the source image on a user message', () {
      final message = ChatMessage.fromJson({
        'id': 'user-1',
        'role': 'user',
        'content': 'Make the sky pink',
        'created_at': '2026-12-23T10:00:01Z',
        'citations': [],
        'source_image': {
          'id': 'source-1',
          'media_type': 'image/jpeg',
          'created_at': '2026-12-23T10:00:00Z',
        },
      }, sessionId: 'session-9');

      expect(message.sourceImages.single.isSource, isTrue);
      expect(message.sourceImages.single.sessionId, 'session-9');
      expect(message.copyWith(content: 'x').sourceImages, message.sourceImages);
    });

    test('sendMessageAndStreamReply posts a streamed backend request', () async {
      httpClient.handler = (request) async {
        expect(request.method, 'POST');
        expect(request.url.toString(), 'https://seraph.test/api/v1/chat/sessions/session-1/messages/stream');
        expect(request.headers['Accept'], 'text/event-stream');
        expect(request.headers['Content-Type'], startsWith('application/json'));
        expect(request.headers['Authorization'], 'Bearer access-token');
        expect(await request.finalize().bytesToString(), '{"message":"Hello there"}');

        return http.StreamedResponse(
          Stream<List<int>>.fromIterable([
            utf8.encode('event: reply\n'),
            utf8.encode('data: {"type":"delta",'),
            utf8.encode('"content":"Hello"}\n\n'),
            utf8.encode('data: {"type":"done"}\n\n'),
          ]),
          200,
          headers: const {
            'content-type': 'text/event-stream',
          },
        );
      };

      final events = await service.sendMessageAndStreamReply('session-1', 'Hello there').toList();

      expect(events, [
        {'type': 'delta', 'content': 'Hello'},
        {'type': 'done'},
      ]);
    });

    test('sendMessageAndStreamReply posts the exact proposal confirmation', () async {
      httpClient.handler = (request) async {
        expect(request.method, 'POST');
        expect(request.url.toString(),
            'https://seraph.test/api/v1/chat/sessions/session-1/messages/stream');
        expect(request.headers['Authorization'], 'Bearer access-token');
        expect(
          await request.finalize().bytesToString(),
          '{"message":"Use these photos","confirm_proposal_id":"proposal-1"}',
        );

        return http.StreamedResponse(
          Stream<List<int>>.fromIterable([
            utf8.encode('data: {"type":"done","proposal":null}\n\n'),
          ]),
          200,
        );
      };

      final events = await service
          .sendMessageAndStreamReply(
            'session-1',
            'Use these photos',
            confirmProposalId: 'proposal-1',
          )
          .toList();

      expect(events, [
        {'type': 'done', 'proposal': null},
      ]);
    });

    test('sendMessageAndStreamReply exposes a 409 proposal conflict', () async {
      httpClient.handler = (request) async => http.StreamedResponse(
            const Stream<List<int>>.empty(),
            409,
          );

      await expectLater(
        service
            .sendMessageAndStreamReply(
              'session-1',
              'Use these photos',
              confirmProposalId: 'proposal-1',
            )
            .toList(),
        throwsA(
          isA<ChatRequestException>()
              .having((error) => error.statusCode, 'statusCode', 409),
        ),
      );
    });
  });
}

typedef _StreamedHandler = Future<http.StreamedResponse> Function(http.BaseRequest request);

class _FakeStreamHttpClient extends http.BaseClient {
  _StreamedHandler? handler;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    final handler = this.handler;
    if (handler == null) {
      throw StateError('No HTTP stream handler configured');
    }

    return handler(request);
  }
}

class _FakeSettingsController extends GetxController implements SettingsController {
  _FakeSettingsController(String serverUrl)
      : _serverUrl = serverUrl.obs,
        _serverUrlConfirmed = true.obs,
        _oidcIssuer = Rx<String?>(null),
        _oidcClientId = Rx<String?>(null),
        _themeMode = Rx<ThemeMode>(ThemeMode.system),
        _fileBrowserViewMode = 'list'.obs;

  final Rx<String> _serverUrl;
  final Rx<bool> _serverUrlConfirmed;
  final Rx<String?> _oidcIssuer;
  final Rx<String?> _oidcClientId;
  final Rx<ThemeMode> _themeMode;
  final Rx<String> _fileBrowserViewMode;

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
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController._(this._isInitialized, this._currentUser, this._isNoAuth);

  factory _FakeLoginController.initialized(String token) {
    return _FakeLoginController._(
      true.obs,
      Rx<OidcUser?>(_FakeOidcUser(token)),
      false.obs,
    );
  }

  final Rx<bool> _isInitialized;
  final Rx<OidcUser?> _currentUser;
  final Rx<bool> _isNoAuth;
  final List<bool> refreshTokenIfNeededCalls = [];

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  Rx<bool> get isNoAuth => _isNoAuth;

  @override
  Future<void> refreshTokenIfNeeded({bool force = false}) async {
    refreshTokenIfNeededCalls.add(force);
    if (force) {
      _currentUser.value = _FakeOidcUser('refreshed-token');
    }
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeOidcUser implements OidcUser {
  _FakeOidcUser(String accessToken) : _token = _FakeOidcToken(accessToken);

  final OidcToken _token;

  @override
  OidcToken get token => _token;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeOidcToken implements OidcToken {
  _FakeOidcToken(this.accessToken);

  @override
  final String accessToken;

  @override
  Duration? get expiresIn => null;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
