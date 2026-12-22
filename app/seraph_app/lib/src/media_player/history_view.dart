import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:path/path.dart' as p;
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/media_player/audio_handler.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/history_label.dart';
import 'package:seraph_app/src/media_player/history_model.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

/// The current playlist and the archive of recent ones. Rows expand to their
/// tracks (file names): tapping a track plays that playlist from the track's
/// beginning; Play promotes an archived entry and restores its resume point.
/// Save as playlist offers the entry's paths to the add-to-playlist sheet.
class HistoryView extends StatefulWidget {
  static const String routeName = '/history';

  const HistoryView({super.key});

  @override
  State<HistoryView> createState() => _HistoryViewState();
}

class _HistoryViewState extends State<HistoryView> {
  final MyAudioHandler _handler = Get.find();

  @override
  void initState() {
    super.initState();
    _handler.loadHistory();
  }

  /// Plays the playlist [state] belongs to: an archived entry is promoted
  /// first, like Play does. With [track], the entry is restored from the
  /// tapped track at 0:00 instead of its stored resume point; without it,
  /// Play resumes where the playlist was left.
  Future<void> _play(
    HistoryState state,
    int? archiveIndex, {
    int? track,
  }) async {
    if (archiveIndex != null) {
      await _handler.editHistory(
        (s) => const HistoryModel().promote(s, archiveIndex),
      );
    }
    final stored = _handler.history.value.current!;
    final entry = track == null
        ? stored
        : HistoryEntry(
            paths: stored.paths,
            index: track,
            positionMs: 0,
            lastPlayed: stored.lastPlayed,
          );
    if (track != null) {
      // Store the reset resume point, so progress saved from here later on
      // starts from the tapped track at 0:00 rather than the old position.
      await _handler.editHistory(
        (s) => HistoryState(current: entry, archive: s.archive),
      );
    }
    await _handler.restoreHistoryEntry(entry);
    await Get.find<AudioPlayerController>().play();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: seraphAppBar(context, routeName: HistoryView.routeName),
      bottomNavigationBar: const MediaBottomBar(),
      body: StreamBuilder<HistoryState>(
        stream: _handler.history,
        initialData: _handler.history.value,
        builder: (context, snapshot) {
          final state = snapshot.data!;
          final now = DateTime.now();
          if (state.current == null && state.archive.isEmpty) {
            return const Center(child: Text('No recent playlists'));
          }
          return FastScroll(
            builder: (context, scroll) => ListView(
              controller: scroll,
              children: [
                if (state.current != null)
                  _row(state, state.current!, null, now),
                for (var i = 0; i < state.archive.length; i++)
                  _row(state, state.archive[i], i, now),
              ],
            ),
          );
        },
      ),
    );
  }

  Widget _row(
    HistoryState state,
    HistoryEntry entry,
    int? archiveIndex,
    DateTime now,
  ) {
    final isCurrent = archiveIndex == null;
    final tile = ExpansionTile(
      key: PageStorageKey(
        '${entry.lastPlayed}-${entry.paths.length}-${entry.paths.first}',
      ),
      leading: Icon(isCurrent ? Icons.play_circle : Icons.queue_music),
      title: Text(historyLabel(entry, now), overflow: TextOverflow.ellipsis),
      subtitle: isCurrent ? const Text('Current') : null,
      children: [
        Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            TextButton.icon(
              icon: const Icon(Icons.play_arrow),
              label: const Text('Play'),
              onPressed: () => _play(state, archiveIndex),
            ),
            TextButton.icon(
              icon: const Icon(Icons.playlist_add),
              label: const Text('Add to queue'),
              onPressed: () => Get.find<AudioPlayerController>().enqueue(
                entry.paths,
                playNext: false,
              ),
            ),
            TextButton.icon(
              icon: const Icon(Icons.playlist_add_check),
              label: const Text('Save as playlist'),
              onPressed: () => showAddToPlaylistSheet(
                context,
                client: Get.find<SubsonicClient>(),
                paths: entry.paths,
                initialName: historyLabel(entry, now),
              ),
            ),
          ],
        ),
        for (var i = 0; i < entry.paths.length; i++)
          ListTile(
            dense: true,
            title: Text(
              p.basename(entry.paths[i]),
              overflow: TextOverflow.ellipsis,
            ),
            onTap: () => _play(state, archiveIndex, track: i),
          ),
      ],
    );
    if (isCurrent) {
      return tile;
    }
    return Dismissible(
      key: ValueKey(
        'history-${entry.lastPlayed}-${entry.paths.first}-$archiveIndex',
      ),
      direction: DismissDirection.endToStart,
      background: Container(
        color: Theme.of(context).colorScheme.errorContainer,
        alignment: Alignment.centerRight,
        padding: const EdgeInsets.only(right: 24),
        child: const Icon(Icons.delete),
      ),
      onDismissed: (_) => _handler.editHistory(
        (s) => const HistoryModel().delete(s, archiveIndex),
      ),
      child: tile,
    );
  }
}
