import 'dart:async';
import 'dart:io';

import 'package:audio_service/audio_service.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:just_audio_platform_interface/just_audio_platform_interface.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/media_player/audio_handler.dart';

class _FakeFileService implements FileService {
  @override
  String getFileUrl(String path) => 'u/$path';
  @override
  String getAlbumArtUrl(String path) => 'art/$path';
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Just enough of a player for just_audio to keep its sequence state.
class _Player extends AudioPlayerPlatform {
  _Player(super.id);

  final _events = StreamController<PlaybackEventMessage>.broadcast();

  void _ready(int? index) => _events.add(PlaybackEventMessage(
        processingState: ProcessingStateMessage.ready,
        updatePosition: Duration.zero,
        updateTime: DateTime.now(),
        bufferedPosition: Duration.zero,
        icyMetadata: null,
        duration: const Duration(minutes: 3),
        currentIndex: index,
        androidAudioSessionId: null,
      ));

  @override
  Stream<PlaybackEventMessage> get playbackEventMessageStream => _events.stream;
  @override
  Future<LoadResponse> load(LoadRequest request) async {
    _ready(request.initialIndex);
    return LoadResponse(duration: const Duration(minutes: 3));
  }
  @override
  Future<SetVolumeResponse> setVolume(SetVolumeRequest request) async =>
      SetVolumeResponse();
  @override
  Future<SetSpeedResponse> setSpeed(SetSpeedRequest request) async =>
      SetSpeedResponse();
  @override
  Future<SetPitchResponse> setPitch(SetPitchRequest request) async =>
      SetPitchResponse();
  @override
  Future<SetSkipSilenceResponse> setSkipSilence(
          SetSkipSilenceRequest request) async =>
      SetSkipSilenceResponse();
  @override
  Future<SetLoopModeResponse> setLoopMode(SetLoopModeRequest request) async =>
      SetLoopModeResponse();
  @override
  Future<SetShuffleModeResponse> setShuffleMode(
          SetShuffleModeRequest request) async =>
      SetShuffleModeResponse();
  @override
  Future<SetShuffleOrderResponse> setShuffleOrder(
          SetShuffleOrderRequest request) async =>
      SetShuffleOrderResponse();
  @override
  Future<PlayResponse> play(PlayRequest request) async => PlayResponse();
  @override
  Future<PauseResponse> pause(PauseRequest request) async => PauseResponse();
  @override
  Future<SeekResponse> seek(SeekRequest request) async {
    _ready(request.index);
    return SeekResponse();
  }
  @override
  Future<DisposeResponse> dispose(DisposeRequest request) async =>
      DisposeResponse();
}

class _Platform extends JustAudioPlatform {
  @override
  Future<AudioPlayerPlatform> init(InitRequest request) async =>
      _Player(request.id);
  @override
  Future<DisposePlayerResponse> disposePlayer(
          DisposePlayerRequest request) async =>
      DisposePlayerResponse();
  @override
  Future<DisposeAllPlayersResponse> disposeAllPlayers(
          DisposeAllPlayersRequest request) async =>
      DisposeAllPlayersResponse();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('the next item follows the shuffled order, not the queue order',
      () async {
    final dir = Directory.systemTemp.createTempSync('seraph_next_item_test');
    addTearDown(() => dir.deleteSync(recursive: true));
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(
        const MethodChannel('plugins.flutter.io/path_provider'),
        (call) async => dir.path);
    messenger.setMockMethodCallHandler(
        const MethodChannel('com.ryanheise.audio_session'),
        (call) async => null);
    JustAudioPlatform.instance = _Platform();
    Get.put<FileService>(_FakeFileService());
    addTearDown(Get.reset);

    final handler = MyAudioHandler();
    final paths = [for (var i = 0; i < 20; i++) 't$i'];
    await handler.updateQueue([
      for (final path in paths)
        MediaItem(id: 'u/$path', title: path, extras: {'path': path})
    ]);
    await handler.play();
    await pumpEventQueue();
    expect(handler.nextItem.value?.title, 't1');

    await handler.setShuffleMode(AudioServiceShuffleMode.all);
    final order = <String>[];
    // walk the shuffled queue: each announced item is the one skipped to
    for (var i = 0; i < 5; i++) {
      await pumpEventQueue();
      final next = handler.nextItem.value!.title;
      order.add(next);
      await handler.skipToNext();
      await pumpEventQueue();
      expect(handler.mediaItem.value?.title, next);
    }
    // 20 tracks: a shuffle that keeps the queue order is practically impossible
    expect(order, isNot(['t1', 't2', 't3', 't4', 't5']));
    await handler.stop();
    expect(handler.nextItem.value, isNull);
  });
}
