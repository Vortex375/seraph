// The playback wiring layer for the Subsonic music pages.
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
//     (now playing); a track that was played for half its length or four
//     minutes is then recorded with `scrobble submission=true` (play count
//     + last played). Both are fire-and-forget: a failed report is logged
//     with `developer.log` and never interrupts playback or throws into the
//     UI.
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

/// Maps Subsonic tracks onto the app's audio player and reports plays to the
/// Subsonic API.
///
/// Register it with `Get.put(MusicPlayback())` once the player and client
/// exist; the music views then call [playAll], [playOne] and [playNext].
class MusicPlayback extends GetxService {
  /// The tracked tracks by Space path, so current-item transitions can be
  /// turned back into track ids for scrobbles.
  final Map<String, TrackChild> _tracksByPath = {};

  /// The path of the track whose `submission=false` report is outstanding;
  /// null when no tracked track is known to be playing.
  String? _nowPlayingPath;

  StreamSubscription<MediaItem?>? _transitions;
  StreamSubscription<Duration>? _positions;
  StreamSubscription<bool>? _completions;

  /// Furthest position reached in the now-playing track. The player's
  /// position has already reset by the time the item change is seen, so the
  /// played share has to be remembered.
  Duration _furthest = Duration.zero;

  AudioPlayerController get player => Get.find<AudioPlayerController>();

  SubsonicClient get client => Get.find<SubsonicClient>();

  @override
  void onClose() {
    _transitions?.cancel();
    _transitions = null;
    _positions?.cancel();
    _positions = null;
    _completions?.cancel();
    _completions = null;
    super.onClose();
  }

  /// Plays [tracks] as a whole queue, starting at [startIndex] (clamped into
  /// the list). An empty [tracks] is a no-op.
  ///
  /// Passes the Space paths verbatim to `setPlaylist`, which builds the
  /// WebDAV URLs, and reports the starting track as now playing.
  void playAll(List<TrackChild> tracks, {int startIndex = 0}) {
    if (tracks.isEmpty) {
      return;
    }
    final index = startIndex.clamp(0, tracks.length - 1);
    _register(tracks);
    _listenForTransitions();
    final start = tracks[index];
    _beginTrack(start);
    unawaited(_start(tracks.map((track) => track.path).toList(), index));
  }

  Future<void> _start(List<String> paths, int index) async {
    await player.setPlaylist(paths, index);
    await player.play();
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
    _furthest = Duration.zero;
    _report(track, submission: false);
  }

  /// Records the play of [path] if it was tracked and listened to long
  /// enough; a skip is not a play.
  void _complete(String path) {
    final track = _tracksByPath[path];
    if (track != null && countsAsPlay(_furthest, track.duration)) {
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
    _positions = player.position.listen((position) {
      if (position > _furthest) _furthest = position;
    });
    // The last track of a queue ends without a current-item change.
    _completions = player.completed.listen((done) {
      final path = _nowPlayingPath;
      if (!done || path == null) return;
      _nowPlayingPath = null;
      _complete(path);
    });
    _transitions = player.currentMediaItem.listen((item) {
      final path = item == null ? null : mediaItemPath(item);
      final previous = _nowPlayingPath;
      if (previous == null || previous == path) {
        return;
      }
      // The reported now-playing track is no longer current: it completed.
      _nowPlayingPath = null;
      _complete(previous);
      _furthest = Duration.zero;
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
      await client.call(
        'scrobble',
        params: <String, dynamic>{
          'id': id,
          'submission': submission ? 'true' : 'false',
        },
      );
    } catch (error) {
      developer.log(
        'scrobble (submission=$submission) failed for $id: $error',
        name: 'seraph.music_playback',
        error: error,
      );
    }
  }
}

/// Subsonic's usual scrobble rule: half of the track or four minutes,
/// whichever comes first. [durationSeconds] of 0 (unknown) leaves only the
/// four-minute rule.
bool countsAsPlay(Duration played, int durationSeconds) {
  if (played >= const Duration(minutes: 4)) return true;
  return durationSeconds > 0 && played.inSeconds * 2 >= durationSeconds;
}
