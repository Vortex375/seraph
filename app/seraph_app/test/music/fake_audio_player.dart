import 'package:audio_service/audio_service.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';

/// Stands in for [AudioPlayerController] and records the queues it is given.
class FakeAudioPlayer extends GetxController implements AudioPlayerController {
  @override
  final currentIndex = RxInt(-1);

  @override
  final position = Rx<Duration>(Duration.zero);

  @override
  final completed = RxBool(false);

  @override
  final open = RxBool(false);

  @override
  final playing = RxBool(false);

  @override
  final buffering = RxBool(false);

  @override
  final currentMediaItem = Rx<MediaItem?>(null);

  /// Every `setPlaylist` call as (Space paths, start index).
  final playlists = <(List<String>, int)>[];

  /// Every `enqueue` call as (Space paths, playNext).
  final enqueues = <(List<String>, bool)>[];

  @override
  Future<void> setPlaylist(List<String> files, int position) async {
    playlists.add((files, position));
  }

  @override
  Future<void> enqueue(List<String> files, {required bool playNext}) async {
    enqueues.add((files, playNext));
  }

  @override
  Future<void> play() async {}

  @override
  Future<void> pause() async {}

  @override
  Future<void> closePlayer() async {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
