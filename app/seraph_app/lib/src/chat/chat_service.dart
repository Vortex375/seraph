import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:http/http.dart' as http;
import 'package:seraph_app/src/chat/chat_models.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';

typedef ChatImageFetcher = Future<Uint8List> Function(
    String sessionId, String imageId);

/// An HTTP failure opening a chat reply stream. The status is retained so
/// the controller can handle a stale proposal confirmation (409) specially.
class ChatRequestException implements Exception {
  ChatRequestException(this.statusCode, [String? message])
      : message = message ?? 'Chat request failed ($statusCode)';

  final int statusCode;
  final String message;

  @override
  String toString() => 'ChatRequestException($statusCode): $message';
}

class ChatService {
  ChatService(this.settingsController, this.loginController, {Dio? dio, http.Client? httpClient})
      : dio = dio ?? Dio(BaseOptions(baseUrl: settingsController.serverUrl.value)),
        httpClient = httpClient ?? http.Client() {
    settingsController.serverUrl.listen((url) {
      this.dio.options.baseUrl = url;
      _canRefineImages = null;
    });
  }

  final SettingsController settingsController;
  final LoginController loginController;
  final Dio dio;
  final http.Client httpClient;

  Future<Map<String, String>> _getRequestHeaders() =>
      loginController.authHeaders();

  Future<List<ChatSession>> listSessions() async {
    final response = await dio.get<List<dynamic>>(
      '/api/v1/chat/sessions',
      options: Options(headers: await _getRequestHeaders()),
    );

    return (response.data ?? const [])
        .map((item) => ChatSession.fromJson(item as Map<String, dynamic>))
        .toList();
  }

  Future<ChatSession> createSession(String title) async {
    final response = await dio.post<Map<String, dynamic>>(
      '/api/v1/chat/sessions',
      data: {'title': title},
      options: Options(headers: await _getRequestHeaders()),
    );

    return ChatSession.fromJson(response.data!);
  }

  bool? _canRefineImages;

  /// Whether the server can refine images. Only an answer from the server is
  /// cached; a failed request counts as "no" and is asked again next time.
  Future<bool> canRefineImages() async {
    final cached = _canRefineImages;
    if (cached != null) {
      return cached;
    }
    try {
      final response = await dio.get<Map<String, dynamic>>(
        '/api/v1/chat/capabilities',
        options: Options(headers: await _getRequestHeaders()),
      );
      return _canRefineImages = response.data?['image_refinement'] == true;
    } catch (_) {
      return false;
    }
  }

  /// Creates a chat holding a copy of the image to refine. The prompt is sent
  /// afterwards as an ordinary message.
  Future<({ChatSession session, List<ChatImage> sourceImages})>
      createRefinement(
          List<({String filename, Uint8List bytes})> images) async {
    final form = FormData();
    // The same field name for every part; their order is the picture order.
    form.files.addAll([
      for (final image in images)
        MapEntry('image',
            MultipartFile.fromBytes(image.bytes, filename: image.filename)),
    ]);
    final response = await dio.post<Map<String, dynamic>>(
      '/api/v1/chat/refinements',
      data: form,
      options: Options(headers: await _getRequestHeaders()),
    );
    final session = ChatSession.fromJson(response.data!['session'] as Map);
    return (
      session: session,
      sourceImages: [
        for (final image in (response.data!['source_images'] as List?) ??
            [response.data!['source_image']])
          ChatImage.fromJson(image, sessionId: session.id, isSource: true),
      ],
    );
  }

  Future<void> deleteSession(String sessionId) async {
    await dio.delete<void>(
      '/api/v1/chat/sessions/$sessionId',
      options: Options(headers: await _getRequestHeaders()),
    );
  }

  Future<List<ChatMessage>> listMessages(String sessionId) async {
    final response = await dio.get<List<dynamic>>(
      '/api/v1/chat/sessions/$sessionId/messages',
      options: Options(headers: await _getRequestHeaders()),
    );

    return (response.data ?? const [])
        .map((item) => ChatMessage.fromJson(
              item as Map<String, dynamic>,
              sessionId: sessionId,
            ))
        .toList();
  }

  /// Fetches a Generated Image's stored bytes from its chat. The endpoint is
  /// owner-scoped by the server; the app never turns these bytes into a
  /// Gallery Item or a file-search result.
  ///
  /// As with the other authenticated byte loaders, an expired token gets one
  /// forced refresh and one retry. Other failures (including 404) propagate
  /// unchanged so the UI can distinguish "No longer available" from a
  /// retryable network failure.
  Future<Uint8List> fetchImage(String sessionId, String imageId) async {
    Future<Uint8List> request() async {
      final response = await dio.get<List<int>>(
        '/api/v1/chat/sessions/$sessionId/images/$imageId',
        options: Options(
          responseType: ResponseType.bytes,
          headers: await _getRequestHeaders(),
        ),
      );
      return Uint8List.fromList(response.data ?? const []);
    }

    try {
      return await request();
    } on DioException catch (error) {
      final status = error.response?.statusCode;
      if (status != 401 && status != 403) {
        rethrow;
      }
      await loginController.refreshTokenIfNeeded(force: true);
      return request();
    }
  }

  Stream<Map<String, dynamic>> sendMessageAndStreamReply(
    String sessionId,
    String message, {
    String? confirmProposalId,
  }) async* {
    final request = http.Request(
      'POST',
      Uri.parse('${settingsController.serverUrl.value}/api/v1/chat/sessions/$sessionId/messages/stream'),
    );
    request.headers.addAll({
      'Content-Type': 'application/json',
      'Accept': 'text/event-stream',
      ...await _getRequestHeaders(),
    });
    request.body = jsonEncode({
      'message': message,
      if (confirmProposalId != null) 'confirm_proposal_id': confirmProposalId,
    });

    final response = await httpClient.send(request);
    if (response.statusCode < 200 || response.statusCode >= 300) {
      throw ChatRequestException(
        response.statusCode,
        'Failed to open assistant reply stream (${response.statusCode})',
      );
    }

    final stream = response.stream
        .transform(utf8.decoder)
        .transform(const LineSplitter());

    final dataLines = <String>[];
    await for (final line in stream) {
      if (line.isEmpty) {
        if (dataLines.isEmpty) {
          continue;
        }

        final payload = dataLines.join('\n');
        dataLines.clear();
        yield json.decode(payload) as Map<String, dynamic>;
        continue;
      }

      if (line.startsWith('data:')) {
        dataLines.add(line.substring(5).trimLeft());
      }
    }
  }
}
