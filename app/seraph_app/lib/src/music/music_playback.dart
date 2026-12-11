// The playback wiring layer for the Subsonic music pages (T054).
//
// The detail views stay playback-agnostic; this service translates their
// play-all / play-one / play-next actions into calls on the existing player:
//
//   * every [TrackChild.path] (`<spaceProviderId>/<path in space>`) is handed
//     to [AudioPlayerController] verbatim - exactly like the file browser -
//     and the handler turns it into the WebDAV stream URL and album art
//     (`MyAudioHandler.mediaItemFor` -> `FileService.getFileUrl`), so no URL
//     is ever pre-built here;
//   * queues are started with `AudioPlayerController.setPlaylist` (play-all,
//     at the tapped index) and `AudioPlayerController.enqueue(playNext:)`
//     (play-next);
//   * every track that starts is reported with `scrobble submission=false`
//     (now playing) and every track that completes with
//     `scrobble submission=true` (play count + last played), both
//     fire-and-forget: a failed report is logged with `developer.log` and
//     never interrupts playback or throws into the UI.
//
// Completion is detected here rather than in the shared handler: this
// service keeps a path -> track map for the tracks it queued (the queue's
// `extras` only carry the path) and listens for [AudioPlayerController]'s
// current-item transitions to know when the reported "now playing" track
// stopped being the current one.

import 'dart:async';
import 'dart:developer' as developer;

import 'package:audio_service/audio_service.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/audio_tags.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';

/// The slice of the player [MusicPlayback] drives.
///
/// [AudioPlayerController] satisfies this structurally (its `setPlaylist`,
/// `enqueue`, `currentIndex` and `currentMediaItem` members line up 1:1),
/// which keeps the wiring unit-testable with a fake player.
abstract class MusicPlaybackPlayer {
  /// The queue index that is currently playing; -1 when nothing is.
  RxInt get currentIndex;

  /// The media item currently loaded in the player; null when nothing is.
  Rx<MediaItem?> get currentMediaItem;

  /// Replaces the queue with [files] (Space paths, like the file browser
  /// passes) and starts at [position].
  Future<void> setPlaylist(List<String> files, int position);

  /// Adds [files] after the playing track ([playNext]) or at the end.
  Future<void> enqueue(List<String> files, {required bool playNext});
}

/// Maps Subsonic tracks onto the app's audio player and reports plays to the
/// Subsonic API (T054).
///
/// Register it with `Get.put(MusicPlayback())` once the player and client
/// exist; the music views then call [playAll], [playOne] and [playNext].
/// Both dependencies can also be injected by constructor for tests.
class MusicPlayback extends GetxService {
  MusicPlayback({MusicPlaybackPlayer? player, SubsonicClient? client})
      : _playerOverride = player,
        _clientOverride = client;

  MusicPlaybackPlayer? _playerOverride;
  SubsonicClient? _clientOverride;

  /// The tracked tracks by Space path, so current-item transitions can be
  /// turned back into track ids for scrobbles.
  final Map<String, TrackChild> _tracksByPath = {};

  /// The path of the track whose `submission=false` report is outstanding;
  /// null when no tracked track is known to be playing.
  String? _nowPlayingPath;

  StreamSubscription<MediaItem?>? _transitions;

  MusicPlaybackPlayer get player =>
      _playerOverride ??= _ControllerAdapter(Get.find<AudioPlayerController>());

  SubsonicClient get client => _clientOverride ??= Get.find<SubsonicClient>();

  @override
  void onClose() {
    _transitions?.cancel();
    _transitions = null;
    super.onClose();
  }

  /// Plays [tracks] as a whole queue, starting at [startIndex] (clamped into
  /// the list). An empty [tracks] is a no-op.
  ///
  /// Passes the Space paths verbatim to `setPlaylist`, which builds the
  /// WebDAV URLs (T044 expects queue entries to resolve to them in track
  /// order), and reports the starting track as now playing.
  void playAll(List<TrackChild> tracks, {int startIndex = 0}) {
    if (tracks.isEmpty) {
      return;
    }
    final index = startIndex.clamp(0, tracks.length - 1);
    _register(tracks);
    _listenForTransitions();
    final start = tracks[index];
    _beginTrack(start);
    unawaited(
      player.setPlaylist(
        tracks.map((track) => track.path).toList(growable: false),
        index,
      ),
    );
  }

  /// Plays exactly one track: replaces the queue with it and starts it.
  void playOne(TrackChild track) {
    playAll([track]);
  }

  /// Queues [track] to play right after the current one. When nothing is
  /// playing the player starts with it, so it is reported as now playing
  /// right away.
  void playNext(TrackChild track) {
    _register([track]);
    _listenForTransitions();
    if (player.currentIndex.value < 0) {
      _beginTrack(track);
    }
    unawaited(player.enqueue([track.path], playNext: true));
  }

  /// Marks [track] as the now-playing track: completes the previously
  /// reported one (its queue slot is gone) and reports [track] as now
  /// playing. The transition listener skips the resulting current-item
  /// change because the path already matches.
  void _beginTrack(TrackChild track) {
    final previous = _nowPlayingPath;
    _nowPlayingPath = track.path;
    if (previous != null && previous != track.path) {
      _complete(previous);
    }
    _report(track, submission: false);
  }

  /// Sends the completion report for [path], if it was a tracked track.
  void _complete(String path) {
    final track = _tracksByPath[path];
    if (track != null) {
      _report(track, submission: true);
    }
  }

  void _register(List<TrackChild> tracks) {
    for (final track in tracks) {
      if (track.path.isNotEmpty) {
        _tracksByPath[track.path] = track;
      }
    }
  }

  /// Starts watching the player's current item once (lazily, on the first
  /// play action): leaving the reported now-playing track completes it, and
  /// arriving at another tracked track reports it as now playing.
  void _listenForTransitions() {
    if (_transitions != null) {
      return;
    }
    _transitions = player.currentMediaItem.listen((item) {
      final path = item == null ? null : mediaItemPath(item);
      final previous = _nowPlayingPath;
      if (previous == null || previous == path) {
        return;
      }
      // The reported now-playing track is no longer current: it completed.
      _nowPlayingPath = null;
      _complete(previous);
      if (path != null && _tracksByPath.containsKey(path)) {
        _nowPlayingPath = path;
        _report(_tracksByPath[path]!, submission: false);
      }
    });
  }

  /// Fire-and-forget `scrobble` report: [submission] `false` marks the track
  /// as now playing, `true` records a completed play (play count + last
  /// played). Failures are logged and swallowed so playback never breaks.
  void _report(TrackChild track, {required bool submission}) {
    final id = track.id;
    if (id == null || id.isEmpty) {
      return;
    }
    unawaited(_scrobble(id, submission));
  }

  Future<void> _scrobble(String id, bool submission) async {
    try {
      await client.call('scrobble', <String, dynamic>{
        'id': id,
        'submission': submission ? 'true' : 'false',
      });
    } catch (error) {
      developer.log(
        'scrobble (submission=$submission) failed for $id: $error',
        name: 'seraph.music_playback',
        error: error,
      );
    }
  }
}

/// Binds [MusicPlayback] to the concrete [AudioPlayerController], whose
/// `setPlaylist`, `enqueue`, `currentIndex` and `currentMediaItem` members
/// already match [MusicPlaybackPlayer] 1:1.
class _ControllerAdapter implements MusicPlaybackPlayer {
  _ControllerAdapter(this._controller);

  final AudioPlayerController _controller;

  @override
  RxInt get currentIndex => _controller.currentIndex;

  @override
  Rx<MediaItem?> get currentMediaItem => _controller.currentMediaItem;

  @override
  Future<void> setPlaylist(List<String> files, int position) =>
      _controller.setPlaylist(files, position);

  @override
  Future<void> enqueue(List<String> files, {required bool playNext}) =>
      _controller.enqueue(files, playNext: playNext);
}
