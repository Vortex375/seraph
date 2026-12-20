// Unit tests for the playback wiring layer: play-all / play-one must
// hand the Space paths to `AudioPlayerController.setPlaylist` in track order
// at the tapped index, play-next must `enqueue(..., playNext: true)`, and
// every reported play must produce the right `scrobble` call - with a
// throwing client never breaking the caller.

import 'package:audio_service/audio_service.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/audio_tags.dart';
import 'package:seraph_app/src/music/music_models.dart';
import 'package:seraph_app/src/music/music_playback.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';

/// A queue entry the way `MyAudioHandler.mediaItemFor` builds it: id is the
/// (fake) WebDAV URL, the Space path rides along in `extras`.
MediaItem _item(String path) => MediaItem(
      id: 'https://server.example.com/dav/p/$path',
      title: path,
      extras: {'path': path},
    );

/// One recorded `setPlaylist(files, position)` call. A record would not do:
/// record `==` compares its `List` fields by identity, not contents.
class _QueueCall {
  _QueueCall(this.files, this.position);

  final List<String> files;
  final int position;

  @override
  bool operator ==(Object other) =>
      other is _QueueCall &&
      other.position == position &&
      _samePaths(other.files, files);

  @override
  int get hashCode => Object.hash(files.join('\n'), position);

  @override
  String toString() => 'setPlaylist($files, $position)';
}

/// One recorded `enqueue(files, playNext:)` call (see [_QueueCall]).
class _EnqueueCall {
  _EnqueueCall(this.files, this.playNext);

  final List<String> files;
  final bool playNext;

  @override
  bool operator ==(Object other) =>
      other is _EnqueueCall &&
      other.playNext == playNext &&
      _samePaths(other.files, files);

  @override
  int get hashCode => Object.hash(files.join('\n'), playNext);

  @override
  String toString() => 'enqueue($files, playNext: $playNext)';
}

bool _samePaths(List<String> a, List<String> b) {
  if (a.length != b.length) {
    return false;
  }
  for (var i = 0; i < a.length; i++) {
    if (a[i] != b[i]) {
      return false;
    }
  }
  return true;
}

/// Records every `setPlaylist` / `enqueue` call and lets a test drive the
/// current-item transitions the way the real player would.
class _FakePlayer extends GetxController implements AudioPlayerController {
  @override
  final currentIndex = RxInt(-1);

  @override
  final position = Rx<Duration>(Duration.zero);

  @override
  final completed = RxBool(false);

  @override
  Future<void> play() async {}

  @override
  final currentMediaItem = Rx<MediaItem?>(null);

  /// Every `setPlaylist` call, in order.
  final playlists = <_QueueCall>[];

  /// Every `enqueue` call, in order.
  final enqueues = <_EnqueueCall>[];

  @override
  Future<void> setPlaylist(List<String> files, int position) async {
    playlists.add(_QueueCall(files, position));
  }

  @override
  Future<void> enqueue(List<String> files, {required bool playNext}) async {
    enqueues.add(_EnqueueCall(files, playNext));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Records every `call`; optionally fails every call like a server that is
/// having a bad day.
class _RecordingClient implements SubsonicClient {
  _RecordingClient({this.fail = false});

  final bool fail;

  /// The (method, params) pairs, in order.
  final calls = <(String, Map<String, dynamic>?)>[];

  /// The scrobble submissions seen so far, as `(id, submission)` pairs.
  List<(Object?, Object?)> get scrobbles => [
        for (final (method, params) in calls)
          if (method == 'scrobble') (params?['id'], params?['submission']),
      ];

  @override
  Future<Map<String, dynamic>> call(
    String method, {
    Map<String, dynamic>? params,
    bool post = false,
  }) async {
    calls.add((method, params));
    if (fail) {
      throw const SubsonicException(70, 'server is down');
    }
    return const {'status': 'ok'};
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Lets every pending microtask/timer (the fire-and-forget scrobbles and the
/// Rx transition listeners) run to completion.
Future<void> _settle() => Future<void>.delayed(Duration.zero);

MusicPlayback _playback(_FakePlayer player, SubsonicClient client) {
  Get.put<AudioPlayerController>(player);
  Get.put<SubsonicClient>(client);
  return Get.put(MusicPlayback());
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    Get.testMode = true;
    Get.reset();
  });
  tearDown(Get.reset);

  const trackA = TrackChild(
    id: 't1',
    title: '01.mp3',
    path: 'space1/album/01.mp3',
    duration: 200,
  );
  const trackB = TrackChild(
    id: 't2',
    title: '02.mp3',
    path: 'space1/album/02.mp3',
    duration: 200,
  );
  const trackC = TrackChild(
    id: 't3',
    title: '03.flac',
    path: 'space2/folder/03.flac',
    duration: 200,
  );

  group('play-all / play-one', () {
    test(
        'passes the Space paths verbatim in track order from the tapped '
        'index', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playAll([trackA, trackB, trackC], startIndex: 1);

      expect(player.playlists, [
        _QueueCall([
          'space1/album/01.mp3',
          'space1/album/02.mp3',
          'space2/folder/03.flac',
        ], 1),
      ]);
      // The track that starts (the tapped index) is reported as now playing.
      expect(client.scrobbles, [('t2', 'false')]);
      await _settle();
    });

    test('starts at index 0 by default', () async {
      final player = _FakePlayer();
      final playback = _playback(player, _RecordingClient());

      playback.playAll([trackA, trackB]);

      expect(player.playlists, [
        _QueueCall(['space1/album/01.mp3', 'space1/album/02.mp3'], 0),
      ]);
    });

    test('play-one queues exactly the one track and starts it', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playOne(trackB);

      expect(player.playlists, [
        _QueueCall(['space1/album/02.mp3'], 0),
      ]);
      expect(client.scrobbles, [('t2', 'false')]);
      await _settle();
    });

    test('an empty list is a no-op: no queue call, no scrobble', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playAll(const []);

      expect(player.playlists, isEmpty);
      expect(client.calls, isEmpty);
    });
  });

  group('play-next', () {
    test('enqueues with playNext: true', () async {
      final player = _FakePlayer();
      player.currentIndex.value = 0; // something is already playing
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playNext(trackC);

      expect(player.enqueues, [
        _EnqueueCall(['space2/folder/03.flac'], true),
      ]);
      // Nothing started yet, so nothing is reported as now playing.
      expect(client.calls, isEmpty);
      await _settle();
    });

    test(
      'reports the queued track as now playing when nothing plays yet',
      () async {
        final player = _FakePlayer(); // currentIndex stays -1
        final client = _RecordingClient();
        final playback = _playback(player, client);

        playback.playNext(trackC);

        expect(player.enqueues, [
          _EnqueueCall(['space2/folder/03.flac'], true),
        ]);
        expect(client.scrobbles, [('t3', 'false')]);
        await _settle();
      },
    );
  });

  group('scrobble completions', () {
    test(
      'moving on to the next queued track completes the previous one',
      () async {
        final player = _FakePlayer();
        final client = _RecordingClient();
        final playback = _playback(player, client);

        playback.playAll([trackA, trackB]);
        await _settle();

        // A played past half its length, then the player moves to B.
        player.position.value = const Duration(seconds: 150);
        player.currentIndex.value = 1;
        player.currentMediaItem.value = _item(trackB.path);
        await _settle();

        expect(client.scrobbles, [
          ('t1', 'false'), // A starts
          ('t1', 'true'), // A completes
          ('t2', 'false'), // B starts
        ]);
      },
    );

    test(
      'leaving the queue for an untracked item completes the track',
      () async {
        final player = _FakePlayer();
        final client = _RecordingClient();
        final playback = _playback(player, client);

        playback.playAll([trackA]);
        await _settle();

        player.position.value = const Duration(seconds: 100);
        player.currentMediaItem.value = _item('dav/some-file-from-elsewhere');
        await _settle();

        expect(client.scrobbles, [('t1', 'false'), ('t1', 'true')]);
      },
    );

    test(
        're-playing the same track does not duplicate the now-playing '
        'report', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playAll([trackA]);
      await _settle();

      // The handler re-publishes the same current item (e.g. tags arriving).
      player.currentMediaItem.value = _item(trackA.path);
      await _settle();

      expect(client.scrobbles, [('t1', 'false')]);
    });
  });

  group('what counts as a play', () {
    test('a skipped track is only reported as now playing', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playAll([trackA, trackB]);
      player.position.value = const Duration(seconds: 20);
      player.currentIndex.value = 1;
      player.currentMediaItem.value = _item(trackB.path);
      await _settle();

      expect(client.scrobbles, [('t1', 'false'), ('t2', 'false')]);
    });

    test(
      'the last track is recorded when the queue ends after the rule',
      () async {
        final player = _FakePlayer();
        final client = _RecordingClient();
        final playback = _playback(player, client);

        playback.playAll([trackA]);
        player.position.value = const Duration(seconds: 190);
        player.completed.value = true;
        await _settle();

        expect(client.scrobbles, [('t1', 'false'), ('t1', 'true')]);
      },
    );

    test('a skipped last track is not recorded when the queue ends', () async {
      final player = _FakePlayer();
      final client = _RecordingClient();
      final playback = _playback(player, client);

      playback.playAll([trackA]);
      player.position.value = const Duration(seconds: 10);
      player.completed.value = true;
      await _settle();

      expect(client.scrobbles, [('t1', 'false')]);
    });

    test('half the track, or four minutes, counts', () {
      expect(countsAsPlay(const Duration(seconds: 100), 200), isTrue);
      expect(countsAsPlay(const Duration(seconds: 99), 200), isFalse);
      expect(countsAsPlay(const Duration(minutes: 4), 1800), isTrue);
      expect(countsAsPlay(const Duration(minutes: 3), 0), isFalse);
    });
  });

  group('failing SubsonicClient', () {
    test('a throwing client never breaks the caller', () async {
      final player = _FakePlayer();
      final client = _RecordingClient(fail: true);
      final playback = _playback(player, client);

      // No exception escapes any of the three actions.
      playback.playAll([trackA, trackB]);
      playback.playNext(trackC);
      player.position.value = const Duration(seconds: 150);
      player.currentIndex.value = 1;
      player.currentMediaItem.value = _item(trackB.path);
      await _settle();

      // The queue calls still went through...
      expect(player.playlists.length, 1);
      expect(player.enqueues.length, 1);
      // ... and the scrobbles were attempted (and swallowed).
      expect(client.scrobbles, [
        ('t1', 'false'),
        ('t3', 'false'),
        ('t3', 'true'),
        ('t2', 'false'),
      ]);
    });
  });

  group('integration with the real controller shape', () {
    test(
        'the queue entries the layer hands over carry the Space paths the '
        'handler turns into mediaItem paths', () {
      // mediaItemPath is what the player reads back out of a queue entry;
      // what music_playback passes to setPlaylist must survive it.
      final item = _item(trackA.path);
      expect(mediaItemPath(item), trackA.path);
    });
  });
}
